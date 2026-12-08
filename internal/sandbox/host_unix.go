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

// detach starts c in a session of its own (TEN-489): with no controlling
// terminal, sudo and other /dev/tty readers fail at once instead of grabbing
// the operator's terminal or hanging to the timeout. The timeout kills the
// whole group, so a command's children don't outlive it.
func detach(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	c.Cancel = func() error { return syscall.Kill(-c.Process.Pid, syscall.SIGKILL) }
}

// killGroup kills the process group pid leads: the started process and every
// child that stayed in its group. A process that made a session or a group of
// its own has left it; only a container closes that (TEN-575).
func killGroup(pid int) error {
	if pid <= 0 {
		return nil
	}
	return syscall.Kill(-pid, syscall.SIGKILL)
}

// groupEnd ends a host process's group when the process ends because Close
// asked it to (TEN-575). Close kills only after its grace, so a process that
// ends by itself when its input closes is never killed, and once a leader has
// been reaped its group is not signalled: the leader's id, which is the
// group's, may be another process's by then. What such a process had started
// was left running: the programs an os_python runner's code had started, when
// the runner was reset or Tenant shut down.
//
// One moment is safe for it: the leader has exited and is not reaped yet. Its
// id is still taken then, so a group with that id is its own or none at all.
type groupEnd struct{ closing atomic.Bool }

// hold is told that Close has begun: from here on the group ends with its
// leader.
func (g *groupEnd) hold() { g.closing.Store(true) }

// beforeReap waits for the leader to exit and, if Close has begun, kills what
// is left of its group. A leader that ends with nobody having asked lets go
// of what it started detached, as before. Where an exit cannot be seen
// without reaping it (awaitExit), nothing is done.
func (g *groupEnd) beforeReap(pid int) {
	if awaitExit(pid) && g.closing.Load() {
		_ = killGroup(pid)
	}
}

// startHost starts c, already set up, as a long-lived host process that leads
// its own session (detach), so Close, a clean shutdown and a Tenant that dies
// each end the whole group: Close through killGroup, or through groupEnd when
// the process ends by itself once asked; a dead Tenant through a watcher that
// holds a pipe from this process and kills the group when the pipe closes,
// which the kernel does when Tenant exits however it exits.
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

// deathWatch starts a small shell that waits for this process to end and then
// runs script with args ($1…). It reads a pipe whose write end only this
// process holds (close-on-exec, so no child inherits it); the kernel closes it
// when this process exits, however it exits, and the read ends. stop, called
// when the watched thing ended normally, kills the shell before closing the
// pipe, so script never runs then. env nil keeps this process's environment.
//
// The shell leads a session of its own: a group kill of the job does not
// reach it, and neither does a hangup of Tenant's terminal.
//
// ponytail: a process group id is reused only once its last member is gone; if
// Tenant dies between a job's end and stop, the watcher could signal a group
// that reused the id. That window is the few instructions between the job's
// exit and stop; checking the leader's start time first would close it.
func deathWatch(script string, args []string, env []string) (stop func(), err error) {
	c := exec.Command("/bin/sh", append([]string{"-c", `while read -r _; do :; done; ` + script, "tenant-job-watch"}, args...)...)
	c.Env = env
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	procprotect.Child(c)
	var r, w *os.File
	procprotect.Ordinary(func() { // the pipe is made here, as startProcess makes its own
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
