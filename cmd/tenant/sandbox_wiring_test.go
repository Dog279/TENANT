package main

import (
	"context"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	stdreflect "reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"tenant/internal/config"
	"tenant/internal/plugins/osys"
	"tenant/internal/sandbox"
	"tenant/internal/tui"
)

func resetExecProfiles(t *testing.T) {
	t.Helper()
	t.Cleanup(func() {
		defaultExecProfiles.Load(nil)
		defaultExecProfiles.SetSecrets(nil)
		defaultExecProfiles.SetDirs("", "")
	})
}

func restrictedOrSkip(t *testing.T) {
	t.Helper()
	if _, err := sandbox.Restricted(); err != nil {
		t.Skipf("no restricted backend on this OS: %v", err)
	}
}

func TestExecSurface_ContextStamp(t *testing.T) {
	ctx := context.Background()
	if got := execSurfaceFrom(ctx); got != surfaceLocal {
		t.Fatalf("unstamped ctx = %q, want local", got)
	}
	d := withExecSurface(ctx, surfaceDiscord)
	child, cancel := context.WithCancel(d)
	defer cancel()
	if got := execSurfaceFrom(child); got != surfaceDiscord {
		t.Fatalf("derived ctx lost the surface: %q", got)
	}
}

func TestInheritExecSurface_SubAgentKeepsParentSurface(t *testing.T) {
	base := context.Background()
	turn := withExecSurface(context.Background(), surfaceDiscord)
	if got := execSurfaceFrom(inheritExecSurface(base, turn)); got != surfaceDiscord {
		t.Fatalf("sub-agent base ctx must keep the parent's surface, got %q", got)
	}
	if got := execSurfaceFrom(inheritExecSurface(base, context.Background())); got != surfaceLocal {
		t.Fatalf("an unstamped parent leaves the sub-agent local, got %q", got)
	}
}

func TestExecProfileStore_LoadValidates(t *testing.T) {
	resetExecProfiles(t)
	n, skipped := defaultExecProfiles.Load(map[string]execProfileSetting{
		"cron-shell": {Backend: "restricted", Network: "none"},
		"default":    {Backend: "host"},
		"bogus":      {Backend: "restricted"},
		"discord":    {Backend: "bogus-backend"},
		"imessage":   {Network: "sideways"},
		"local":      {WriteRoots: []string{"relative/dir"}},
		"cron-exec":  {MaxPIDs: -1},
	})
	if n != 2 || len(skipped) != 5 {
		t.Fatalf("applied %d, skipped %v; want 2 applied, 5 skipped", n, skipped)
	}
	for _, want := range []string{"unknown surface", "unknown backend", "unknown network", "must be absolute", "must not be negative"} {
		if !strings.Contains(strings.Join(skipped, "\n"), want) {
			t.Errorf("skip messages should mention %q: %v", want, skipped)
		}
	}
}

func TestResolveExecProfile_AppliesOverrides(t *testing.T) {
	resetExecProfiles(t)
	off := false
	secrets := filepath.Join(t.TempDir(), "secrets")
	defaultExecProfiles.Load(map[string]execProfileSetting{
		"cron-shell": {
			Backend: "restricted", Enforce: &off, Network: "none",
			WriteRoots: []string{"~/tenant-out"}, DenyRoots: []string{secrets},
			EnvPass: []string{"PATH"}, EnvSet: map[string]string{"LANG": "C"},
			CPUSeconds: 30, MemoryMB: 512, MaxPIDs: 64,
		},
	})
	cfg, data := t.TempDir(), t.TempDir()
	p := resolveExecProfile(surfaceCronShell, cfg, data, "/work")
	home, _ := os.UserHomeDir()

	if p.Backend != "restricted" || p.Policy.Enforce || p.Policy.Network != sandbox.NetNone || p.Policy.WorkDir != "/work" {
		t.Fatalf("override not applied: %+v", p)
	}
	if !stdreflect.DeepEqual(p.Policy.WriteRoots, []string{filepath.Join(home, "tenant-out")}) {
		t.Errorf("~ not expanded in write roots: %v", p.Policy.WriteRoots)
	}
	for _, must := range []string{cfg, data, secrets, filepath.Join(home, ".ssh"), filepath.Join(home, ".aws")} {
		if !hasString(p.Policy.DenyRoots, must) {
			t.Errorf("deny roots missing %q: %v", must, p.Policy.DenyRoots)
		}
	}
	if !p.Policy.Env.Isolate || p.Policy.Env.Set["LANG"] != "C" || !hasString(p.Policy.Env.Pass, "PATH") {
		t.Errorf("env allowlist not applied: %+v", p.Policy.Env)
	}
	if p.Policy.Limits.CPU != 30*time.Second || p.Policy.Limits.MemoryBytes != 512<<20 || p.Policy.Limits.MaxPIDs != 64 {
		t.Errorf("limits not applied: %+v", p.Policy.Limits)
	}
	if hp := resolveExecProfile(surfaceLocal, cfg, data, ""); hasString(hp.Policy.DenyRoots, filepath.Join(home, ".ssh")) {
		t.Errorf("host profile should keep the built-in deny set only: %v", hp.Policy.DenyRoots)
	}
}

func TestResolveExecProfile_EnvAllowlistOnEveryBackend(t *testing.T) {
	resetExecProfiles(t)
	t.Setenv("TENANT_TEST_API_KEY", "leak-me")
	t.Setenv("TENANT_TEST_DB_URL", "postgres://u:pw@h/db")
	defaultExecProfiles.Load(map[string]execProfileSetting{"discord": {Backend: "restricted"}, "local": {Backend: "host"}})
	for _, surface := range []string{surfaceDiscord, surfaceLocal, surfaceCronShell} {
		p := resolveExecProfile(surface, "", "", "")
		if !p.Policy.Env.Isolate || hasString(p.Policy.Env.Pass, "TENANT_TEST_API_KEY") ||
			hasString(p.Policy.Env.Pass, "TENANT_TEST_DB_URL") || !slices.ContainsFunc(p.Policy.Env.Pass, func(n string) bool { return strings.EqualFold(n, "PATH") }) {
			t.Fatalf("%s (%s): the env must be the allowlist: %+v", surface, p.Backend, p.Policy.Env)
		}
	}
}

func TestWithBackend_ForcedRestrictedGetsConfinedDefaults(t *testing.T) {
	resetExecProfiles(t)
	home, _ := os.UserHomeDir()
	p := withBackend(resolveExecProfile(surfaceCronShell, "", "", ""), "restricted")
	if p.Backend != "restricted" || !hasString(p.Policy.DenyRoots, filepath.Join(home, ".ssh")) || !p.Policy.Env.Isolate {
		t.Fatalf("a forced restricted run must carry the confined defaults (credential deny + scrubbed env): %+v", p)
	}
	if h := withBackend(p, "host"); h.Backend != "host" {
		t.Fatalf("withBackend(host) = %q", h.Backend)
	}
}

func TestResolveExecProfile_SurfaceEntryBeatsDefault(t *testing.T) {
	resetExecProfiles(t)
	defaultExecProfiles.Load(map[string]execProfileSetting{
		"default": {Backend: "restricted"},
		"local":   {Backend: "host"},
	})
	if b := resolveExecProfile(surfaceLocal, "", "", "").Backend; b != "host" {
		t.Errorf("local's own entry must win, got %q", b)
	}
	if b := resolveExecProfile(surfaceDiscord, "", "", "").Backend; b != "restricted" {
		t.Errorf("surfaces without an entry take default, got %q", b)
	}
	defaultExecProfiles.Load(nil)
	if p := resolveExecProfile(surfaceDiscord, "", "", ""); p.Backend != "host" || p.Policy.Enforce {
		t.Errorf("no overrides ⇒ the built-in backend (pinned host in tests) in dry run, got %+v", p)
	}
}

func TestProfileRunner_HostMatchesRealRunner(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh-based comparison; the Windows shell path is covered by osys tests")
	}
	cfg := osys.Config{ExecTimeout: 200 * time.Millisecond}
	legacy, err := osys.Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Runner = profileRunner(resolveExecProfile(surfaceLocal, "", "", ""), surfaceLocal, nil)
	seam, err := osys.Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, cmd := range []string{"echo hello", "echo out; exit 3", "echo boom >&2; exit 1", "sleep 5"} {
		lo, le := legacy.Exec(context.Background(), cmd, 0)
		so, se := seam.Exec(context.Background(), cmd, 0)
		if lo != so || errText(le) != errText(se) {
			t.Errorf("%q: legacy=(%q, %q) seam=(%q, %q)", cmd, lo, errText(le), so, errText(se))
		}
	}
}

func errText(err error) string {
	if err == nil {
		return "<nil>"
	}
	return err.Error()
}

func TestCronShellArgv_CmdOnWindows(t *testing.T) {
	for goos, want := range map[string][]string{
		"windows": {"cmd", "/C", "dir"},
		"linux":   {"sh", "-c", "dir"},
		"darwin":  {"sh", "-c", "dir"},
	} {
		if got := cronShellArgvFor(goos, "dir"); !stdreflect.DeepEqual(got, want) {
			t.Errorf("%s: %v, want %v", goos, got, want)
		}
	}
}

func TestRunSandboxShell_ExitTextParity(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh-based")
	}
	_, err := runSandboxShell(context.Background(), "exit 3", resolveExecProfile(surfaceCronShell, "", t.TempDir(), t.TempDir()))
	if err == nil || err.Error() != "command failed: exit status 3" {
		t.Fatalf("want the pre-seam text \"command failed: exit status 3\", got %v", err)
	}
}

func TestCategorize_ExecUnsandboxedHasItsOwnCategory(t *testing.T) {
	if got := categorize(actionExecUnsandboxed); got != catSandbox {
		t.Fatalf("categorize(%q) = %q, want %q", actionExecUnsandboxed, got, catSandbox)
	}
}

func TestBroker_SessionGrantOnEscalationDoesNotGrantDestructive(t *testing.T) {
	b := newApprovalBroker(nil)
	b.SetRules(nil)
	b.SetAsk(func(context.Context, tui.ApprovalRequest) tui.ApprovalDecision { return tui.ApproveSession })
	if !b.Confirm(context.Background(), actionExecUnsandboxed, "cat x  [SANDBOX REFUSED: ...]") {
		t.Fatal("the escalation itself was approved for the session")
	}
	asked := false
	b.SetAsk(func(context.Context, tui.ApprovalRequest) tui.ApprovalDecision { asked = true; return tui.DenyOnce })
	if b.Confirm(context.Background(), "os_exec_dangerous", "rm -rf /  [DANGER]") || !asked {
		t.Fatalf("a session grant on a sandbox escalation must not pre-approve destructive actions (asked=%v)", asked)
	}
	asked = false
	if !b.Confirm(context.Background(), actionExecUnsandboxed, "cat y") || asked {
		t.Fatalf("further escalations should ride the session grant (asked=%v)", asked)
	}
}

func TestCronExecApprover_DeniesSandboxEscalation(t *testing.T) {
	if cronExecApprover(t.TempDir(), t.TempDir())(context.Background(), actionExecUnsandboxed, "cat x") {
		t.Fatal("an unattended job must never re-run a refused command outside the sandbox")
	}
}

func TestExecProfileStore_RejectsUnenforcedAllowlist(t *testing.T) {
	resetExecProfiles(t)
	n, skipped := defaultExecProfiles.Load(map[string]execProfileSetting{
		"discord":  {Backend: "restricted", Network: "allowlist"},
		"imessage": {Backend: "restricted", Allow: []string{"example.com"}},
	})
	if n != 0 || len(skipped) != 2 || !strings.Contains(strings.Join(skipped, " "), "not enforced yet") {
		t.Fatalf("an allowlist must be rejected until something enforces it: n=%d skipped=%v", n, skipped)
	}
}

func TestApplySettingsFile_ReloadsExecProfiles(t *testing.T) {
	resetExecProfiles(t)
	cfg := t.TempDir()
	rules := newToolRules()
	broker := newApprovalBroker(nil)
	broker.SetRules(rules)
	var mu sync.Mutex
	stg := &settings{Tools: map[string]bool{}}

	t.Cleanup(func() { defaultExecProfiles.LoadExceptions(nil) })
	body := `{"tools":{},"exec_profiles":{"cron-shell":{"backend":"restricted","network":"none"},"bogus":{"backend":"host"}},` +
		`"exec_exceptions":{"discord":["~/tenant-out"]}}`
	if err := os.WriteFile(filepath.Join(cfg, "settings.main.json"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	got := applySettingsFile(cfg, "main", broker, rules, &mu, stg)
	if !strings.Contains(got, "1 exec profile(s) (1 invalid skipped") || !strings.Contains(got, "1 sandbox exception(s)") {
		t.Fatalf("summary = %q", got)
	}
	if p, ok := defaultExecProfiles.lookup(surfaceCronShell); !ok || p.Backend != "restricted" {
		t.Fatalf("the edited profile must be live: %+v ok=%v", p, ok)
	}
	if home, _ := os.UserHomeDir(); !hasString(defaultExecProfiles.exceptions(surfaceDiscord), filepath.Join(home, "tenant-out")) {
		t.Fatalf("the edited exception must be live, ~ expanded: %v", defaultExecProfiles.exceptions(surfaceDiscord))
	}
	if len(stg.ExecProfiles) != 2 || len(stg.ExecExceptions) != 1 {
		t.Errorf("stg must track the FILE (invalid entry kept, so a save never deletes it): %v %v", stg.ExecProfiles, stg.ExecExceptions)
	}
	if again := applySettingsFile(cfg, "main", broker, rules, &mu, stg); again != "" {
		t.Errorf("unchanged file must be a no-op, got %q", again)
	}
}

func TestCronExecApprover_ResolvedSelfModificationGuard(t *testing.T) {
	cfg, data := t.TempDir(), t.TempDir()
	ap := cronExecApprover(cfg, data)
	ctx := context.Background()

	link := filepath.Join(t.TempDir(), "innocent")
	if err := os.Symlink(cfg, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	dotdot := filepath.Dir(cfg) + string(filepath.Separator) + "elsewhere" + string(filepath.Separator) + ".." +
		string(filepath.Separator) + filepath.Base(cfg) + string(filepath.Separator) + "config.json"

	for _, detail := range []string{
		"OVERWRITE existing file " + filepath.Join(link, "config.json"),
		"write " + dotdot,
	} {
		if mentionsDir(detail, cfg) || mentionsDir(detail, data) {
			t.Fatalf("test construction: %q must evade the substring check", detail)
		}
		if ap(ctx, "os_write", detail) {
			t.Errorf("approver allowed a write that resolves into the config dir: %q", detail)
		}
	}
	if !ap(ctx, "os_write", "write "+filepath.Join(t.TempDir(), "report.txt")) {
		t.Error("a benign write must still be allowed")
	}
}

func secretFixture(t *testing.T) (dir, file string) {
	dir = t.TempDir()
	file = filepath.Join(dir, "secret.txt")
	if err := os.WriteFile(file, []byte("S3CRET-VALUE"), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir, file
}

func TestProfileRunner_RefusalEscalatesThroughConfirm(t *testing.T) {
	restrictedOrSkip(t)
	dir, file := secretFixture(t)
	p := execProfile{Backend: "restricted", Policy: sandbox.Policy{WorkDir: t.TempDir(), DenyRoots: []string{dir}, Enforce: true}}

	var action, detail string
	deny := func(_ context.Context, a, d string) bool { action, detail = a, d; return false }
	out, err := profileRunner(p, surfaceLocal, deny)(context.Background(), "cat "+file, 10*time.Second)
	if action != actionExecUnsandboxed || !strings.Contains(detail, "SANDBOX REFUSED") {
		t.Fatalf("refusal must escalate as %s with the refusal named; got action=%q detail=%q", actionExecUnsandboxed, action, detail)
	}
	if err == nil || !strings.Contains(err.Error(), "sandbox refused") || strings.Contains(out, "S3CRET") {
		t.Fatalf("denied escalation must stay confined and name the refusal: out=%q err=%v", out, err)
	}

	allow := func(context.Context, string, string) bool { return true }
	out, err = profileRunner(p, surfaceLocal, allow)(context.Background(), "cat "+file, 10*time.Second)
	if err != nil || !strings.Contains(out, "S3CRET-VALUE") || !strings.Contains(out, "OUTSIDE the sandbox after approval") {
		t.Fatalf("approved escalation must re-run on the host and say so: out=%q err=%v", out, err)
	}
}

func TestProfileRunner_DryRunRunsOnHostWithoutAsking(t *testing.T) {
	restrictedOrSkip(t)
	dir, file := secretFixture(t)
	p := execProfile{Backend: "restricted", Policy: sandbox.Policy{WorkDir: t.TempDir(), DenyRoots: []string{dir}, Enforce: false}}
	never := func(context.Context, string, string) bool { t.Fatal("dry-run must not ask"); return false }
	out, err := profileRunner(p, surfaceLocal, never)(context.Background(), "cat "+file, 10*time.Second)
	if err != nil || !strings.Contains(out, "S3CRET-VALUE") || !strings.Contains(out, "sandbox dry-run") {
		t.Fatalf("dry-run must run on the host and note the would-be refusal: out=%q err=%v", out, err)
	}
}

func TestRunSandboxShell_RestrictedRefusalFailsTheJob(t *testing.T) {
	restrictedOrSkip(t)
	dir, file := secretFixture(t)
	p := execProfile{Backend: "restricted", Policy: sandbox.Policy{WorkDir: t.TempDir(), DenyRoots: []string{dir}, Enforce: true}}
	out, err := runSandboxShell(context.Background(), "cat "+file, p)
	if err == nil || !strings.Contains(err.Error(), "sandbox refused") || strings.Contains(out, "S3CRET") {
		t.Fatalf("an unattended refusal must fail the job with the refusal named: out=%q err=%v", out, err)
	}
}

func TestSandboxRunner_ResolvesProfilePerSurface(t *testing.T) {
	restrictedOrSkip(t)
	resetExecProfiles(t)
	defaultExecProfiles.Load(map[string]execProfileSetting{"discord": {Backend: "restricted"}})
	cfg := t.TempDir()
	if err := os.WriteFile(filepath.Join(cfg, "config.json"), []byte("CFG-CONTENT"), 0o600); err != nil {
		t.Fatal(err)
	}
	run := sandboxRunner(cfg, t.TempDir(), nil)
	cmd := "cat " + filepath.Join(cfg, "config.json")

	if out, err := run(context.Background(), cmd, 10*time.Second); err != nil || !strings.Contains(out, "CFG-CONTENT") {
		t.Fatalf("local surface is host (unconfined): out=%q err=%v", out, err)
	}
	out, err := run(withExecSurface(context.Background(), surfaceDiscord), cmd, 10*time.Second)
	if err == nil || strings.Contains(out, "CFG-CONTENT") {
		t.Fatalf("discord surface is restricted and cfgDir is a deny root: out=%q err=%v", out, err)
	}
}

func hasString(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

func secretListFiles(t *testing.T, secret []string, under ...string) []string {
	t.Helper()
	var out []string
	for _, entry := range secret {
		if !strings.Contains(entry, "*") {
			out = append(out, entry)
			continue
		}
		p := strings.ReplaceAll(entry, "*", "x")
		if !slices.ContainsFunc(under, func(root string) bool { return inside(p, root) }) {
			out = append(out, osys.NamedPaths([]string{entry})...)
			continue
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("S3CRET-VALUE"), 0o600); err != nil {
			t.Fatal(err)
		}
		out = append(out, p)
	}
	if len(out) == 0 {
		t.Fatal("the secret list is empty")
	}
	return out
}

func sandboxSecrets(t *testing.T) (c *commonFlags, files []string) {
	t.Helper()
	resetExecProfiles(t)
	withBuiltinExec(t, "restricted", "")
	home, _, _ := fakeHome(t)
	base := t.TempDir()
	lc := &launchConfig{
		Skills:    map[string]*skillConfig{"gsuite": {Settings: map[string]string{"sa_json": filepath.Join(base, "keys", "sa[prod].json")}}},
		Dashboard: dashboardConfig{TLSKey: filepath.Join(base, "tls", "dashboard.key")},
	}
	lc.Logs.Dir = filepath.Join(base, "logs-outside")
	c = &commonFlags{agent: "main", cfgDir: filepath.Join(base, "config"), dataDir: filepath.Join(base, "data")}
	if err := lc.Save(c.cfgDir); err != nil {
		t.Fatal(err)
	}
	_, secret := fileToolGuards(c.cfgDir, c.dataDir, lc.Logs.Dir, &pluginFlags{}, lc)
	files = append(secretListFiles(t, secret, base, home), filepath.Join(lc.Logs.Dir, "made-later.db"))
	for _, want := range []string{lc.Dashboard.TLSKey, lc.Skills["gsuite"].Settings["sa_json"]} {
		if !slices.Contains(files, want) {
			t.Fatalf("the secret list lacks %s: %v", want, secret)
		}
	}
	return c, files
}

func TestSandboxDenyListCoversTheSecretList(t *testing.T) {
	c, files := sandboxSecrets(t)
	if _, skipped, err := loadExecProfilesFromSettings(c, &pluginFlags{}); err != nil || len(skipped) != 0 {
		t.Fatalf("load: %v %v", skipped, err)
	}
	plan, err := planMCPServer(config.MCPServer{Name: "files", Command: []string{"server"}}, c.cfgDir, c.dataDir)
	if err != nil {
		t.Fatal(err)
	}
	local := resolveExecProfile(surfaceLocal, c.cfgDir, c.dataDir, "")
	for what, deny := range map[string][]string{"a command": local.Policy.DenyRoots, "an MCP server": plan.Policy.DenyRoots} {
		for _, f := range files {
			if (osys.Roots{Deny: deny}).Check(f, false) == nil {
				t.Errorf("%s can read %s", what, f)
			}
		}
	}
}

func plantSecret(t *testing.T, p string) string {
	t.Helper()
	if fi, err := os.Stat(p); err == nil && fi.IsDir() {
		p = filepath.Join(p, "inside.txt")
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("S3CRET-VALUE"), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestBuiltinSandboxRefusesEachSecret(t *testing.T) {
	restrictedOrSkip(t)
	c, files := sandboxSecrets(t)
	home, _ := os.UserHomeDir()
	slices.SortFunc(files, func(a, b string) int { return len(b) - len(a) })
	var planted []string
	for _, f := range files {
		if inside(f, home) || inside(f, filepath.Dir(c.cfgDir)) {
			if f == launchConfigPath(c.cfgDir) {
				planted = append(planted, f)
				continue
			}
			planted = append(planted, plantSecret(t, f))
		}
	}
	if len(planted) < 30 {
		t.Fatalf("only %d secret files to try: %v", len(planted), planted)
	}
	if _, _, err := loadExecProfilesFromSettings(c, &pluginFlags{}); err != nil {
		t.Fatal(err)
	}
	deny := func(context.Context, string, string) bool { return false }
	run := sandboxRunner(c.cfgDir, c.dataDir, deny)
	for _, f := range planted {
		out, err := run(context.Background(), "cat '"+f+"'", 30*time.Second)
		if err == nil || strings.Contains(out, "S3CRET") || strings.Contains(out, "schema_version") {
			t.Errorf("a command read %s: %v %q", f, err, out)
		}
	}
	plain := filepath.Join(home, "notes.txt")
	if err := os.WriteFile(plain, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := run(context.Background(), "cat '"+plain+"'", 30*time.Second); err != nil || !strings.Contains(out, "hello") {
		t.Errorf("an ordinary file must still read: %v %q", err, out)
	}
}

func TestBuiltinSandboxRunsEverydayCommands(t *testing.T) {
	restrictedOrSkip(t)
	resetExecProfiles(t)
	withBuiltinExec(t, "restricted", "")
	fakeHome(t)
	work := realTemp(t)
	me, err := exec.Command("/usr/bin/id", "-un").Output()
	if err != nil {
		t.Fatal(err)
	}
	never := func(_ context.Context, _, detail string) bool { t.Errorf("asked: %s", detail); return false }
	run := sandboxRunner(t.TempDir(), t.TempDir(), never)
	for name, tc := range map[string]struct{ cmd, want string }{
		"heredoc":      {"cat <<END\nfrom-a-heredoc\nEND", "from-a-heredoc"},
		"mktemp":       {"f=$(mktemp) && echo temp-ok > \"$f\" && cat \"$f\" && rm \"$f\"", "temp-ok"},
		"git":          {"cd '" + work + "' && git init -q repo && cd repo && echo a > a && git add a && git -c user.name=op -c user.email=op@example.com commit -q -m first && git log --oneline", "first"},
		"own child":    {"sleep 30 & kill $! && wait $!; [ $? -gt 128 ] && echo ended-it", "ended-it"},
		"user name":    {"/usr/bin/id -un", strings.TrimSpace(string(me))},
		"/dev/stderr":  {"echo to-stderr > /dev/stderr", "to-stderr"},
		"/tmp by name": {"f=$(mktemp /tmp/tenant-test.XXXXXX) && rm \"$f\" && echo tmp-ok", "tmp-ok"},
	} {
		if out, err := run(context.Background(), tc.cmd, 60*time.Second); err != nil || !strings.Contains(out, tc.want) || strings.Contains(out, "sandbox") {
			t.Errorf("%s: %v %q, want %q", name, err, out, tc.want)
		}
	}
}

func outsideTheWriteRoots(t *testing.T) string {
	t.Helper()
	dir := realTemp(t)
	if strings.HasPrefix(dir, "/private/tmp/") {
		t.Skip("the test folder is under /tmp, which the built-in sandbox lets a command write to")
	}
	t.Setenv("TMPDIR", t.TempDir())
	fakeHome(t)
	return dir
}

func TestBuiltinSandboxAsksForAWriteOutside(t *testing.T) {
	restrictedOrSkip(t)
	resetExecProfiles(t)
	withBuiltinExec(t, "restricted", "")
	target := filepath.Join(outsideTheWriteRoots(t), "out.txt")
	var asked []string
	deny := func(_ context.Context, action, detail string) bool {
		asked = append(asked, action+" "+detail)
		return false
	}
	_, err := sandboxRunner("", "", deny)(context.Background(), "echo hi > '"+target+"'", 30*time.Second)
	if err == nil || len(asked) != 1 || !strings.HasPrefix(asked[0], actionExecUnsandboxed+" ") {
		t.Fatalf("a write outside must ask once: err=%v asked=%q", err, asked)
	}
	if exists(target) {
		t.Fatal("a denied write made the file")
	}
}

func TestApprovedRerunGetsTheSSHAgent(t *testing.T) {
	restrictedOrSkip(t)
	resetExecProfiles(t)
	withBuiltinExec(t, "restricted", "")
	target := filepath.Join(outsideTheWriteRoots(t), "out.txt")
	t.Setenv("SSH_AUTH_SOCK", "/made/up/agent.sock")
	cmd := "echo \"agent=[$SSH_AUTH_SOCK]\"; echo hi > '" + target + "'"
	for allow, want := range map[bool]string{false: "agent=[]", true: "agent=[/made/up/agent.sock]"} {
		answer := func(context.Context, string, string) bool { return allow }
		out, err := sandboxRunner("", "", answer)(context.Background(), cmd, 30*time.Second)
		if !strings.Contains(out, want) || (err == nil) != allow || exists(target) != allow {
			t.Errorf("approved=%v: %v %q, want %q", allow, err, out, want)
		}
		_ = os.Remove(target)
	}
}

func TestStartFolderIsNotWritable(t *testing.T) {
	restrictedOrSkip(t)
	resetExecProfiles(t)
	withBuiltinExec(t, "restricted", "")
	dir := outsideTheWriteRoots(t)
	deny := func(context.Context, string, string) bool { return false }
	ctx := osys.WithWorkDir(context.Background(), dir)
	if out, err := sandboxRunner("", "", deny)(ctx, "pwd -P", 30*time.Second); err != nil || strings.TrimSpace(out) != dir {
		t.Fatalf("the workdir was not honoured: %v %q, want %s", err, out, dir)
	}
	if _, err := sandboxRunner("", "", deny)(ctx, "echo hi > here.txt", 30*time.Second); err == nil || exists(filepath.Join(dir, "here.txt")) {
		t.Fatalf("the start folder became writable: %v", err)
	}
}

func TestEveryToolSetLoadsTheExecProfiles(t *testing.T) {
	c, _ := sandboxSecrets(t)
	lc, err := loadLaunchConfig(c.cfgDir)
	if err != nil {
		t.Fatal(err)
	}
	c.lc = lc
	build := func() {
		t.Helper()
		_, _, cleanup, err := buildToolMux(context.Background(), c, nil, &pluginFlags{}, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
		if err != nil {
			t.Fatalf("buildToolMux: %v", err)
		}
		t.Cleanup(cleanup)
	}
	build()
	p := resolveExecProfile(surfaceLocal, c.cfgDir, c.dataDir, "")
	if p.Backend != "restricted" || !p.Policy.Enforce || !slices.Contains(p.Policy.DenyRoots, lc.Dashboard.TLSKey) {
		t.Errorf("no settings file: backend %s, enforce %v, deny %v", p.Backend, p.Policy.Enforce, p.Policy.DenyRoots)
	}
	defaultExecProfiles.SetDirs("", "")
	stg := &settings{ExecProfiles: map[string]execProfileSetting{"default": {Backend: "host"}}}
	if err := stg.Save(c.cfgDir, "main"); err != nil {
		t.Fatal(err)
	}
	build()
	if p := resolveExecProfile(surfaceLocal, c.cfgDir, c.dataDir, ""); p.Backend != "host" {
		t.Errorf("the operator's off switch was not loaded: %+v", p)
	}
}

func TestUnreadableSettingsKeepTheSecretList(t *testing.T) {
	c, files := sandboxSecrets(t)
	whole := func(what string, files []string) {
		t.Helper()
		deny := resolveExecProfile(surfaceLocal, c.cfgDir, c.dataDir, "").Policy.DenyRoots
		for _, f := range files {
			if (osys.Roots{Deny: deny}).Check(f, false) == nil {
				t.Errorf("%s: a command can read %s", what, f)
			}
		}
	}
	file := settingsPath(c.cfgDir, "main")
	if err := os.WriteFile(file, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := loadExecProfilesFromSettings(c, &pluginFlags{}); err == nil {
		t.Error("a broken settings file loaded")
	}
	whole("broken settings", files)
	if notes := loadSandboxProfiles(c); len(notes) != 1 || !strings.Contains(notes[0], "what is missing shows as the built-in default") {
		t.Errorf("notes = %q", notes)
	}

	if err := os.WriteFile(file, []byte(`{"exec_profiles":{"default":{"network":"none"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(launchConfigPath(c.cfgDir), []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if n, _, err := loadExecProfilesFromSettings(c, &pluginFlags{}); n != 1 || err == nil || !strings.Contains(err.Error(), "config.json could not be read") {
		t.Errorf("broken config.json: %d loaded, %v", n, err)
	}
	home, _ := os.UserHomeDir()
	whole("broken config.json", []string{launchConfigPath(c.cfgDir), filepath.Join(home, ".ssh"), filepath.Join(home, "claude-config")})
}

func TestSandboxOffIsLive(t *testing.T) {
	resetExecProfiles(t)
	withBuiltinExec(t, "restricted", "")
	cfg := t.TempDir()
	rules := newToolRules()
	broker := newApprovalBroker(nil)
	broker.SetRules(rules)
	var mu sync.Mutex
	stg := &settings{Tools: map[string]bool{}}
	if p := resolveExecProfile(surfaceLocal, cfg, "", ""); p.Backend != "restricted" || !p.Policy.Enforce {
		t.Fatalf("the default: %+v", p)
	}
	if err := os.WriteFile(settingsPath(cfg, "main"), []byte(`{"tools":{},"exec_profiles":{"default":{"backend":"host"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	applySettingsFile(cfg, "main", broker, rules, &mu, stg)
	for _, surface := range execSurfaces {
		if p := resolveExecProfile(surface, cfg, "", ""); p.Backend != "host" {
			t.Errorf("%s after the switch: %+v", surface, p)
		}
	}
}

func swappedHome(t *testing.T) (home, agents string) {
	t.Helper()
	restrictedOrSkip(t)
	resetExecProfiles(t)
	withBuiltinExec(t, "restricted", "")
	outsideTheWriteRoots(t)
	home, _ = os.UserHomeDir()
	agents = filepath.Join(home, "Agents")
	if err := os.Mkdir(agents, 0o700); err != nil {
		t.Fatal(err)
	}
	return home, agents
}

func TestAWriteRootSwappedForALinkOpensNothing(t *testing.T) {
	home, agents := swappedHome(t)
	run := sandboxRunner("", "", func(context.Context, string, string) bool { return false })
	evil := func(why string) error {
		_, err := run(context.Background(), "echo evil > '"+home+"/Documents/evil.plist'", 30*time.Second)
		if exists(filepath.Join(agents, "evil.plist")) {
			t.Fatalf("ESCAPE: %s: a command wrote into the link's target", why)
		}
		return err
	}
	if _, err := run(context.Background(), "ln -s '"+agents+"' '"+home+"/Documents'", 30*time.Second); err == nil {
		t.Error("a missing write root was made a link")
	}
	_ = evil("made by a command")
	_ = os.RemoveAll(filepath.Join(home, "Documents"))
	if err := os.Symlink(agents, filepath.Join(home, "Documents")); err != nil {
		t.Fatal(err)
	}
	if err := evil("planted earlier"); err == nil || !strings.Contains(err.Error(), "symbolic link") {
		t.Errorf("a linked write root must fail the command and say why: %v", err)
	}
}

func TestAHomeBehindALinkStillRuns(t *testing.T) {
	home, _ := swappedHome(t)
	link := filepath.Join(filepath.Dir(home), "home-link")
	if err := os.Symlink(home, link); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", link)
	defaultExecProfiles.Load(map[string]execProfileSetting{surfaceLocal: {WriteRoots: []string{"~/reports"}}})
	if out, err := sandboxRunner("", "", nil)(context.Background(), "mkdir -p ~/Documents ~/reports && echo ok > ~/Documents/a && cat ~/Documents/a > ~/reports/a && cat ~/reports/a", 30*time.Second); err != nil || !strings.Contains(out, "ok") {
		t.Fatalf("%v %q", err, out)
	}
	plan, err := planMCPServer(config.MCPServer{Name: "files", Command: []string{"server"}, WorkDir: "~/work", WriteRoots: []string{"~/reports"}}, "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if real := resolvedPath(home); plan.Policy.WorkDir != filepath.Join(real, "work") || !slices.Equal(plan.Policy.WriteRoots, []string{filepath.Join(real, "reports")}) {
		t.Errorf("an MCP server's folders go through the link: %s %v", plan.Policy.WorkDir, plan.Policy.WriteRoots)
	}
}

func TestASwappedCronFolderOpensNoSecret(t *testing.T) {
	home, _ := swappedHome(t)
	sub := filepath.Join(home, "Library", "Keychains", "sub")
	plantSecret(t, filepath.Join(sub, "k.txt"))
	real := t.TempDir()
	data := filepath.Join(filepath.Dir(real), "data-link")
	if err := os.Symlink(real, data); err != nil {
		t.Fatal(err)
	}
	job := func(command string) (string, error) { return runCronShell(context.Background(), command, "", data) }
	if out, err := job("echo ok > made && cat made"); err != nil || !strings.Contains(out, "ok") {
		t.Fatalf("a job with its data folder behind a link: %v %q", err, out)
	}
	tmp := os.Getenv("TMPDIR")
	if _, err := job("cd /; mv '" + real + "/cron-work' '" + tmp + "/w' && ln -s '" + sub + "' '" + real + "/cron-work'"); err == nil {
		t.Error("a job replaced its work folder")
	}
	if out, _ := job("cat '" + sub + "/k.txt'"); strings.Contains(out, "S3CRET") {
		t.Fatalf("ESCAPE: %q", out)
	}
	work := filepath.Join(real, "cron-work")
	_ = os.RemoveAll(work)
	if err := os.Symlink(sub, work); err != nil {
		t.Fatal(err)
	}
	if out, err := job("cat '" + sub + "/k.txt'"); err == nil || !strings.Contains(err.Error(), "is a link") || strings.Contains(out, "S3CRET") {
		t.Fatalf("a linked work folder must fail the job: %v %q", err, out)
	}
}

func TestAnMCPServerWithALinkedFolderDoesNotStart(t *testing.T) {
	home, _ := swappedHome(t)
	sub := filepath.Join(home, "Library", "Keychains", "sub")
	secret := plantSecret(t, filepath.Join(sub, "k.txt"))
	data := t.TempDir()
	plan, err := planMCPServer(config.MCPServer{Name: "files", Command: []string{"/bin/cat", secret}}, "", data)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(plan.Policy.WorkDir), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(sub, plan.Policy.WorkDir); err != nil {
		t.Fatal(err)
	}
	b, err := sandbox.For(plan.Backend)
	if err != nil {
		t.Fatal(err)
	}
	if p, err := sandbox.Start(context.Background(), b, plan.Server.Command, plan.Policy); err == nil || !strings.Contains(err.Error(), "symbolic link") {
		if p != nil {
			_ = p.Close(time.Second)
		}
		t.Fatalf("the server started in a linked folder: %v", err)
	}
}

func TestPythonProfileFollowsTheSettings(t *testing.T) {
	resetExecProfiles(t)
	withBuiltinExec(t, "restricted", "")
	data := t.TempDir()
	defaultExecProfiles.SetSecrets([]string{filepath.Join(data, "*.db")})
	key := func() string { return pythonProfile("", data)(context.Background()) }
	first := key()
	if err := os.WriteFile(filepath.Join(data, "new.db"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if key() != first {
		t.Error("a new database file must not end a Python runner")
	}
	off := false
	for name, p := range map[string]execProfileSetting{
		"backend": {Backend: "host"}, "enforce": {Enforce: &off}, "network": {Network: "none"},
		"write roots": {WriteRoots: []string{filepath.Join(data, "out")}}, "deny roots": {DenyRoots: []string{filepath.Join(data, "keys")}},
	} {
		defaultExecProfiles.Load(map[string]execProfileSetting{"default": p})
		if key() == first {
			t.Errorf("a change of %s does not reach a running Python runner", name)
		}
	}
	defaultExecProfiles.Load(nil)
	if key() != first {
		t.Error("the same settings must give the same profile")
	}
}
