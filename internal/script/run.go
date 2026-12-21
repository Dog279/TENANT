package script

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"

	"tenant/internal/agent"
	"tenant/internal/model"
	"tenant/internal/procprotect"
)

const (
	timeLimit = 2 * time.Minute
	lineCap   = 4 << 20
	stderrCap = 2 << 10
)

var (
	errTimeLimit   = errors.New("time limit")
	errLineTooLong = errors.New("the script's runner wrote a line over 4 MiB, and the script was stopped")
)

type runner struct {
	exe   string
	arg   string
	limit time.Duration
}

func (r runner) run(ctx context.Context, code string, tools map[string]bool, call model.ScriptCaller) (final, error) {
	began := time.Now()
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	clk := startClock(r.limit, func() { cancel(errTimeLimit) })
	defer clk.t.Stop()
	cmd := exec.CommandContext(ctx, r.exe, r.arg)
	cmd.Env = []string{}
	cmd.WaitDelay = time.Second
	errs := &head{}
	cmd.Stderr = errs
	stdin, stdout, err := start(cmd)
	if err != nil {
		return final{}, fmt.Errorf("the script runner did not start: %w", err)
	}
	ran := &tally{}
	done, talkErr := talk(ctx, stdin, stdout, request{Code: code, Tools: tools}, ran.answering(clk, call))
	why := context.Cause(ctx)
	if done == nil {
		_ = cmd.Process.Kill()
	}
	_ = stdin.Close()
	waitErr := cmd.Wait()
	if done != nil {
		switch done.Kind {
		case KindMemory:
			agent.ScriptRunnerStopped.Log(ctx, "reason", "memory limit", "duration", time.Since(began), "error", errs.String())
		case KindSteps:
			agent.ScriptRunnerStopped.Log(ctx, "reason", "step limit", "duration", time.Since(began), "error", errs.String())
		}
		done.ran = ran.String()
		return *done, nil
	}
	return final{ran: ran.String()}, stopped(ctx, time.Since(began), r.limit, why, errors.Join(talkErr, waitErr), errs.String())
}

type clock struct {
	t     *time.Timer
	left  time.Duration
	since time.Time
}

func startClock(limit time.Duration, fire func()) *clock {
	return &clock{t: time.AfterFunc(limit, fire), left: limit, since: time.Now()}
}

func (c *clock) pause() {
	if c.t.Stop() {
		c.left -= time.Since(c.since)
	}
}

func (c *clock) resume() {
	c.since = time.Now()
	c.t.Reset(max(c.left, 0))
}

type tally struct {
	names []string
	n     map[string]int
}

func (t *tally) answering(clk *clock, call model.ScriptCaller) func(context.Context, *callLine) (string, bool, error) {
	return func(ctx context.Context, l *callLine) (string, bool, error) {
		clk.pause()
		defer clk.resume()
		if ctx.Err() != nil {
			return "", true, context.Cause(ctx)
		}
		result, failed := call(ctx, l.Name, l.Args)
		if !failed {
			t.add(l.Name)
		}
		return result, failed, nil
	}
}

func (t *tally) add(name string) {
	if t.n == nil {
		t.n = map[string]int{}
	}
	if t.n[name] == 0 {
		t.names = append(t.names, name)
	}
	t.n[name]++
}

func (t *tally) String() string {
	if len(t.names) == 0 {
		return ""
	}
	parts := make([]string, len(t.names))
	for i, name := range t.names {
		parts[i] = fmt.Sprintf("%s ×%d", name, t.n[name])
	}
	return "Calls that ran before it stopped, not undone: " + strings.Join(parts, ", ") + "."
}

func start(cmd *exec.Cmd) (stdin io.WriteCloser, stdout io.ReadCloser, err error) {
	procprotect.Child(cmd)
	procprotect.Ordinary(func() {
		if stdin, err = cmd.StdinPipe(); err != nil {
			return
		}
		if stdout, err = cmd.StdoutPipe(); err != nil {
			return
		}
		err = cmd.Start()
	})
	return stdin, stdout, err
}

func stopped(ctx context.Context, took, limit time.Duration, why, err error, stderr string) error {
	switch {
	case errors.Is(why, errTimeLimit):
		agent.ScriptRunnerStopped.Log(ctx, "reason", "time limit", "duration", took, "error", stderr)
		return fmt.Errorf("the script ran longer than %s, not counting time in tool calls, and was stopped", limit)
	case why != nil:
		return fmt.Errorf("the script was stopped: %w", why)
	case errors.Is(err, errLineTooLong):
		agent.ScriptRunnerStopped.Log(ctx, "reason", "oversized line", "duration", took, "error", stderr)
		return errLineTooLong
	}
	agent.ScriptRunnerStopped.Log(ctx, "reason", "crash", "duration", took, "error", strings.TrimSpace(err.Error()+"\n"+stderr))
	if stderr != "" {
		return fmt.Errorf("the script's runner ended without an answer (%v): %s", err, stderr)
	}
	return fmt.Errorf("the script's runner ended without an answer (%v)", err)
}

func talk(ctx context.Context, stdin io.Writer, stdout io.Reader, req request, answer func(context.Context, *callLine) (string, bool, error)) (*final, error) {
	enc := json.NewEncoder(stdin)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(req); err != nil {
		return nil, err
	}
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 0, 64<<10), lineCap)
	n := 0
	for sc.Scan() {
		var l line
		if err := json.Unmarshal(sc.Bytes(), &l); err != nil {
			return nil, fmt.Errorf("the script runner wrote a line that is not JSON: %w", err)
		}
		if l.Done != nil {
			return l.Done, nil
		}
		if l.Call == nil || l.Call.N != n+1 {
			return nil, errors.New("the script runner wrote a line out of turn")
		}
		n++
		if ctx.Err() != nil {
			return nil, context.Cause(ctx)
		}
		result, failed := argsTooLarge(l.Call.Name, len(l.Call.Args)).Error(), true
		if len(l.Call.Args) <= ArgsCap {
			var err error
			if result, failed, err = answer(ctx, l.Call); err != nil {
				return nil, err
			}
		}
		if err := enc.Encode(reply{Reply: n, Result: result, Failed: failed}); err != nil {
			return nil, err
		}
	}
	if err := sc.Err(); errors.Is(err, bufio.ErrTooLong) {
		return nil, errLineTooLong
	} else if err != nil {
		return nil, err
	}
	return nil, io.ErrUnexpectedEOF
}

type head struct {
	mu  sync.Mutex
	buf []byte
}

func (h *head) Write(p []byte) (int, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if room := stderrCap - len(h.buf); room > 0 {
		h.buf = append(h.buf, p[:min(room, len(p))]...)
	}
	return len(p), nil
}

func (h *head) String() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return strings.TrimSpace(string(h.buf))
}

func executable() (string, error) {
	if _, err := os.Stat("/proc/self/exe"); err == nil && runtime.GOOS == "linux" {
		return "/proc/self/exe", nil
	}
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("tool_script cannot find Tenant's own program to run the script: %w", err)
	}
	return exe, nil
}
