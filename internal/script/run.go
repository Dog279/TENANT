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
	ctx, cancel := context.WithTimeoutCause(ctx, r.limit, errTimeLimit)
	defer cancel()
	cmd := exec.CommandContext(ctx, r.exe, r.arg)
	cmd.Env = []string{}
	cmd.WaitDelay = time.Second
	errs := &head{}
	cmd.Stderr = errs
	stdin, stdout, err := start(cmd)
	if err != nil {
		return final{}, fmt.Errorf("the script runner did not start: %w", err)
	}
	done, talkErr := talk(ctx, stdin, stdout, request{Code: code, Tools: tools}, call)
	why := context.Cause(ctx)
	if done == nil {
		_ = cmd.Process.Kill()
	}
	_ = stdin.Close()
	waitErr := cmd.Wait()
	if done != nil {
		if done.Kind == KindMemory {
			agent.ScriptRunnerStopped.Log(ctx, "reason", "memory limit", "duration", time.Since(began), "error", errs.String())
		}
		return *done, nil
	}
	return final{}, stopped(ctx, time.Since(began), r.limit, why, errors.Join(talkErr, waitErr), errs.String())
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
		return fmt.Errorf("the script ran longer than %s and was stopped", limit)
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

func talk(ctx context.Context, stdin io.Writer, stdout io.Reader, req request, call model.ScriptCaller) (*final, error) {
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
		result, failed := argsTooLarge(l.Call.Name, len(l.Call.Args)).Error(), true
		if len(l.Call.Args) <= ArgsCap {
			result, failed = call(ctx, l.Call.Name, l.Call.Args)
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
