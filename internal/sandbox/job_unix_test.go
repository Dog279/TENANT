//go:build !windows

package sandbox

// job_unix_test.go: what job_test.go needs of a Unix system, and the watcher
// that ends a host job with its Tenant here (host_unix.go).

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

// hostJobArgv is the host job: a shell that leaves a child running.
func hostJobArgv() []string { return []string{"/bin/sh", "-c", jobScript} }

// detachedJobArgv is a host command that starts a child detached, with none
// of the command's output to hold, prints the child's pid and ends.
func detachedJobArgv() []string {
	return []string{"/bin/sh", "-c", "sleep 300 </dev/null >/dev/null 2>&1 & echo $!"}
}

// politeJobArgv is detachedJobArgv's command made to stay until its input
// closes: it then ends by itself.
func politeJobArgv() []string {
	return []string{"/bin/sh", "-c", "sleep 300 </dev/null >/dev/null 2>&1 & echo $!; cat >/dev/null"}
}

// endProcess kills pid: the test's own cleanup of a child that was let go.
func endProcess(pid int) { _ = syscall.Kill(pid, syscall.SIGKILL) }

// alive reports whether pid is a process this user may signal. A zombie
// answers too, until its new parent reaps it, so waitGone polls.
func alive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// A job that ends on its own leaves no watcher behind, and its group is not
// signalled after it ended.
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
		// Another test's job may be running; this one's watcher was started
		// by this process and must be gone.
		if ppid, err := exec.Command("ps", "-o", "ppid=", "-p", f).Output(); err == nil &&
			strings.TrimSpace(string(ppid)) == strconv.Itoa(os.Getpid()) {
			t.Errorf("a watcher (pid %d) is still running after its job ended", pid)
		}
	}
}
