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
