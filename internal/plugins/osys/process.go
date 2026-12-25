package osys

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

type Proc interface {
	Pid() int
	Stdin() io.WriteCloser
	Stdout() io.ReadCloser
	Done() <-chan struct{}
	Wait() error
	Close(grace time.Duration) error
}

type starter func(ctx context.Context, command string, log io.Writer) (Proc, error)

var ErrNoBackground = errors.New("this surface cannot run a background process")

type bgKey struct{}

func AsBackground(ctx context.Context) context.Context { return context.WithValue(ctx, bgKey{}, true) }

func IsBackground(ctx context.Context) bool { v, _ := ctx.Value(bgKey{}).(bool); return v }

const (
	procExpiry = time.Hour
	procGrace  = 2 * time.Second
	waitMax    = 10 * time.Minute
	logTail    = 200

	maxJobs     = 8
	maxLogBytes = 64 << 20
)

type cappedLog struct {
	mu      sync.Mutex
	f       *os.File
	written int64
	dropped int64
}

func (c *cappedLog) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	keep := int64(len(p))
	if room := int64(maxLogBytes) - c.written; keep > room {
		keep = max(room, 0)
	}
	if keep > 0 {
		n, err := c.f.Write(p[:keep])
		c.written += int64(n)
		if err != nil {
			return n, err
		}
	}
	c.dropped += int64(len(p)) - keep
	return len(p), nil
}

func (c *cappedLog) finish() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.dropped > 0 {
		fmt.Fprintf(c.f, "\n[the log keeps the first %d MB; %d more bytes of output were not kept]\n", maxLogBytes>>20, c.dropped)
	}
	c.f.Close()
}

type proc struct {
	ID, Command, Log string
	PID              int
	Started          time.Time
	owner            string
	outside          bool
	p                Proc
	pumped           chan struct{}
	mu               sync.Mutex
	exited           time.Time
	status           string
}

func (p *proc) state() (status string, exited time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.status, p.exited
}

type ForeignProcess struct{ ID string }

func (e *ForeignProcess) Error() string {
	return fmt.Sprintf("blocked: %s was started outside the sandbox by another conversation, and this task's commands run in the sandbox, "+
		"so it can't read, write to, stop or wait on it. This is a safety boundary, not a bug", e.ID)
}

func (s *Service) asker(ctx context.Context) (conversation string, confined bool) {
	if s.caller == nil {
		return "", false
	}
	return s.caller(ctx)
}

func (s *Service) mayReach(ctx context.Context, pr *proc) bool {
	if !pr.outside {
		return true
	}
	conversation, confined := s.asker(ctx)
	return !confined || (conversation != "" && conversation == pr.owner)
}

func (s *Service) mayReadLog(ctx context.Context, target string) error {
	if _, confined := s.asker(ctx); !confined || (Roots{Deny: []string{s.procDir}}).Check(target, false) == nil {
		return nil
	}
	_, err := s.find(ctx, strings.TrimSuffix(filepath.Base(target), ".log"))
	return err
}

func startedOutside(p Proc) bool {
	c, ok := p.(interface{ Confined() bool })
	return !ok || !c.Confined()
}

func (s *Service) launch(ctx context.Context, command string) (*proc, error) {
	if s.start == nil {
		return nil, ErrNoBackground
	}
	if err := os.MkdirAll(s.procDir, 0o700); err != nil {
		return nil, err
	}
	id := fmt.Sprintf("%06x", rand.Uint32()&0xffffff)
	logPath := filepath.Join(s.procDir, id+".log")
	f, err := os.OpenFile(logPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, err
	}
	lw := &cappedLog{f: f}
	p, err := s.start(context.WithoutCancel(ctx), command, lw)
	if err != nil {
		f.Close()
		os.Remove(logPath)
		return nil, err
	}
	owner, _ := s.asker(ctx)
	pr := &proc{ID: id, Command: command, Log: logPath, PID: p.Pid(), Started: time.Now(), owner: owner, outside: startedOutside(p), p: p, pumped: make(chan struct{})}
	s.mu.Lock()
	s.procs[id] = pr
	s.mu.Unlock()
	go func() {
		_, _ = io.Copy(lw, p.Stdout())
		err := p.Wait()
		lw.finish()
		pr.mu.Lock()
		pr.exited = time.Now()
		pr.status = ""
		if err != nil {
			pr.status = err.Error()
		}
		pr.mu.Unlock()
		close(pr.pumped)
	}()
	return pr, nil
}

func (s *Service) forget(pr *proc) {
	s.mu.Lock()
	delete(s.procs, pr.ID)
	s.mu.Unlock()
	os.Remove(pr.Log)
}

func (s *Service) Background(ctx context.Context, command string) (string, error) {
	if n := s.runningCount(); n >= maxJobs {
		return "", fmt.Errorf("%d background processes are running, the most there may be: os_process list shows them, os_process kill ends one", n)
	}
	pr, err := s.launch(AsBackground(ctx), command)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("started %s in the background (pid %d); log: %s\nos_process log|wait|kill %s follows it", pr.ID, pr.PID, pr.Log, pr.ID), nil
}

func (s *Service) execStarted(ctx context.Context, pr *proc, timeout time.Duration) (string, error) {
	select {
	case <-pr.pumped:
		out := s.tail(pr, maxOutputBytes)
		status, _ := pr.state()
		s.forget(pr)
		if status != "" {
			return out, errors.New(status)
		}
		return out, nil
	case <-ctx.Done():
		_ = pr.p.Close(procGrace)
		<-pr.pumped
		out := s.tail(pr, maxOutputBytes)
		s.forget(pr)
		return out, ctx.Err()
	case <-time.After(timeout):
		if n := s.runningCount() - 1; n >= maxJobs {
			_ = pr.p.Close(procGrace)
			<-pr.pumped
			out := s.tail(pr, maxOutputBytes)
			s.forget(pr)
			return out, fmt.Errorf("command timed out after %s and was ended: %d background processes already run, the most there may be", timeout, n)
		}
		return s.tail(pr, maxOutputBytes) + fmt.Sprintf("\n[still running after %s; moved to the background as %s — os_process log|wait|kill %s]", timeout, pr.ID, pr.ID), nil
	}
}

func (s *Service) tail(pr *proc, n int) string {
	b, err := os.ReadFile(pr.Log)
	if err != nil {
		return ""
	}
	return clipMiddle(string(b), n)
}

func (s *Service) prune() {
	s.mu.Lock()
	var old []*proc
	for _, pr := range s.procs {
		if _, exited := pr.state(); !exited.IsZero() && time.Since(exited) > procExpiry {
			old = append(old, pr)
		}
	}
	s.mu.Unlock()
	for _, pr := range old {
		s.forget(pr)
	}
}

func (s *Service) find(ctx context.Context, id string) (*proc, error) {
	s.prune()
	s.mu.Lock()
	pr := s.procs[strings.TrimSpace(id)]
	s.mu.Unlock()
	if pr == nil {
		return nil, fmt.Errorf("no background process %q (os_process list shows them; a finished one is kept an hour)", id)
	}
	if !s.mayReach(ctx, pr) {
		return nil, &ForeignProcess{ID: pr.ID}
	}
	return pr, nil
}

func (s *Service) ProcessList(ctx context.Context) string {
	s.prune()
	s.mu.Lock()
	all := make([]*proc, 0, len(s.procs))
	for _, pr := range s.procs {
		all = append(all, pr)
	}
	s.mu.Unlock()
	all = slices.DeleteFunc(all, func(pr *proc) bool { return !s.mayReach(ctx, pr) })
	if len(all) == 0 {
		return "no background processes"
	}
	sort.Slice(all, func(i, j int) bool { return all[i].Started.Before(all[j].Started) })
	var b strings.Builder
	for _, pr := range all {
		status, exited := pr.state()
		state := "running"
		if !exited.IsZero() {
			state = "exited 0"
			if status != "" {
				state = status
			}
			state += " " + exited.Format("15:04:05")
		}
		fmt.Fprintf(&b, "%s  pid %d  %s  started %s  %s\n", pr.ID, pr.PID, state, pr.Started.Format("15:04:05"), clip(pr.Command, 120))
	}
	return strings.TrimRight(b.String(), "\n")
}

func (s *Service) ProcessLog(ctx context.Context, id string, offset, limit int) (string, error) {
	pr, err := s.find(ctx, id)
	if err != nil {
		return "", err
	}
	f, err := os.Open(pr.Log)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if offset <= 0 && limit <= 0 {
		b, err := io.ReadAll(f)
		if err != nil {
			return "", err
		}
		if n := strings.Count(string(b), "\n"); n > logTail {
			offset = n - logTail + 1
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return "", err
		}
	}
	out, err := readLines(f, offset, limit, maxOutputBytes, "")
	if err != nil {
		return "", err
	}
	status, _ := pr.state()
	switch {
	case status != "":
		out += "\n[" + status + "]"
	case s.running(pr):
		out += "\n[still running]"
	default:
		out += "\n[exited 0]"
	}
	return out, nil
}

func (s *Service) runningCount() int {
	s.mu.Lock()
	all := make([]*proc, 0, len(s.procs))
	for _, pr := range s.procs {
		all = append(all, pr)
	}
	s.mu.Unlock()
	n := 0
	for _, pr := range all {
		if s.running(pr) {
			n++
		}
	}
	return n
}

func (s *Service) running(pr *proc) bool {
	select {
	case <-pr.pumped:
		return false
	default:
		return true
	}
}

func (s *Service) ProcessWait(ctx context.Context, id string, timeout time.Duration) (string, error) {
	pr, err := s.find(ctx, id)
	if err != nil {
		return "", err
	}
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	if timeout > waitMax {
		timeout = waitMax
	}
	select {
	case <-pr.pumped:
	case <-ctx.Done():
		return "", ctx.Err()
	case <-time.After(timeout):
		tail, _ := s.ProcessLog(ctx, id, 0, 0)
		return fmt.Sprintf("%s is still running after %s\n%s", pr.ID, timeout, tail), nil
	}
	return s.ProcessLog(ctx, id, 0, 0)
}

func (s *Service) ProcessKill(ctx context.Context, id string) (string, error) {
	pr, err := s.find(ctx, id)
	if err != nil {
		return "", err
	}
	if !s.running(pr) {
		status, _ := pr.state()
		return fmt.Sprintf("%s had already exited (%s)", pr.ID, orExit0(status)), nil
	}
	if err := pr.p.Close(procGrace); err != nil {
		return "", err
	}
	<-pr.pumped
	status, _ := pr.state()
	return fmt.Sprintf("killed %s (%s)", pr.ID, orExit0(status)), nil
}

func (s *Service) ProcessWrite(ctx context.Context, id, input string) (string, error) {
	pr, err := s.find(ctx, id)
	if err != nil {
		return "", err
	}
	if !s.running(pr) {
		return "", fmt.Errorf("%s has exited; nothing reads its stdin", pr.ID)
	}
	if _, err := io.WriteString(pr.p.Stdin(), input+"\n"); err != nil {
		return "", fmt.Errorf("write to %s: %w", pr.ID, err)
	}
	return fmt.Sprintf("sent %s and Enter to %s", inputSize(input), pr.ID), nil
}

func orExit0(status string) string {
	if status == "" {
		return "exit status 0"
	}
	return status
}

func (s *Service) Close() {
	s.closePythons()
	s.mu.Lock()
	all := make([]*proc, 0, len(s.procs))
	for _, pr := range s.procs {
		all = append(all, pr)
	}
	s.mu.Unlock()
	for _, pr := range all {
		if s.running(pr) {
			_ = pr.p.Close(procGrace)
		}
	}
}
