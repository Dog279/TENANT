package sandbox

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

const jobScript = "sleep 300 & echo $!; wait"

func jobHelperMain(mode string) int {
	var p *Process
	var err error
	name := "-"
	switch mode {
	case "tenant-hostjob":
		p, err = Start(context.Background(), Host(), hostJobArgv(), Policy{})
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

func closeKillsTheJobsChildren(t *testing.T, b Backend) {
	t.Helper()
	p, err := Start(context.Background(), b, hostJobArgv(), Policy{})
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

func TestHostJobCloseKillsItsChildren(t *testing.T) { closeKillsTheJobsChildren(t, Host()) }

func TestHostJobDiesWithTenant(t *testing.T) {
	helper, leader, child, _ := startJobHelper(t, "tenant-hostjob")
	if !alive(leader) || !alive(child) {
		t.Fatal("the job is not running before Tenant is killed")
	}
	killed := time.Now()
	if err := helper.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = helper.Wait()
	waitGone(t, "the job's first process", leader, 5*time.Second)
	waitGone(t, "the job's child", child, 5*time.Second)
	t.Logf("Tenant killed; its job and the job's child were gone %s later", time.Since(killed).Round(time.Millisecond))
}

func TestHostJobEndsWholeWhenItsContextEnds(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p, err := Start(ctx, Host(), hostJobArgv(), Policy{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Close(time.Second) })
	leader, child := p.Pid(), readChildPid(t, p)
	cancel()
	waitGone(t, "the job's first process", leader, 5*time.Second)
	waitGone(t, "the job's child", child, 5*time.Second)
}

func TestHostJobCloseEndsWhatAPoliteCommandStartedDetached(t *testing.T) {
	p, err := Start(context.Background(), Host(), politeJobArgv(), Policy{})
	if err != nil {
		t.Fatal(err)
	}
	child := readChildPid(t, p)
	t.Cleanup(func() { endProcess(child) })
	if !alive(child) {
		t.Fatal("what the command started is not running before Close")
	}
	if err := p.Close(30 * time.Second); err != nil {
		t.Fatal(err)
	}
	if p.Killed() {
		t.Fatal("the command did not end by itself when its input closed, so this proved nothing")
	}
	waitGone(t, "what the command started detached", child, 5*time.Second)
}

func TestHostJobThatEndsLetsGoOfWhatItStartedDetached(t *testing.T) {
	p, err := Start(context.Background(), Host(), detachedJobArgv(), Policy{})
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
	if err := p.Wait(); err != nil {
		t.Fatalf("the command: %v (stderr %q)", err, p.Stderr())
	}
	time.Sleep(500 * time.Millisecond)
	if !alive(child) {
		t.Fatal("what the command started detached was ended when the command ended")
	}
}
