//go:build windows

package sandbox

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func hostJobArgv() []string {
	exe := strings.ReplaceAll(os.Args[0], "'", "''")
	return ShellArgv(`$env:TENANT_SANDBOX_HELPER = 'stuck'; ` +
		`$p = Start-Process -NoNewWindow -PassThru -FilePath '` + exe + `' -ArgumentList '-test.run=^$'; ` +
		`$p.Id; $p.WaitForExit()`)
}

func detachedJobArgv() []string {
	exe := strings.ReplaceAll(os.Args[0], "'", "''")
	return ShellArgv(`$env:TENANT_SANDBOX_HELPER = 'stuck'; ` +
		`$p = Start-Process -WindowStyle Hidden -PassThru -FilePath '` + exe + `' -ArgumentList '-test.run=^$'; $p.Id`)
}

func politeJobArgv() []string {
	argv := detachedJobArgv()
	argv[len(argv)-1] += `; [Console]::In.ReadToEnd() | Out-Null`
	return argv
}

func endProcess(pid int) {
	if h, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, uint32(pid)); err == nil {
		_ = windows.TerminateProcess(h, 1)
		windows.CloseHandle(h)
	}
}

func alive(pid int) bool {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return errors.Is(err, windows.ERROR_ACCESS_DENIED)
	}
	defer windows.CloseHandle(h)
	ev, _ := windows.WaitForSingleObject(h, 0)
	return ev == uint32(windows.WAIT_TIMEOUT)
}

func TestJobObjectJobCloseKillsItsChildren(t *testing.T) {
	jb, err := For("jobobject")
	if err != nil {
		t.Fatal(err)
	}
	closeKillsTheJobsChildren(t, jb)
}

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
