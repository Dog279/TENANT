package sandbox

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"tenant/internal/procprotect"
)

type hostBackend struct{}

func Host() Backend { return hostBackend{} }

func (hostBackend) Name() string         { return "host" }
func (hostBackend) Isolation() Isolation { return IsolationNone }

func (hostBackend) Probe(context.Context) Capabilities {
	return Capabilities{
		Backend:    "host",
		Isolation:  IsolationNone,
		Filesystem: EnforceNone,
		Network:    EnforceNone,
		Limits:     EnforcePartial,
		Env:        EnforceFull,
		Shell:      shellName(runtime.GOOS),
		Detail:     "no filesystem or network confinement; wall-timeout, output cap and env allowlist only",
	}
}

func (hostBackend) Start(ctx context.Context, argv []string, pol Policy) (*Process, error) {
	c := exec.CommandContext(ctx, argv[0], argv[1:]...)
	if pol.WorkDir != "" {
		c.Dir = pol.WorkDir
	}
	c.Env = pol.Env.materialize(os.Environ())
	return startHost(c, pol)
}

func (hostBackend) Run(ctx context.Context, cmd Command, pol Policy) (Result, error) {
	if pol.Limits.Wall > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, pol.Limits.Wall)
		defer cancel()
	}

	name, args := shellArgs(cmd)
	c := exec.CommandContext(ctx, name, args...)
	if strings.TrimSpace(cmd.Stdin) != "" {
		c.Stdin = strings.NewReader(cmd.Stdin)
	}
	if pol.WorkDir != "" {
		c.Dir = pol.WorkDir
	}
	c.Env = pol.Env.materialize(os.Environ())
	detach(c)
	c.WaitDelay = time.Second

	out := &headTailBuffer{max: pol.Limits.MaxOutputBytes}
	c.Stdout, c.Stderr = out, out
	err := procprotect.Run(c)
	res := Result{Output: out.String(), PID: pidOf(c)}
	if errors.Is(err, exec.ErrWaitDelay) {
		err = nil
		res.Output += "\n[a background process is still running; its later output is not captured]"
	}

	var ee *exec.ExitError
	if errors.As(err, &ee) {
		res.ExitCode = ee.ExitCode()
		res.ExitStatus = ee.Error()
	}
	if ctx.Err() == context.DeadlineExceeded {
		res.TimedOut = true
		if res.ExitCode == 0 {
			res.ExitCode = -1
		}
		return res, nil
	}
	if err != nil && ee == nil {
		return res, err
	}
	return res, nil
}
