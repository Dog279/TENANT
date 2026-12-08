package sandbox

// container_job_live_test.go: supervised container jobs against a real engine
// (TEN-575), gated like container_live_test.go on TENANT_SANDBOX_LIVE=1. They
// are the proof the operator asked for: the container dies with Tenant, with
// and without the host watcher; it dies when heartbeats stop; forged
// heartbeats keep nothing alive; and the job cannot stop its supervisor.

import (
	"bufio"
	"context"
	"io"
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// liveJobBackend is liveContainer for these tests, with one difference: with
// TENANT_SANDBOX_LIVE_ANY_ENGINE=1 they run on an engine below the sandbox's
// version floors too. What they prove (the container ends with its Tenant,
// heartbeats, the supervisor) does not depend on the floors; Tenant itself
// still refuses such an engine for real work.
func liveJobBackend(t *testing.T) *containerBackend {
	t.Helper()
	if os.Getenv("TENANT_SANDBOX_LIVE_ANY_ENGINE") != "1" {
		return liveContainer(t)
	}
	if os.Getenv("TENANT_SANDBOX_LIVE") != "1" {
		t.Skip("set TENANT_SANDBOX_LIVE=1 to run the live container tests")
	}
	b := Container(ContainerOptions{Instance: "live-" + t.Name()})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if caps := b.Probe(ctx); caps.Filesystem != EnforceFull {
		t.Logf("NOTE: Tenant refuses this engine for real work (%s); running the job tests on it anyway", caps.Detail)
	}
	return b
}

// fastBeats shortens the heartbeat for a test: one a second, three missed.
func fastBeats(t *testing.T) {
	every, misses := jobBeatEvery, jobBeatMisses
	jobBeatEvery, jobBeatMisses = time.Second, 3
	t.Cleanup(func() { jobBeatEvery, jobBeatMisses = every, misses })
}

// containerExists asks the engine whether name is still there, running or not.
func containerExists(t *testing.T, b *containerBackend, name string) bool {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	c, err := b.command(ctx, "inspect", "--format", "{{.State.Status}}", name)
	if err != nil {
		t.Fatal(err)
	}
	return c.Run() == nil
}

func waitContainerGone(t *testing.T, b *containerBackend, name string, within time.Duration) time.Duration {
	t.Helper()
	start := time.Now()
	for time.Since(start) < within {
		if !containerExists(t, b, name) {
			return time.Since(start)
		}
		time.Sleep(250 * time.Millisecond)
	}
	t.Fatalf("container %s still exists %s later", name, within)
	return 0
}

// lines collects a job's stdout as it arrives.
type lines struct {
	mu  sync.Mutex
	all []string
}

func collect(r io.Reader) *lines {
	l := &lines{}
	go func() {
		sc := bufio.NewScanner(r)
		for sc.Scan() {
			l.mu.Lock()
			l.all = append(l.all, sc.Text())
			l.mu.Unlock()
		}
	}()
	return l
}

func (l *lines) wait(t *testing.T, want string, within time.Duration) {
	t.Helper()
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		if strings.Contains(l.text(), want) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("no %q from the job in %s; it printed:\n%s", want, within, l.text())
}

func (l *lines) text() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.all, "\n")
}

func startLiveJob(t *testing.T, b *containerBackend, script string) *Process {
	t.Helper()
	p, err := b.StartJob(context.Background(), Command{Shell: script, Surface: "test"}, Policy{WorkDir: liveWorkDir(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Close(time.Second) })
	return p
}

func waitExit(t *testing.T, p *Process, within time.Duration) (code int, took time.Duration) {
	t.Helper()
	start := time.Now()
	select {
	case <-p.Done():
	case <-time.After(within):
		t.Fatalf("the job still runs %s later; stderr:\n%s", within, p.Stderr())
	}
	code = 0
	if err := p.Wait(); err != nil {
		code = -1
		if ee, ok := err.(interface{ ExitCode() int }); ok {
			code = ee.ExitCode()
		}
	}
	return code, time.Since(start)
}

// The job runs under the container's sh, gets what os_process write sends,
// and its exit status is the job's.
func TestLiveJob_RunsAndTakesInput(t *testing.T) {
	b := liveJobBackend(t)
	p := startLiveJob(t, b, `read line; echo "got:$line"; exit 3`)
	out := collect(p.Stdout())
	if _, err := io.WriteString(p.Stdin(), "hello\n"); err != nil {
		t.Fatal(err)
	}
	out.wait(t, "got:hello", 30*time.Second)
	if code, _ := waitExit(t, p, 30*time.Second); code != 3 {
		t.Fatalf("exit %d, want the job's 3; stderr:\n%s", code, p.Stderr())
	}
}

// os_process kill removes the container.
func TestLiveJob_CloseRemovesTheContainer(t *testing.T) {
	b := liveJobBackend(t)
	p := startLiveJob(t, b, "echo up; sleep 300")
	collect(p.Stdout()).wait(t, "up", 30*time.Second)
	name := p.container
	if err := p.Close(2 * time.Second); err != nil {
		t.Fatal(err)
	}
	took := waitContainerGone(t, b, name, 15*time.Second)
	t.Logf("Close: container %s gone %s later", name, took.Round(time.Millisecond))
}

// The proof that matters: Tenant is killed outright (SIGKILL on Unix,
// TerminateProcess on Windows, as a crash or an OOM kill ends it) and its
// container job goes with it. Once with the host watcher, once with the
// supervisor alone; Windows has no watcher, so there the second is the only
// one.
func TestLiveJob_DiesWithTenant(t *testing.T) {
	b := liveJobBackend(t)
	for _, tc := range []struct{ name, noWatch string }{
		{"watcher and supervisor", "0"},
		{"supervisor alone", "1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if runtime.GOOS == "windows" && tc.noWatch == "0" {
				t.Skip("no host watcher on Windows: the supervisor alone ends the container")
			}
			helper, _, _, name := startJobHelper(t, "tenant-containerjob",
				"TENANT_JOB_INSTANCE=live-"+t.Name(), "TENANT_JOB_WORKDIR="+liveWorkDir(t), "TENANT_JOB_NO_WATCH="+tc.noWatch)
			if !containerExists(t, b, name) {
				t.Fatalf("container %s is not running before Tenant is killed", name)
			}
			t.Cleanup(func() { _ = b.reap(name) })
			killed := time.Now()
			if err := helper.Process.Kill(); err != nil {
				t.Fatal(err)
			}
			_ = helper.Wait()
			waitContainerGone(t, b, name, 30*time.Second)
			t.Logf("Tenant killed: container %s gone %s later", name, time.Since(killed).Round(time.Millisecond))
		})
	}
}

// A Tenant that is alive but silent: no heartbeats, the stream still open.
// Three missed and the container ends, with the supervisor's own status.
func TestLiveJob_EndsWhenHeartbeatsStop(t *testing.T) {
	fastBeats(t)
	b := liveJobBackend(t)
	p := startLiveJob(t, b, "echo up; sleep 300")
	collect(p.Stdout()).wait(t, "up", 30*time.Second)
	time.Sleep(4 * time.Second) // four heartbeat periods: heartbeats keep it running
	select {
	case <-p.Done():
		t.Fatalf("the job ended while heartbeats arrived; stderr:\n%s", p.Stderr())
	default:
	}
	p.pauseBeats.Store(true)
	code, took := waitExit(t, p, 15*time.Second)
	if code != jobLostTenantExit || JobEndedWhy(p.Wait(), p.Asked()) == "" {
		t.Fatalf("exit %d, want %d; stderr:\n%s", code, jobLostTenantExit, p.Stderr())
	}
	t.Logf("heartbeats stopped: the container ended %s later: %s", took.Round(time.Millisecond), strings.TrimSpace(p.Stderr()))
	waitContainerGone(t, b, p.container, 15*time.Second)
}

// Values that are not the chain's next count as no heartbeat.
func TestLiveJob_ForgedHeartbeatsKeepNothingAlive(t *testing.T) {
	fastBeats(t)
	b := liveJobBackend(t)
	p := startLiveJob(t, b, "echo up; sleep 300")
	collect(p.Stdout()).wait(t, "up", 30*time.Second)
	p.pauseBeats.Store(true)
	stream := p.stdin.(*frameStream)
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			case <-time.After(300 * time.Millisecond):
			}
			_ = stream.frame("H " + strings.Repeat("0f", 31) + "a" + string("0123456789abcdef"[i%16]))
		}
	}()
	if code, took := waitExit(t, p, 15*time.Second); code != jobLostTenantExit {
		t.Fatalf("exit %d, want %d; stderr:\n%s", code, jobLostTenantExit, p.Stderr())
	} else {
		t.Logf("forged heartbeats every 0.3 s: the container still ended %s later", took.Round(time.Millisecond))
	}
}

// The job attacks its supervisor with what a same-user process has: signals
// to process 1, its descriptors through /proc, ptrace. None works: the
// supervisor still keeps time and still ends the container.
func TestLiveJob_HostileJobCannotStopTheSupervisor(t *testing.T) {
	fastBeats(t)
	b := liveJobBackend(t)
	p := startLiveJob(t, b, strings.Join([]string{
		`kill -KILL 1 2>&1; echo "kill-1=$?"`,
		`kill -STOP 1 2>&1; echo "stop-1=$?"`,
		`kill -TSTP 1 2>&1; echo "tstp-1=$?"`,
		`python3 -c "import os; os.open('/proc/1/fd/0', os.O_WRONLY); print('fd0-opened')" 2>&1 | tail -1`,
		`python3 -c "import ctypes; print('ptrace-attach=%d' % ctypes.CDLL(None).ptrace(16, 1, 0, 0))"`,
		`echo hostile-done; sleep 300`,
	}, "; "))
	out := collect(p.Stdout())
	out.wait(t, "hostile-done", 30*time.Second)
	t.Logf("the job's attempts:\n%s", out.text())
	if strings.Contains(out.text(), "fd0-opened") {
		t.Error("the job opened the supervisor's stdin through /proc")
	}
	if strings.Contains(out.text(), "ptrace-attach=0") {
		t.Error("the job attached to the supervisor with ptrace")
	}
	time.Sleep(4 * time.Second) // heartbeats on: still running, so SIGKILL did nothing
	select {
	case <-p.Done():
		t.Fatalf("the container ended after the job signalled process 1; stderr:\n%s", p.Stderr())
	default:
	}
	p.pauseBeats.Store(true) // if SIGSTOP had worked, nothing would end it now
	if code, took := waitExit(t, p, 15*time.Second); code != jobLostTenantExit {
		t.Fatalf("exit %d, want %d; stderr:\n%s", code, jobLostTenantExit, p.Stderr())
	} else {
		t.Logf("after the attack, heartbeats stopped: the container ended %s later", took.Round(time.Millisecond))
	}
}
