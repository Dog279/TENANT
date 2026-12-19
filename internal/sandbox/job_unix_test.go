//go:build !windows

package sandbox

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

func hostJobArgv() []string { return []string{"/bin/sh", "-c", jobScript} }

func detachedJobArgv() []string {
	return []string{"/bin/sh", "-c", "sleep 300 </dev/null >/dev/null 2>&1 & echo $!"}
}

func politeJobArgv() []string {
	return []string{"/bin/sh", "-c", "sleep 300 </dev/null >/dev/null 2>&1 & echo $!; cat >/dev/null"}
}

func endProcess(pid int) { _ = syscall.Kill(pid, syscall.SIGKILL) }

func alive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

func TestHostJobThatEndsStopsItsWatcher(t *testing.T) {
	p, err := Start(context.Background(), Host(), []string{"/bin/sh", "-c", "echo done"}, Policy{})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, p.Stdout())
	if err := p.Wait(); err != nil {
		t.Fatal(err)
	}
	out, _ := exec.Command("pgrep", "-f", "tenant-job-watch").Output()
	for _, f := range strings.Fields(string(out)) {
		pid, _ := strconv.Atoi(f)
		if ppid, err := exec.Command("ps", "-o", "ppid=", "-p", f).Output(); err == nil &&
			strings.TrimSpace(string(ppid)) == strconv.Itoa(os.Getpid()) {
			t.Errorf("a watcher (pid %d) is still running after its job ended", pid)
		}
	}
}
