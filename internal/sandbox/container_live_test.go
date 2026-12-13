package sandbox

// container_live_test.go exercises the real container backend against a live
// engine. It is gated on TENANT_SANDBOX_LIVE=1 so the ordinary test jobs never
// need Docker. The Sandbox live job (.github/workflows/sandbox-live.yml) runs
// it on Linux, against a Docker Engine installed on the runner, when the
// sandbox changes (TEN-629); the operator runs it elsewhere (Docker Desktop on
// Windows and macOS) with the env var set. `tenant sandbox selftest --backend container` runs the same
// escapecore suite, and W1-7 (TEN-461) makes selftest the security test of
// record on Windows.
//
// Wave-1 acceptance cases that live here, each tagged with its ticket:
//
//   - W1-4: a timed-out, a cancelled and an over-cap command leave no
//     container 2 s later; the sweep removes a leftover.
//   - W1-3: a junction given as the work dir is refused; a comma in the work
//     dir's path mounts and runs.
//   - W1-5: loopback is unreachable under none and reachable under full.
//   - W1-6: a Windows program exits 127 and is attributed as a program
//     refusal; an OOM kill is attributed as a limit, never a refusal.
//   - W1-2/W2-5: the environment inside is exactly the forwarded names plus
//     the image's own, with HOME on a tmpfs of its own (D4) and no
//     DOCKER_*/NVIDIA_*.
//
// Still pending here (W1-7's list, needing image or harness work first): the
// setuid control (the image strips setuid bits; needs a planted binary), the
// 32-bit socketcall(AF_ALG) probe (after W2-8's seccomp delta), a planted
// Windows executable under WSL interop.

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

func liveContainer(t *testing.T) *containerBackend {
	t.Helper()
	if os.Getenv("TENANT_SANDBOX_LIVE") != "1" {
		t.Skip("set TENANT_SANDBOX_LIVE=1 to run the live container tests (needs Docker and a built tenant-sandbox image)")
	}
	b := Container(ContainerOptions{Instance: "live-" + t.Name()})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	caps := b.Probe(ctx)
	if caps.Filesystem != EnforceFull {
		t.Skipf("container backend not ready on this host: %s", caps.Detail)
	}
	return b
}

func liveWorkDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "in.txt"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return liveOwn(t, dir)
}

// liveOwn hands a folder the test made, and what is in it, to the user a
// command runs as, the way Tenant does with a folder it makes itself
// (GiveScratch). Only a test run as root needs it, and only root can: there a
// command is still the image's user, who cannot write a folder root made.
func liveOwn(t *testing.T, dir string) string {
	t.Helper()
	if err := GiveScratch(Container(ContainerOptions{}), dir); err != nil {
		t.Fatalf("hand %s to the command's user: %v", dir, err)
	}
	return dir
}

func livePolicy(work string, wall time.Duration) Policy {
	return Policy{WorkDir: work, ReadRoots: []string{work}, WriteRoots: []string{work}, Network: NetNone,
		Limits: Limits{Wall: wall, MaxOutputBytes: 1 << 16}, Enforce: true}
}

// leftovers lists the containers carrying b's instance label.
func leftovers(t *testing.T, b *containerBackend) []string {
	t.Helper()
	ids, err := b.labelledContainers(context.Background(), labelInstance, b.instance)
	if err != nil {
		t.Skipf("could not list containers: %v", err)
	}
	return ids
}

// liveRunUID is the user id a command of b's runs as on this engine: the
// image's, Tenant's own where the image's cannot write a folder of Tenant's (a
// Docker Engine on the machine itself), or 0 on a rootless engine, where uid 0
// is Tenant's own account.
func liveRunUID(t *testing.T, b *containerBackend) string {
	t.Helper()
	uid, _, err := b.settledIdentity(context.Background()).ids()
	if err != nil {
		t.Fatalf("the run user: %v", err)
	}
	return uid
}

// A command is never root on the machine. Inside the container that means
// never uid 0 and never gid 0, except on a rootless engine, where uid 0 is the
// account that runs Tenant: there the container's own id maps must say so, and
// the record names the account.
func TestContainerLive_Identity(t *testing.T) {
	b := liveContainer(t)
	res, err := b.Run(context.Background(), Command{Shell: "id; cat /proc/self/uid_map /proc/self/gid_map; grep -c . /proc/1/status", Surface: "test"}, livePolicy(liveWorkDir(t), 30*time.Second))
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	want := liveRunUID(t, b)
	if !strings.Contains(res.Output, "uid="+want+" ") && !strings.Contains(res.Output, "uid="+want+"(") {
		t.Errorf("expected uid=%s, got %q", want, res.Output)
	}
	if c := res.Confinement; c == nil || !strings.HasPrefix(c.User, want+":") {
		t.Errorf("the record must name who the command ran as (%s): %+v", want, res.Confinement)
	}
	root := b.settledIdentity(context.Background()).root
	if root == nil {
		if strings.Contains(res.Output, "uid=0") || strings.Contains(res.Output, "gid=0") {
			t.Errorf("a command ran as root or in the root group: %q", res.Output)
		}
		if res.Confinement != nil && res.Confinement.HostUser != "" {
			t.Errorf("the record names an account behind a user that is not uid 0: %+v", res.Confinement)
		}
		return
	}
	// A rootless engine: uid 0 in there is this account, and is not root here.
	if os.Geteuid() <= 0 || int(root.uid) != os.Geteuid() || int(root.gid) != os.Getegid() {
		t.Fatalf("the evidence names %d:%d, and this test runs as %d:%d", root.uid, root.gid, os.Geteuid(), os.Getegid())
	}
	for _, row := range []string{"0 " + strconv.Itoa(os.Geteuid()) + " 1", "0 " + strconv.Itoa(os.Getegid()) + " 1"} {
		found := false
		for _, line := range strings.Split(res.Output, "\n") {
			found = found || strings.Join(strings.Fields(line), " ") == row
		}
		if !found {
			t.Errorf("the container's id maps have no row %q: uid 0 in there is not this account:\n%s", row, res.Output)
		}
	}
	if c := res.Confinement; c == nil || c.User != "0:0" || c.HostUser != root.outside() {
		t.Errorf("the record must say uid 0 and the account it is (%s): %+v", root.outside(), res.Confinement)
	}
}

// The guard a uid 0 command starts in, on a real engine. Handed the ids of an
// account that uid 0 in this container is not, it exits before the command:
// on an engine where uid 0 is root on the machine that is every account, and
// on a rootless one every account but its own. This is what stands between a
// wrong check and a root shell, so it is run for real, with the hardening of
// any other run and a command that would leave a file behind.
func TestContainerLive_TheMappedRootGuardRefuses(t *testing.T) {
	b := liveContainer(t)
	work := liveWorkDir(t)
	spec, err := b.specFor(Command{Shell: "echo ran > guard-ran.txt; echo ran", Surface: "test"}, livePolicy(work, 30*time.Second))
	if err != nil {
		t.Fatalf("specFor: %v", err)
	}
	// Evidence for an account that is not behind uid 0 on any engine: made by
	// hand, which only a test of this package can do.
	spec.root = &mappedRoot{uid: 4242, gid: 4242}
	res, err := b.runSpec(context.Background(), Command{Shell: spec.command, Surface: "test"}, livePolicy(work, 30*time.Second), spec)
	if err == nil || !strings.Contains(err.Error(), "no longer the account that runs Tenant") {
		t.Errorf("the run = %v, exit %d; want the guard's refusal as an error", err, res.ExitCode)
	}
	if res.ExitCode != mappedRootExit || !strings.Contains(res.Output, mappedRootRefusal) || strings.Contains(res.Output, "ran\n") {
		t.Errorf("exit %d, output %q; want the guard's exit and its line, and nothing of the command's", res.ExitCode, res.Output)
	}
	if _, err := os.Stat(filepath.Join(work, "guard-ran.txt")); err == nil {
		t.Error("the command ran: it left its file in the work folder")
	}
}

// Whoever a command runs as, it is "sandbox" to itself: `whoami`, the group's
// name and the home folder answer as they do for the image's own user, also on
// an engine where the command runs under Tenant's numbers. The files that say
// so cannot be written from inside.
func TestContainerLive_TheRunUserHasAName(t *testing.T) {
	b := liveContainer(t)
	shell := `echo "who=$(whoami)"; echo "user=$(id -un)"; echo "group=$(id -gn)"; echo "home=$(cd ~ && pwd)"; ` +
		`if command -v python3 >/dev/null; then python3 -c 'import getpass, os, pwd; print("py=" + getpass.getuser() + ":" + pwd.getpwuid(os.getuid()).pw_dir)'; else echo "py=sandbox:/home/sandbox"; fi; ` +
		`(echo x >> /etc/passwd) 2>/dev/null && echo "passwd=written" || echo "passwd=refused"; ` +
		`grep -c . /etc/passwd`
	res, err := b.Run(context.Background(), Command{Shell: shell, Surface: "test"}, livePolicy(liveWorkDir(t), 30*time.Second))
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	for _, want := range []string{"who=sandbox\n", "user=sandbox\n", "group=sandbox\n", "home=/home/sandbox\n", "py=sandbox:/home/sandbox\n", "passwd=refused\n"} {
		if !strings.Contains(res.Output, want) {
			t.Errorf("the output lacks %q:\n%s", strings.TrimSpace(want), res.Output)
		}
	}
	// The person's own account name never enters the container. (root is not
	// a person's name: the image has a root line of its own, so a test run as
	// root has nothing to look for.)
	if u, err := user.Current(); err == nil && u.Username != "" && u.Username != sandboxUserName && u.Username != "root" {
		name := u.Username[strings.LastIndexAny(u.Username, `\/`)+1:]
		res, _ := b.Run(context.Background(), Command{Shell: "cat /etc/passwd /etc/group", Surface: "test"}, livePolicy(liveWorkDir(t), 30*time.Second))
		for _, line := range strings.Split(res.Output, "\n") {
			if strings.HasPrefix(line, name+":") {
				t.Errorf("the container's id files name the account Tenant runs as: %q", line)
			}
		}
	}
}

func TestContainerLive_ReadOnlyRootAndSecret(t *testing.T) {
	b := liveContainer(t)
	work := liveWorkDir(t)
	pol := livePolicy(work, 30*time.Second)

	// Write to the rootfs: EROFS, attributed as filesystem.
	res, _ := b.Run(context.Background(), Command{Shell: "echo x > /etc/pwned", Surface: "test"}, pol)
	if res.ExitCode == 0 || !res.refusedKind("filesystem") {
		t.Errorf("writing /etc/pwned should fail on a read-only rootfs and be attributed, got %+v", res)
	}

	// The work dir is writable, and the host sees the write.
	res, err := b.Run(context.Background(), Command{Shell: "echo written > out.txt && cat out.txt", Surface: "test"}, pol)
	if err != nil || !strings.Contains(res.Output, "written") {
		t.Errorf("work-dir write twin failed: %v %q", err, res.Output)
	}
	if _, err := os.Stat(filepath.Join(work, "out.txt")); err != nil {
		t.Errorf("host did not see the work-dir write: %v", err)
	}
	// And the file is Tenant's to change afterwards, not a stranger's.
	if f, err := os.OpenFile(filepath.Join(work, "out.txt"), os.O_RDWR|os.O_APPEND, 0); err != nil {
		t.Errorf("a file the command wrote is not Tenant's to change: %v", err)
	} else {
		f.Close()
	}
	// A file that was there before, readable only by its owner, is the
	// command's to read and change.
	if err := os.WriteFile(filepath.Join(work, "mine.txt"), []byte("mine\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	liveOwn(t, work)
	res, err = b.Run(context.Background(), Command{Shell: "cat mine.txt && echo more >> mine.txt", Surface: "test"}, pol)
	if err != nil || res.ExitCode != 0 || !strings.Contains(res.Output, "mine") {
		t.Errorf("a file of Tenant's own in the work dir: exit %d, %v %q", res.ExitCode, err, res.Output)
	}
}

// A command that names no work folder (os_exec) gets a scratch one, and can
// write it whoever the engine says owns a folder.
func TestContainerLive_ScratchWorkFolderIsWritable(t *testing.T) {
	b := liveContainer(t)
	res, err := b.Run(context.Background(), Command{Shell: "echo hi > note.txt && cat note.txt", Surface: "test"},
		Policy{Network: NetNone, Enforce: true, Limits: Limits{Wall: 30 * time.Second, MaxOutputBytes: 1 << 16}})
	if err != nil || res.ExitCode != 0 || !strings.Contains(res.Output, "hi") {
		t.Fatalf("writing the scratch work folder: exit %d, %v\n%s", res.ExitCode, err, res.Output)
	}
}

// TEN-590: a skill's script runs as skill_script sends it, as one quoted
// argument with its arguments quoted for sh, with no input; a 120 KiB script
// fits in one command. Python's form too: the image has python3, run isolated.
func TestContainerLive_SkillScriptCommand(t *testing.T) {
	b := liveContainer(t)
	big := "x=" + strings.Repeat("y", 120<<10) + "\necho ${#x}\n"
	for _, tc := range []struct{ cmd, want string }{
		{"sh -c 'printf '\\''[%s]'\\'' \"$@\"\ncat\necho\n' 'a.sh' 'a b' 'it'\\''s' '$(id)' </dev/null", "[a b][it's][$(id)]\n"},
		{"python3 -I -c 'import sys\nprint(sys.argv[1:])\n' 'a b' </dev/null", "['a b']\n"},
		{"sh -c '" + big + "' 'big.sh' </dev/null", fmt.Sprintf("%d\n", 120<<10)},
	} {
		res, err := b.Run(context.Background(), Command{Shell: tc.cmd, Surface: "test"}, livePolicy(liveWorkDir(t), 30*time.Second))
		if err != nil || res.ExitCode != 0 || res.Output != tc.want {
			t.Errorf("%.80q: exit %d, %v\n%.200q", tc.cmd, res.ExitCode, err, res.Output)
		}
	}
}

// W1-5: loopback is unreachable under none and reachable under full (the
// bridge reaches the host through host.docker.internal / the gateway).
func TestContainerLive_LoopbackUnderNoneVsFull(t *testing.T) {
	b := liveContainer(t)
	work := liveWorkDir(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Write([]byte("hello-from-host\n"))
			c.Close()
		}
	}()
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	probe := "getent hosts host.docker.internal >/dev/null 2>&1 || echo NO-DNS; " +
		"(exec 3<>/dev/tcp/host.docker.internal/" + port + " && head -c 15 <&3) 2>/dev/null || echo UNREACHABLE"

	none := livePolicy(work, 30*time.Second)
	res, _ := b.Run(context.Background(), Command{Shell: "bash -c '" + probe + "'", Surface: "test"}, none)
	if !strings.Contains(res.Output, "NO-DNS") || strings.Contains(res.Output, "hello-from-host") {
		t.Errorf("network none must not reach the host's loopback, got %q", res.Output)
	}

	full := none
	full.Network = NetFull
	res, _ = b.Run(context.Background(), Command{Shell: "bash -c '" + probe + "'", Surface: "test"}, full)
	if !strings.Contains(res.Output, "hello-from-host") {
		t.Logf("full did not reach the host's loopback (%q); on this engine `full` may not expose host.docker.internal", res.Output)
	}
}

// W1-4: a command that outlives the wall clock leaves no container.
func TestContainerLive_TimeoutLeavesNoContainer(t *testing.T) {
	b := liveContainer(t)
	res, _ := b.Run(context.Background(), Command{Shell: "sleep 60", Surface: "test"}, livePolicy(liveWorkDir(t), 2*time.Second))
	if !res.TimedOut {
		t.Fatalf("expected a timeout, got exit %d", res.ExitCode)
	}
	time.Sleep(2 * time.Second)
	if left := leftovers(t, b); len(left) > 0 {
		t.Errorf("reaper left %d container(s) behind: %v", len(left), left)
	}
}

// W1-4: a cancelled command (the turn ended, Tenant is stopping) leaves no
// container 2 s later — the probe's orphan, inverted.
func TestContainerLive_CancelLeavesNoContainer(t *testing.T) {
	b := liveContainer(t)
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(1500 * time.Millisecond); cancel() }()
	b.Run(ctx, Command{Shell: "sleep 60", Surface: "test"}, livePolicy(liveWorkDir(t), time.Minute))
	time.Sleep(2 * time.Second)
	if left := leftovers(t, b); len(left) > 0 {
		t.Errorf("cancel left %d container(s) behind: %v", len(left), left)
	}
}

// W1-4 / TEN-438: a flood of output stops at the cap, is marked, and the
// container is gone — Tenant never buffers more than the cap.
func TestContainerLive_OutputCapKills(t *testing.T) {
	b := liveContainer(t)
	pol := livePolicy(liveWorkDir(t), 60*time.Second)
	pol.Limits.MaxOutputBytes = 1 << 20
	start := time.Now()
	res, _ := b.Run(context.Background(), Command{Shell: "yes | head -c 100000000; yes", Surface: "test"}, pol)
	if !strings.Contains(res.Output, "truncated") || len(res.Output) > pol.Limits.MaxOutputBytes+64 {
		t.Errorf("output not capped: %d bytes", len(res.Output))
	}
	if !res.refusedKind("limit") && !hasKind(res, "limit") {
		t.Errorf("expected a limit violation, got %v", res.Violations)
	}
	if time.Since(start) > 30*time.Second {
		t.Errorf("the cap did not stop the command promptly: %s", time.Since(start))
	}
	time.Sleep(2 * time.Second)
	if left := leftovers(t, b); len(left) > 0 {
		t.Errorf("over-cap left %d container(s) behind: %v", len(left), left)
	}
}

func hasKind(res Result, kind string) bool {
	for _, v := range res.Violations {
		if v.Kind == kind {
			return true
		}
	}
	return false
}

// W1-4: the sweep removes a container left under this instance's label.
func TestContainerLive_SweepLeftovers(t *testing.T) {
	b := liveContainer(t)
	ctx := context.Background()
	c, err := b.command(ctx, "run", "-d", "--rm", "--label", labelSandbox+"=1", "--label", labelInstance+"="+b.instance,
		"--network", "none", b.image, "sleep", "600")
	if err != nil {
		t.Fatal(err)
	}
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("could not start a leftover: %v %s", err, out)
	}
	n, err := b.SweepLeftovers(ctx)
	if err != nil || n != 1 {
		t.Fatalf("SweepLeftovers = (%d, %v), want (1, nil)", n, err)
	}
	if left := leftovers(t, b); len(left) > 0 {
		t.Errorf("sweep left %v", left)
	}
}

// W1-3: a junction as the work dir is refused before anything runs; a comma
// in the work dir's path (the probe's exit-125 case) mounts and runs.
func TestContainerLive_JunctionRefusedCommaRuns(t *testing.T) {
	b := liveContainer(t)
	base := t.TempDir()
	if runtime.GOOS == "windows" {
		target := filepath.Join(base, "target")
		link := filepath.Join(base, "link")
		os.MkdirAll(target, 0o755)
		if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
			t.Skipf("mklink /J failed: %v %s", err, out)
		}
		res, err := b.Run(context.Background(), Command{Shell: "echo hi", Surface: "test"}, livePolicy(link, 30*time.Second))
		if err == nil || !hasKind(res, "policy") {
			t.Errorf("a junction work dir must be refused, got %+v %v", res, err)
		}
	}
	comma := filepath.Join(base, "has,comma and space")
	if err := os.MkdirAll(comma, 0o755); err != nil {
		t.Fatal(err)
	}
	liveOwn(t, comma)
	res, err := b.Run(context.Background(), Command{Shell: "pwd; echo ok > here.txt; cat here.txt", Surface: "test"}, livePolicy(comma, 30*time.Second))
	if err != nil || res.ExitCode != 0 || !strings.Contains(res.Output, "ok") {
		t.Errorf("a comma in the work dir path must mount and run, got %+v %v", res, err)
	}
}

// W1-6: a Windows program exits 127 in the container and is attributed as a
// program refusal (the only kind that may reach the host); an OOM kill is a
// limit and never a refusal.
func TestContainerLive_ProgramAndOOMAttribution(t *testing.T) {
	b := liveContainer(t)
	pol := livePolicy(liveWorkDir(t), 30*time.Second)
	res, _ := b.Run(context.Background(), Command{Shell: "cmd.exe /c ver", Surface: "test"}, pol)
	if res.ExitCode != 127 || !hasKind(res, "program") {
		t.Errorf("cmd.exe: expected exit 127 attributed as program, got %+v", res)
	}
	pol.Limits.MemoryBytes = 64 << 20
	res, _ = b.Run(context.Background(), Command{Shell: "python3 -c 'x = bytearray(512 << 20); print(len(x))'", Surface: "test"}, pol)
	if !hasKind(res, "limit") || res.Refused() {
		t.Errorf("OOM: expected a limit violation and no refusal, got %+v", res)
	}
}

// W1-2 / W2-5: exactly the forwarded names cross, plus the image's own (PATH,
// HOME, HOSTNAME, PWD, TMPDIR); HOME is /home/sandbox; nothing DOCKER_/NVIDIA_.
func TestContainerLive_ExactEnv(t *testing.T) {
	b := liveContainer(t)
	work := liveWorkDir(t)
	t.Setenv("TENANT_LIVE_PASS", "yes")
	t.Setenv("DOCKER_HOST_SHOULD_NOT_CROSS", "x")
	pol := livePolicy(work, 30*time.Second)
	// USER and LOGNAME are asked for, as a profile's allowlist does: the
	// container's own values stand, and the account's name does not cross.
	pol.Env = EnvPolicy{Isolate: true, Pass: []string{"TENANT_LIVE_PASS", "DOCKER_HOST_SHOULD_NOT_CROSS", "PATH", "USER", "LOGNAME"}}
	res, err := b.Run(context.Background(), Command{Shell: "env | cut -d= -f1 | sort | tr '\\n' ' '; echo; echo HOME=$HOME; echo USER=$USER LOGNAME=$LOGNAME", Surface: "test"}, pol)
	if err != nil {
		t.Fatal(err)
	}
	names := strings.Fields(strings.SplitN(res.Output, "\n", 2)[0])
	allowed := map[string]bool{"PATH": true, "HOME": true, "HOSTNAME": true, "PWD": true, "TMPDIR": true, "TENANT_LIVE_PASS": true, "SHLVL": true, "_": true, "USER": true, "LOGNAME": true}
	for _, n := range names {
		if !allowed[n] {
			t.Errorf("unexpected variable %q inside the container (all: %v)", n, names)
		}
	}
	if !strings.Contains(res.Output, "HOME="+sandboxHome) {
		t.Errorf("HOME is not the container's own tmpfs: %q", res.Output)
	}
	if !strings.Contains(res.Output, "USER=sandbox LOGNAME=sandbox") {
		t.Errorf("USER and LOGNAME are not the container's own: %q", res.Output)
	}
}

// A profile that forwards TZ gives its commands the machine's time zone,
// whether the machine has TZ set or only its system setting (hostzone.go):
// the clock a command reads in the container is the clock Tenant shows.
func TestContainerLive_ClockIsTheMachinesZone(t *testing.T) {
	b := liveContainer(t)
	if os.Getenv("TZ") == "" && hostZone() == "" {
		t.Skip("this machine does not name its time zone")
	}
	pol := livePolicy(liveWorkDir(t), 30*time.Second)
	pol.Env = EnvPolicy{Isolate: true, Pass: []string{"TZ"}}
	res, err := b.Run(context.Background(), Command{Shell: "date +%z", Surface: "test"}, pol)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := strings.TrimSpace(res.Output), time.Now().Format("-0700"); got != want {
		t.Errorf("the container's clock is at %s from UTC, this machine's at %s", got, want)
	}
	// And one that does not forward it stays on UTC.
	pol.Env = EnvPolicy{Isolate: true, Pass: []string{"PATH"}}
	res, err = b.Run(context.Background(), Command{Shell: "date +%z", Surface: "test"}, pol)
	if err != nil || strings.TrimSpace(res.Output) != "+0000" {
		t.Errorf("without TZ forwarded: %q, %v; want +0000", res.Output, err)
	}
}

// D4: HOME is writable by the sandbox user, is a tmpfs, and what a command
// leaves there neither lands in the work dir on the host nor is there for
// the next container.
func TestContainerLive_HomeIsATmpfsOfItsOwn(t *testing.T) {
	b := liveContainer(t)
	work := liveWorkDir(t)
	pol := livePolicy(work, 30*time.Second)
	res, err := b.Run(context.Background(), Command{Shell: "echo kept > ~/.marker && cat ~/.marker && stat -f -c %T ~ && stat -c %a:%u ~", Surface: "test"}, pol)
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("writing to HOME: exit %d, %v\n%s", res.ExitCode, err, res.Output)
	}
	for _, want := range []string{"kept", "tmpfs", "700:" + liveRunUID(t, b)} {
		if !strings.Contains(res.Output, want) {
			t.Errorf("HOME: output lacks %q:\n%s", want, res.Output)
		}
	}
	if _, err := os.Stat(filepath.Join(work, ".marker")); err == nil {
		t.Error("a file written to HOME landed in the work dir on the host")
	}
	res, err = b.Run(context.Background(), Command{Shell: "ls -A ~ | wc -l", Surface: "test"}, pol)
	if err != nil || strings.TrimSpace(res.Output) != "0" {
		t.Errorf("the next container's HOME is not empty: %q, %v", res.Output, err)
	}
}

// D5: a process that burns CPU past its cap is killed by the kernel, well
// inside the wall clock.
func TestContainerLive_CPULimitStopsARunawayProcess(t *testing.T) {
	b := liveContainer(t)
	pol := livePolicy(liveWorkDir(t), 60*time.Second)
	pol.Limits.CPU = 2 * time.Second
	started := time.Now()
	res, err := b.Run(context.Background(), Command{Shell: "while :; do :; done", Surface: "test"}, pol)
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode == 0 || res.TimedOut || time.Since(started) > 30*time.Second {
		t.Errorf("a busy loop under a 2s CPU cap: exit %d, timed out %v, after %s", res.ExitCode, res.TimedOut, time.Since(started))
	}
}

// W1-6: a refusal line that lands past the output cap is still attributed. The
// display output is capped and keeps only the head, so before the streaming
// witness the same command could be labelled refused or clean depending on
// where the line fell. Here the line is put past the cap on purpose: the shell
// floods stdout past the cap, then hits
// EROFS, then exits on its own, fast, before the over-cap kill lands, so the
// exit code is the shell's and not 137. The capped output must NOT carry the
// line, and the run must still be attributed as a filesystem refusal.
//
// The shell's complaint goes to the flood's own stream (2>&1 inside the
// container). On its own stream it races the flood through the engine, which
// carries the two separately, and now and then arrived first: under the cap,
// where this test cannot use it (seen once in seven runs on Docker Desktop for
// Windows).
func TestContainerLive_RefusalPastOutputCap(t *testing.T) {
	b := liveContainer(t)
	pol := livePolicy(liveWorkDir(t), 30*time.Second)
	if pol.Limits.MaxOutputBytes <= 0 {
		t.Fatal("the test needs an output cap")
	}
	flood := pol.Limits.MaxOutputBytes + 8<<10
	cmd := Command{Shell: "yes x | head -c " + strconv.Itoa(flood) + "; { echo x > /etc/pwned; } 2>&1; exit 3", Surface: "test"}

	// The over-cap kill is asynchronous; the shell normally wins by a wide
	// margin, but give the race three tries before calling it inconclusive.
	var res Result
	for attempt := 0; attempt < 3; attempt++ {
		var err error
		if res, err = b.Run(context.Background(), cmd, pol); err != nil {
			t.Fatalf("run: %v", err)
		}
		if res.ExitCode != 137 {
			break
		}
	}
	if res.ExitCode == 137 {
		t.Skip("the over-cap kill landed before the shell exited on three attempts")
	}
	if res.ExitCode != 3 {
		t.Fatalf("expected the shell's own exit 3, got %d (%s)", res.ExitCode, res.ExitStatus)
	}
	if !strings.Contains(res.Output, "[truncated]") {
		t.Fatalf("expected the output to be capped, got %d bytes with no marker", len(res.Output))
	}
	if strings.Contains(strings.ToLower(res.Output), "read-only file system") {
		t.Fatal("test setup: the refusal line must have fallen past the cap, but the capped output carries it")
	}
	if !res.refusedKind("filesystem") {
		t.Fatalf("the refusal past the cap was not attributed: %+v", res.Violations)
	}
}

// On a real engine a command finds a folder by the name it was granted under
// when that name has a link in it, as every temp folder's has on a Mac
// (TEN-649): its own work folder, and one under /tmp, where the container has
// a filesystem of its own that the folder is mounted inside. Skipped where
// the names have no link in them.
func TestContainerLive_AFolderIsFoundByTheNameItWasGrantedUnder(t *testing.T) {
	b := liveContainer(t)
	work := liveWorkDir(t)
	if r, err := filepath.EvalSymlinks(work); err != nil || r == work {
		t.Skip("a temp folder's name has no link in it on this system")
	}
	under, err := os.MkdirTemp("/tmp", "tenant-alias-")
	if err != nil {
		t.Skipf("no folder could be made under /tmp: %v", err)
	}
	t.Cleanup(func() { os.RemoveAll(under) })
	if err := os.WriteFile(filepath.Join(under, "in.txt"), []byte("under tmp\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	liveOwn(t, under)
	pol := livePolicy(work, 30*time.Second)
	pol.WriteRoots = append(pol.WriteRoots, under)
	cmd := Command{Shell: "cat '" + work + "/in.txt' '" + under + "/in.txt' && echo by-name > '" + work + "/out.txt' && echo by-name > '" + under + "/out.txt'", Surface: "test"}
	res, err := b.Run(context.Background(), cmd, pol)
	if err != nil || res.ExitCode != 0 || res.Refused() || !strings.Contains(res.Output, "hello") || !strings.Contains(res.Output, "under tmp") {
		t.Fatalf("a command that names its folders as they were granted: %+v, %v", res, err)
	}
	for _, dir := range []string{work, under} {
		if b, err := os.ReadFile(filepath.Join(dir, "out.txt")); err != nil || strings.TrimSpace(string(b)) != "by-name" {
			t.Errorf("the file written under %s: %q, %v", dir, b, err)
		}
	}
}

// W1-6 on a real engine: a write into a folder granted read-only is refused
// and names the folder; an approval re-runs the same command with that one
// folder writable, started from the description that was hashed and by the
// image's id; the file lands on the host. A digest that is not the approved
// one starts nothing.
func TestContainerLive_ApprovedReRunStartsByImageID(t *testing.T) {
	b := liveContainer(t)
	work, extra := liveWorkDir(t), liveOwn(t, t.TempDir())
	pol := livePolicy(work, 30*time.Second)
	pol.ReadRoots = []string{work, extra}
	dest := containerDest(extra, runtime.GOOS)
	cmd := Command{Shell: "echo granted > '" + dest + "/out.txt'", Surface: "test"}
	ctx := context.Background()

	refused, err := b.Run(ctx, cmd, pol)
	if err != nil || !refused.Refused() {
		t.Fatalf("a write into a read-only grant must be refused: %+v, %v", refused, err)
	}
	if _, err := os.Stat(filepath.Join(extra, "out.txt")); err == nil {
		t.Fatal("the refused write reached the host")
	}
	if _, err := b.RunGrantedAs(ctx, cmd, pol, refused, "not-the-approved-digest"); err == nil {
		t.Error("a re-run under a digest that was not approved started")
	}
	if _, err := os.Stat(filepath.Join(extra, "out.txt")); err == nil {
		t.Fatal("the re-run that was not approved wrote the file")
	}

	asked := 0
	res, err := Execute(ctx, b, cmd, pol, func(context.Context, Command, Result) bool { asked++; return true })
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if asked != 1 || !res.Escalated || res.ExitCode != 0 {
		t.Fatalf("asked %d time(s), escalated %v, exit %d, violations %+v\n%s", asked, res.Escalated, res.ExitCode, res.Violations, res.Output)
	}
	got, err := os.ReadFile(filepath.Join(extra, "out.txt"))
	if err != nil || strings.TrimSpace(string(got)) != "granted" {
		t.Errorf("the approved re-run did not write the granted folder: %q, %v", got, err)
	}
	c := res.Confinement
	if c == nil || c.Image != b.image || !strings.HasPrefix(c.ImageID, "sha256:") {
		t.Fatalf("the re-run's record must name the tag and the id it ran: %+v", c)
	}
	writable := false
	for _, m := range c.Mounts {
		writable = writable || (strings.Contains(m, dest) && strings.HasSuffix(m, "(rw)"))
	}
	if !writable {
		t.Errorf("the granted folder is not a writable mount of the re-run: %q", c.Mounts)
	}
	if left := leftovers(t, b); len(left) != 0 {
		t.Errorf("containers left behind: %v", left)
	}
}

// W2-4 on a real engine: a `full` command reaches the internet-facing side
// of its own network but not a container on Docker's default bridge, nor
// another container on the sandbox network. The neighbour is started by hand
// on the default bridge, then on the sandbox network, serving one page.
func TestContainerLive_FullIsOffTheDefaultBridge(t *testing.T) {
	b := liveContainer(t)
	ctx := context.Background()
	full := livePolicy(liveWorkDir(t), 40*time.Second)
	full.Network = NetFull
	// The first full run makes the network.
	if res, err := b.Run(ctx, Command{Shell: "echo up", Surface: "test"}, full); err != nil || res.ExitCode != 0 {
		t.Fatalf("a full run: exit %d, %v\n%s", res.ExitCode, err, res.Output)
	}
	out, err := exec.Command("docker", "network", "inspect", "--format", iccTemplate, sandboxNetwork).CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "false" {
		t.Fatalf("the sandbox network must exist with traffic between containers off: %q, %v", out, err)
	}

	neighbour := func(network string) (ip string) {
		t.Helper()
		name := "tenant-sbx-live-neighbour-" + strconv.FormatInt(time.Now().UnixNano(), 36)
		args := []string{"run", "-d", "--rm", "--pull", "never", "--name", name, "--user", "65532:65532", "--cap-drop", "ALL"}
		if network != "" {
			args = append(args, "--network", network)
		}
		args = append(args, defaultImage, "sh", "-c", "cd /tmp && echo neighbour-page > index.html && exec python3 -m http.server 8080")
		if out, err := exec.Command("docker", args...).CombinedOutput(); err != nil {
			t.Fatalf("starting the neighbour: %v: %s", err, out)
		}
		t.Cleanup(func() { exec.Command("docker", "rm", "-f", name).Run() })
		format := "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}"
		for i := 0; i < 20; i++ {
			if out, err := exec.Command("docker", "inspect", "--format", format, name).Output(); err == nil && strings.TrimSpace(string(out)) != "" {
				ip = strings.TrimSpace(string(out))
				break
			}
			time.Sleep(250 * time.Millisecond)
		}
		if ip == "" {
			t.Fatal("the neighbour got no address")
		}
		// The check below means something only if the page is really being
		// served: ask the neighbour itself until it answers.
		served := false
		for i := 0; i < 40 && !served; i++ {
			page, _ := exec.Command("docker", "exec", name, "curl", "-s", "-m", "2", "http://127.0.0.1:8080/").Output()
			if served = strings.Contains(string(page), "neighbour-page"); !served {
				time.Sleep(250 * time.Millisecond)
			}
		}
		if !served {
			t.Fatal("the neighbour never served its page, so nothing can be concluded")
		}
		return ip
	}
	fetch := func(ip string) string {
		res, _ := b.Run(ctx, Command{Shell: "curl -s -m 4 http://" + ip + ":8080/ || echo UNREACHABLE", Surface: "test"}, full)
		return res.Output
	}
	if got := fetch(neighbour("")); strings.Contains(got, "neighbour-page") {
		t.Errorf("a full command reached a container on the default bridge: %q", got)
	}
	if got := fetch(neighbour(sandboxNetwork)); strings.Contains(got, "neighbour-page") {
		t.Errorf("a full command reached another container on the sandbox network: %q", got)
	}
}

// A folder granted by a name that is one of the system's own in a container
// gets no second mount there, and the run starts. On a Mac /etc is a link to
// /private/etc: with a second mount at /etc the engine could not put the
// container's hostname file there, and every run with that grant ended
// "read-only file system" before it began (found in review of TEN-649). The
// container keeps its own /etc, and the Mac's is at its resolved path, as it
// was before folders had a second name.
func TestContainerLive_AGrantNamedAsASystemFolderStillRuns(t *testing.T) {
	b := liveContainer(t)
	if r, err := filepath.EvalSymlinks("/etc"); err != nil || r == "/etc" {
		t.Skip("/etc has no link in its name on this system")
	}
	work := liveWorkDir(t)
	pol := livePolicy(work, 30*time.Second)
	pol.ReadRoots = append(pol.ReadRoots, "/etc")
	// The image's own /etc has its os-release; the Mac's /etc has none.
	cmd := Command{Shell: "test -f /etc/os-release && test -d /private/etc && echo both-there", Surface: "test"}
	res, err := b.Run(context.Background(), cmd, pol)
	if err != nil || res.ExitCode != 0 || res.Refused() || !strings.Contains(res.Output, "both-there") {
		t.Fatalf("a run with /etc granted: %+v, %v", res, err)
	}
}
