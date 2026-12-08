//go:build windows

package sandbox

// job_windows_test.go: what job_test.go needs of Windows, where a host job
// runs in a Job Object with kill-on-close (host_windows.go) and nothing
// watches from outside.

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// hostJobArgv is the host job as os_exec starts one, in PowerShell: it leaves
// a child running and prints the child's pid. The child is this test binary
// as the "stuck" helper, which sleeps and prints nothing; it keeps the job's
// output pipe open, as a dev server would.
func hostJobArgv() []string {
	exe := strings.ReplaceAll(os.Args[0], "'", "''")
	return ShellArgv(`$env:TENANT_SANDBOX_HELPER = 'stuck'; ` +
		`$p = Start-Process -NoNewWindow -PassThru -FilePath '` + exe + `' -ArgumentList '-test.run=^$'; ` +
		`$p.Id; $p.WaitForExit()`)
}

// detachedJobArgv is a host command that starts a child detached, as
// Start-Process does unless told otherwise: the child gets none of the
// command's output to hold. It prints the child's pid and ends.
func detachedJobArgv() []string {
	exe := strings.ReplaceAll(os.Args[0], "'", "''")
	return ShellArgv(`$env:TENANT_SANDBOX_HELPER = 'stuck'; ` +
		`$p = Start-Process -WindowStyle Hidden -PassThru -FilePath '` + exe + `' -ArgumentList '-test.run=^$'; $p.Id`)
}

// politeJobArgv is detachedJobArgv's command made to stay until its input
// closes: it then ends by itself.
func politeJobArgv() []string {
	argv := detachedJobArgv()
	argv[len(argv)-1] += `; [Console]::In.ReadToEnd() | Out-Null`
	return argv
}

// endProcess kills pid: the test's own cleanup of a child that was let go.
func endProcess(pid int) {
	if h, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, uint32(pid)); err == nil {
		_ = windows.TerminateProcess(h, 1)
		windows.CloseHandle(h)
	}
}

// alive reports whether pid is a process that has not exited. One that has
// exited can still be opened while somebody holds a handle to it, so the
// handle is asked, not the id alone.
func alive(pid int) bool {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return errors.Is(err, windows.ERROR_ACCESS_DENIED)
	}
	defer windows.CloseHandle(h)
	ev, _ := windows.WaitForSingleObject(h, 0)
	return ev == uint32(windows.WAIT_TIMEOUT)
}

// The Job Object backend's Close ends the job's children as the host's does:
// a surface that caps its commands' resources runs its background commands
// under this backend.
func TestJobObjectJobCloseKillsItsChildren(t *testing.T) {
	jb, err := For("jobobject")
	if err != nil {
		t.Fatal(err)
	}
	closeKillsTheJobsChildren(t, jb)
}

// The Job Object backend is a limit on what a surface's commands may use, so
// it keeps what the host lets go: a command that ends takes what it started
// with it, detached or not. Nothing outlives the limits it ran under.
func TestJobObjectJobThatEndsTakesWhatItStartedWithIt(t *testing.T) {
	jb, err := For("jobobject")
	if err != nil {
		t.Fatal(err)
	}
	p, err := Start(context.Background(), jb, detachedJobArgv(), Policy{})
	if err != nil {
		t.Fatal(err)
	}
	child := readChildPid(t, p)
	t.Cleanup(func() { endProcess(child) })
	select {
	case <-p.Done():
	case <-time.After(60 * time.Second):
		t.Fatalf("the command did not end; stderr %q", p.Stderr())
	}
	waitGone(t, "what the command started detached", child, 5*time.Second)
}
