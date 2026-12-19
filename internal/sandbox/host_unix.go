//go:build !windows

package sandbox

import (
	"os"
	"os/exec"
	"strconv"
	"sync/atomic"
	"syscall"

	"tenant/internal/procprotect"
)

func detach(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	c.Cancel = func() error { return syscall.Kill(-c.Process.Pid, syscall.SIGKILL) }
}

func killGroup(pid int) error {
	if pid <= 0 {
		return nil
	}
	return syscall.Kill(-pid, syscall.SIGKILL)
}

type groupEnd struct{ closing atomic.Bool }

func (g *groupEnd) hold() { g.closing.Store(true) }

func (g *groupEnd) beforeReap(pid int) {
	if awaitExit(pid) && g.closing.Load() {
		_ = killGroup(pid)
	}
}

func startHost(c *exec.Cmd, pol Policy) (*Process, error) {
	detach(c)
	var stopWatch func()
	release := func() {
		if stopWatch != nil {
			stopWatch()
		}
	}
	g := &groupEnd{}
	p, err := startProcess(c, pol.Stderr, func(pid int) error {
		var err error
		stopWatch, err = deathWatch(`kill -s KILL -- "-$1"`, []string{strconv.Itoa(pid)}, nil)
		return err
	}, g.beforeReap, release)
	if err != nil {
		return nil, err
	}
	pid := p.Pid()
	p.kill, p.closing = func() error { return killGroup(pid) }, g.hold
	return p, nil
}

func deathWatch(script string, args []string, env []string) (stop func(), err error) {
	c := exec.Command("/bin/sh", append([]string{"-c", `while read -r _; do :; done; ` + script, "tenant-job-watch"}, args...)...)
	c.Env = env
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	procprotect.Child(c)
	var r, w *os.File
	procprotect.Ordinary(func() {
		if r, w, err = os.Pipe(); err != nil {
			return
		}
		c.Stdin = r
		err = c.Start()
		r.Close()
	})
	if err != nil {
		if w != nil {
			w.Close()
		}
		return nil, err
	}
	done := make(chan struct{})
	go func() { _ = c.Wait(); close(done) }()
	return func() {
		_ = c.Process.Kill()
		<-done
		w.Close()
	}, nil
}
