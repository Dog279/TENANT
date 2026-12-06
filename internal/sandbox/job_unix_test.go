//go:build !windows

package sandbox

// job_unix_test.go: a job ends whole (TEN-575). Close kills what the job
// started, not only its first process, and a Tenant that dies takes its jobs
// with it. "Tenant" here is this test binary run as a helper (TestMain), so
// the test can kill it with SIGKILL, the way a crash or an OOM kill ends it.

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// jobScript leaves a child running and prints its pid: what a dev server or a
// watcher started from a shell looks like.
const jobScript = "sleep 300 & echo $!; wait"

// jobHelperMain is the helper "Tenant": it starts one job, prints
// "leader=<pid> child=<pid> name=<container>" and waits to be killed.
func jobHelperMain(mode string) int {
	var p *Process
	var err error
	name := "-"
	switch mode {
	case "tenant-hostjob":
		p, err = Start(context.Background(), Host(), []string{"/bin/sh", "-c", jobScript}, Policy{})
	case "tenant-containerjob":
		jobDeathWatch = os.Getenv("TENANT_JOB_NO_WATCH") != "1"
		b := Container(ContainerOptions{Instance: os.Getenv("TENANT_JOB_INSTANCE")})
		p, err = b.StartJob(context.Background(), Command{Shell: jobScript, Surface: "test"}, Policy{WorkDir: os.Getenv("TENANT_JOB_WORKDIR")})
		if err == nil {
			name = p.container
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "helper:", err)
		return 2
	}
	line, err := bufio.NewReader(p.Stdout()).ReadString('\n')
	if err != nil {
		fmt.Fprintln(os.Stderr, "helper: read the job's child pid:", err, p.Stderr())
		return 2
	}
	fmt.Printf("leader=%d child=%s name=%s\n", p.Pid(), strings.TrimSpace(line), name)
	time.Sleep(time.Hour)
	return 0
}

// startJobHelper runs the helper "Tenant" in mode and returns it with the
// numbers it printed.
func startJobHelper(t *testing.T, mode string, env ...string) (helper *exec.Cmd, leader, child int, name string) {
	t.Helper()
	helper = exec.Command(os.Args[0], "-test.run=^$")
	helper.Env = append(append(os.Environ(), "TENANT_SANDBOX_HELPER="+mode), env...)
	var stderr strings.Builder
	helper.Stderr = &stderr
	out, err := helper.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := helper.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = helper.Process.Kill(); _ = helper.Wait() })
	got := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(out).ReadString('\n')
		got <- line
		_, _ = io.Copy(io.Discard, out)
	}()
	var line string
	select {
	case line = <-got:
	case <-time.After(60 * time.Second):
		t.Fatalf("the helper reported nothing in 60 s; stderr:\n%s", stderr.String())
	}
	if _, err := fmt.Sscanf(line, "leader=%d child=%d name=%s", &leader, &child, &name); err != nil {
		t.Fatalf("helper said %q (%v); stderr:\n%s", line, err, stderr.String())
	}
	return helper, leader, child, name
}

// alive reports whether pid is a process this user may signal. A zombie
// answers too, until its new parent reaps it, so waitGone polls.
func alive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

func waitGone(t *testing.T, what string, pid int, within time.Duration) time.Duration {
	t.Helper()
	start := time.Now()
	for time.Since(start) < within {
		if !alive(pid) {
			return time.Since(start)
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("%s (pid %d) still runs %s later", what, pid, within)
	return 0
}

func readChildPid(t *testing.T, p *Process) int {
	t.Helper()
	line, err := bufio.NewReader(p.Stdout()).ReadString('\n')
	if err != nil {
		t.Fatalf("read the job's child pid: %v (stderr %q)", err, p.Stderr())
	}
	pid, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil {
		t.Fatalf("the job printed %q, not a pid", line)
	}
	return pid
}

// Close ends the job's children too. It used to kill the first process only,
// and a dev server a shell had started kept running.
func TestHostJobCloseKillsItsChildren(t *testing.T) {
	p, err := Start(context.Background(), Host(), []string{"/bin/sh", "-c", jobScript}, Policy{})
	if err != nil {
		t.Fatal(err)
	}
	child := readChildPid(t, p)
	if !alive(child) {
		t.Fatal("the job's child is not running before Close")
	}
	if err := p.Close(500 * time.Millisecond); err != nil {
		t.Fatal(err)
	}
	took := waitGone(t, "the job's child", child, 5*time.Second)
	t.Logf("the child ended %s after Close returned", took)
}

// A Tenant that dies, here by SIGKILL, takes its host jobs with it: the
// watcher sees its pipe close and kills the job's group.
func TestHostJobDiesWithTenant(t *testing.T) {
	helper, leader, child, _ := startJobHelper(t, "tenant-hostjob")
	if !alive(leader) || !alive(child) {
		t.Fatal("the job is not running before Tenant is killed")
	}
	killed := time.Now()
	if err := helper.Process.Signal(syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	_ = helper.Wait()
	waitGone(t, "the job's first process", leader, 5*time.Second)
	waitGone(t, "the job's child", child, 5*time.Second)
	t.Logf("Tenant killed; its job and the job's child were gone %s later", time.Since(killed).Round(time.Millisecond))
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
