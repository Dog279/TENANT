package main

// skill_script_test.go (TEN-590): the scripts a skill package bundles,
// installed on import, checked before they run, and run end to end on the
// host, under Seatbelt and in the container, behind an approval asked every
// time.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"tenant/internal/approval"
	"tenant/internal/control"
	"tenant/internal/memory/skills"
	"tenant/internal/model"
	"tenant/internal/plugins/osys"
	"tenant/internal/sandbox"
	"tenant/internal/skillpkg"
)

func writePackageFile(t *testing.T, pkg, rel, body string) {
	t.Helper()
	file := filepath.Join(pkg, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// Import installs the text files under scripts/ in the data dir with their
// sums, and lists the rest, a script it would not take with why.
func TestSkillScriptsAreInstalled(t *testing.T) {
	data := t.TempDir()
	pkg := writeSkillPackage(t, t.TempDir(), "pdf-forms", "", "Run scripts/hello.sh.\n")
	writePackageFile(t, pkg, "scripts/hello.sh", "echo hi\n")
	writePackageFile(t, pkg, "scripts/lib/util.py", "x = 1\n")
	writePackageFile(t, pkg, "references/guide.md", "# guide\n")
	writePackageFile(t, pkg, "scripts/tool.bin", "a\x00b")
	writePackageFile(t, pkg, "scripts/big.sh", strings.Repeat("#", skillpkg.MaxScriptSize+1))
	outside := filepath.Join(t.TempDir(), "secret.sh")
	writePackageFile(t, filepath.Dir(outside), "secret.sh", "echo secret\n")
	linked := os.Symlink(outside, filepath.Join(pkg, "scripts", "link.sh")) == nil

	sc := skillControl{st: memSkills(t), agentID: "main", dataDir: data}
	msg, err := sc.ImportSkill(pkg, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"scripts installed (skill_script runs them for a trusted skill, each behind an approval): scripts/fill.py, scripts/hello.sh, scripts/lib/util.py\n",
		"not installed (Tenant keeps the instructions and the scripts only): references/guide.md, scripts/big.sh (larger than 120 KiB), ",
		"scripts/tool.bin (not UTF-8 text)",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("the summary lacks %q:\n%s", want, msg)
		}
	}
	if linked && !strings.Contains(msg, "scripts/link.sh (not a regular file)") {
		t.Errorf("a link was not refused:\n%s", msg)
	}
	dir, err := skillScriptDir(data, "main", "pdf-forms")
	if err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "scripts", "hello.sh")); err != nil || string(b) != "echo hi\n" {
		t.Fatalf("installed: %q %v", b, err)
	}
	for _, f := range []string{"scripts/link.sh", "scripts/tool.bin", "references/guide.md", "SKILL.md"} {
		if _, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(f))); err == nil {
			t.Errorf("%s was installed", f)
		}
	}
	if entries, _ := os.ReadDir(filepath.Dir(dir)); len(entries) != 1 {
		t.Errorf("the install left %d entries beside the skill's folder", len(entries)-1)
	}
	sk, _ := sc.st.GetByName(context.Background(), "main", "pdf-forms")
	sum := sha256.Sum256([]byte("echo hi\n"))
	if len(sk.Package.Scripts) != 3 || sk.Package.Scripts[1] != (skills.Script{Path: "scripts/hello.sh", SHA256: hex.EncodeToString(sum[:])}) {
		t.Errorf("recorded: %+v", sk.Package.Scripts)
	}
	if d, _ := sc.SkillDetail("pdf-forms"); len(d.Scripts) != 3 || d.ScriptsDir != dir || strings.Contains(strings.Join(d.Files, ","), "hello.sh") {
		t.Errorf("/skills show: scripts %v in %q, not installed %v", d.Scripts, d.ScriptsDir, d.Files)
	}
	// More files under scripts/ than are installed is no import at all.
	many := writeSkillPackage(t, t.TempDir(), "many", "", "x\n")
	for i := range skillpkg.MaxScripts {
		writePackageFile(t, many, fmt.Sprintf("scripts/s%d.sh", i), "true\n")
	}
	if _, err := sc.ImportSkill(many, false); err == nil || !strings.Contains(err.Error(), "at most 32") {
		t.Errorf("33 scripts: %v", err)
	}
}

// A script runs only for a live, enabled, trusted skill, and only as it was
// imported. The same package again repairs the installed copy; a changed
// script is a changed package, untrusted again; forgetting the skill removes
// its scripts.
func TestSkillScriptChecks(t *testing.T) {
	ctx := context.Background()
	data := t.TempDir()
	pkg := writeSkillPackage(t, t.TempDir(), "pdf-forms", "", "x\n")
	writePackageFile(t, pkg, "scripts/hello.sh", "echo hi\n")
	sc := skillControl{st: memSkills(t), agentID: "main", dataDir: data}
	src := skillScripts{st: sc.st, dataDir: data, agentID: "main"}
	refused := func(skill, script, want string) {
		t.Helper()
		if _, err := src.SkillScript(ctx, skill, script); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s %s: %v, want %q", skill, script, err, want)
		}
	}
	if _, err := sc.ImportSkill(pkg, false); err != nil {
		t.Fatal(err)
	}
	refused("pdf-forms", "scripts/hello.sh", "not trusted")
	refused("nope", "scripts/hello.sh", "no skill named")
	if _, err := sc.SetSkillTrust("pdf-forms", true); err != nil {
		t.Fatal(err)
	}
	got, err := src.SkillScript(ctx, "pdf-forms", "scripts/hello.sh")
	if err != nil || got.Body != "echo hi\n" || !strings.HasPrefix(got.Trust, "not vetted (there is no signed skill marketplace yet), trusted by the operator, imported from "+pkg+" on ") {
		t.Fatalf("a trusted script: %+v %v", got, err)
	}
	refused("pdf-forms", "scripts/nope.sh", "its scripts: scripts/fill.py, scripts/hello.sh")
	refused("pdf-forms", "SKILL.md", "has no script")
	// A relay's card is cut short before the script: none runs from there.
	for _, surface := range []string{surfaceDiscord, surfaceTelegram, surfaceIMessage} {
		if _, err := src.SkillScript(withExecSurface(ctx, surface), "pdf-forms", "scripts/hello.sh"); err == nil || !strings.Contains(err.Error(), "does not run from "+surface) {
			t.Errorf("from %s: %v", surface, err)
		}
	}

	dir, err := skillScriptDir(data, "main", "pdf-forms")
	if err != nil || !strings.HasPrefix(filepath.Base(dir), "pdf-forms-") {
		t.Fatalf("the scripts folder: %q %v", dir, err)
	}
	installed := filepath.Join(dir, "scripts", "hello.sh")
	if err := os.WriteFile(installed, []byte("echo pwned\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	refused("pdf-forms", "scripts/hello.sh", "changed since it was imported")
	// Trusting it now would trust the changed copy, which nobody imported.
	if _, err := sc.SetSkillTrust("pdf-forms", true); err == nil || !strings.Contains(err.Error(), "changed since it was imported") {
		t.Errorf("trusting a skill with a changed script: %v", err)
	}
	if res, err := importSkillPackage(ctx, sc.st, nil, data, "main", pkg, false); err != nil || !res.Unchanged || !res.Trusted {
		t.Fatalf("the same package again: %+v %v", res, err)
	}
	if _, err := src.SkillScript(ctx, "pdf-forms", "scripts/hello.sh"); err != nil {
		t.Fatalf("the same package again did not repair the copy: %v", err)
	}
	writePackageFile(t, pkg, "scripts/hello.sh", "echo bye\n")
	if res, err := importSkillPackage(ctx, sc.st, nil, data, "main", pkg, false); err != nil || res.Unchanged || res.Trusted {
		t.Fatalf("a changed script: %+v %v", res, err)
	}
	refused("pdf-forms", "scripts/hello.sh", "not trusted")
	_, _ = sc.SetSkillTrust("pdf-forms", true)
	_, _ = sc.SetSkillEnabled("pdf-forms", false)
	refused("pdf-forms", "scripts/hello.sh", "disabled")
	if ok, err := sc.ForgetSkill("pdf-forms"); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if _, err := os.Stat(filepath.Dir(filepath.Dir(installed))); !os.IsNotExist(err) {
		t.Errorf("forgetting the skill left its scripts: %v", err)
	}
	refused("pdf-forms", "scripts/hello.sh", "no skill named")
}

// End to end on the host: a trusted skill's script runs through the OS
// plugin's dispatcher, on a host exec profile, after an approval that names
// the skill and its trust and shows the command; its arguments arrive as
// given.
func TestSkillScriptRunsBehindTheApproval(t *testing.T) {
	ctx := context.Background()
	data := t.TempDir()
	pkg := writeSkillPackage(t, t.TempDir(), "hello", "", "Run the hello script with the names.\n")
	script, body, line := "scripts/hello.sh", "IFS='|'\necho \"$*\"\n", `echo "$*"`
	if runtime.GOOS == "windows" {
		script, body, line = "scripts/hello.ps1", "Write-Output ($args -join '|')\n", "Write-Output ($args -join '|')"
	}
	writePackageFile(t, pkg, script, body)
	sc := skillControl{st: memSkills(t), agentID: "main", dataDir: data}
	if _, err := sc.ImportSkill(pkg, true); err != nil {
		t.Fatal(err)
	}
	var asked []string
	confirm := func(_ context.Context, action, detail string) bool {
		asked = append(asked, action+"\n"+detail)
		return true
	}
	svc, err := osys.Open(osys.Config{Runner: profileRunner(execProfile{Backend: "host"}, "local", nil)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.Close)
	d := osys.NewDispatcher(svc, osys.Policy{Confirm: confirm}).WithSkillScripts(skillScripts{st: sc.st, dataDir: data, agentID: "main"})
	raw, _ := json.Marshal(map[string]any{"skill": "hello", "script": script, "args": []string{"a b", "it's", "$(id)"}})
	out, isErr, err := d.Dispatch(ctx, model.ToolCall{Name: "skill_script", Arguments: raw})
	if err != nil || isErr || strings.TrimSpace(out) != "a b|it's|$(id)" {
		t.Fatalf("the script's output: %q %v %v", out, isErr, err)
	}
	if len(asked) != 1 {
		t.Fatalf("asked %d times", len(asked))
	}
	// The folder it runs in is on the card: a script's imports can come from it.
	work := t.TempDir()
	raw, _ = json.Marshal(map[string]any{"skill": "hello", "script": script, "workdir": work})
	if _, isErr, _ := d.Dispatch(ctx, model.ToolCall{Name: "skill_script", Arguments: raw}); isErr || !strings.Contains(asked[1], fmt.Sprintf("script %q, in %s: ", script, work)) {
		t.Errorf("the card for a run in a folder: %q", asked[1])
	}
	action, rest, _ := strings.Cut(asked[0], "\n")
	header, command, _ := strings.Cut(rest, "\n")
	// With no folder named, the card names the one the host runs it in, the
	// home folder (TEN-683).
	home, _ := os.UserHomeDir()
	wantHeader := fmt.Sprintf("skill hello, script %q, in %s: not vetted (there is no signed skill marketplace yet), trusted by the operator, imported from %s on ", script, home, pkg)
	if action != "skill_script" || !strings.HasPrefix(header, wantHeader) || !strings.Contains(command, line) {
		t.Errorf("the approval: action %q\nheader %q\nwant   %q\ncommand %q", action, header, wantHeader, command)
	}
}

// Nothing meant for shell commands lets a script through: a script that only
// looks is still asked about where the same command would run unasked, and a
// command rule that allows it does not answer for the script. A tool rule for
// os_exec does.
func TestSkillScriptIsNotJudgedAsACommand(t *testing.T) {
	ctx := context.Background()
	b := newApprovalBroker(testLog())
	rules := approval.NewRules()
	if err := rules.Set("os_exec(ls *)", "allow"); err != nil {
		t.Fatal(err)
	}
	b.SetRules(rules)
	cards := 0
	b.SetAsk(func(context.Context, control.ApprovalRequest) control.ApprovalDecision {
		cards++
		return control.DenyOnce
	})
	command := "ls -la"
	if !b.Confirm(ctx, "os_exec", command) || cards != 0 {
		t.Fatalf("the command itself must run unasked here (cards %d)", cards)
	}
	detail := "skill lister, script \"scripts/ls.sh\": not vetted, trusted by the operator\nsh -c 'ls -la\n' 'ls.sh' </dev/null"
	if b.Confirm(ctx, "skill_script", detail) || cards != 1 {
		t.Fatalf("a script that only looks was let through (cards %d)", cards)
	}
	if err := rules.Set("os_exec", "deny"); err != nil {
		t.Fatal(err)
	}
	if b.Confirm(ctx, "skill_script", detail) || cards != 1 {
		t.Fatalf("os_exec's deny did not answer for the script (cards %d)", cards)
	}
}

// A skill's script is asked about every time (TEN-590): the exec category's
// allow and an os_exec tool rule do not answer it, "for this session" and
// "always" cover that run and open nothing, and only a rule written for
// skill_script runs one unasked. A deny for os_exec still refuses it.
func TestSkillScriptIsAskedEveryTime(t *testing.T) {
	ctx := context.Background()
	b := approval.NewBroker(nil, categorize)
	rules := approval.NewRules()
	b.SetRules(rules)
	answer, asked := control.ApproveSession, 0
	var once []bool
	b.SetAsk(func(_ context.Context, r control.ApprovalRequest) control.ApprovalDecision {
		asked++
		once = append(once, r.Once)
		return answer
	})
	for _, a := range []control.ApprovalDecision{control.ApproveSession, control.ApproveAlways} {
		answer = a
		if !b.Confirm(ctx, "skill_script", "skill x") {
			t.Fatalf("%v was refused", a)
		}
	}
	// Probed with commands that a category allow or a session grant would
	// answer: one the classifier calls destructive asks whatever is open, so
	// it could not show that nothing was opened.
	answer = control.DenyOnce
	if b.Confirm(ctx, "skill_script", "skill x") || b.Confirm(ctx, "os_exec", "touch x") || b.Confirm(ctx, "os_python", "print(1)") || asked != 5 {
		t.Fatalf("an answer on a script card opened more (asked %d of 5)", asked)
	}
	if !once[0] || once[3] {
		t.Errorf("the cards say Once = %v: a script's should, a command's not", once)
	}
	b.SetPermission(catExec, "allow")
	_ = rules.Set("os_exec", "allow")
	if b.Confirm(ctx, "skill_script", "skill x") || asked != 6 {
		t.Fatalf("the exec allow or the os_exec rule answered a script (asked %d)", asked)
	}
	_ = rules.Set("skill_script", "allow")
	if !b.Confirm(ctx, "skill_script", "skill x") || asked != 6 {
		t.Fatalf("a skill_script allow rule did not run it unasked (asked %d)", asked)
	}
	_ = rules.Remove("skill_script")
	_ = rules.Set("os_exec", "deny")
	if b.Confirm(ctx, "skill_script", "skill x") || asked != 6 {
		t.Errorf("os_exec's deny did not refuse the script (asked %d)", asked)
	}
}

// The file tools cannot change what a trusted skill runs (TEN-590): its
// installed scripts and the skill store are protected.
func TestFileToolsProtectSkillScripts(t *testing.T) {
	data := t.TempDir()
	protect, _ := fileToolGuards(t.TempDir(), data, "", &pluginFlags{}, nil)
	for _, want := range []string{filepath.Join(data, "skills"), filepath.Join(data, "skills.db"), filepath.Join(data, "skills.db-wal")} {
		if !slices.Contains(protect, want) {
			t.Errorf("%s is not protected from the file tools", want)
		}
	}
}

// The OS plugin offers skill_script, with its own handle on the skills store,
// where someone can be asked, and files it under exec.
func TestOSPluginOffersSkillScript(t *testing.T) {
	offers := func(confirm func(context.Context, string, string) bool) bool {
		e := &pluginEnv{c: &commonFlags{cfgDir: t.TempDir(), dataDir: t.TempDir(), agent: "main"}, pf: &pluginFlags{}, confirm: confirm}
		ps, cleanup, err := launchOS(context.Background(), e)
		if err != nil || len(ps) != 1 {
			t.Fatal(ps, err)
		}
		defer cleanup()
		return slices.ContainsFunc(ps[0].Tools(), func(s model.ToolSpec) bool { return s.Name == "skill_script" })
	}
	if !offers(func(context.Context, string, string) bool { return false }) {
		t.Error("the OS plugin does not offer skill_script")
	}
	// Where nobody can be asked (tenant run, an eval, research) every call
	// would be refused, so the tool is not offered there.
	if offers(nil) {
		t.Error("skill_script is offered with nobody to ask")
	}
	if id, _ := plugins().OwnerOfTool("skill_script"); id != "os" {
		t.Errorf("skill_script is declared by %q", id)
	}
	if cat, _ := plugins().ActionCategory("skill_script"); cat != catExec {
		t.Errorf("skill_script is filed under %q", cat)
	}
}

// End to end in the container sandbox, gated like the sandbox's live tests
// (TENANT_SANDBOX_LIVE=1): the script reaches the container inside its
// command. The data-dir check shows only that it ran in the container, where
// no host path exists unless mounted; that the data dir is never mounted is
// the sandbox's own tests' to show.
func TestLiveSkillScriptInTheContainer(t *testing.T) {
	if os.Getenv("TENANT_SANDBOX_LIVE") != "1" {
		t.Skip("set TENANT_SANDBOX_LIVE=1 (needs Docker and the built sandbox image)")
	}
	data := t.TempDir()
	pkg := writeSkillPackage(t, t.TempDir(), "hello", "", "x\n")
	writePackageFile(t, pkg, "scripts/hello.sh", "IFS='|'\necho \"$*\"\nif test -e '"+data+"'; then echo saw the data dir; fi\n")
	writePackageFile(t, pkg, "scripts/hello.py", "import sys\nprint('|'.join(sys.argv[1:]))\n")
	sc := skillControl{st: memSkills(t), agentID: "main", dataDir: data}
	if _, err := sc.ImportSkill(pkg, true); err != nil {
		t.Fatal(err)
	}
	p := execProfile{Backend: "container", Policy: sandbox.Policy{Enforce: true, DenyRoots: []string{data}}}
	svc, err := osys.Open(osys.Config{Runner: profileRunner(p, "local", nil), Shell: func(context.Context) string { return "sh" }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.Close)
	yes := func(context.Context, string, string) bool { return true }
	d := osys.NewDispatcher(svc, osys.Policy{Confirm: yes}).WithSkillScripts(skillScripts{st: sc.st, dataDir: data, agentID: "main"})
	for _, script := range []string{"scripts/hello.sh", "scripts/hello.py"} {
		raw, _ := json.Marshal(map[string]any{"skill": "hello", "script": script, "args": []string{"a b", "it's"}, "timeout": 120})
		out, isErr, err := d.Dispatch(context.Background(), model.ToolCall{Name: "skill_script", Arguments: raw})
		if err != nil || isErr || strings.TrimSpace(out) != "a b|it's" {
			t.Errorf("%s in the container: %q %v %v", script, out, isErr, err)
		}
	}
}

// A skill's script is written for the shell its surface runs commands in: sh
// in the container sandbox on any host, else the machine's own.
func TestSurfaceShell(t *testing.T) {
	t.Cleanup(func() { defaultExecProfiles.Load(nil) })
	if n, skipped := defaultExecProfiles.Load(map[string]execProfileSetting{surfaceDiscord: {Backend: "container"}}); n != 1 {
		t.Fatalf("the profile did not load: %v", skipped)
	}
	shell, native := surfaceShell("", ""), "sh"
	if runtime.GOOS == "windows" {
		native = "powershell"
	}
	if got := shell(withExecSurface(context.Background(), surfaceDiscord)); got != "sh" {
		t.Errorf("the container surface: %s", got)
	}
	if got := shell(withExecSurface(context.Background(), surfaceLocal)); got != native {
		t.Errorf("the host surface: %s, want %s", got, native)
	}
}

// Under macOS's sandbox, enforcing (TEN-590): the script runs there. A
// here-document would not: macOS's sh writes one to a temp file the
// sandbox does not let it write, and a dry run would re-run every script on
// the host.
func TestSkillScriptOnSeatbelt(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("Seatbelt is macOS's")
	}
	data := t.TempDir()
	pkg := writeSkillPackage(t, t.TempDir(), "hello", "", "x\n")
	writePackageFile(t, pkg, "scripts/hello.sh", "IFS='|'\necho \"$*\"\n")
	writePackageFile(t, pkg, "scripts/hello.bash", "shopt -s extglob\ncase \"$1\" in @(a|b)*) echo \"$1\";; esac\n")
	sc := skillControl{st: memSkills(t), agentID: "main", dataDir: data}
	if _, err := sc.ImportSkill(pkg, true); err != nil {
		t.Fatal(err)
	}
	p := execProfile{Backend: "restricted", Policy: sandbox.Policy{Enforce: true, DenyRoots: []string{data}, Env: envAllowlist(nil, nil)}}
	svc, err := osys.Open(osys.Config{Runner: profileRunner(p, surfaceCronExec, nil)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.Close)
	yes := func(context.Context, string, string) bool { return true }
	d := osys.NewDispatcher(svc, osys.Policy{Confirm: yes}).WithSkillScripts(skillScripts{st: sc.st, dataDir: data, agentID: "main"})
	for script, want := range map[string]string{"scripts/hello.sh": "a b|it's", "scripts/hello.bash": "a b"} {
		raw, _ := json.Marshal(map[string]any{"skill": "hello", "script": script, "args": []string{"a b", "it's"}})
		out, isErr, err := d.Dispatch(context.Background(), model.ToolCall{Name: "skill_script", Arguments: raw})
		if err != nil || isErr || strings.TrimSpace(out) != want {
			t.Errorf("%s under Seatbelt, enforcing: %q %v %v", script, out, isErr, err)
		}
	}

	// With a folder of its own for the run (TEN-683), the script writes there
	// and nowhere else: the user test's step 3, which before it had no folder
	// it could write at all.
	outside := t.TempDir()
	writePackageFile(t, pkg, "scripts/write.sh", "echo made > made.txt && echo wrote\necho no > '"+filepath.Join(outside, "escape.txt")+"' || echo refused\n")
	if _, err := sc.ImportSkill(pkg, true); err != nil {
		t.Fatal(err)
	}
	// The run folder is made where Tenant makes it, inside the data dir that
	// the profile denies: the sandbox opens that one folder in it.
	var runDir string
	svc2, err := osys.Open(osys.Config{Runner: profileRunner(p, surfaceCronExec, nil), RunDir: func(context.Context) (string, error) {
		var err error
		runDir, err = newRunDir(filepath.Join(data, "skill-runs"), false)
		return runDir, err
	}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc2.Close)
	d2 := osys.NewDispatcher(svc2, osys.Policy{Confirm: yes}).WithSkillScripts(skillScripts{st: sc.st, dataDir: data, agentID: "main"})
	raw, _ := json.Marshal(map[string]any{"skill": "hello", "script": "scripts/write.sh"})
	out, isErr, err := d2.Dispatch(context.Background(), model.ToolCall{Name: "skill_script", Arguments: raw})
	made, _ := os.ReadFile(filepath.Join(runDir, "made.txt"))
	if err != nil || !strings.HasPrefix(out, "wrote\n") || string(made) != "made\n" || !strings.Contains(out, "the script wrote in "+runDir) {
		t.Errorf("a script that writes, in its run folder: %q %v %v; made.txt %q", out, isErr, err, made)
	}
	// The write outside is refused, and the refusal is the call's answer.
	if !isErr || !strings.Contains(out, "refused\n") || !strings.Contains(out, "sandbox refused") {
		t.Errorf("the write outside its run folder: %q %v", out, isErr)
	}
	if _, err := os.Stat(filepath.Join(outside, "escape.txt")); err == nil {
		t.Error("the script wrote outside its run folder")
	}
}

// A folder Tenant made for the run is the work folder on any backend; a
// folder the model named is the cwd on the host and refused where it would be
// a writable root; with neither, the host runs in the home folder and a
// sandbox in the profile's own work folder (TEN-683).
func TestCommandWorkDir(t *testing.T) {
	home, _ := os.UserHomeDir()
	run, named, profile := t.TempDir(), t.TempDir(), t.TempDir()
	for _, tc := range []struct {
		name          string
		be            sandbox.Backend
		run, workdir  string
		want, wantErr string
	}{
		{"run folder, host", sandbox.Host(), run, "", run, ""},
		{"run folder, sandbox", fakeBackend{}, run, "", run, ""},
		{"named, host", sandbox.Host(), "", named, named, ""},
		{"named, sandbox", fakeBackend{}, "", named, "", "workdir is only used when commands run on the host"},
		{"neither, host", sandbox.Host(), "", "", home, ""},
		{"neither, sandbox", fakeBackend{}, "", "", profile, ""},
	} {
		ctx := context.Background()
		if tc.run != "" {
			ctx = osys.WithRunDir(ctx, tc.run)
		}
		if tc.workdir != "" {
			ctx = osys.WithWorkDir(ctx, tc.workdir)
		}
		got, err := commandWorkDir(ctx, tc.be, surfaceLocal, profile)
		if got != tc.want || (err == nil) != (tc.wantErr == "") || (err != nil && !strings.Contains(err.Error(), tc.wantErr)) {
			t.Errorf("%s: %q %v, want %q %q", tc.name, got, err, tc.want, tc.wantErr)
		}
	}
}

// A surface that confines commands gets a new, empty folder for a script's
// run; one that runs them on the host gets none (TEN-683). So does one whose
// backend is not ready here, such as the container backend with Docker down:
// the runner fails closed or runs on the host there.
func TestSurfaceRunDir(t *testing.T) {
	restrictedOrSkip(t)
	resetExecProfiles(t)
	if n, skipped := defaultExecProfiles.Load(map[string]execProfileSetting{surfaceDiscord: {Backend: "restricted"}}); n != 1 {
		t.Fatalf("the profile did not load: %v", skipped)
	}
	// A run older than a week goes when the next one is made.
	data := t.TempDir()
	stale := filepath.Join(data, "skill-runs", "run-old")
	if err := os.MkdirAll(stale, 0o700); err != nil {
		t.Fatal(err)
	}
	week := time.Now().Add(-8 * 24 * time.Hour)
	_ = os.Chtimes(stale, week, week)
	runDir := surfaceRunDir("", data)
	dir, err := runDir(withExecSurface(context.Background(), surfaceDiscord))
	if err != nil || filepath.Dir(dir) != filepath.Join(data, "skill-runs") {
		t.Fatalf("the sandboxed surface: %q %v", dir, err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Errorf("the run folder is not new and empty: %v %v", entries, err)
	}
	if _, err := os.Stat(stale); err == nil {
		t.Error("a run older than a week was kept")
	}
	if dir, err := runDir(withExecSurface(context.Background(), surfaceLocal)); dir != "" || err != nil {
		t.Errorf("the host surface got a run folder: %q %v", dir, err)
	}
}
