package sandbox

// container_job_test.go: the supervised container job (TEN-575) without an
// engine: the run argv, the heartbeat chain, the supervisor's file, and the
// supervisor itself run as a plain process on Linux (it needs prctl).
// container_job_live_test.go runs it for real, as process 1.

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// A supervisor that sees its input close exits the same way whoever closed
// it. Only a job nobody asked to end is said to have lost contact with
// Tenant: `os_process kill` answered "killed ... its container ended because
// it lost contact with Tenant" for a job it had just ended itself.
func TestJobEndedWhyKnowsWhoEndedTheJob(t *testing.T) {
	exited := func(code int) error {
		argv := ShellArgv("exit " + strconv.Itoa(code))
		err := exec.Command(argv[0], argv[1:]...).Run()
		var ee *exec.ExitError
		if !errors.As(err, &ee) || ee.ExitCode() != code {
			t.Fatalf("a shell asked to exit %d: %v", code, err)
		}
		return err
	}
	lost, broken := exited(jobLostTenantExit), exited(jobSupervisorBroken)
	if why := JobEndedWhy(lost, false); !strings.Contains(why, "lost contact with Tenant") {
		t.Errorf("a job that lost its Tenant: %q", why)
	}
	if why := JobEndedWhy(lost, true); why != "" {
		t.Errorf("a job Tenant ended itself is explained as %q", why)
	}
	for _, asked := range []bool{false, true} {
		if why := JobEndedWhy(broken, asked); !strings.Contains(why, "supervisor could not start") {
			t.Errorf("a supervisor that could not start (asked %v): %q", asked, why)
		}
	}
	if why := JobEndedWhy(exited(3), false); why != "" {
		t.Errorf("a job's own exit status is explained as %q", why)
	}
	if why := JobEndedWhy(nil, false); why != "" {
		t.Errorf("a clean exit is explained as %q", why)
	}
}

// A supervised job's argv is the hardened one with the supervisor as process
// 1 in place of --init, and nothing else changed.
func TestBuildRunArgv_SupervisedJob(t *testing.T) {
	plain, err := buildRunArgv(sampleSpec())
	if err != nil {
		t.Fatal(err)
	}
	s := sampleSpec()
	s.supervisor = []string{strings.Repeat("ab", 32), "30", "3"}
	s.supervisorFile = mount{host: "/cache/tenant/supervisor/supervisor-linux-arm64-0011", ctr: supervisorInContainer, ro: true}
	got, err := buildRunArgv(s)
	if err != nil {
		t.Fatal(err)
	}
	want := slices.DeleteFunc(slices.Clone(plain), func(a string) bool { return a == "--init" })
	user := slices.Index(want, "--user")
	want = slices.Insert(want, user, "--mount", "type=bind,src=/cache/tenant/supervisor/supervisor-linux-arm64-0011,dst=/tenant-supervisor,readonly")
	img := slices.Index(want, s.image)
	want = slices.Insert(want, img+1, supervisorInContainer, strings.Repeat("ab", 32), "30", "3")
	if !slices.Equal(got, want) {
		t.Fatalf("argv mismatch:\n got: %q\nwant: %q", got, want)
	}
	for _, a := range got {
		for _, f := range forbiddenRunFlags {
			if a == f {
				t.Errorf("forbidden flag %q in a supervised job's argv", f)
			}
		}
		for _, sub := range forbiddenRunSubstrings {
			if strings.Contains(a, sub) {
				t.Errorf("forbidden %q inside a supervised job's argv element", sub)
			}
		}
	}
	s.supervisor = []string{"only-one"}
	if _, err := buildRunArgv(s); err == nil {
		t.Error("a supervisor with the wrong arguments was rendered")
	}
	s.supervisor = []string{strings.Repeat("ab", 32), "30", "3"}
	for _, bad := range []mount{{}, {host: "/x", ctr: "/elsewhere", ro: true}, {host: "/x", ctr: supervisorInContainer}} {
		s.supervisorFile = bad
		if _, err := buildRunArgv(s); err == nil {
			t.Errorf("a supervisor mounted as %+v was rendered: it must be read-only at %s", bad, supervisorInContainer)
		}
	}
}

// The supervisor's file holds exactly the embedded bytes: a file changed on
// disk is replaced before it could be mounted, and it is not writable.
func TestWriteSupervisorReplacesAChangedFile(t *testing.T) {
	dir := t.TempDir()
	data := []byte("the supervisor")
	path, err := writeSupervisor(dir, data, "arm64")
	if err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm()&0o222 != 0 {
		t.Fatalf("the supervisor file is writable or missing: %v %v", fi.Mode(), err)
	}
	_ = os.Chmod(path, 0o644)
	if err := os.WriteFile(path, []byte("something else"), 0o644); err != nil {
		t.Fatal(err)
	}
	again, err := writeSupervisor(dir, data, "arm64")
	if err != nil || again != path {
		t.Fatalf("%q %v", again, err)
	}
	if got, _ := os.ReadFile(path); string(got) != string(data) {
		t.Fatalf("a changed supervisor file was kept: %q", got)
	}
	if engineArch("aarch64") != "arm64" || engineArch("x86_64") != "amd64" || engineArch("s390x") != "" {
		t.Fatal("engineArch")
	}
}

// Each heartbeat hashes to the one before it, the first to the anchor, across
// checkpoints, and the chain ends.
func TestBeatChain(t *testing.T) {
	const n = 3*beatCheckpoint + 5
	c, err := newBeatChain(n)
	if err != nil {
		t.Fatal(err)
	}
	prev, _ := hex.DecodeString(c.anchor())
	for i := 1; i <= n; i++ {
		v, ok := c.next()
		if !ok {
			t.Fatalf("the chain ended at %d of %d", i, n)
		}
		b, _ := hex.DecodeString(v)
		if h := sha256.Sum256(b); string(h[:]) != string(prev) {
			t.Fatalf("heartbeat %d does not hash to the one before it", i)
		}
		prev = b
	}
	if _, ok := c.next(); ok {
		t.Fatal("the chain gave a heartbeat past its end")
	}
}

// runSupervisor runs the supervisor script with python3, as a plain process
// (not process 1), heartbeat period every.
type supervised struct {
	cmd   *exec.Cmd
	in    io.WriteCloser
	out   *strings.Builder
	chain *beatChain
	done  chan error
}

func startSupervisor(t *testing.T, every string, job ...string) *supervised {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("the supervisor is a Linux program (the live container test runs it everywhere Docker does)")
	}
	bin := supervisorForTest(t)
	chain, err := newBeatChain(64)
	if err != nil {
		t.Fatal(err)
	}
	c := exec.Command(bin, append([]string{chain.anchor(), every, "3"}, job...)...)
	var out strings.Builder
	c.Stdout, c.Stderr = &out, &out
	c.WaitDelay = 2 * time.Second // a grandchild that kept the output pipe cannot hang Wait
	in, err := c.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	s := &supervised{cmd: c, in: in, out: &out, chain: chain, done: make(chan error, 1)}
	go func() { s.done <- c.Wait() }()
	t.Cleanup(func() { _ = c.Process.Kill(); <-s.done })
	return s
}

// supervisorForTest is the supervisor for this machine's architecture: the
// embedded one when `go generate` built it, else built here with go.
func supervisorForTest(t *testing.T) string {
	t.Helper()
	if data, err := supervisorBinary(runtime.GOARCH); err == nil {
		path, err := writeSupervisor(t.TempDir(), data, runtime.GOARCH)
		if err != nil {
			t.Fatal(err)
		}
		return path
	}
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no embedded supervisor (go generate ./internal/sandbox) and no go to build one")
	}
	out := filepath.Join(t.TempDir(), "supervisor")
	b := exec.Command(goBin, "build", "-o", out, "./supervisor")
	b.Env = append(os.Environ(), "CGO_ENABLED=0")
	if msg, err := b.CombinedOutput(); err != nil {
		t.Fatalf("build the supervisor: %v\n%s", err, msg)
	}
	return out
}

func (s *supervised) beat(t *testing.T) {
	v, _ := s.chain.next()
	if _, err := io.WriteString(s.in, "H "+v+"\n"); err != nil {
		t.Fatal(err)
	}
}

func (s *supervised) exit(t *testing.T, within time.Duration) (int, time.Duration) {
	t.Helper()
	start := time.Now()
	select {
	case err := <-s.done:
		s.done <- err
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return ee.ExitCode(), time.Since(start)
		}
		if err != nil {
			t.Fatal(err)
		}
		return 0, time.Since(start)
	case <-time.After(within):
		t.Fatalf("the supervisor still runs %s later; it said:\n%s", within, s.out.String())
		return 0, 0
	}
}

func TestSupervisorEndsWhenItsStreamCloses(t *testing.T) {
	s := startSupervisor(t, "30", "sleep", "300")
	time.Sleep(300 * time.Millisecond)
	s.in.Close()
	if code, took := s.exit(t, 3*time.Second); code != jobLostTenantExit {
		t.Fatalf("exit %d, want %d; it said:\n%s", code, jobLostTenantExit, s.out.String())
	} else {
		t.Logf("stream closed: the supervisor ended in %s", took.Round(time.Millisecond))
	}
}

func TestSupervisorEndsAfterThreeMissedHeartbeats(t *testing.T) {
	s := startSupervisor(t, "0.3", "sleep", "300")
	start := time.Now()
	code, _ := s.exit(t, 5*time.Second)
	if code != jobLostTenantExit || !strings.Contains(s.out.String(), "3 heartbeats missed") {
		t.Fatalf("exit %d; it said:\n%s", code, s.out.String())
	}
	if took := time.Since(start); took < 800*time.Millisecond {
		t.Fatalf("ended after %s, before three heartbeats of 0.3 s were missed", took)
	}
}

// Heartbeats keep it alive; a forged one (any value that is not the chain's
// next) counts as none.
func TestSupervisorKeepsTimeOnlyWithRealHeartbeats(t *testing.T) {
	s := startSupervisor(t, "0.3", "sleep", "300")
	for i := 0; i < 8; i++ { // 2.4 s, eight periods
		s.beat(t)
		time.Sleep(300 * time.Millisecond)
	}
	select {
	case err := <-s.done:
		t.Fatalf("ended with heartbeats arriving (%v):\n%s", err, s.out.String())
	default:
	}
	forged := make([]byte, 32)
	for i := 0; i < 8; i++ {
		_, _ = rand.Read(forged)
		_, _ = io.WriteString(s.in, "H "+hex.EncodeToString(forged)+"\n")
		time.Sleep(300 * time.Millisecond)
		select {
		case err := <-s.done:
			s.done <- err // exit reads it again
			i = 8
		default:
		}
	}
	if code, _ := s.exit(t, 3*time.Second); code != jobLostTenantExit {
		t.Fatalf("forged heartbeats: exit %d; it said:\n%s", code, s.out.String())
	}
}

// What os_process write sends reaches the job's stdin, "E" closes it, and the
// job's own exit status is the container's.
func TestSupervisorPassesInputAndTheJobsExit(t *testing.T) {
	s := startSupervisor(t, "30", "sh", "-c", "cat; exit 7")
	s.beat(t)
	_, _ = io.WriteString(s.in, "D "+base64.StdEncoding.EncodeToString([]byte("hello job\n"))+"\nE\n")
	if code, _ := s.exit(t, 3*time.Second); code != 7 {
		t.Fatalf("exit %d, want the job's 7; it said:\n%s", code, s.out.String())
	}
	if !strings.Contains(s.out.String(), "hello job") {
		t.Fatalf("the job did not get its input; output:\n%s", s.out.String())
	}
}
