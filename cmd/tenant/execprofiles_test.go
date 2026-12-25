package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"tenant/internal/logs"
	"tenant/internal/logs/capture"
	"tenant/internal/model"
	"tenant/internal/plugins/osys"
	"tenant/internal/runtrace"
	"tenant/internal/sandbox"
	"tenant/internal/tui"
)

func TestSandboxRunnerRunsShellCommand(t *testing.T) {
	p := resolveExecProfile("os-exec", "", "", "")
	run := profileRunner(p, surfaceLocal, nil)
	cmd := "echo hello-sandbox"
	if runtime.GOOS == "windows" {
		cmd = "'hello-sandbox'"
	}
	out, err := run(context.Background(), cmd, 2*time.Minute)
	if err != nil {
		t.Fatalf("sandboxRunner returned error: %v", err)
	}
	if !strings.Contains(out, "hello-sandbox") {
		t.Fatalf("output %q does not contain the echoed text", out)
	}
}

func TestHostRunIsFiledInTheSandboxLog(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell $VAR expansion assumes sh; skipping on windows")
	}
	hub := logs.NewMemory(100)
	prev := logs.Default()
	logs.Install(hub)
	t.Cleanup(func() { logs.Install(prev) })
	trace := runtrace.NewID()
	ctx := runtrace.WithSpan(context.Background(), runtrace.NewSpan(trace))
	token := "ghp_" + strings.Repeat("a", 36)

	run := profileRunner(resolveExecProfile(surfaceLocal, "", "", ""), surfaceLocal, nil)
	out, err := run(ctx, "echo trace=$"+capture.EnvTrace+" act=$"+capture.EnvActivity+"; exit 3 # "+token, 30*time.Second)
	if err == nil || !strings.Contains(out, "trace="+trace) {
		t.Fatalf("out = %q, err = %v; want exit 3 and the trace", out, err)
	}
	all, _ := hub.Snapshot()
	var got []string
	var act string
	for _, e := range all {
		if e.Source != "sandbox" || e.Field("backend") != "host" || e.Field("surface") != surfaceLocal {
			continue
		}
		kind := e.Field("event") + " " + e.Field("opcode")
		got = append(got, kind)
		switch kind {
		case "sandbox/1 start":
			act = e.Field("activity")
			if cmd := e.Field("command"); strings.Contains(cmd, token) || !strings.Contains(cmd, "«secret:") || e.Field("limits") != "wall=30s" || e.Field("related") != trace {
				t.Errorf("start = %s", e.Line())
			}
		case "sandbox/1001 ":
			if e.Field("exit") != "3" || e.Field("pid") == "0" || e.Field("tail") != "trace="+trace+" act="+act || e.Level != slog.LevelInfo {
				t.Errorf("exit = %s", e.Line())
			}
		case "sandbox/1 stop":
			if e.Field("duration") == "" || e.Field("activity") != act {
				t.Errorf("stop = %s", e.Line())
			}
		}
	}
	if want := []string{"sandbox/1 start", "sandbox/1001 ", "sandbox/1 stop"}; !slices.Equal(got, want) || act == "" {
		t.Errorf("sandbox events = %q, want %q", got, want)
	}
}

func TestSandboxRefusalsAndUnavailableBackend(t *testing.T) {
	hub := logs.NewMemory(100)
	prev := logs.Default()
	logs.Install(hub)
	t.Cleanup(func() { logs.Install(prev) })
	fs := []sandbox.Violation{{Kind: "filesystem", Detail: "read denied: ~/.ssh"}}
	for _, c := range []struct {
		enforce bool
		res     sandbox.Result
	}{
		{true, sandbox.Result{ExitCode: 1, Violations: fs}},
		{false, sandbox.Result{Violations: fs, Escalated: true}},
		{true, sandbox.Result{Violations: fs, Escalated: true}},
		{true, sandbox.Result{ExitCode: 1}},
		{true, sandbox.Result{Violations: []sandbox.Violation{{Kind: "limit"}}}},
	} {
		logSandboxRun(context.Background(), surfaceDiscord, "restricted", c.enforce, sandbox.Command{Shell: "cat ~/.ssh/id"}, c.res)
	}
	enforcing := execProfile{Backend: "no-such-backend", Policy: sandbox.Policy{Enforce: true}}
	if _, err := profileRunner(enforcing, surfaceDiscord, nil)(context.Background(), "true", time.Second); err == nil {
		t.Fatal("an enforcing profile's unavailable backend ran the command")
	}
	all, _ := hub.Snapshot()
	var got []string
	for _, e := range all {
		got = append(got, e.Field("event"))
		if e.Field("event") != "sandbox/3001" && (e.Field("violations") != "filesystem: read denied: ~/.ssh" || e.Level != slog.LevelWarn) {
			t.Errorf("refusal = %s", e.Line())
		}
	}
	if want := []string{"sandbox/2001", "sandbox/2002", "sandbox/2003", "sandbox/3001"}; !slices.Equal(got, want) {
		t.Errorf("events = %q, want %q", got, want)
	}
}

func TestDryRunUnavailableBackendRunsOnHost(t *testing.T) {
	hub := logs.NewMemory(100)
	prev := logs.Default()
	logs.Install(hub)
	t.Cleanup(func() { logs.Install(prev) })
	dry := execProfile{Backend: "no-such-backend", Policy: sandbox.Policy{WorkDir: t.TempDir()}}
	if out, err := profileRunner(dry, surfaceDiscord, nil)(context.Background(), "echo ran-on-host", 30*time.Second); err != nil || !strings.Contains(out, "ran-on-host") {
		t.Fatalf("os_exec in dry run: out=%q err=%v", out, err)
	}
	if out, err := runSandboxShell(context.Background(), "echo job-ran", dry); err != nil || !strings.Contains(out, "job-ran") {
		t.Fatalf("cron shell in dry run: out=%q err=%v", out, err)
	}
	all, _ := hub.Snapshot()
	n := 0
	for _, e := range all {
		if e.Field("event") == "sandbox/2005" && e.Field("backend") == "no-such-backend" {
			n++
		}
		if e.Field("event") == "sandbox/1" && e.Field("backend") != "host" {
			t.Errorf("ran on %s, want the host: %s", e.Field("backend"), e.Line())
		}
	}
	if n != 2 {
		t.Errorf("want one sandbox/2005 per command, got %d", n)
	}
}

func TestResolveExecProfileDenyRootsAlwaysPinned(t *testing.T) {
	cfg := t.TempDir()
	data := t.TempDir()
	p := resolveExecProfile("os-exec", cfg, data, "")

	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	for _, want := range append([]string{cfg, data}, programFiles(exe)...) {
		if !slices.Contains(p.Policy.DenyRoots, want) {
			t.Errorf("DenyRoots %v is missing %q", p.Policy.DenyRoots, want)
		}
	}

	if slices.Contains(p.Policy.DenyRoots, filepath.Dir(exe)) {
		t.Errorf("DenyRoots %v must not include the executable's directory", p.Policy.DenyRoots)
	}

	p2 := resolveExecProfile("os-exec", "", data, "")
	for _, r := range p2.Policy.DenyRoots {
		if r == "" {
			t.Errorf("DenyRoots %v contains an empty entry", p2.Policy.DenyRoots)
		}
	}
	if got := countOccurrences(p2.Policy.DenyRoots, data); got != 1 {
		t.Errorf("dataDir appears %d times in %v, want 1", got, p2.Policy.DenyRoots)
	}
}

func TestSandboxRunnerEnvAllowlist(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell $VAR expansion assumes sh; skipping on windows")
	}
	t.Setenv("SANDBOX_ALLOWED", "keep-me")
	t.Setenv("SANDBOX_SECRET_KEY", "leak-me")

	p := execProfile{
		Backend: "host",
		Policy: sandbox.Policy{
			Env: sandbox.EnvPolicy{
				Isolate: true,
				Pass:    []string{"SANDBOX_ALLOWED"},
				Set:     map[string]string{"SANDBOX_SET": "set-value"},
			},
		},
	}
	run := profileRunner(p, surfaceLocal, nil)
	out, err := run(context.Background(),
		"echo A=$SANDBOX_ALLOWED S=$SANDBOX_SET K=$SANDBOX_SECRET_KEY", 5*time.Second)
	if err != nil {
		t.Fatalf("sandboxRunner returned error: %v", err)
	}
	if !strings.Contains(out, "A=keep-me") {
		t.Errorf("allowlisted var not forwarded; output=%q", out)
	}
	if !strings.Contains(out, "S=set-value") {
		t.Errorf("Set var not injected; output=%q", out)
	}
	if strings.Contains(out, "leak-me") {
		t.Errorf("unlisted secret var leaked into the child env; output=%q", out)
	}
}

func withBuiltinExec(t *testing.T, backend, why string) {
	t.Helper()
	prev := builtinExec
	builtinExec = func() (string, string) { return backend, why }
	t.Cleanup(func() { builtinExec = prev })
}

func TestResolveExecProfile_BuiltinProfile(t *testing.T) {
	resetExecProfiles(t)
	home := filepath.FromSlash("/srv/op")
	for _, env := range []string{"HOME", "USERPROFILE"} {
		t.Setenv(env, home)
	}
	for _, env := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(env, t.TempDir())
	}
	t.Setenv("SSH_AUTH_SOCK", "/made/up/agent.sock")
	for _, tc := range []struct{ backend, why string }{{"restricted", ""}, {"host", "no bubblewrap"}} {
		withBuiltinExec(t, tc.backend, tc.why)
		for _, surface := range execSurfaces {
			p := resolveExecProfile(surface, "", "", "")
			confined := tc.backend == "restricted"
			wantNet, wantWrite := sandbox.NetInherit, []string(nil)
			if confined {
				wantWrite = builtinWriteRoots()
			} else if surface == surfaceCronShell {
				wantNet = sandbox.NetNone
			}
			if p.Backend != tc.backend || p.Fallback != tc.why || p.Policy.Enforce != confined || p.Policy.Network != wantNet ||
				!p.Policy.Env.Isolate || !slices.Equal(p.Policy.WriteRoots, wantWrite) {
				t.Errorf("%s with the %s built-in: %+v", surface, tc.backend, p)
			}
			if slices.ContainsFunc(p.Policy.WriteRoots, func(r string) bool { return inside(r, filepath.Join(home, "Library")) || inside(home, r) }) {
				t.Errorf("%s: a write root in ~/Library, or over the home folder: %v", surface, p.Policy.WriteRoots)
			}
			interactive := surface != surfaceCronExec && surface != surfaceCronShell
			if got := slices.Contains(p.Policy.HostPass, "SSH_AUTH_SOCK"); got != (confined && interactive) {
				t.Errorf("%s with the %s built-in: the re-run gets the ssh agent: %v", surface, tc.backend, got)
			}
			if got := slices.Contains(p.Policy.Env.Pass, "SSH_AUTH_SOCK"); got != !confined {
				t.Errorf("%s with the %s built-in: the command gets the ssh agent: %v", surface, tc.backend, got)
			}
			if got := p.Policy.Env.Set["HOME"]; confined && got != home {
				t.Errorf("%s: HOME = %q, want %q", surface, got, home)
			}
		}
	}
}

func TestResolveExecProfile_EnforceSwitch(t *testing.T) {
	resetExecProfiles(t)
	withBuiltinExec(t, "restricted", "")
	on, off := true, false
	builtin := builtinWriteRoots()
	out := filepath.Join(t.TempDir(), "out")
	for _, tc := range []struct {
		name     string
		profiles map[string]execProfileSetting
		surface  string
		enforce  bool
		network  sandbox.NetworkMode
		write    []string
	}{
		{"built-in", nil, surfaceCronExec, true, sandbox.NetInherit, builtin},
		{"built-in, cron-shell has a network", nil, surfaceCronShell, true, sandbox.NetInherit, builtin},
		{"switch off: a dry run of the default", map[string]execProfileSetting{"default": {Enforce: &off}}, surfaceLocal, false, sandbox.NetInherit, builtin},
		{"switch off, cron-shell", map[string]execProfileSetting{"default": {Enforce: &off}}, surfaceCronShell, false, sandbox.NetInherit, builtin},
		{"an entry with neither key gets the default", map[string]execProfileSetting{surfaceCronShell: {WriteRoots: []string{out}}},
			surfaceCronShell, true, sandbox.NetInherit, append(slices.Clone(builtin), out)},
		{"an entry's own network wins", map[string]execProfileSetting{surfaceCronShell: {Network: "none"}}, surfaceCronShell, true, sandbox.NetNone, builtin},
		{"switch on", map[string]execProfileSetting{"default": {Enforce: &on}}, surfaceDiscord, true, sandbox.NetInherit, nil},
		{"switch on, cron-shell keeps no network", map[string]execProfileSetting{"default": {Enforce: &on}}, surfaceCronShell, true, sandbox.NetNone, nil},
		{"switch reaches an entry without enforce or backend", map[string]execProfileSetting{
			"default": {Enforce: &on}, surfaceCronShell: {WriteRoots: []string{out}}}, surfaceCronShell, true, sandbox.NetNone, []string{out}},
		{"an entry's own enforce wins", map[string]execProfileSetting{
			"default": {Enforce: &on}, surfaceDiscord: {Enforce: &off}}, surfaceDiscord, false, sandbox.NetInherit, builtin},
		{"a named backend enforces, network inherit", map[string]execProfileSetting{
			surfaceCronShell: {Backend: "restricted"}}, surfaceCronShell, true, sandbox.NetInherit, nil},
		{"default naming a backend flips the switch", map[string]execProfileSetting{
			"default": {Backend: "restricted"}, surfaceLocal: {Network: "none"}}, surfaceLocal, true, sandbox.NetNone, nil},
	} {
		defaultExecProfiles.Load(tc.profiles)
		p := resolveExecProfile(tc.surface, "", "", "")
		if p.Policy.Enforce != tc.enforce || p.Policy.Network != tc.network || p.Backend != "restricted" {
			t.Errorf("%s: enforce=%v network=%s backend=%s, want enforce=%v network=%s", tc.name,
				p.Policy.Enforce, p.Policy.Network, p.Backend, tc.enforce, tc.network)
		}
		if !slices.Equal(p.Policy.WriteRoots, tc.write) {
			t.Errorf("%s: write roots %q, want %q", tc.name, p.Policy.WriteRoots, tc.write)
		}
	}
	defaultExecProfiles.Load(map[string]execProfileSetting{"default": {Backend: "host"}})
	if p := resolveExecProfile(surfaceLocal, "", "", ""); p.Backend != "host" || len(p.Policy.WriteRoots)+len(p.Policy.HostPass) != 0 {
		t.Errorf("switched off: %+v", p)
	}
}

func TestChooseBuiltinExec(t *testing.T) {
	ok := func(res sandbox.Result, err error) func() (sandbox.Backend, error) {
		return func() (sandbox.Backend, error) { return fakeBackend{res: res, err: err}, nil }
	}
	none := func() (sandbox.Backend, error) {
		return nil, errors.New("sandbox: no restricted backend on linux: restricted is macOS-only")
	}
	for _, tc := range []struct {
		name       string
		restricted func() (sandbox.Backend, error)
		want, why  string
	}{
		{"no restricted backend (Linux, Windows)", none, "host", "macOS-only"},
		{"macOS", ok(sandbox.Result{}, nil), "restricted", ""},
		{"macOS, the test command fails", ok(sandbox.Result{ExitCode: 71, Output: "sandbox_apply: Operation not permitted"}, nil), "restricted", "sandbox_apply"},
		{"macOS, the backend can't start", ok(sandbox.Result{}, errors.New("no sandbox-exec")), "restricted", "no sandbox-exec"},
	} {
		got, why := chooseBuiltinExec(tc.restricted)
		if got != tc.want || !strings.Contains(why, tc.why) || (tc.why == "") != (why == "") {
			t.Errorf("%s: %s (%q), want %s (%q)", tc.name, got, why, tc.want, tc.why)
		}
	}
}

func TestTheSandboxCheckIsMadeAgain(t *testing.T) {
	now, runs, why := time.Unix(0, 0), 0, "broken"
	exec := recheckedExec(func() (string, string) { runs++; return "restricted", why }, func() time.Time { return now })
	step := func(after time.Duration, wantRuns int, wantWhy string) {
		t.Helper()
		now = now.Add(after)
		if be, got := exec(); be != "restricted" || got != wantWhy || runs != wantRuns {
			t.Errorf("after %s: %s %q, %d checks; want %q, %d", after, be, got, runs, wantWhy, wantRuns)
		}
	}
	step(0, 1, "broken")
	why = ""
	step(time.Second, 1, "broken")
	step(sandboxCheckRetry, 2, "")
	why = "broken again"
	step(sandboxCheckKept-time.Second, 2, "")
	step(time.Second, 3, "broken again")
}

type fakeBackend struct {
	res sandbox.Result
	err error
}

func (fakeBackend) Name() string                               { return "restricted" }
func (fakeBackend) Isolation() sandbox.Isolation               { return sandbox.IsolationProcess }
func (fakeBackend) Probe(context.Context) sandbox.Capabilities { return sandbox.Capabilities{} }
func (f fakeBackend) Run(context.Context, sandbox.Command, sandbox.Policy) (sandbox.Result, error) {
	return f.res, f.err
}

func TestEnvAllowlist(t *testing.T) {
	parent := []string{"PATH=/bin", "HOME=/h", "LC_ALL=C", "GITHUB_TOKEN=t", "DATABASE_URL=postgres://u:p@h/db",
		"HTTPS_PROXY=http://u:p@proxy", "SSH_AUTH_SOCK=/s", "MY_TOOL_HOME=/opt/tool", "=C:=C:\\x"}
	for _, tc := range []struct {
		goos   string
		parent []string
		pass   []string
		want   []string
	}{
		{"linux", parent, nil, []string{"PATH", "HOME", "LC_ALL", "TZ"}},
		{"darwin", parent, []string{"MY_TOOL_HOME", "NOT_SET"}, []string{"PATH", "HOME", "LC_ALL", "MY_TOOL_HOME", "TZ"}},
		{"windows", []string{"Path=C:\\w", "SystemRoot=C:\\Windows", "psmodulepath=x", "ComSpec=cmd", "OPENAI_API_KEY=k", "My_Var=v"},
			[]string{"MY_VAR"}, []string{"Path", "SystemRoot", "psmodulepath", "ComSpec", "My_Var", "TZ"}},
		{"linux", []string{"Path=/bin"}, nil, []string{"TZ"}},
		{"linux", []string{"TZ=UTC", "PATH=/bin"}, nil, []string{"TZ", "PATH"}},
		{"windows", []string{"tz=UTC", "Path=x"}, nil, []string{"tz", "Path"}},
		{"linux", []string{"tz=UTC"}, nil, []string{"TZ"}},
	} {
		e := envAllowlistFrom(tc.goos, tc.parent, tc.pass, map[string]string{"X": "1"})
		if !e.Isolate || !slices.Equal(e.Pass, tc.want) || e.Set["X"] != "1" {
			t.Errorf("%s %v: %+v, want pass %v", tc.goos, tc.pass, e, tc.want)
		}
	}
}

func TestRunSandboxShell_EnvAllowlist(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell $VAR expansion assumes sh; skipping on windows")
	}
	resetExecProfiles(t)
	t.Setenv("CRON_PLAIN_VAR", "visible")
	t.Setenv("CRON_OTHER_VAR", "dropped")
	t.Setenv("CRON_API_KEY", "topsecret")
	defaultExecProfiles.Load(map[string]execProfileSetting{surfaceCronShell: {EnvPass: []string{"CRON_PLAIN_VAR"}}})

	data := t.TempDir()
	out, err := runSandboxShell(context.Background(),
		"echo P=$CRON_PLAIN_VAR O=$CRON_OTHER_VAR K=$CRON_API_KEY PATH=${PATH:+set}", resolveExecProfile(surfaceCronShell, "", data, data))
	if err != nil {
		t.Fatalf("runSandboxShell returned error: %v", err)
	}
	if !strings.Contains(out, "P=visible") || !strings.Contains(out, "PATH=set") {
		t.Errorf("env_pass and the safe set must reach the job; output=%q", out)
	}
	if strings.Contains(out, "dropped") || strings.Contains(out, "topsecret") {
		t.Errorf("a variable no allowlist names reached the job; output=%q", out)
	}
	if out != strings.TrimSpace(out) {
		t.Errorf("output not trimmed: %q", out)
	}
}

func countOccurrences(ss []string, want string) int {
	n := 0
	for _, s := range ss {
		if s == want {
			n++
		}
	}
	return n
}

func TestBuiltinDryRunBlocksNothing(t *testing.T) {
	restrictedOrSkip(t)
	resetExecProfiles(t)
	withBuiltinExec(t, "restricted", "")
	hub := logs.NewMemory(200)
	prev := logs.Default()
	logs.Install(hub)
	t.Cleanup(func() { logs.Install(prev) })

	off := false
	closed := t.TempDir()
	defaultExecProfiles.Load(map[string]execProfileSetting{
		"default":        {Enforce: &off, DenyRoots: []string{closed}},
		surfaceCronShell: {Enforce: &off, Network: "none"},
	})
	out := filepath.Join(closed, "made-on-host.txt")
	never := func(context.Context, string, string) bool { t.Fatal("a dry run must not ask"); return false }
	res, err := sandboxRunner("", "", never)(withExecSurface(context.Background(), surfaceCronExec), "echo hi > "+out, 30*time.Second)
	if err != nil || !strings.Contains(res, "sandbox dry-run") {
		t.Fatalf("os_exec: out=%q err=%v", res, err)
	}
	if b, err := os.ReadFile(out); err != nil || strings.TrimSpace(string(b)) != "hi" {
		t.Fatalf("the host re-run must have written the file: %q %v", b, err)
	}

	data := t.TempDir()
	dir, err := cronSandboxDir(data)
	if err != nil {
		t.Fatal(err)
	}
	p := resolveExecProfile(surfaceCronShell, "", data, dir)
	if p.Policy.Network != sandbox.NetNone {
		t.Fatalf("cron-shell network = %s, want none", p.Policy.Network)
	}
	if res, _ := runSandboxShell(context.Background(), "curl -sS -m 5 http://tenant-sandbox-probe.invalid/", p); !strings.Contains(res, "sandbox dry-run") {
		t.Fatalf("a cut lookup must re-run on the host in a dry run: %q", res)
	}
	home, _ := os.UserHomeDir()
	if res, err := runSandboxShell(context.Background(), "cd ~ && pwd -P", p); err != nil || res != mustEval(t, home) {
		t.Fatalf("a cron job's ~ must be the real home in a dry run: %q %v", res, err)
	}
	all, _ := hub.Snapshot()
	would := 0
	for _, e := range all {
		if e.Field("event") == "sandbox/2002" {
			would++
		}
	}
	if would != 2 {
		t.Errorf("want 2 would-refuse events (os_exec write, cron lookup), got %d", would)
	}

	on := true
	defaultExecProfiles.Load(map[string]execProfileSetting{"default": {Enforce: &on}})
	asked := false
	deny := func(context.Context, string, string) bool { asked = true; return false }
	blocked := filepath.Join(t.TempDir(), "never.txt")
	if _, err := sandboxRunner("", "", deny)(context.Background(), "echo hi > "+blocked, 30*time.Second); err == nil || !asked {
		t.Fatalf("enforcing, the write must ask and, denied, fail: err=%v asked=%v", err, asked)
	}
	if _, err := os.Stat(blocked); !os.IsNotExist(err) {
		t.Fatalf("a denied escalation wrote the file: %v", err)
	}
}

func mustEval(t *testing.T, p string) string {
	t.Helper()
	r, err := filepath.EvalSymlinks(p)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestRefusedPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX paths")
	}
	for _, tc := range []struct{ out, want string }{
		{"touch: /Users/me/Desktop/x.txt: Operation not permitted", "/Users/me/Desktop/x.txt"},
		{"sh: /Users/me/My Docs/out.log: Operation not permitted", "/Users/me/My Docs/out.log"},
		{"PermissionError: [Errno 1] Operation not permitted: '/srv/app/cache.db'", "/srv/app/cache.db"},
		{"Error: EPERM: operation not permitted, open '/srv/app/x.json'", "/srv/app/x.json"},
		{"fatal: Unable to create '/w/repo/.git/index.lock': Operation not permitted", "/w/repo/.git/index.lock"},
		{"touch: cannot touch '/home/u/notes.md': Read-only file system", "/home/u/notes.md"},
		{"sh: 1: cannot create /home/u/out.txt: Read-only file system", "/home/u/out.txt"},
		{"some noise\nmkdir: /opt/build: Operation not permitted\n", "/opt/build"},
		{"fatal: could not create work tree dir 'repo': Operation not permitted", ""},
		{"cat: /etc/x: No such file or directory", ""},
	} {
		if got := refusedPath(tc.out); got != tc.want {
			t.Errorf("refusedPath(%q) = %q, want %q", tc.out, got, tc.want)
		}
	}
}

func TestExceptionScope(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX paths")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip(err)
	}
	work := t.TempDir()
	real := mustEval(t, work)
	deny := t.TempDir()
	fs := func(out string) sandbox.Result {
		return sandbox.Result{Output: out, Violations: []sandbox.Violation{{Kind: "filesystem", Detail: "x"}}}
	}
	link := filepath.Join(t.TempDir(), "via-link")
	if err := os.Symlink(work, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	const system = "system folder, a drive or volume root"
	for _, tc := range []struct {
		name      string
		res       sandbox.Result
		scope, no string
	}{
		{"a file's folder", fs("touch: " + filepath.Join(work, "new.txt") + ": Operation not permitted"), real, ""},
		{"a folder itself", fs("mkdir: " + work + ": Operation not permitted"), real, ""},
		{"through a symlink: its real path", fs("touch: " + filepath.Join(link, "x") + ": Operation not permitted"), real, ""},
		{"a folder not there yet", fs("mkdir: " + filepath.Join(work, "a", "b") + ": Operation not permitted"), "", "does not exist yet"},
		{"inside a deny root", fs("cat: " + filepath.Join(deny, "k") + ": Operation not permitted"), "", "no exception opens"},
		{"a dotfile in home", fs("sh: " + filepath.Join(home, ".zshrc") + ": Operation not permitted"), "", "whole home folder"},
		{"network", sandbox.Result{Violations: []sandbox.Violation{{Kind: "network"}}}, "", "network"},
		{"no path", fs("Operation not permitted"), "", "no absolute path"},
		{"the root", fs("touch: /x: Operation not permitted"), "", system},
		{"a file in /etc", fs("sh: /etc/hosts: Operation not permitted"), "", system},
		{"a file in /tmp", fs("touch: '/tmp/x': Read-only file system"), "", system},
		{"/usr itself", fs("mkdir: /usr: Operation not permitted"), "", system},
		{"/Users, above every home", fs(`PermissionError: [Errno 1] Operation not permitted: '/Users/x.txt'`), "", ""},
		{"/dev", fs("sh: 1: cannot create /dev/evil: Read-only file system"), "", system},
	} {
		scope, why := exceptionScope(tc.res, []string{deny})
		if scope != tc.scope || !strings.Contains(why, tc.no) {
			t.Errorf("%s: scope %q (%q), want %q (%q)", tc.name, scope, why, tc.scope, tc.no)
		}
	}
}

func TestSystemScope(t *testing.T) {
	macLinks := map[string]string{"/etc": "/private/etc", "/tmp": "/private/tmp", "/var": "/private/var", "/sneaky": "/usr"}
	resolve := func(links map[string]string) func(string) string {
		return func(p string) string {
			if r, ok := links[p]; ok {
				return r
			}
			return p
		}
	}
	for _, tc := range []struct {
		goos, dir string
		want      bool
	}{
		{"linux", "/", true},
		{"linux", "/etc", true},
		{"linux", "/home", true},
		{"linux", "/srv", true},
		{"linux", "/run", true},
		{"linux", "/mnt/c", true},
		{"linux", "/home/me/proj", false},
		{"linux", "/opt/app/data", false},
		{"linux", "/var/lib/app", false},
		{"linux", "/mnt/c/Users/me/work", false},
		{"linux", "/Etc", false},
		{"darwin", "/private", true},
		{"darwin", "/private/etc", true},
		{"darwin", "/sneaky", true},
		{"darwin", "/USR", true},
		{"darwin", "/Applications", true},
		{"darwin", "/Volumes/Backup", true},
		{"darwin", "/System/Volumes/Data/Users", true},
		{"darwin", "/Users/me/Projects", false},
		{"darwin", "/private/var/folders/xy/T/job", false},
		{"darwin", "/Volumes/Backup/jobs", false},
		{"windows", `C:\`, true},
		{"windows", `D:\`, true},
		{"windows", `c:\windows`, true},
		{"windows", `C:\Program Files`, true},
		{"windows", `C:\Program Files (x86)`, true},
		{"windows", `C:\ProgramData`, true},
		{"windows", `C:\Users`, true},
		{"windows", `C:\Program Files\App`, false},
		{"windows", `C:\Users\me\Desktop`, false},
		{"windows", `D:\projects\x`, false},
	} {
		if got := systemScope(tc.goos, tc.dir, resolve(macLinks)); got != tc.want {
			t.Errorf("%s %q: %v, want %v", tc.goos, tc.dir, got, tc.want)
		}
	}
}

func TestLiveExceptions_SymlinkSwap(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation needs privileges on Windows")
	}
	resetExecProfiles(t)
	t.Cleanup(func() { defaultExecProfiles.LoadExceptions(nil) })
	hub := logs.NewMemory(50)
	prev := logs.Default()
	logs.Install(hub)
	t.Cleanup(func() { logs.Install(prev) })

	folder := filepath.Join(mustEval(t, t.TempDir()), "reports")
	if err := os.Mkdir(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	defaultExecProfiles.LoadExceptions(map[string][]string{surfaceCronShell: {folder}})
	if got := liveExceptions(surfaceCronShell); !slices.Equal(got, []string{folder}) {
		t.Fatalf("the saved folder must be live: %v", got)
	}

	home := mustEval(t, t.TempDir())
	if err := os.Remove(folder); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(home, folder); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	for i := 0; i < 2; i++ {
		if p := resolveExecProfile(surfaceCronShell, "", "", ""); slices.Contains(p.Policy.WriteRoots, folder) || slices.Contains(p.Policy.WriteRoots, home) {
			t.Fatalf("a swapped-in symlink must not become a write root: %v", p.Policy.WriteRoots)
		}
	}
	os.Remove(folder)
	if got := liveExceptions(surfaceCronShell); len(got) != 0 {
		t.Fatalf("a folder that is gone is not live: %v", got)
	}
	all, _ := hub.Snapshot()
	var whys []string
	for _, e := range all {
		if e.Field("event") == "sandbox/2006" {
			whys = append(whys, e.Field("why"))
		}
	}
	if len(whys) != 2 || !strings.Contains(whys[0], "now resolves to "+home) || !strings.Contains(whys[1], "no longer exists") {
		t.Fatalf("want one warning per drift, once each: %q", whys)
	}
}

func TestExceptionDrift(t *testing.T) {
	dirInfo, _ := os.Stat(t.TempDir())
	fileInfo, _ := os.Stat(os.Args[0])
	for _, tc := range []struct {
		goos, p, resolved string
		err               error
		info              os.FileInfo
		want              string
	}{
		{"linux", "/srv/x", "/srv/x", nil, dirInfo, ""},
		{"linux", "/srv/x", "/home/me", nil, dirInfo, "now resolves to /home/me"},
		{"linux", "/srv/x", "", os.ErrNotExist, nil, "no longer exists"},
		{"linux", "/srv/x", "/srv/x", nil, fileInfo, "no longer a folder"},
		{"windows", `c:\tenant\out`, `C:\Tenant\out`, nil, dirInfo, ""},
		{"linux", "/srv/X", "/srv/x", nil, dirInfo, "now resolves to"},
	} {
		eval := func(string) (string, error) { return tc.resolved, tc.err }
		stat := func(string) (os.FileInfo, error) { return tc.info, nil }
		if got := exceptionDrift(tc.goos, tc.p, eval, stat); !strings.Contains(got, tc.want) || (tc.want == "") != (got == "") {
			t.Errorf("%s %q → %q: %q, want %q", tc.goos, tc.p, tc.resolved, got, tc.want)
		}
	}
}

func TestExecExceptions_LoadAndResolve(t *testing.T) {
	resetExecProfiles(t)
	t.Cleanup(func() { defaultExecProfiles.LoadExceptions(nil) })
	dir := mustEval(t, t.TempDir())
	n, skipped := defaultExecProfiles.LoadExceptions(map[string][]string{
		surfaceDiscord: {dir, "relative/x"},
		"bogus":        {dir},
	})
	if n != 1 || len(skipped) != 2 {
		t.Fatalf("applied %d, skipped %v; want 1 applied, 2 skipped", n, skipped)
	}
	other := filepath.Join(t.TempDir(), "w")
	defaultExecProfiles.Load(map[string]execProfileSetting{"default": {WriteRoots: []string{other}}})
	if p := resolveExecProfile(surfaceDiscord, "", "", ""); !slices.Equal(p.Policy.WriteRoots, []string{other, dir}) {
		t.Errorf("discord write roots = %v, want the profile's then the exception", p.Policy.WriteRoots)
	}
	if p := resolveExecProfile(surfaceLocal, "", "", ""); slices.Contains(p.Policy.WriteRoots, dir) {
		t.Errorf("an exception for discord leaked to local: %v", p.Policy.WriteRoots)
	}
}

func TestApproveAlwaysOnEscalationSavesScopedException(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX paths")
	}
	resetExecProfiles(t)
	t.Cleanup(func() { defaultExecProfiles.LoadExceptions(nil); persistExecException = nil })
	cfg := t.TempDir()
	stg := &settings{Tools: map[string]bool{}}
	var mu sync.Mutex
	loadExecSettings(&commonFlags{cfgDir: cfg, dataDir: t.TempDir(), agent: "main"}, &pluginFlags{}, stg, &mu, func(string) {})

	b := newApprovalBroker(nil)
	b.SetRules(nil)
	b.SetAsk(func(context.Context, tui.ApprovalRequest) tui.ApprovalDecision { return tui.ApproveAlways })
	work := mustEval(t, t.TempDir())
	refused := sandbox.Result{ExitCode: 1, Output: "touch: " + filepath.Join(work, "a.txt") + ": Operation not permitted",
		Violations: []sandbox.Violation{{Kind: "filesystem", Detail: "x"}}}
	var detail string
	confirm := func(ctx context.Context, action, d string) bool { detail = d; return b.Confirm(ctx, action, d) }
	esc := execEscalator(confirm, sandbox.Policy{}, sandbox.Host())
	if !esc(context.Background(), sandbox.Command{Shell: "touch a.txt", Surface: surfaceDiscord}, refused) {
		t.Fatal("always approves this run")
	}
	if !strings.Contains(detail, "lets discord commands write under "+work) {
		t.Errorf("the prompt must say what always saves: %q", detail)
	}
	if got := b.Modes()[catSandbox]; got != modeAsk.String() {
		t.Fatalf("always on an escalation opened the sandbox category: %s", got)
	}
	saved, err := loadSettings(cfg, "main")
	if err != nil || !slices.Equal(saved.ExecExceptions[surfaceDiscord], []string{work}) {
		t.Fatalf("exec_exceptions on disk = %v (err %v), want discord: [%s]", saved.ExecExceptions, err, work)
	}
	if p := resolveExecProfile(surfaceDiscord, "", "", ""); !slices.Contains(p.Policy.WriteRoots, work) {
		t.Errorf("the exception is not live: %v", p.Policy.WriteRoots)
	}

	net := sandbox.Result{ExitCode: 6, Output: "curl: (6) Could not resolve host: x", Violations: []sandbox.Violation{{Kind: "network"}}}
	if !esc(context.Background(), sandbox.Command{Shell: "curl x", Surface: surfaceLocal}, net) {
		t.Fatal("always approves this run")
	}
	if !strings.Contains(detail, "approves this time only") {
		t.Errorf("the prompt must say always saves nothing here: %q", detail)
	}
	if saved, _ := loadSettings(cfg, "main"); len(saved.ExecExceptions) != 1 || b.Modes()[catSandbox] != modeAsk.String() {
		t.Errorf("a network refusal saved something: %v, sandbox %s", saved.ExecExceptions, b.Modes()[catSandbox])
	}
}

func TestExecException_OnlyFromTheEscalation(t *testing.T) {
	t.Cleanup(func() { persistExecException = nil })
	var calls int
	persistExecException = func(string, string) error { calls++; return nil }
	ctx := context.WithValue(context.Background(), execExceptionKey{}, execException{surface: surfaceLocal, path: "/tmp"})
	b := newApprovalBroker(nil)
	b.SetRules(nil)
	b.SetAsk(func(context.Context, tui.ApprovalRequest) tui.ApprovalDecision { return tui.ApproveAlways })
	if !b.Confirm(ctx, "os_exec", "ls") || calls != 0 {
		t.Fatalf("always on os_exec saved an exception (calls=%d)", calls)
	}
	saveExecException(context.Background())
	if calls != 0 {
		t.Fatal("the hook saved an exception with no escalation in its context")
	}
}

func TestWithSandboxBanner(t *testing.T) {
	if got := withSandboxBanner("all good", 0); got != "all good" {
		t.Errorf("no violations must leave the summary alone: %q", got)
	}
	if got := withSandboxBanner("brief", 3); !strings.HasPrefix(got, "🛡 SANDBOX: 3 sandbox violation(s) since the last run") || !strings.HasSuffix(got, "\n\nbrief") {
		t.Errorf("banner = %q", got)
	}
}

func TestSandboxViolationsSince(t *testing.T) {
	keepLogDefaults(t)
	hub := openBootTestHub(t, t.TempDir())
	logs.Install(hub)
	ctx := context.Background()
	kv := []any{"surface", surfaceCronShell, "backend", "restricted", "command", "x", "exit", 1, "violations", "filesystem: x"}
	sandbox.Refused.Log(ctx, kv...)
	sandbox.WouldRefuse.Log(ctx, kv...)
	sandbox.Escalated.Log(ctx, kv...)
	sandbox.ExceptionSaved.Log(ctx, "surface", surfaceLocal, "path", "/tmp")
	if err := hub.Flush(); err != nil {
		t.Fatal(err)
	}
	count := sandboxViolationsSince(hub)
	if n := count(time.Now().Add(-time.Hour)); n != 3 {
		t.Errorf("violations in the last hour = %d, want 3", n)
	}
	if n := count(time.Now().Add(time.Hour)); n != 0 {
		t.Errorf("violations since a later run = %d, want 0", n)
	}
	if n := sandboxViolationsSince(logs.NewMemory(10))(time.Time{}); n != 0 {
		t.Errorf("no store counts nothing, got %d", n)
	}
}

func TestContainerOptions(t *testing.T) {
	data := t.TempDir()
	c := &commonFlags{dataDir: data, lc: &launchConfig{}}
	if o := containerOptions(c, false); o != (sandbox.ContainerOptions{}) {
		t.Fatalf("nothing configured should be the zero options, got %+v", o)
	}
	c.lc.Container.Endpoint = "  ssh://ops@build-host "
	c.lc.Container.TLSCertDir = filepath.Join(data, "certs")
	o := containerOptions(c, false)
	if o.Endpoint != "ssh://ops@build-host" || o.TLSCertDir != filepath.Join(data, "certs") || o.Instance != "" {
		t.Fatalf("containerOptions = %+v", o)
	}
	if o := containerOptions(c, true); o.Instance != sandbox.InstanceID(data) || o.Endpoint != "ssh://ops@build-host" {
		t.Fatalf("serve's options = %+v", o)
	}
	if o := containerOptions(&commonFlags{dataDir: data}, false); o != (sandbox.ContainerOptions{}) {
		t.Fatalf("no launch config should be the zero options, got %+v", o)
	}
}

func TestLoad_ContainerGrantOverlappingAProtectedFolder(t *testing.T) {
	root := t.TempDir()
	cfg, data := filepath.Join(root, "home", "cfg"), filepath.Join(root, "home", "data")
	work, own := filepath.Join(root, "work"), filepath.Join(root, "work", "private")
	for _, d := range []string{cfg, data, work, own} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	old := defaultExecProfiles.Snapshot()
	oldCfg, oldData := defaultExecProfiles.dirs()
	t.Cleanup(func() {
		defaultExecProfiles.SetDirs(oldCfg, oldData)
		defaultExecProfiles.Load(old)
	})
	defaultExecProfiles.SetDirs(cfg, data)

	cases := []struct {
		name    string
		entry   execProfileSetting
		refused string
	}{
		{"a grant that contains the config and data dirs", execProfileSetting{Backend: "container", ReadRoots: []string{filepath.Join(root, "home")}}, "read_roots"},
		{"a grant that is the data dir", execProfileSetting{Backend: "container", WriteRoots: []string{data}}, "write_roots"},
		{"a grant inside the config dir", execProfileSetting{Backend: "container", ReadRoots: []string{filepath.Join(cfg, "soul")}}, "read_roots"},
		{"a grant that contains the entry's own deny root", execProfileSetting{Backend: "container", WriteRoots: []string{work}, DenyRoots: []string{own}}, "write_roots"},
		{"an unrelated folder", execProfileSetting{Backend: "container", ReadRoots: []string{work}, WriteRoots: []string{work}}, ""},
		{"the same grant on the host backend", execProfileSetting{Backend: "host", ReadRoots: []string{filepath.Join(root, "home")}}, ""},
		{"the same grant with no backend named", execProfileSetting{ReadRoots: []string{filepath.Join(root, "home")}}, ""},
	}
	for _, c := range cases {
		n, skipped := defaultExecProfiles.Load(map[string]execProfileSetting{"cron-shell": c.entry})
		if c.refused == "" {
			if n != 1 || len(skipped) != 0 {
				t.Errorf("%s: loaded %d, skipped %v; want it to load", c.name, n, skipped)
			}
			continue
		}
		if n != 0 || len(skipped) != 1 || !strings.Contains(skipped[0], "exec_profiles.cron-shell: "+c.refused) || !strings.Contains(skipped[0], "may never mount") {
			t.Errorf("%s: loaded %d, skipped %v; want one refusal naming %s", c.name, n, skipped, c.refused)
		}
		if _, live := defaultExecProfiles.Snapshot()["cron-shell"]; live {
			t.Errorf("%s: the refused entry is live", c.name)
		}
	}
}

func TestValidateExecProfileSetting_ContainerHasNoDryRun(t *testing.T) {
	off, on := false, true
	err := validateExecProfileSetting("local", execProfileSetting{Backend: "container", Enforce: &off})
	if err == nil || !strings.Contains(err.Error(), "no dry run") {
		t.Fatalf("expected the dry-run refusal, got %v", err)
	}
	if err := validateExecProfileSetting("local", execProfileSetting{Backend: "container", Enforce: &on}); err != nil {
		t.Fatalf("enforce true must be accepted: %v", err)
	}
	if err := validateExecProfileSetting("cron-shell", execProfileSetting{Backend: "container"}); err != nil {
		t.Fatalf("enforce unset must be accepted: %v", err)
	}
	if err := validateExecProfileSetting("cron-shell", execProfileSetting{Backend: "restricted", Enforce: &off}); err != nil {
		t.Fatalf("a dry run on restricted stays allowed: %v", err)
	}
}

func TestSecretLookingEnv(t *testing.T) {
	got := secretLookingEnv([]string{"JAVA_HOME", "MY_SERVICE_TOKEN", "DB_PASSWORD", "BUILD_API_KEY", "ssh_auth_sock",
		"KEYBOARD_LAYOUT", "MONKEY", "LANG", "HTTPS_PROXY", "MY_SERVICE_TOKEN", "DEPLOY-PAT", "SITE_COOKIE", "APP_PRIVATE_PEM"})
	want := []string{"MY_SERVICE_TOKEN", "DB_PASSWORD", "BUILD_API_KEY", "ssh_auth_sock", "DEPLOY-PAT", "SITE_COOKIE", "APP_PRIVATE_PEM"}
	if !slices.Equal(got, want) {
		t.Errorf("secretLookingEnv = %v, want %v", got, want)
	}
	if secretLookingEnv(nil) != nil {
		t.Error("no names must give no hint")
	}

	resetExecProfiles(t)
	defaultExecProfiles.Load(map[string]execProfileSetting{
		"default":        {EnvPass: []string{"JAVA_HOME", "MY_SERVICE_TOKEN"}},
		surfaceCronShell: {EnvPass: []string{"JAVA_HOME"}},
	})
	cfg, data := t.TempDir(), t.TempDir()
	probes := probeExecSurfaces(context.Background(), cfg, data)
	lines := envSecretLines(probes)
	if len(lines) != 1 || !strings.Contains(lines[0], "env_pass forwards MY_SERVICE_TOKEN") || strings.Contains(lines[0], "JAVA_HOME") {
		t.Fatalf("lines = %q, want one line naming only the credential-looking name", lines)
	}
	if strings.HasPrefix(lines[0], surfaceCronShell+",") || strings.Contains(lines[0], ", "+surfaceCronShell+":") || strings.Contains(lines[0], ", "+surfaceCronShell+",") {
		t.Errorf("cron-shell has its own entry without the name, but is in the line: %s", lines[0])
	}
	t.Setenv("MY_SERVICE_TOKEN", "x")
	if p := resolveExecProfile(surfaceLocal, cfg, data, ""); !slices.Contains(p.Policy.Env.Pass, "MY_SERVICE_TOKEN") {
		t.Errorf("the hinted name was dropped from the environment: %v", p.Policy.Env.Pass)
	}
}

type refusingBox struct{ sandbox.Backend }

func (refusingBox) Isolation() sandbox.Isolation { return sandbox.IsolationContainer }

type grantingBox struct{ refusingBox }

func (grantingBox) RunGranted(context.Context, sandbox.Command, sandbox.Policy, sandbox.Result) (sandbox.Result, error) {
	return sandbox.Result{}, nil
}

func TestAskingToLeaveTheSandboxNamesTheFolder(t *testing.T) {
	here, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	plain, granting := refusingBox{sandbox.Host()}, grantingBox{refusingBox{sandbox.Host()}}
	for _, tc := range []struct {
		name, kind, dir string
		be              sandbox.Backend
		want            string
		start           string
	}{
		{"rerun on the host", "filesystem", "", plain, "In the folder " + here, ""},
		{"rerun on the host, folder set", "filesystem", "/srv/run", plain, "In the folder /srv/run", ""},
		{"one more grant, inside", "filesystem", "", granting, "In a new empty folder inside the sandbox", ""},
		{"one more grant, folder set", "network", "/srv/run", granting, "In the folder /srv/run", ""},
		{"a refused program goes to the host", "program", "", granting, "In the folder " + here, ""},
		{"the folder the command started in", "filesystem", "/srv/run", plain, "In the folder /srv/start", "/srv/start"},
	} {
		var note string
		ask := execEscalator(func(ctx context.Context, _, _ string) bool { note = model.AskNote(ctx); return false }, sandbox.Policy{WorkDir: tc.dir, StartDir: tc.start}, tc.be)
		ctx := model.WithAskNote(context.Background(), osys.FolderNote(""))
		ask(ctx, sandbox.Command{Shell: "make"}, sandbox.Result{Violations: []sandbox.Violation{{Kind: tc.kind, Detail: "x"}}})
		if note != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, note, tc.want)
		}
	}
}

func TestAContainerGrantOverAMachineFolderLoadsAndIsRefusedAtRunTime(t *testing.T) {
	machine := sandbox.MachineSecretRoots()
	if len(machine) == 0 {
		t.Skip("no machine folders are listed on this system")
	}
	old := defaultExecProfiles.Snapshot()
	t.Cleanup(func() { defaultExecProfiles.Load(old) })
	for _, grant := range []string{"/Library", "/Library/Application Support"} {
		n, skipped := defaultExecProfiles.Load(map[string]execProfileSetting{surfaceLocal: {Backend: "container", ReadRoots: []string{grant}}})
		p := resolveExecProfile(surfaceLocal, "", "", t.TempDir())
		if n != 1 || len(skipped) != 0 || p.Backend != "container" || !p.Policy.Enforce {
			t.Errorf("%s: loaded %d, skipped %v, backend %s, enforce %v; want an enforced container", grant, n, skipped, p.Backend, p.Policy.Enforce)
		}
		for _, root := range machine {
			if !slices.Contains(p.Policy.DenyRoots, root) {
				t.Errorf("%s: %s is not in the deny roots %v", grant, root, p.Policy.DenyRoots)
			}
		}
		be := sandbox.Container(sandbox.ContainerOptions{CLI: filepath.Join(t.TempDir(), "no-engine")})
		if _, err := be.Run(context.Background(), sandbox.Command{Shell: "true"}, p.Policy); err == nil || !strings.Contains(err.Error(), "overlaps the deny root") {
			t.Errorf("%s: the container backend must refuse the command, got %v", grant, err)
		}
	}
}

func TestAContainerGrantOverASecretFileFailsClosed(t *testing.T) {
	resetExecProfiles(t)
	keys := t.TempDir()
	key := filepath.Join(keys, "dashboard.key")
	if err := os.WriteFile(key, []byte("s3cret"), 0o600); err != nil {
		t.Fatal(err)
	}
	cli := sandbox.ContainerOptions{CLI: filepath.Join(t.TempDir(), "no-engine")}
	sandbox.SetContainerDefaults(cli)
	t.Cleanup(func() { sandbox.SetContainerDefaults(sandbox.ContainerOptions{}) })
	defaultExecProfiles.SetSecrets([]string{key})
	n, skipped := defaultExecProfiles.Load(map[string]execProfileSetting{surfaceLocal: {Backend: "container", ReadRoots: []string{keys}}})
	p := resolveExecProfile(surfaceLocal, "", "", t.TempDir())
	if n != 1 || len(skipped) != 0 || p.Backend != "container" || !p.Policy.Enforce {
		t.Fatalf("loaded %d, skipped %v, backend %s, enforce %v; want an enforced container", n, skipped, p.Backend, p.Policy.Enforce)
	}
	if _, err := sandbox.Container(cli).Run(context.Background(), sandbox.Command{Shell: "true"}, p.Policy); err == nil || !strings.Contains(err.Error(), "overlaps the deny root") {
		t.Errorf("the container backend must refuse the command, got %v", err)
	}
	marker := filepath.Join(t.TempDir(), "ran.txt")
	ask := func(context.Context, string, string) bool {
		t.Error("asked to leave a sandbox that never started")
		return true
	}
	if out, err := sandboxRunner("", "", ask)(context.Background(), "echo hi > "+marker, 10*time.Second); err == nil {
		t.Errorf("the command ran: %q", out)
	}
	if exists(marker) {
		t.Error("the command ran on the host")
	}
}
