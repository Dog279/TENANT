package sandbox

import (
	"errors"
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

var hasConsoleWindow = func() bool {
	hwnd, _, _ := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetConsoleWindow").Call()
	return hwnd != 0
}

func procAttr(flags uint32) *syscall.SysProcAttr {
	if hasConsoleWindow() {
		return &syscall.SysProcAttr{CreationFlags: flags}
	}
	return &syscall.SysProcAttr{CreationFlags: flags | windows.CREATE_NO_WINDOW, HideWindow: true}
}

func detach(c *exec.Cmd) { c.SysProcAttr = procAttr(0) }

func startHost(c *exec.Cmd, pol Policy) (*Process, error) {
	h, err := newLimitedJob(Limits{})
	if err != nil {
		return nil, err
	}
	job := &jobHandle{h: h}
	c.SysProcAttr = procAttr(windows.CREATE_SUSPENDED)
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

func deathWatch(string, []string, []string) (func(), error) {
	return nil, errors.New("sandbox: no death watcher on Windows")
}
