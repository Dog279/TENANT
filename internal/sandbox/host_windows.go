package sandbox

import (
	"errors"
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

// hasConsoleWindow reports whether this process has a console with a window:
// the terminal Tenant was started in, or the one the logon task's --hidden
// hid. A Tenant started by the service control manager has none, and neither
// has a fleet child running under it. Tests replace it.
var hasConsoleWindow = func() bool {
	hwnd, _, _ := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetConsoleWindow").Call()
	return hwnd != 0
}

// procAttr is how every command is created on Windows, with flags added. A
// Tenant that has a console window shares it with what it starts, and nothing
// opens. One that has none would have Windows open a new console window for
// every command: on a service's own desktop, or, started without a console
// in somebody's session, in front of them. Such a Tenant gives its commands
// a console that has no window (CREATE_NO_WINDOW) instead.
func procAttr(flags uint32) *syscall.SysProcAttr {
	if hasConsoleWindow() {
		return &syscall.SysProcAttr{CreationFlags: flags}
	}
	return &syscall.SysProcAttr{CreationFlags: flags | windows.CREATE_NO_WINDOW, HideWindow: true}
}

// detach has no controlling terminal to escape on Windows; what it keeps a
// command from is a console window of its own (procAttr).
func detach(c *exec.Cmd) { c.SysProcAttr = procAttr(0) }

// startHost starts c, already set up, as a long-lived host process inside a
// Job Object of its own with kill-on-close and no other limit (TEN-575). The
// child starts suspended and joins the job before it runs any code, so it
// cannot start anything outside it. Close terminates the job, and so does c's
// context when it ends, and so does the kernel when Tenant exits however it
// exits, since Tenant holds the only handle: everything the command started
// ends with it.
//
// A command that ends on its own, with nobody having asked it to, is another
// matter. What it left running by then, it meant to: a program opened with
// Start-Process, an editor, a server started detached. Those are let go, as
// they are on Unix, where a group is not signalled once its leader has ended:
// kill-on-close is taken off before the handle is closed. Let go of by the
// command, that is, not by Tenant: such a program is still in the job Tenant
// itself joined at its start (TEN-401, cmd/tenant's killChildrenOnExit), which
// a process cannot leave once it is in it, so it goes on running for as long
// as this Tenant does and ends with it. (A child that still
// holds the command's output keeps the command from ending, here as there,
// and so stays in reach of Close.) Once Close has begun or the context has
// ended, nothing is let go: a command that ends then, even by itself because
// its input closed, takes what it started with it.
//
// One kind of program is in no job of ours: a program installed from the
// Microsoft Store. Windows starts it outside every Job Object its starter is
// in, whether or not they allow a process to leave. One that a command
// starts is therefore not ended with the command, and outlives Tenant. One
// that is the command itself is held another way (internal/procprotect, the
// relay).
func startHost(c *exec.Cmd, pol Policy) (*Process, error) {
	h, err := newLimitedJob(Limits{})
	if err != nil {
		return nil, err
	}
	job := &jobHandle{h: h}
	c.SysProcAttr = procAttr(windows.CREATE_SUSPENDED)
	// The context ending: the whole job, and the first process by itself too,
	// which is not in the job yet if this comes before it has joined.
	c.Cancel = func() error {
		job.holdAll()
		_ = job.terminate()
		return c.Process.Kill()
	}
	p, err := startProcess(c, pol.Stderr, job.assignAndResume, nil, func() { job.close(true) })
	if err != nil {
		return nil, err
	}
	p.kill, p.closing = job.terminate, job.holdAll
	return p, nil
}

// deathWatch has no Windows form: a Job Object ends a host job with Tenant, and
// a container job's supervisor ends its container.
func deathWatch(string, []string, []string) (func(), error) {
	return nil, errors.New("sandbox: no death watcher on Windows")
}
