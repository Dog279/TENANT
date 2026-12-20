package osys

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

	"tenant/internal/model"
)

//go:embed pydriver.py
var PythonDriver string

type pyStarter func(ctx context.Context, stderr io.Writer) (Proc, error)

const (
	pyMark           = "\x1eTENANT-PY "
	pyIdle           = 30 * time.Minute
	pyDefaultTimeout = 60 * time.Second
	pyMaxTimeout     = 10 * time.Minute
	pyStartWait      = 90 * time.Second
)

var errPythonRaised = errors.New("the code raised an exception")

type pyRunner struct {
	key    string
	p      Proc
	lines  chan string
	gone   chan struct{}
	stderr *tailText
	mu     sync.Mutex
	n      int
	idle   *time.Timer
}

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
	call, _ := model.OpenScriptCalls(ctx)
	req, _ := json.Marshal(map[string]any{"id": r.n, "code": code, "calls": call != nil})
	if _, err := r.p.Stdin().Write(append(req, '\n')); err != nil {
		s.dropPython(r.key, r)
		return "", fmt.Errorf("the Python runner has ended, and its variables with it%s", r.why())
	}
	return s.pyWait(ctx, r, timeout, call)
}

type pyLine struct {
	ID                           int
	Stdout, Stderr, Value, Error *string
	Call                         *struct {
		N    int             `json:"n"`
		Name string          `json:"name"`
		Args json.RawMessage `json:"args"`
	} `json:"call"`
}

func (s *Service) pyWait(ctx context.Context, r *pyRunner, timeout time.Duration, call model.ScriptCaller) (string, error) {
	end := time.Now().Add(timeout)
	deadline := time.After(timeout)
	for {
		select {
		case line := <-r.lines:
			var a pyLine
			if json.Unmarshal([]byte(line), &a) != nil || a.ID != r.n {
				continue
			}
			if a.Call == nil {
				return pyAnswer(a.Stdout, a.Stderr, a.Value, a.Error)
			}
			if err := r.reply(ctx, end, call, a.Call.N, a.Call.Name, a.Call.Args); err != nil {
				s.dropPython(r.key, r)
				return "", fmt.Errorf("the Python runner has ended, and its variables with it%s", r.why())
			}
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

func (r *pyRunner) reply(ctx context.Context, end time.Time, call model.ScriptCaller, n int, name string, args json.RawMessage) error {
	result, failed := "tenant.call is off in this Tenant", true
	if call != nil {
		if len(args) == 0 || string(args) == "null" {
			args = json.RawMessage(`{}`)
		}
		callCtx, cancel := context.WithDeadline(ctx, end)
		result, failed = call(callCtx, name, args)
		cancel()
	}
	out, _ := json.Marshal(map[string]any{"reply": n, "result": result, "failed": failed})
	_, err := r.p.Stdin().Write(append(out, '\n'))
	return err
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

func (d *Dispatcher) EndPython(ctx context.Context) {
	if d.svc != nil {
		d.svc.dropPython(d.svc.pythonKey(ctx), nil)
	}
}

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
