package main

// serverestart.go: a serve that starts again by itself, as the binary now at
// its own path. It is how an update finishes where no service manager was
// asked to run Tenant (a scheduled task of the operator's own, a terminal),
// and how an update started from the dashboard finishes anywhere: the updater
// there is serve's own child, and a stop by the service manager would end it
// with serve.
//
// The request is a file in the data folder (serveRestartPath). Whoever may
// write there may already replace everything serve reads, so the file adds no
// authority; and a serve whose dashboard hangs still sees it.
//
//  1. `tenant update` puts the new binary in place and writes the file
//     (askServeRestart).
//  2. serve sees it within a second, takes it (removes it) and stops as for
//     any stop: the stores are closed in order, under the stop budget.
//  3. The process then stays, as the keeper of the new one (serveKeep): it
//     starts the binary at its path with the command line it was started
//     with, and whoever watches this process (the service manager, the
//     scheduled task, a terminal) sees no change. That is so on every
//     system, though Linux and macOS could exec in place: a keeper is still
//     there when the new version does not come up, and exec leaves nobody.
//  4. A kept serve does not watch the file. Its keeper does, and stops and
//     starts it: for the next update, or when the old binary was put back
//     because the new version did not come up (update.go).
//
// A request written before the serve that reads it began is void: it was
// meant for a process that is gone.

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

// serveKeptEnv marks a serve that a keeper started (serveKeep). It is stopped
// by the end of its standard input and started again by its keeper.
const serveKeptEnv = "TENANT_SERVE_KEPT"

var (
	// serveRestartAsked: this serve is stopping to start again (step 2).
	serveRestartAsked atomic.Bool
	// serveDataDir and serveSessionEnding are the running serve's data folder
	// and, on Windows, its helper's word that the session is ending: what the
	// keeper needs once serve itself has returned.
	serveDataDir       string
	serveSessionEnding <-chan struct{}
	// serveRestartPoll is how often the request is looked for, serveKeepLinger
	// how long a keeper waits for one after the serve it kept ended badly in
	// the middle of an update. Tests shorten both.
	serveRestartPoll, serveKeepLinger = time.Second, 3 * time.Minute
	// serveRestartTake is how long an update waits for a serve to take its
	// request before it concludes that none will.
	serveRestartTake = 10 * time.Second
	// serveMarkerRetry is how long a keeper goes on reading an update's
	// marker that does not read. Tests shorten it.
	serveMarkerRetry = 2 * time.Second
)

// readUpdateState reads an update's marker. Tests replace it.
var readUpdateState = selfupdate.ReadState

// updateMarked reports whether an update is under way in dataDir: its marker
// is there. The update writes the marker anew at each step, and on Windows a
// read in the instant a file is replaced is refused, as is one of a file a
// virus scanner has open. So a marker that does not read is read again, and
// one that still does not counts as an update: a keeper that waits for
// nothing loses minutes, and one that leaves in the middle of an update
// leaves nobody to start the old version again. (2026-12-08: one run in ten
// of TestServeStartsAgainAfterAnUpdate ended that way on a machine with an
// endpoint security agent.)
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

// serveRestartPath is the request file of the serve that uses dataDir.
func serveRestartPath(dataDir string) string { return filepath.Join(dataDir, "serve-restart.json") }

// stdinClosed is closed when this process's standard input ends: how a kept
// serve hears that its keeper wants it stopped, or has died.
func stdinClosed() <-chan struct{} {
	ch := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, os.Stdin)
		close(ch)
	}()
	return ch
}

// serveRestartRequest is the request file's content. Asked is when it was
// made, by the clock of the one who asked: the file's own time is the file
// system's, which on Linux lags the clock by up to a few milliseconds, enough
// to make a request look older than the serve it was written for.
type serveRestartRequest struct {
	Asked time.Time `json:"asked"`
	Why   string    `json:"why,omitempty"`
}

// watchServeRestart is closed once a request to start again appears in
// dataDir that was made after since. It takes the request: the file is
// removed. An older one is removed and ignored, and so is one that does not
// read. The watching ends with ctx.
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
				// A request that cannot be removed is still one request: acted
				// on now, and void for the serve that starts next (it is older).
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

// askServeRestart asks the serve that uses dataDir to start again, and
// reports whether one took the request within wait. When none did, the
// request is withdrawn: no serve that starts later finds it.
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
			// Taken in this instant counts as taken, as at the deadline: the
			// caller is told both, and does not take the binary back from
			// under a serve that is starting again.
			if err := os.Remove(path); errors.Is(err, os.ErrNotExist) {
				return true, ctx.Err()
			}
			return false, ctx.Err()
		case <-deadline.C:
			// Taken in this instant counts as taken: the remove says which.
			if err := os.Remove(path); errors.Is(err, os.ErrNotExist) {
				return true, nil
			}
			return false, nil
		case <-t.C:
		}
	}
}

// cmdServe is serve, and what comes after it when it stopped to start again.
func cmdServe(ctx context.Context, args []string) error {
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
	// The stop that comes to this process from now on is the kept serve's:
	// a signal here, or the session's end (serveSessionEnding).
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	return serveKeep(ctx, exe, args)
}

// keptServe is the serve a keeper keeps.
type keptServe interface {
	ended() <-chan struct{}
	stop()       // ask it to end (its standard input closes), and kill it if it does not
	code() int   // its exit code, once ended
	how() string // how it ended, in words
}

// serveCommand is the command line of the serve a keeper starts: the binary
// at exe, as `serve` with the arguments this one was started with. Tests
// replace it.
var serveCommand = func(ctx context.Context, exe string, args []string) *exec.Cmd {
	return exec.CommandContext(ctx, exe, append([]string{"serve"}, args...)...)
}

// startKeptServe starts the binary at exe as a kept serve: marked so, with
// this process's output as its own and a pipe for its input. Tests replace
// it.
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
	procprotect.Ordinary(func() { // its input's pipe is made here
		if in, err = cmd.StdinPipe(); err == nil {
			err = cmd.Start()
		}
	})
	if err != nil {
		kill()
		return nil, err
	}
	// It stops as serve stops: within the stop budget, and a little more
	// before it is killed.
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

// serveKeep runs the binary at exe as a kept serve until ctx ends or the
// session does, which it passes on by closing the serve's standard input. A
// request to start again (step 4) stops that serve and starts the binary
// that is at exe by then. A serve that ends by itself is this process's end,
// with its code; but one that ends badly while an update is under way is
// waited on for a while first: the update puts the old binary back and asks
// for a start. The keeper holds nothing of serve's: no store, no listener.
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
		case <-serveSessionEnding: // nil, so never, where there is no window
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
