package main

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"

	"tenant/internal/procprotect"
)

// The system's log can be reached by this account: the event source
// registers on Windows, the syslog socket connects elsewhere. Nothing is
// written.
func TestSystemLogOpens(t *testing.T) {
	l, err := openSystemLog()
	if err != nil {
		if runtime.GOOS != "windows" {
			t.Skipf("no syslog here (a container, or a system without one): %v", err)
		}
		t.Fatal(err)
	}
	if err := l.Close(); err != nil {
		t.Error(err)
	}
}

// TestSystemLogLive writes one line to this machine's real system log, under
// a name of its own. Nothing can take a line back out of that log, so it
// runs only when asked: TENANT_LIVE_SYSTEM_LOG=1. On a Mac it reads its own
// line back and fails without it: a write that returned no error went
// nowhere there once (TEN-651). Elsewhere, read it back by hand:
//
//	Windows  Get-WinEvent -FilterHashtable @{LogName='Application'; ProviderName='TenantTest'} -MaxEvents 1 | Format-List
//	Linux    journalctl -t tenant-test -n 1
//	macOS    /usr/bin/log show --last 5m --predicate 'eventMessage CONTAINS "TEN-535"'
func TestSystemLogLive(t *testing.T) {
	if os.Getenv("TENANT_LIVE_SYSTEM_LOG") != "1" {
		t.Skip("TENANT_LIVE_SYSTEM_LOG=1 writes one line to this machine's system log")
	}
	prev := systemLogSource
	t.Cleanup(func() { systemLogSource = prev })
	systemLogSource = map[bool]string{true: "TenantTest", false: "tenant-test"}[runtime.GOOS == "windows"]
	mark := fmt.Sprintf("run-%d-%d", os.Getpid(), time.Now().UnixNano())
	if err := writeSystemLog("Tenant test (TEN-535): written by go test; it means nothing (" + mark + ")"); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "darwin" {
		return
	}
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(500 * time.Millisecond) {
		out, err := procprotect.CombinedOutput(exec.Command("/usr/bin/log", "show", "--last", "2m", "--style", "compact",
			"--predicate", `eventMessage CONTAINS "`+mark+`"`))
		// The reader's own start is logged with its arguments, the mark among
		// them: the line that counts is the one that says what was written.
		for _, line := range strings.Split(string(out), "\n") {
			if strings.Contains(line, mark) && strings.Contains(line, "written by go test") && !strings.Contains(line, "log run noninteractively") {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("the line was written without an error and cannot be read back from the system log (%v):\n%s", err, out)
		}
	}
}
