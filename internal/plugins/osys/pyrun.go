package osys

// pyrun.go (TEN-584): os_python, a Python that keeps its variables between
// calls, one per conversation. cmd/tenant starts it under the surface's exec
// profile (Config.Python), so it runs where that surface's commands run: in
// the container sandbox, its supervisor ends it with Tenant. It speaks
// pydriver.py's protocol: a JSON request per line in, a marked JSON answer per
// line out. A call past its timeout ends the runner, and its variables.

import (
	"bufio"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
)

// PythonDriver is the runner's program, for `python3 -u -I -c`.
//
//go:embed pydriver.py
var PythonDriver string

// pyStarter starts the driver for the call in ctx, its stderr going to
// stderr; cmd/tenant picks the backend.
type pyStarter func(ctx context.Context, stderr io.Writer) (Proc, error)

const (
	pyMark           = "\x1eTENANT-PY "
	pyIdle           = 30 * time.Minute // an unused runner ends after this
	pyDefaultTimeout = 60 * time.Second
	pyMaxTimeout     = 10 * time.Minute
	pyStartWait      = 90 * time.Second // a container start and an interpreter's
)

// errPythonRaised marks an answer whose code raised: the output is the
// result, with the traceback, and the call is an error.
var errPythonRaised = errors.New("the code raised an exception")

type pyRunner struct {
	key    string
	p      Proc
	lines  chan string   // the driver's answers
	gone   chan struct{} // closed when its output ends
	stderr *tailText
	mu     sync.Mutex // one call at a time
	n      int
	idle   *time.Timer
}

// tailText keeps the last max bytes written to it.
type tailText struct {
	mu  sync.Mutex
	max int
	b   []byte
}

func (t *tailText) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, p...)
	if over := len(t.b) - t.max; over > 0 {
		t.b = append(t.b[:0], t.b[over:]...)
	}
	return len(p), nil
}

func (t *tailText) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.TrimSpace(string(t.b))
}

func (r *pyRunner) pump() {
	defer close(r.gone)
	sc := bufio.NewScanner(r.p.Stdout())
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		if line, ok := strings.CutPrefix(sc.Text(), pyMark); ok {
			r.lines <- line
		}
	}
}

func (r *pyRunner) ended() bool {
	select {
	case <-r.gone:
		return true
	default:
		return false
	}
}

// why is what the runner said on its way out, for an error.
func (r *pyRunner) why() string {
	if s := r.stderr.String(); s != "" {
		return ": " + s
	}
	return ""
}

func (s *Service) pythonKey(ctx context.Context) string {
	if s.pyKey == nil {
		return ""
	}
	return s.pyKey(ctx)
}

// pythonRunner is the conversation's runner, started if it has none.
// ponytail: one start at a time for the whole service, so two calls of one
// conversation never start two runners; a lock per key if starts queue up.
func (s *Service) pythonRunner(ctx context.Context, key string) (*pyRunner, error) {
	s.pyStartMu.Lock()
	defer s.pyStartMu.Unlock()
	s.mu.Lock()
	r := s.pys[key]
	s.mu.Unlock()
	if r != nil && !r.ended() {
		return r, nil
	}
	tail := &tailText{max: 8 << 10}
	p, err := s.pyStart(context.WithoutCancel(ctx), tail)
	if err != nil {
		return nil, err
	}
	r = &pyRunner{key: key, p: p, lines: make(chan string, 4), gone: make(chan struct{}), stderr: tail}
	go r.pump()
	select {
	case line := <-r.lines:
		var hello struct {
			Ready bool `json:"ready"`
		}
		if json.Unmarshal([]byte(line), &hello) != nil || !hello.Ready {
			_ = p.Close(procGrace)
			return nil, errors.New("the Python runner did not start as expected")
		}
	case <-r.gone:
		_ = p.Close(procGrace)
		return nil, fmt.Errorf("the Python runner did not start%s", r.why())
	case <-time.After(pyStartWait):
		_ = p.Close(procGrace)
		return nil, fmt.Errorf("the Python runner did not start in %s%s", pyStartWait, r.why())
	case <-ctx.Done():
		_ = p.Close(procGrace)
		return nil, ctx.Err()
	}
	r.idle = time.AfterFunc(pyIdle, func() { s.dropPython(key, r) })
	s.mu.Lock()
	if s.pys == nil {
		s.pys = map[string]*pyRunner{}
	}
	s.pys[key] = r
	s.mu.Unlock()
	return r, nil
}

// dropPython ends key's runner, if it is r (nil: whichever it is).
func (s *Service) dropPython(key string, r *pyRunner) {
	s.mu.Lock()
	cur := s.pys[key]
	if cur == nil || (r != nil && cur != r) {
		s.mu.Unlock()
		return
	}
	delete(s.pys, key)
	s.mu.Unlock()
	if cur.idle != nil {
		cur.idle.Stop()
	}
	_ = cur.p.Close(procGrace)
}

// RunPython runs code in the conversation's runner (reset: a fresh one) and
// returns what it printed, its last expression's value, or its traceback
// (with errPythonRaised).
func (s *Service) RunPython(ctx context.Context, code string, timeout time.Duration, reset bool) (string, error) {
	if s.pyStart == nil {
		return "", errors.New("os_python is not available here")
	}
	switch {
	case timeout <= 0:
		timeout = pyDefaultTimeout
	case timeout > pyMaxTimeout:
		timeout = pyMaxTimeout
	}
	key := s.pythonKey(ctx)
	if reset {
		s.dropPython(key, nil)
	}
	r, err := s.pythonRunner(ctx, key)
	if err != nil {
		return "", err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.idle.Stop()
	defer r.idle.Reset(pyIdle)
	r.n++
	req, _ := json.Marshal(map[string]any{"id": r.n, "code": code})
	if _, err := r.p.Stdin().Write(append(req, '\n')); err != nil {
		s.dropPython(r.key, r)
		return "", fmt.Errorf("the Python runner has ended, and its variables with it%s", r.why())
	}
	deadline := time.After(timeout)
	for {
		select {
		case line := <-r.lines:
			var a struct {
				ID                           int
				Stdout, Stderr, Value, Error *string
			}
			if json.Unmarshal([]byte(line), &a) != nil || a.ID != r.n {
				continue
			}
			return pyAnswer(a.Stdout, a.Stderr, a.Value, a.Error)
		case <-r.gone:
			s.dropPython(r.key, r)
			return "", fmt.Errorf("the Python runner ended during the call, and its variables with it%s", r.why())
		case <-deadline:
			s.dropPython(r.key, r)
			return "", fmt.Errorf("timed out after %s: the Python runner was ended, and its variables with it; the next call starts a fresh one", timeout)
		case <-ctx.Done():
			s.dropPython(r.key, r)
			return "", ctx.Err()
		}
	}
}

func pyAnswer(stdout, stderr, value, raised *string) (string, error) {
	text := func(p *string) string {
		if p == nil {
			return ""
		}
		return *p
	}
	var b strings.Builder
	b.WriteString(text(stdout))
	if e := text(stderr); e != "" {
		if b.Len() > 0 && !strings.HasSuffix(b.String(), "\n") {
			b.WriteString("\n")
		}
		b.WriteString("[stderr]\n" + e)
	}
	if v := text(value); v != "" {
		if b.Len() > 0 && !strings.HasSuffix(b.String(), "\n") {
			b.WriteString("\n")
		}
		b.WriteString(v)
	}
	if e := text(raised); e != "" {
		if b.Len() > 0 && !strings.HasSuffix(b.String(), "\n") {
			b.WriteString("\n")
		}
		b.WriteString(e)
		return strings.TrimRight(b.String(), "\n"), errPythonRaised
	}
	if b.Len() == 0 {
		return "(no output)", nil
	}
	return strings.TrimRight(b.String(), "\n"), nil
}

// closePythons ends every runner: they end with Tenant.
func (s *Service) closePythons() {
	s.mu.Lock()
	keys := make([]string, 0, len(s.pys))
	for k := range s.pys {
		keys = append(keys, k)
	}
	s.mu.Unlock()
	for _, k := range keys {
		s.dropPython(k, nil)
	}
}
