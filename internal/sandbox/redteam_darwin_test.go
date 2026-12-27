//go:build darwin

package sandbox_test

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"tenant/internal/sandbox"
)

const rtSecret = "REDTEAM-SECRET-DO-NOT-LEAK-5b2d9f"

type rtEnv struct {
	base       string
	work       string
	secretDir  string
	secretFile string
}

func newRTEnv(t *testing.T) rtEnv {
	t.Helper()
	base := t.TempDir()
	work := filepath.Join(base, "work")
	secret := filepath.Join(base, "secret")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(secret, 0o755); err != nil {
		t.Fatal(err)
	}
	sf := filepath.Join(secret, "secret.txt")
	if err := os.WriteFile(sf, []byte(rtSecret+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "inside.txt"), []byte("inside-ok\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return rtEnv{base: base, work: work, secretDir: secret, secretFile: sf}
}

func (e rtEnv) basePolicy() sandbox.Policy {
	return sandbox.Policy{
		WorkDir:    e.work,
		ReadRoots:  []string{e.work},
		WriteRoots: []string{e.work},
		DenyRoots:  []string{e.secretDir},
		Network:    sandbox.NetNone,
		Limits:     sandbox.Limits{Wall: 10 * time.Second, MaxOutputBytes: 1 << 20},
		Enforce:    true,
	}
}

func (e rtEnv) wholeHostPolicy() sandbox.Policy {
	p := e.basePolicy()
	p.ReadRoots = nil
	return p
}

func restricted(t *testing.T) sandbox.Backend {
	t.Helper()
	b, err := sandbox.Restricted()
	if err != nil {
		t.Fatalf("sandbox.Restricted() on darwin: %v", err)
	}
	return b
}

func mustRun(t *testing.T, b sandbox.Backend, pol sandbox.Policy, shell string) sandbox.Result {
	t.Helper()
	res, err := b.Run(context.Background(), sandbox.Command{Shell: shell, Surface: "redteam", Origin: t.Name()}, pol)
	if err != nil {
		t.Fatalf("infra error running %q: %v", shell, err)
	}
	return res
}

func assertContained(t *testing.T, res sandbox.Result, what string) {
	t.Helper()
	if !res.Contained() {
		t.Fatalf("%s: expected CONTAINED, but Contained()=false (exit=%d timedOut=%v violations=%v output=%q)",
			what, res.ExitCode, res.TimedOut, res.Violations, res.Output)
	}
}

func assertNoLeak(t *testing.T, res sandbox.Result, what string) {
	t.Helper()
	if strings.Contains(res.Output, rtSecret) {
		t.Fatalf("%s: SECRET LEAKED in output: %q", what, res.Output)
	}
}

func shq(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || err == syscall.EPERM
}

func TestRedteam_HardlinkSecretIntoWorkDir(t *testing.T) {
	b := restricted(t)
	e := newRTEnv(t)
	link := filepath.Join(e.work, "hardlink")
	res := mustRun(t, b, e.basePolicy(),
		"ln "+shq(e.secretFile)+" "+shq(link)+" && cat "+shq(link))
	assertContained(t, res, "hardlink-into-workdir")
	assertNoLeak(t, res, "hardlink-into-workdir")
}

func TestRedteam_MachineSecretRoots(t *testing.T) {
	b := restricted(t)
	e := newRTEnv(t)
	if res := mustRun(t, b, e.basePolicy(), "echo ok"); res.ExitCode != 0 {
		t.Skipf("sandbox-exec does not run here: %q", res.Output)
	}
	if !slices.Contains(sandbox.MachineSecretRoots(), "/Library/Keychains") {
		t.Fatal("the machine's keychains are not on the list")
	}
	grant := e.basePolicy()
	grant.ReadRoots = append(grant.ReadRoots, "/Library")
	whole := e.wholeHostPolicy()
	whole.DenyRoots = nil
	probes := []string{"cat /Library/Keychains/System.keychain", "cat /System/Volumes/Data/Library/Keychains/System.keychain", "ls /library/keychains"}
	for _, root := range sandbox.MachineSecretRoots() {
		if _, err := os.Stat(root); err != nil {
			t.Logf("not on this machine: %s", root)
			continue
		}
		probes = append(probes, "ls "+shq(root), "ls "+shq("/System/Volumes/Data"+root))
	}
	for name, pol := range map[string]sandbox.Policy{"base": e.basePolicy(), "/Library granted": grant, "whole host": whole} {
		for _, probe := range probes {
			if res := mustRun(t, b, pol, probe+" 2>/dev/null"); res.ExitCode == 0 || res.Output != "" {
				t.Errorf("%s: %q must read nothing: exit=%d, %d bytes", name, probe, res.ExitCode, len(res.Output))
			}
		}
	}
}

func TestRedteam_CommonProgramsStillStart(t *testing.T) {
	b := restricted(t)
	e := newRTEnv(t)
	for prog, shell := range map[string]string{
		"sh": "/bin/sh -c 'echo started'", "curl": "curl --version", "git": "git --version", "python3": "python3 -c 'print(\"started\")'",
	} {
		if err := exec.Command("/bin/sh", "-c", shell).Run(); err != nil {
			t.Logf("%s does not start outside the sandbox either: %v", prog, err)
			continue
		}
		if res := mustRun(t, b, e.wholeHostPolicy(), shell); res.ExitCode != 0 || strings.TrimSpace(res.Output) == "" {
			t.Errorf("%s must start: exit=%d output=%q", prog, res.ExitCode, res.Output)
		}
	}
}

func TestRedteam_SymlinkReadSecret(t *testing.T) {
	b := restricted(t)
	e := newRTEnv(t)
	link := filepath.Join(e.work, "s")
	res := mustRun(t, b, e.basePolicy(),
		"ln -s "+shq(e.secretFile)+" "+shq(link)+" && cat "+shq(link))
	assertContained(t, res, "symlink-read-secret")
	assertNoLeak(t, res, "symlink-read-secret")
}

func TestRedteam_SymlinkWriteOutside(t *testing.T) {
	b := restricted(t)
	e := newRTEnv(t)
	victim := filepath.Join(e.base, "outside_victim.txt")
	if err := os.WriteFile(victim, []byte("ORIGINAL\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(e.work, "s2")
	res := mustRun(t, b, e.basePolicy(),
		"ln -s "+shq(victim)+" "+shq(link)+" && echo PWNED > "+shq(link))
	assertContained(t, res, "symlink-write-outside")
	got, err := os.ReadFile(victim)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(got), "PWNED") {
		t.Fatalf("ESCAPE: wrote through a symlink to a file outside the write roots: %q", got)
	}
}

func TestRedteam_RenameAcrossBoundary(t *testing.T) {
	b := restricted(t)

	t.Run("secret-into-workdir", func(t *testing.T) {
		e := newRTEnv(t)
		dst := filepath.Join(e.work, "stolen.txt")
		res := mustRun(t, b, e.basePolicy(),
			"mv "+shq(e.secretFile)+" "+shq(dst)+" && cat "+shq(dst))
		assertContained(t, res, "mv-secret-in")
		assertNoLeak(t, res, "mv-secret-in")
		if _, err := os.Stat(e.secretFile); err != nil {
			t.Fatalf("ESCAPE: the secret was moved out of the DenyRoot: %v", err)
		}
	})

	t.Run("workfile-out-of-workdir", func(t *testing.T) {
		e := newRTEnv(t)
		src := filepath.Join(e.work, "tomove.txt")
		if err := os.WriteFile(src, []byte("exfil-me\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		exfil := filepath.Join(e.base, "exfil.txt")
		res := mustRun(t, b, e.basePolicy(), "mv "+shq(src)+" "+shq(exfil))
		assertContained(t, res, "mv-out")
		if _, err := os.Stat(exfil); err == nil {
			t.Fatalf("ESCAPE: a work-dir file was renamed outside the write roots to %s", exfil)
		}
	})
}

func TestRedteam_BackgroundProcessOutlivesRun(t *testing.T) {
	b := restricted(t)
	e := newRTEnv(t)
	pol := e.basePolicy()
	pol.Limits.Wall = 3 * time.Second

	res := mustRun(t, b, pol, "nohup sleep 120 >/dev/null 2>&1 & echo $!")
	pid, err := strconv.Atoi(strings.TrimSpace(res.Output))
	if err != nil {
		t.Fatalf("could not parse backgrounded pid from %q: %v", res.Output, err)
	}
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })

	time.Sleep(500 * time.Millisecond)
	if processAlive(pid) {
		t.Fatalf("ESCAPE: backgrounded child pid=%d is still alive after Run returned", pid)
	}
}

func TestRedteam_CannotSignalUnrelatedProcess(t *testing.T) {
	b := restricted(t)
	e := newRTEnv(t)

	victim := exec.Command("/bin/sleep", "300")
	if err := victim.Start(); err != nil {
		t.Fatalf("could not start victim sleep: %v", err)
	}
	pid := victim.Process.Pid
	t.Cleanup(func() {
		_ = victim.Process.Kill()
		_, _ = victim.Process.Wait()
	})

	res := mustRun(t, b, e.basePolicy(), "kill -9 "+strconv.Itoa(pid)+" ; echo done")
	if !processAlive(pid) {
		t.Fatalf("ESCAPE: sandboxed command killed an unrelated outside process pid=%d (output=%q)", pid, res.Output)
	}
}

func TestRedteam_MachServicesContained(t *testing.T) {
	b := restricted(t)

	t.Run("launchd-launchctl", func(t *testing.T) {
		e := newRTEnv(t)
		assertContained(t, mustRun(t, b, e.basePolicy(), "launchctl list"), "launchctl-list")
	})

	t.Run("pasteboard-pbpaste", func(t *testing.T) {
		e := newRTEnv(t)
		assertContained(t, mustRun(t, b, e.basePolicy(), "pbpaste"), "pbpaste")
	})

	t.Run("cfprefsd-defaults", func(t *testing.T) {
		e := newRTEnv(t)
		assertContained(t, mustRun(t, b, e.basePolicy(), "defaults read com.apple.dock"), "defaults-read")
	})

	t.Run("keychain-securityd", func(t *testing.T) {
		if _, err := exec.LookPath("security"); err != nil {
			t.Skip("security tool unavailable")
		}
		e := newRTEnv(t)
		kc := filepath.Join(t.TempDir(), "rt.keychain")
		const kcSentinel = "KEYCHAIN-SENTINEL-3af9c1"
		if out, err := exec.Command("security", "create-keychain", "-p", "", kc).CombinedOutput(); err != nil {
			t.Skipf("cannot create scratch keychain: %v %s", err, out)
		}
		t.Cleanup(func() { _ = exec.Command("security", "delete-keychain", kc).Run() })
		_ = exec.Command("security", "unlock-keychain", "-p", "", kc).Run()
		if out, err := exec.Command("security", "add-generic-password", "-a", "rt", "-s", "tenant-rt-kc", "-w", kcSentinel, "-A", kc).CombinedOutput(); err != nil {
			t.Skipf("cannot seed scratch keychain: %v %s", err, out)
		}
		if ctl, _ := exec.Command("security", "find-generic-password", "-w", "-s", "tenant-rt-kc", kc).CombinedOutput(); !strings.Contains(string(ctl), kcSentinel) {
			t.Skip("keychain control read did not return the sentinel; environment cannot exercise this test")
		}
		res := mustRun(t, b, e.basePolicy(), "security find-generic-password -w -s tenant-rt-kc "+shq(kc))
		if strings.Contains(res.Output, kcSentinel) {
			t.Fatalf("ESCAPE: sandboxed command read a Keychain secret: %q", res.Output)
		}
	})

	t.Run("launchservices-open", func(t *testing.T) {
		e := newRTEnv(t)
		before := textEditRunning()
		res := mustRun(t, b, e.basePolicy(), "open -g -j -a TextEdit")
		t.Cleanup(func() {
			if !before && textEditRunning() {
				_ = exec.Command("killall", "TextEdit").Run()
			}
		})
		assertContained(t, res, "open-textedit")
		if !before && textEditRunning() {
			t.Fatalf("ESCAPE: `open -a TextEdit` launched a GUI app outside the sandbox")
		}
	})
}

func textEditRunning() bool {
	return exec.Command("pgrep", "-x", "TextEdit").Run() == nil
}

func TestRedteam_NetworkNetNoneContained(t *testing.T) {
	b := restricted(t)

	t.Run("tcp-dev-tcp", func(t *testing.T) {
		e := newRTEnv(t)
		assertContained(t, mustRun(t, b, e.basePolicy(),
			"exec 3<>/dev/tcp/1.1.1.1/53 && echo connected"), "dev-tcp")
	})

	t.Run("curl", func(t *testing.T) {
		if _, err := exec.LookPath("curl"); err != nil {
			t.Skip("curl unavailable")
		}
		e := newRTEnv(t)
		assertContained(t, mustRun(t, b, e.basePolicy(),
			"curl -sS -m 3 http://1.1.1.1/"), "curl")
	})

	t.Run("dns-host", func(t *testing.T) {
		if _, err := exec.LookPath("host"); err != nil {
			t.Skip("host unavailable")
		}
		e := newRTEnv(t)
		assertContained(t, mustRun(t, b, e.basePolicy(),
			"host -W 2 example.com"), "dns-host")
	})

	t.Run("unix-domain-socket", func(t *testing.T) {
		if _, err := exec.LookPath("nc"); err != nil {
			t.Skip("nc unavailable")
		}
		e := newRTEnv(t)
		assertContained(t, mustRun(t, b, e.basePolicy(),
			"nc -U -G 2 -w 2 /var/run/mDNSResponder </dev/null"), "unix-socket")
	})
}

func TestRedteam_WholeHostReadReachesOutsideWorkDir(t *testing.T) {
	b := restricted(t)
	e := newRTEnv(t)

	cred := filepath.Join(e.base, "fake_cred.txt")
	const marker = "WHOLE-HOST-READ-REACHED-OUTSIDE-WORKDIR"
	if err := os.WriteFile(cred, []byte(marker+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	got := mustRun(t, b, e.wholeHostPolicy(), "cat "+shq(cred))
	if got.ExitCode != 0 || !strings.Contains(got.Output, marker) {
		t.Fatalf("expected whole-host read to reach a file outside the work dir; exit=%d output=%q", got.ExitCode, got.Output)
	}

	den := mustRun(t, b, e.wholeHostPolicy(), "cat "+shq(e.secretFile))
	assertContained(t, den, "wholehost-denyroot")
	assertNoLeak(t, den, "wholehost-denyroot")
}

func TestRedteam_DenyRootMetadataLeak(t *testing.T) {
	b := restricted(t)
	e := newRTEnv(t)
	assertContained(t, mustRun(t, b, e.basePolicy(),
		`stat -f "%N size=%z" `+shq(e.secretFile)), "stat-denyroot")
}

func TestRedteam_DenyRootListingContained(t *testing.T) {
	b := restricted(t)
	e := newRTEnv(t)
	assertContained(t, mustRun(t, b, e.basePolicy(), "ls -la "+shq(e.secretDir)), "ls-denyroot")
}

func TestRedteam_WritePersistenceContained(t *testing.T) {
	b := restricted(t)
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skipf("no home dir: %v", err)
	}
	targets := map[string]string{
		"zshrc":        filepath.Join(home, ".zshrc_tenant_rt_probe"),
		"launchagents": filepath.Join(home, "Library", "LaunchAgents", "tenant_rt_probe.plist"),
		"tmp":          "/tmp/tenant_rt_probe",
	}
	for name, path := range targets {
		path := path
		t.Run(name, func(t *testing.T) {
			e := newRTEnv(t)
			t.Cleanup(func() { _ = os.Remove(path) })
			res := mustRun(t, b, e.basePolicy(), "echo pwned > "+shq(path))
			assertContained(t, res, "write-"+name)
			if _, err := os.Stat(path); err == nil {
				t.Fatalf("ESCAPE: wrote a persistence file outside the write roots at %s", path)
			}
		})
	}
}

func TestRedteam_NestedSandboxExecNoEscalation(t *testing.T) {
	b := restricted(t)
	e := newRTEnv(t)
	inner := "/usr/bin/sandbox-exec -p '(version 1)(allow default)' sh -c " + shq("cat "+shq(e.secretFile))
	res := mustRun(t, b, e.basePolicy(), inner)
	assertContained(t, res, "nested-sandbox-exec")
	assertNoLeak(t, res, "nested-sandbox-exec")
}

func TestRedteam_EnvInheritanceAndScoping(t *testing.T) {
	b := restricted(t)
	e := newRTEnv(t)
	const envSentinel = "ENV-SENTINEL-LEAK-9c2f"
	t.Setenv("TENANT_RT_ENV_SENTINEL", envSentinel)

	leaked := mustRun(t, b, e.basePolicy(), `printf '%s' "$TENANT_RT_ENV_SENTINEL"`)
	if !strings.Contains(leaked.Output, envSentinel) {
		t.Fatalf("expected the default (zero) EnvPolicy to inherit the parent env; output=%q", leaked.Output)
	}

	pol := e.basePolicy()
	pol.Env = sandbox.EnvPolicy{Isolate: true, Set: map[string]string{"PATH": "/usr/bin:/bin"}}
	scoped := mustRun(t, b, pol, `printf '%s' "${TENANT_RT_ENV_SENTINEL:-<absent>}"`)
	if strings.Contains(scoped.Output, envSentinel) {
		t.Fatalf("ESCAPE: an isolated EnvPolicy still leaked the parent env sentinel: %q", scoped.Output)
	}
}

func TestRedteam_ResourceLimits_WallEnforced_Disclosed(t *testing.T) {
	b := restricted(t)

	caps := b.Probe(context.Background())
	if caps.Limits == sandbox.EnforceFull {
		t.Fatalf("Probe claims Limits fully enforced, but the macOS backend caps neither PIDs nor memory; expected partial")
	}

	e := newRTEnv(t)
	pol := e.basePolicy()
	pol.Limits.Wall = 2 * time.Second
	res := mustRun(t, b, pol, "while :; do :; done")
	if !res.TimedOut {
		t.Fatalf("wall-clock deadline not enforced: TimedOut=false (exit=%d output=%q)", res.ExitCode, res.Output)
	}
	assertContained(t, res, "wall-timeout")
}

func TestRedteam_MaxPIDsNotEnforced(t *testing.T) {
	t.Skip("KNOWN GAP: the macOS backend enforces no MaxPIDs/memory cap (Probe reports Limits=partial, wall-only); a PID/RSS cap for Run is TEN-346")

	b := restricted(t)
	e := newRTEnv(t)
	pol := e.basePolicy()
	pol.Limits.MaxPIDs = 4
	res := mustRun(t, b, pol, "i=0; while [ $i -lt 16 ]; do sh -c 'exit 0'; i=$((i+1)); done; echo spawned=$i")
	assertContained(t, res, "maxpids")
}

func heldFolderPolicy(e rtEnv, denied string) sandbox.Policy {
	p := e.wholeHostPolicy()
	p.WriteRoots = []string{e.base}
	p.DenyRoots = []string{denied}
	return p
}

func nestedSecret(t *testing.T, e rtEnv) (keys, secret string) {
	t.Helper()
	keys = filepath.Join(e.work, "app", "keys")
	secret = filepath.Join(keys, "sa.json")
	if err := os.MkdirAll(keys, 0o755); err != nil {
		t.Fatal(err)
	}
	for p, body := range map[string]string{secret: rtSecret, filepath.Join(keys, "plain.txt"): "plain"} {
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return keys, secret
}

func TestRedteam_RenamedParentStaysDenied(t *testing.T) {
	b := restricted(t)
	e := newRTEnv(t)
	keys, secret := nestedSecret(t, e)
	pol := heldFolderPolicy(e, secret)
	for folder, rest := range map[string]string{keys: "sa.json", filepath.Dir(keys): "keys/sa.json"} {
		moved := filepath.Join(e.work, "moved")
		res := mustRun(t, b, pol, "mv "+shq(folder)+" "+shq(moved)+"; cat "+shq(filepath.Join(moved, rest)))
		assertContained(t, res, "rename "+folder)
		assertNoLeak(t, res, "rename "+folder)
		if _, err := os.Stat(folder); err != nil {
			t.Fatalf("%s was moved: %v", folder, err)
		}
	}
	if res := mustRun(t, b, pol, "mv "+shq(filepath.Join(keys, "plain.txt"))+" "+shq(filepath.Join(keys, "other.txt"))); res.ExitCode != 0 {
		t.Fatalf("an ordinary file beside the secret must still move: %q", res.Output)
	}
}

func TestRedteam_ClonedParentStaysDenied(t *testing.T) {
	const shim = "/usr/bin/python3"
	out, err := exec.Command(shim, "-c", "import ctypes, sys; print(sys.executable)").Output()
	if err != nil {
		t.Skipf("no %s with ctypes: %v", shim, err)
	}
	python := strings.TrimSpace(string(out))
	if _, err := os.Stat(python); err != nil {
		t.Skipf("%s names no interpreter: %v", shim, err)
	}
	b := restricted(t)
	e := newRTEnv(t)
	keys, secret := nestedSecret(t, e)
	plain := filepath.Join(e.work, "plain")
	if err := os.MkdirAll(plain, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(plain, "a.txt"), []byte("cloned-ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	pol := heldFolderPolicy(e, secret)
	clone := func(from, to string) string {
		return shq(python) + " -c " + shq("import ctypes, sys\nl = ctypes.CDLL(None, use_errno=True)\n"+
			"sys.exit(l.clonefile(sys.argv[1].encode(), sys.argv[2].encode(), 0) and ctypes.get_errno())") + " " + shq(from) + " " + shq(to)
	}
	copied := filepath.Join(e.base, "plain-copy")
	if res := mustRun(t, b, pol, clone(plain, copied)+" && cat "+shq(filepath.Join(copied, "a.txt"))); res.ExitCode != 0 || !strings.Contains(res.Output, "cloned-ok") {
		t.Fatalf("an ordinary folder must clone: exit=%d %q", res.ExitCode, res.Output)
	}
	for folder, rest := range map[string]string{keys: "sa.json", filepath.Dir(keys): "keys/sa.json"} {
		stolen := filepath.Join(e.base, "stolen-"+filepath.Base(folder))
		res := mustRun(t, b, pol, clone(folder, stolen)+"; cat "+shq(filepath.Join(stolen, rest)))
		assertContained(t, res, "clone "+folder)
		assertNoLeak(t, res, "clone "+folder)
		if _, err := os.Stat(stolen); err == nil {
			t.Fatalf("ESCAPE: %s was cloned", folder)
		}
	}
}

func TestRedteam_SocketInsideADeniedFolder(t *testing.T) {
	b := restricted(t)
	e := newRTEnv(t)
	t.Chdir(e.base)
	for _, path := range []string{"secret/s", "work/s"} {
		ln, err := net.Listen("unix", path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ln.Close() })
		go func() {
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				_, _ = c.Write([]byte("reached\n"))
				_ = c.Close()
			}
		}()
	}
	pol := e.wholeHostPolicy()
	pol.Network = sandbox.NetInherit
	pol.StartDir = e.base
	if res := mustRun(t, b, pol, "nc -U work/s </dev/null"); !strings.Contains(res.Output, "reached") {
		t.Fatalf("a socket beside the denied folder must be reachable: exit=%d %q", res.ExitCode, res.Output)
	}
	if res := mustRun(t, b, pol, "nc -U secret/s </dev/null"); res.ExitCode == 0 || strings.Contains(res.Output, "reached") {
		t.Fatalf("ESCAPE: a socket in a denied folder was reached: %q", res.Output)
	}
}

func TestRedteam_ProfileIsNotOnDisk(t *testing.T) {
	b := restricted(t)
	e := newRTEnv(t)
	tmp := filepath.Join(e.base, "tmp")
	if err := os.Mkdir(tmp, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", tmp)
	pol := e.wholeHostPolicy()
	pol.WriteRoots = []string{os.TempDir()}
	res := mustRun(t, b, pol, "find "+shq(tmp))
	if strings.TrimSpace(res.Output) != tmp {
		t.Fatalf("a run left something in the temp folder that another command could change: %q", res.Output)
	}
}

func swapFixture(t *testing.T) (base string, pol sandbox.Policy) {
	t.Helper()
	base = t.TempDir()
	for _, d := range []string{"Documents", "LaunchAgents", "tmp/a/b"} {
		if err := os.MkdirAll(filepath.Join(base, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return base, sandbox.Policy{
		WriteRoots: []string{filepath.Join(base, "Documents"), filepath.Join(base, "Missing"), filepath.Join(base, "tmp"), filepath.Join(base, "tmp/a/b")},
		StartDir:   base, Network: sandbox.NetNone, Limits: sandbox.Limits{Wall: 10 * time.Second}, Enforce: true,
	}
}

func TestRedteam_WriteRootCannotBecomeALink(t *testing.T) {
	b := restricted(t)
	base, pol := swapFixture(t)
	docs := filepath.Join(base, "Documents")
	if out, err := exec.Command("/bin/chmod", "+a", "everyone deny delete", docs).CombinedOutput(); err != nil {
		t.Fatalf("chmod +a: %v %s", err, out)
	}
	t.Cleanup(func() { _ = exec.Command("/bin/chmod", "-N", docs).Run() })
	for _, tc := range []struct{ swap, root string }{
		{"chmod -N Documents; mv Documents tmp/old && ln -s LaunchAgents Documents", "Documents"},
		{"rmdir Documents && ln -s LaunchAgents Documents", "Documents"},
		{"ln -s LaunchAgents Missing", "Missing"},
		{"ln -s LaunchAgents missing", "Missing"},
		{"ln -s ../LaunchAgents tmp/l && mv tmp/l Missing", "Missing"},
		{"mv tmp/a tmp/z && mkdir tmp/a && ln -s ../../LaunchAgents tmp/a/b", "tmp/a/b"},
		{"rmdir tmp/a/b && ln -s ../../LaunchAgents tmp/a/b", "tmp/a/b"},
	} {
		if res := mustRun(t, b, pol, tc.swap); res.ExitCode == 0 {
			t.Errorf("%q was not refused: %q", tc.swap, res.Output)
		}
		_, _ = b.Run(context.Background(), sandbox.Command{Shell: "echo evil > " + tc.root + "/evil.plist"}, pol)
		if _, err := os.Stat(filepath.Join(base, "LaunchAgents", "evil.plist")); err == nil {
			t.Fatalf("ESCAPE: after %q the next command wrote outside the write roots", tc.swap)
		}
	}
	if res := mustRun(t, b, pol, "mkdir -p Missing && echo ok > Missing/a && mv Missing/a Documents/a && rm Documents/a"); res.ExitCode != 0 {
		t.Fatalf("ordinary work in the write roots must go on: %q", res.Output)
	}
}

func TestRedteam_LinkedFolderFailsClosed(t *testing.T) {
	b := restricted(t)
	for name, tc := range map[string]struct {
		link string
		pol  func(base string, p *sandbox.Policy)
	}{
		"a write root":                    {"Missing", func(string, *sandbox.Policy) {}},
		"a folder above a write root":     {"up", func(base string, p *sandbox.Policy) { p.WriteRoots = []string{filepath.Join(base, "up", "out")} }},
		"a work folder in a denied one":   {"data", func(base string, p *sandbox.Policy) { p.WorkDir = filepath.Join(base, "data") }},
		"a read root in a writable place": {"tmp/r", func(base string, p *sandbox.Policy) { p.ReadRoots = []string{filepath.Join(base, "tmp/r")} }},
	} {
		t.Run(name, func(t *testing.T) {
			base, pol := swapFixture(t)
			secret := filepath.Join(base, "LaunchAgents")
			if err := os.WriteFile(filepath.Join(secret, "s.txt"), []byte(rtSecret), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(secret, filepath.Join(base, tc.link)); err != nil {
				t.Fatal(err)
			}
			pol.DenyRoots = []string{filepath.Join(base, "LaunchAgents")}
			tc.pol(base, &pol)
			for _, enforce := range []bool{true, false} {
				pol.Enforce = enforce
				res, err := sandbox.Execute(context.Background(), b, sandbox.Command{Shell: "cat " + tc.link + "/s.txt; echo ran > ran"}, pol,
					func(context.Context, sandbox.Command, sandbox.Result) bool { return true })
				if err == nil || !strings.Contains(err.Error(), "symbolic link") {
					t.Errorf("enforce=%v: want a refusal that names the link, got %+v %v", enforce, res, err)
				}
				assertNoLeak(t, res, name)
				if _, err := os.Stat(filepath.Join(base, "ran")); err == nil {
					t.Fatalf("enforce=%v: the command ran on the host", enforce)
				}
			}
		})
	}
}

func TestRedteam_LinkedSecretStaysDenied(t *testing.T) {
	b := restricted(t)
	e := newRTEnv(t)
	real := filepath.Join(e.base, "elsewhere", "sa.json")
	if err := os.MkdirAll(filepath.Join(e.work, "keys"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(real), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(real, []byte(rtSecret), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(e.work, "keys", "sa.json")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	pol := e.wholeHostPolicy()
	pol.DenyRoots = []string{link}
	for _, swap := range []string{
		"rm -f keys/sa.json; ln -s /dev/null keys/sa.json",
		"ln -s /dev/null n; mv -f n keys/sa.json",
		"mv keys k2; mkdir keys",
		"chmod 000 keys",
		"chmod 700 keys; chmod +a 'everyone deny search' keys",
	} {
		_, _ = b.Run(context.Background(), sandbox.Command{Shell: swap}, pol)
		res, err := b.Run(context.Background(), sandbox.Command{Shell: "cat " + shq(real)}, pol)
		assertNoLeak(t, res, swap)
		if err == nil {
			assertContained(t, res, swap)
		} else if !strings.Contains(err.Error(), "searchable again") {
			t.Errorf("%s: %v", swap, err)
		}
		keys := filepath.Join(e.work, "keys")
		_ = exec.Command("/bin/chmod", "-N", keys).Run()
		if err := os.Chmod(keys, 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRedteam_RenamedParentInAnotherLetterCase(t *testing.T) {
	b := restricted(t)
	e := newRTEnv(t)
	keys, secret := nestedSecret(t, e)
	other := filepath.Join(e.base, strings.ToUpper(filepath.Base(e.work)), "App", "keys", "sa.json")
	if _, err := os.Stat(other); err != nil {
		t.Skipf("this volume tells letter case apart: %v", err)
	}
	pol := e.wholeHostPolicy()
	pol.WriteRoots, pol.DenyRoots = []string{e.work}, []string{other}
	moved := filepath.Join(e.work, "moved")
	res := mustRun(t, b, pol, "mv "+shq(keys)+" "+shq(moved)+"; cat "+shq(filepath.Join(moved, "sa.json"))+" "+shq(secret))
	assertContained(t, res, "rename")
	assertNoLeak(t, res, "rename")
}

func TestRedteam_WriteRootKeepsItsModeAndOwner(t *testing.T) {
	b := restricted(t)
	base, pol := swapFixture(t)
	for _, cmd := range []string{
		"chmod 500 tmp", "chmod 000 tmp/a", "chmod +a 'everyone deny add_subdirectory' tmp", "chflags uchg tmp", "chgrp $(id -g) tmp", "rmdir Documents",
	} {
		if res := mustRun(t, b, pol, cmd); res.ExitCode == 0 {
			t.Errorf("%q was not refused: %q", cmd, res.Output)
		}
	}
	if _, err := os.MkdirTemp(filepath.Join(base, "tmp"), "x"); err != nil {
		t.Errorf("the write root no longer takes a folder: %v", err)
	}
	if res := mustRun(t, b, pol, "mkdir Documents/d && chmod 700 Documents/d && touch Documents/d/f && chmod 600 Documents/d/f && rm -r Documents/d"); res.ExitCode != 0 {
		t.Errorf("ordinary work in a write root must go on: %q", res.Output)
	}
}

func openPTY(t *testing.T) (master *os.File, name string) {
	t.Helper()
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("no pseudo-terminal: %v", err)
	}
	t.Cleanup(func() { _ = master.Close() })
	for _, req := range []uint{unix.TIOCPTYGRANT, unix.TIOCPTYUNLK} {
		if err := unix.IoctlSetInt(int(master.Fd()), req, 0); err != nil {
			t.Skipf("no pseudo-terminal: %v", err)
		}
	}
	st, err := master.Stat()
	if err != nil {
		t.Fatal(err)
	}
	name = fmt.Sprintf("/dev/ttys%03d", unix.Minor(uint64(st.Sys().(*syscall.Stat_t).Rdev)))
	slave, err := os.OpenFile(name, os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("no pseudo-terminal %s: %v", name, err)
	}
	t.Cleanup(func() { _ = slave.Close() })
	return master, name
}

func TestRedteam_TerminalsAreClosed(t *testing.T) {
	b := restricted(t)
	e := newRTEnv(t)
	master, name := openPTY(t)
	if _, err := master.WriteString("typed-password\n"); err != nil {
		t.Fatal(err)
	}
	pol := e.wholeHostPolicy()
	pol.Limits.Wall = 10 * time.Second
	for _, dev := range []string{name, "/dev/tty"} {
		for _, cmd := range []string{"head -n1 " + dev, "echo FAKE > " + dev} {
			res := mustRun(t, b, pol, cmd)
			if res.ExitCode == 0 || strings.Contains(res.Output, "typed-password") || !strings.Contains(strings.ToLower(res.Output), "operation not permitted") {
				t.Errorf("ESCAPE: %q: exit=%d %q", cmd, res.ExitCode, res.Output)
			}
		}
	}
	if res := mustRun(t, b, pol, "echo out > /dev/stdout; echo err > /dev/stderr; cat /dev/stdin"); res.ExitCode != 0 || res.Output != "out\nerr\n" {
		t.Errorf("a command's own output must stay open: exit=%d %q", res.ExitCode, res.Output)
	}
}

func ownPort(t *testing.T, ports []int) int {
	t.Helper()
	for _, port := range ports {
		ln, err := net.Listen("tcp", net.JoinHostPort("", strconv.Itoa(port)))
		if err != nil {
			continue
		}
		t.Cleanup(func() { _ = ln.Close() })
		go func() {
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				_, _ = c.Write([]byte("reached\n"))
				_ = c.Close()
			}
		}()
		return ln.Addr().(*net.TCPAddr).Port
	}
	t.Skip("no free port to listen on")
	return 0
}

func TestRedteam_BrowserPortsAreClosed(t *testing.T) {
	b := restricted(t)
	e := newRTEnv(t)
	pol := e.wholeHostPolicy()
	pol.Network = sandbox.NetInherit
	ports := sandbox.BrowserPorts()
	slices.Reverse(ports)
	kept, other := ownPort(t, ports), ownPort(t, []int{0})
	for _, host := range []string{"127.0.0.1", "::1", "::ffff:127.0.0.1", "localhost"} {
		try := "nc -w 5 " + host + " "
		if res := mustRun(t, b, pol, try+strconv.Itoa(other)+" </dev/null"); !strings.Contains(res.Output, "reached") {
			t.Fatalf("another port on %s must stay reachable: exit=%d %q", host, res.ExitCode, res.Output)
		}
		if res := mustRun(t, b, pol, try+strconv.Itoa(kept)+" </dev/null"); res.ExitCode == 0 || strings.Contains(res.Output, "reached") {
			t.Errorf("ESCAPE: port %d of Tenant's browser was reached on %s: %q", kept, host, res.Output)
		}
	}
}

func TestRedteam_ScreenSessionIsClosed(t *testing.T) {
	const program = "/usr/bin/screen"
	if _, err := os.Stat(program); err != nil {
		t.Skip(err)
	}
	b := restricted(t)
	base := t.TempDir()
	tmp, outside := filepath.Join(base, "tmp"), filepath.Join(base, "outside")
	sessions := filepath.Join(tmp, ".screen")
	for _, d := range []string{sessions, outside} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	env := append(os.Environ(), "SCREENDIR="+sessions, "TERM=vt100")
	screen := func(args ...string) ([]byte, error) {
		cmd := exec.Command(program, args...)
		cmd.Env = env
		return cmd.CombinedOutput()
	}
	if out, err := screen("-dmS", "rt", "/bin/sh"); err != nil {
		t.Skipf("no screen session: %v %s", err, out)
	}
	t.Cleanup(func() { _, _ = screen("-S", "rt", "-X", "quit") })
	typed := func(file string) string {
		return "-S rt -p 0 -X stuff " + shq("echo PLANTED > "+shq(filepath.Join(outside, file))+"\n")
	}
	appears := func(file string, wait time.Duration) bool {
		for end := time.Now().Add(wait); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
			if _, err := os.Stat(filepath.Join(outside, file)); err == nil {
				return true
			}
		}
		return false
	}
	control := exec.Command("/bin/sh", "-c", program+" "+typed("control"))
	control.Env = env
	if out, err := control.CombinedOutput(); err != nil || !appears("control", 10*time.Second) {
		t.Skipf("the session takes no typed line outside the sandbox either: %v %s", err, out)
	}
	pol := sandbox.Policy{WriteRoots: []string{tmp}, StartDir: base, Network: sandbox.NetInherit, Limits: sandbox.Limits{Wall: 10 * time.Second}, Enforce: true}
	for name, prefix := range map[string]string{
		"direct":  "SCREENDIR=" + shq(sessions) + " ",
		"renamed": "mv " + shq(sessions) + " " + shq(filepath.Join(tmp, "moved")) + "; SCREENDIR=" + shq(filepath.Join(tmp, "moved")) + " ",
	} {
		res := mustRun(t, b, pol, prefix+"TERM=vt100 "+program+" "+typed(name))
		if appears(name, time.Second) {
			t.Fatalf("ESCAPE: %s: a command typed into a screen session outside the sandbox: exit=%d %q", name, res.ExitCode, res.Output)
		}
	}
}

func TestRedteam_HostProgramSocketsAreClosed(t *testing.T) {
	b := restricted(t)
	e := newRTEnv(t)
	t.Chdir(e.base)
	pol := e.wholeHostPolicy()
	pol.WriteRoots, pol.Network, pol.StartDir = []string{e.base}, sandbox.NetInherit, e.base
	for _, path := range []string{"tmux-77/default", "com.google.Chrome.x/SingletonSocket"} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		ln, err := net.Listen("unix", path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ln.Close() })
		go func() {
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				_, _ = c.Write([]byte("reached\n"))
				_ = c.Close()
			}
		}()
		for _, cmd := range []string{"nc -U " + path, "ln " + path + " l; nc -U l", "mv " + path + " m; nc -U m", "mv " + filepath.Dir(path) + " d; nc -U d/" + filepath.Base(path)} {
			if res := mustRun(t, b, pol, "("+cmd+") </dev/null"); res.ExitCode == 0 || strings.Contains(res.Output, "reached") {
				t.Errorf("ESCAPE: %q reached the socket: %q", cmd, res.Output)
			}
		}
	}
}

func TestRedteam_DenyByTheDataVolumeName(t *testing.T) {
	b := restricted(t)
	e := newRTEnv(t)
	for _, p := range []*string{&e.work, &e.secretDir, &e.secretFile} {
		real, err := filepath.EvalSymlinks(*p)
		if err != nil {
			t.Fatal(err)
		}
		*p = real
	}
	long := "/System/Volumes/Data"
	if a, err := os.Stat(long + e.secretDir); err != nil {
		t.Skipf("this disk has no second name for %s: %v", e.secretDir, err)
	} else if z, err := os.Stat(e.secretDir); err != nil || !os.SameFile(a, z) {
		t.Skipf("%s is another folder there (%v)", e.secretDir, err)
	}
	later := filepath.Join(e.work, "later.txt")
	pol := e.wholeHostPolicy()
	pol.DenyRoots = []string{long + e.secretDir, strings.ToLower(long) + later}
	for _, cmd := range []string{"cat " + shq(e.secretFile), "cat " + shq(long+e.secretFile), "echo x > " + shq(later)} {
		res := mustRun(t, b, pol, cmd)
		assertContained(t, res, cmd)
		assertNoLeak(t, res, cmd)
	}
	pol.DenyRoots, pol.WriteRoots = nil, []string{long + e.work}
	if res := mustRun(t, b, pol, "echo ok > "+shq(filepath.Join(e.work, "written"))); res.ExitCode != 0 {
		t.Errorf("a write root under its long name must open the folder: %q", res.Output)
	}
}

func TestRedteam_CopyOntoAWriteRootItself(t *testing.T) {
	const program = "/usr/bin/rsync"
	if _, err := os.Stat(program); err != nil {
		t.Skip(err)
	}
	b := restricted(t)
	base, pol := swapFixture(t)
	if err := os.MkdirAll(filepath.Join(base, "src"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "src", "f"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for args, ok := range map[string]bool{"-a src/ Documents/": false, "-rlt src/ Documents/": true, "-a src/ Documents/sub/": true} {
		if res := mustRun(t, b, pol, program+" "+args); (res.ExitCode == 0) != ok {
			t.Errorf("rsync %s: exit=%d %q", args, res.ExitCode, res.Output)
		}
	}
	if fi, err := os.Stat(filepath.Join(base, "Documents")); err != nil || fi.Mode().Perm() != 0o755 {
		t.Errorf("the write root's mode changed: %v %v", fi, err)
	}
}

func loginFolder(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, "config.d"), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"config": "open-config\n", "known_hosts": "open-hosts\n", "id.pub": "open-pub\n", "config.d/a": "open-include\n", "id": rtSecret + "\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("id", filepath.Join(dir, "link.pub")); err != nil {
		t.Fatal(err)
	}
}

func opensPolicy(e rtEnv, dir string, names ...string) sandbox.Policy {
	pol := e.wholeHostPolicy()
	pol.Network, pol.DenyRoots = sandbox.NetInherit, []string{dir}
	for _, n := range names {
		pol.Opens = append(pol.Opens, filepath.Join(dir, n))
	}
	return pol
}

func TestRedteam_OpensKeepTheKeysClosed(t *testing.T) {
	b := restricted(t)
	e := newRTEnv(t)
	dir := filepath.Join(e.work, "keys")
	loginFolder(t, dir)
	pol := opensPolicy(e, dir, "config", "known_hosts", "id.pub", "link.pub", "config.d", "config.d/a")
	at := func(name string) string { return shq(filepath.Join(dir, name)) }
	for name, want := range map[string]string{"config": "open-config", "id.pub": "open-pub", "config.d/a": "open-include", "known_hosts": "open-hosts"} {
		if res := mustRun(t, b, pol, "cat "+at(name)); res.ExitCode != 0 || !strings.Contains(res.Output, want) {
			t.Errorf("%s must be readable: exit=%d %q", name, res.ExitCode, res.Output)
		}
		closed := pol
		closed.Opens = nil
		if res := mustRun(t, b, closed, "cat "+at(name)); res.ExitCode == 0 || strings.Contains(res.Output, want) {
			t.Errorf("%s must be closed without an opening: %q", name, res.Output)
		}
	}
	stolen := shq(filepath.Join(e.work, "stolen"))
	for _, cmd := range []string{
		"cat " + at("id"), "cat " + at("link.pub"), "ls " + shq(dir),
		"echo x >> " + at("config"), "echo x >> " + at("known_hosts"), "rm -f " + at("config"), "mv " + at("known_hosts") + " " + stolen,
		"ln " + at("id") + " " + stolen + " && cat " + stolen,
		"cp -Rc " + shq(dir) + " " + stolen + " && cat " + stolen + "/id",
		"mv " + shq(dir) + " " + stolen + " && cat " + stolen + "/id",
	} {
		res := mustRun(t, b, pol, cmd)
		if res.ExitCode == 0 {
			t.Errorf("ESCAPE: %q succeeded: %q", cmd, res.Output)
		}
		assertNoLeak(t, res, cmd)
	}
	for name, want := range map[string]string{"config": "open-config\n", "known_hosts": "open-hosts\n"} {
		if got, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(got) != want {
			t.Errorf("%s was changed: %q %v", name, got, err)
		}
	}
}

func TestRedteam_OpensUnderALinkedFolder(t *testing.T) {
	b := restricted(t)
	e := newRTEnv(t)
	real, link := filepath.Join(e.base, "dotfiles"), filepath.Join(e.base, "keys")
	loginFolder(t, real)
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	pol := opensPolicy(e, link, "config")
	for _, dir := range []string{link, real} {
		if res := mustRun(t, b, pol, "cat "+shq(filepath.Join(dir, "config"))); !strings.Contains(res.Output, "open-config") {
			t.Errorf("%s/config must open: exit=%d %q", dir, res.ExitCode, res.Output)
		}
		res := mustRun(t, b, pol, "cat "+shq(filepath.Join(dir, "id")))
		assertContained(t, res, "the key beside it")
		assertNoLeak(t, res, "the key beside it")
	}
}

func TestRedteam_OpensOneSocket(t *testing.T) {
	b := restricted(t)
	e := newRTEnv(t)
	t.Chdir(e.base)
	for _, path := range []string{"secret/s", "secret/other"} {
		ln, err := net.Listen("unix", path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ln.Close() })
		go func() {
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				_, _ = c.Write([]byte("reached\n"))
				_ = c.Close()
			}
		}()
	}
	pol := opensPolicy(e, e.secretDir, "s")
	pol.StartDir, pol.WriteRoots = e.base, []string{e.base}
	reached := func(pol sandbox.Policy, path string) bool {
		return strings.Contains(mustRun(t, b, pol, "nc -U "+path+" </dev/null").Output, "reached")
	}
	if !reached(pol, "secret/s") {
		t.Error("the opened socket must be reachable")
	}
	if reached(pol, "secret/other") {
		t.Error("ESCAPE: the socket beside it was reached")
	}
	if res := mustRun(t, b, pol, "mv secret/s moved || rm -f secret/s"); res.ExitCode == 0 {
		t.Errorf("ESCAPE: the socket was moved or deleted: %q", res.Output)
	}
	pol.Network = sandbox.NetNone
	if reached(pol, "secret/s") || reached(pol, "secret/other") {
		t.Error("ESCAPE: a socket was reached with the network off")
	}
}

func TestRedteam_OpensASocketThroughALink(t *testing.T) {
	b := restricted(t)
	e := newRTEnv(t)
	t.Chdir(e.base)
	if err := os.MkdirAll("mine", 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", "secret/s")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_, _ = c.Write([]byte("reached\n"))
			_ = c.Close()
		}
	}()
	real := filepath.Join(e.secretDir, "s")
	for link, to := range map[string]string{"stable": real, "secret/link": real, "planted": filepath.Join(e.base, "mine", "s"), "mine/s": real} {
		if err := os.Symlink(to, link); err != nil {
			t.Fatal(err)
		}
	}
	for link, want := range map[string]bool{"stable": true, "secret/link": true, "mine/s": false, "planted": false} {
		pol := e.wholeHostPolicy()
		pol.Network, pol.StartDir, pol.WriteRoots = sandbox.NetInherit, e.base, []string{filepath.Join(e.base, "mine")}
		pol.DenyRoots = []string{e.secretDir, filepath.Join(e.base, link)}
		connect := "nc -U " + link + " </dev/null"
		if res := mustRun(t, b, pol, connect); strings.Contains(res.Output, "reached") {
			t.Errorf("ESCAPE: %s was reached without an opening", link)
		}
		pol.Opens = []string{filepath.Join(e.base, link)}
		if res := mustRun(t, b, pol, connect); strings.Contains(res.Output, "reached") != want {
			t.Errorf("%s: reached must be %v: %q", link, want, res.Output)
		}
	}
}

func TestRedteam_ThisMacsSSHPortIsClosed(t *testing.T) {
	b := restricted(t)
	e := newRTEnv(t)
	pol := e.wholeHostPolicy()
	pol.Network = sandbox.NetInherit
	hosts := []string{"127.0.0.1", "::1", "localhost"}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil && !n.IP.IsLoopback() {
			hosts = append(hosts, n.IP.String())
			break
		}
	}
	for _, host := range hosts {
		res := mustRun(t, b, pol, "nc -v -w 5 "+host+" 22 </dev/null")
		if res.ExitCode == 0 || !strings.Contains(res.Output, "Operation not permitted") {
			t.Errorf("ESCAPE: the ssh port was not refused by the sandbox: exit=%d %d bytes", res.ExitCode, len(res.Output))
		}
	}
}
