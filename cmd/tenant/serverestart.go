package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"time"

	"tenant/internal/procprotect"
	"tenant/internal/selfupdate"
)

const serveKeptEnv = "TENANT_SERVE_KEPT"

var (
	serveRestartAsked                 atomic.Bool
	serveDataDir                      string
	serveSessionEnding                <-chan struct{}
	serveRestartPoll, serveKeepLinger = time.Second, 3 * time.Minute
	serveRestartTake                  = 10 * time.Second
	serveMarkerRetry                  = 2 * time.Second
)

var readUpdateState = selfupdate.ReadState

func updateMarked(dataDir string) bool {
	path := updateMarker(dataDir)
	said := false
	for start := time.Now(); ; time.Sleep(50 * time.Millisecond) {
		_, marked, err := readUpdateState(path)
		if err == nil {
			return marked
		}
		if time.Since(start) >= serveMarkerRetry {
			fmt.Printf("still could not read %s: taking it for an update under way\n", filepath.Base(path))
			return true
		}
		if !said {
			said = true
			fmt.Printf("could not read %s (%v); reading it again\n", filepath.Base(path), err)
		}
	}
}

func serveKept() bool { return os.Getenv(serveKeptEnv) == "1" }

func serveRestartPath(dataDir string) string { return filepath.Join(dataDir, "serve-restart.json") }

func stdinClosed() <-chan struct{} {
	ch := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, os.Stdin)
		close(ch)
	}()
	return ch
}

type serveRestartRequest struct {
	Asked time.Time `json:"asked"`
	Why   string    `json:"why,omitempty"`
}

func watchServeRestart(ctx context.Context, dataDir string, since time.Time) <-chan struct{} {
	ch := make(chan struct{})
	path := serveRestartPath(dataDir)
	t := time.NewTicker(serveRestartPoll)
	go func() {
		defer t.Stop()
		for {
			if b, err := os.ReadFile(path); err == nil {
				var req serveRestartRequest
				fresh := json.Unmarshal(b, &req) == nil && !req.Asked.Before(since)
				_ = os.Remove(path)
				if fresh {
					close(ch)
					return
				}
			}
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}()
	return ch
}

func askServeRestart(ctx context.Context, dataDir, why string, wait time.Duration) (bool, error) {
	path := serveRestartPath(dataDir)
	b, _ := json.Marshal(serveRestartRequest{Asked: time.Now(), Why: why})
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return false, err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return false, err
	}
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	t := time.NewTicker(serveRestartPoll / 4)
	defer t.Stop()
	for {
		if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
			return true, nil
		}
		select {
		case <-ctx.Done():
			if err := os.Remove(path); errors.Is(err, os.ErrNotExist) {
				return true, ctx.Err()
			}
			return false, ctx.Err()
		case <-deadline.C:
			if err := os.Remove(path); errors.Is(err, os.ErrNotExist) {
				return true, nil
			}
			return false, nil
		case <-t.C:
		}
	}
}

func outliveClosedOutput() { signal.Notify(make(chan os.Signal, 1), syscall.SIGPIPE) }

func cmdServe(ctx context.Context, args []string) error {
	outliveClosedOutput()
	err := serveOnce(ctx, args)
	if err != nil || !serveRestartAsked.Swap(false) {
		return err
	}
	exe, err := selfExe()
	if err == nil {
		exe, err = resolveExe(exe)
	}
	if err != nil {
		return fmt.Errorf("serve stopped to start again, and cannot find its own program: %w", err)
	}
	fmt.Println("starting again as " + exe)
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	return serveKeep(ctx, exe, args)
}

type keptServe interface {
	ended() <-chan struct{}
	stop()
	code() int
	how() string
}

var serveCommand = func(ctx context.Context, exe string, args []string) *exec.Cmd {
	return exec.CommandContext(ctx, exe, append([]string{"serve"}, args...)...)
}

var startKeptServe = func(exe string, args []string) (keptServe, error) {
	ctx, kill := context.WithCancel(context.Background())
	cmd := serveCommand(ctx, exe, args)
	if cmd.Env == nil {
		cmd.Env = os.Environ()
	}
	cmd.Env = append(cmd.Env, serveKeptEnv+"=1")
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	var in io.WriteCloser
	var err error
	procprotect.Child(cmd)
	procprotect.Ordinary(func() {
		if in, err = cmd.StdinPipe(); err == nil {
			err = cmd.Start()
		}
	})
	if err != nil {
		kill()
		return nil, err
	}
	p := &childProc{cmd: cmd, in: in, kill: kill, done: make(chan struct{}), until: serveStopBudget + 15*time.Second, said: &tailBuffer{}}
	go func() {
		p.err = cmd.Wait()
		close(p.done)
	}()
	return keptProc{p}, nil
}

type keptProc struct{ p *childProc }

func (k keptProc) ended() <-chan struct{} { return k.p.done }
func (k keptProc) stop()                  { k.p.stop() }
func (k keptProc) code() int              { return k.p.code() }
func (k keptProc) how() string            { return k.p.result() }

func serveKeep(ctx context.Context, exe string, args []string) error {
	for {
		began := time.Now()
		p, err := startKeptServe(exe, args)
		if err != nil {
			return fmt.Errorf("serve stopped to start again, and the program at %s did not start: %w", exe, err)
		}
		wctx, stopWatch := context.WithCancel(ctx)
		again := watchServeRestart(wctx, serveDataDir, began)
		ended := false
		select {
		case <-ctx.Done():
		case <-serveSessionEnding:
		case <-again:
			stopWatch()
			p.stop()
			fmt.Println("starting again as " + exe)
			continue
		case <-p.ended():
			ended = true
		}
		if !ended {
			stopWatch()
			p.stop()
			return nil
		}
		code := p.code()
		if code == 0 {
			stopWatch()
			return nil
		}
		gone := exitError{code: max(1, code), msg: "serve ended: " + p.how()}
		if !updateMarked(serveDataDir) {
			stopWatch()
			return gone
		}
		fmt.Println("serve ended in the middle of an update (" + p.how() + "); waiting for the update to put the old version back")
		linger := time.NewTimer(serveKeepLinger)
		select {
		case <-again:
			linger.Stop()
			stopWatch()
			fmt.Println("starting again as " + exe)
		case <-ctx.Done():
			linger.Stop()
			stopWatch()
			return nil
		case <-serveSessionEnding:
			linger.Stop()
			stopWatch()
			return nil
		case <-linger.C:
			stopWatch()
			return gone
		}
	}
}
