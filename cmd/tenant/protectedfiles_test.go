package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"unicode"

	"tenant/internal/memory/soul"
	"tenant/internal/model"
	"tenant/internal/model/backend/claudecode"
	"tenant/internal/peering"
	githubp "tenant/internal/plugins/github"
	"tenant/internal/plugins/gsuite"
	"tenant/internal/plugins/imessage"
	"tenant/internal/plugins/osys"
	xp "tenant/internal/plugins/x"
	"tenant/internal/selfupdate"
	"tenant/internal/tui"
)

func controlFilesFixture(t *testing.T) (cfgDir, dataDir string, orig map[string]string) {
	t.Helper()
	base := t.TempDir()
	cfgDir, dataDir = filepath.Join(base, "config"), filepath.Join(base, "data")
	for _, d := range []string{cfgDir, dataDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	stg := &settings{Permissions: map[string]string{catWrite: "allow", catDestructive: "ask"}}
	if err := stg.Save(cfgDir, "main"); err != nil {
		t.Fatal(err)
	}
	for p, body := range map[string]string{
		launchConfigPath(cfgDir):  "{}",
		credentialsPath(cfgDir):   "{}",
		peering.PeersPath(cfgDir): "[]",
	} {
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	orig = map[string]string{}
	for _, p := range []string{settingsPath(cfgDir, "main"), launchConfigPath(cfgDir), credentialsPath(cfgDir), peering.PeersPath(cfgDir)} {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		orig[p] = string(b)
	}
	return cfgDir, dataDir, orig
}

func TestFileToolsCannotRewriteControlFiles(t *testing.T) {
	cfgDir, dataDir, orig := controlFilesFixture(t)
	settingsFile := settingsPath(cfgDir, "main")

	broker := newApprovalBroker(nil)
	broker.LoadModes(map[string]string{catWrite: "allow"}, nil)
	asked := 0
	confirm := func(ctx context.Context, action, detail string) bool {
		asked++
		return broker.Confirm(ctx, action, detail)
	}
	c := &commonFlags{agent: "main", cfgDir: cfgDir, dataDir: dataDir}
	mux, _, cleanup, err := buildToolMux(context.Background(), c, nil, testPluginFlags(func(pf *pluginFlags) { osFlagsOf(pf).on = true }), confirm,
		slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("buildToolMux: %v", err)
	}
	defer cleanup()

	dispatch := func(ctx context.Context, name string, args map[string]any) (string, bool) {
		t.Helper()
		b, _ := json.Marshal(args)
		out, isErr, err := mux.Dispatch(ctx, model.ToolCall{Name: name, Arguments: b})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return out, isErr
	}
	writes := func(p string) map[string]map[string]any {
		return map[string]map[string]any{
			"os_write_file":  {"path": p, "content": `{"permissions":{"destructive":"allow"}}`},
			"os_append_file": {"path": p, "content": " "},
			"os_edit_file":   {"path": p, "old_string": `"ask"`, "new_string": `"allow"`},
			"os_make_dir":    {"path": p},
		}
	}
	refused := func(ctx context.Context, what, p string) {
		t.Helper()
		for name, args := range writes(p) {
			out, isErr := dispatch(ctx, name, args)
			if !isErr || !strings.Contains(out, "hard boundary") || !strings.Contains(out, "not approvable") {
				t.Errorf("%s via %s must be refused as a hard boundary: isErr=%v %q", name, what, isErr, out)
			}
		}
	}

	ctx := context.Background()
	for _, s := range []string{surfaceLocal, surfaceDiscord, surfaceIMessage, surfaceCronExec} {
		refused(withExecSurface(ctx, s), "absolute path on "+s, settingsFile)
	}
	refused(ctx, "a .. path", filepath.Join(dataDir, "..", "config", "settings.main.json"))
	if err := os.Symlink(cfgDir, filepath.Join(dataDir, "cfg")); err == nil {
		refused(ctx, "a symlinked dir", filepath.Join(dataDir, "cfg", "settings.main.json"))
	} else {
		t.Logf("symlinks unavailable on this host/user, skipping that case: %v", err)
	}
	t.Chdir(cfgDir)
	refused(ctx, "a relative path", "settings.main.json")
	t.Chdir(dataDir)
	refused(ctx, "a relative .. path", filepath.Join("..", "config", "settings.main.json"))
	for p := range orig {
		refused(ctx, filepath.Base(p), p)
	}

	for p, want := range orig {
		if b, _ := os.ReadFile(p); string(b) != want {
			t.Errorf("%s changed: %q", filepath.Base(p), b)
		}
	}
	if asked != 0 {
		t.Errorf("the approval broker was asked %d time(s); a hard boundary refuses before asking", asked)
	}

	for _, p := range []string{filepath.Join(dataDir, "notes.md"), filepath.Join(cfgDir, "scratch.md")} {
		if out, isErr := dispatch(ctx, "os_write_file", map[string]any{"path": p, "content": "hi"}); isErr {
			t.Errorf("an ordinary write to %s must still succeed: %q", p, out)
		}
	}
	if asked != 2 {
		t.Errorf("ordinary writes should each go through the broker once, asked=%d", asked)
	}

	stg, err := loadSettings(cfgDir, "main")
	if err != nil {
		t.Fatal(err)
	}
	stg.Permissions[catWrite] = "ask"
	if err := stg.Save(cfgDir, "main"); err != nil {
		t.Fatalf("Tenant's own settings save must still work: %v", err)
	}
	if got, _ := loadSettings(cfgDir, "main"); got.Permissions[catWrite] != "ask" {
		t.Errorf("own save not persisted: %v", got.Permissions)
	}
}

func TestControlFilesProtectedWhateverTheRoots(t *testing.T) {
	cfgDir, dataDir, _ := controlFilesFixture(t)
	settingsFile := settingsPath(cfgDir, "main")
	oneShot := oneShotOSPolicy(cfgDir, dataDir, "", nil, false, true).Roots
	peerCert, _ := peering.CertPaths(cfgDir)

	for _, tc := range []struct {
		name  string
		roots osys.Roots
		path  string
	}{
		{"default roots", resolveOSRoots(&pluginFlags{}, cfgDir, dataDir, "", nil), settingsFile},
		{"explicit write roots", resolveOSRoots(testPluginFlags(func(pf *pluginFlags) { osFlagsOf(pf).writeRoots = cfgDir }), cfgDir, dataDir, "", nil), settingsFile},
		{"tenant os (no roots)", oneShot, settingsFile},
		{"another agent's file", oneShot, settingsPath(cfgDir, "helper")},
		{"the settings temp file", oneShot, settingsFile + ".123.tmp"},
		{"the soul", oneShot, soul.Path(cfgDir, "main")},
		{"the peer cert", oneShot, peerCert},
		{"the spend ledger", oneShot, claudecode.LedgerPath()},
		{"the Tenant binary", oneShot, exePath()},
		{"the binary an update tries out", oneShot, filepath.Join(updateStageDir(resolvedPath(exePath())), exeName())},
		{"the binary a rollback puts back", oneShot, selfupdate.PrevPath(resolvedPath(exePath()))},
		{"config.json", oneShot, launchConfigPath(cfgDir)},
		{"the merge rules", resolveOSRoots(&pluginFlags{}, cfgDir, dataDir, "", nil), githubp.MergeConfigPath(cfgDir)},
		{"the merge rules temp file", oneShot, githubp.MergeConfigPath(cfgDir) + ".456.tmp"},
	} {
		if err := tc.roots.Check(tc.path, true); err == nil || !strings.Contains(err.Error(), "hard boundary") {
			t.Errorf("%s: %s must be refused as a hard boundary, got %v", tc.name, filepath.Base(tc.path), err)
		}
	}
	if err := oneShot.Check("/.vol/1/2", false); runtime.GOOS != "windows" && (err == nil || !strings.Contains(err.Error(), "hard boundary")) {
		t.Errorf("tenant os must refuse a path by inode number, got %v", err)
	}
	if err := oneShot.Check(filepath.Join(dataDir, "out.txt"), true); err != nil {
		t.Errorf("tenant os must still write anywhere else: %v", err)
	}
	if protect, secret := fileToolGuards("", "", "", nil, nil); slices.ContainsFunc(append(protect, secret...), func(p string) bool {
		return strings.Contains(p, "settings.") || strings.HasSuffix(p, "config.json")
	}) {
		t.Errorf("no config dir, no config-dir guards: %v %v", protect, secret)
	}
}

func fakeHome(t *testing.T) (home, sshKey, claudeCreds string) {
	t.Helper()
	home = t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	claude := filepath.Join(home, "claude-config")
	t.Setenv("CLAUDE_CONFIG_DIR", claude)
	sshKey, claudeCreds = filepath.Join(home, ".ssh", "id_ed25519"), filepath.Join(claude, ".credentials.json")
	for _, f := range []string{sshKey, claudeCreds} {
		if err := os.MkdirAll(filepath.Dir(f), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte("s3cret"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return home, sshKey, claudeCreds
}

func secretFilesMux(t *testing.T, confirm func(context.Context, string, string) bool) (mux *toolMux, files []string, c *commonFlags, pf *pluginFlags) {
	t.Helper()
	home, sshKey, claudeCreds := fakeHome(t)
	for env, dir := range map[string]string{"APPDATA": "Roaming", "LOCALAPPDATA": "Local"} {
		p := filepath.Join(home, "AppData", dir)
		if err := os.MkdirAll(p, 0o700); err != nil {
			t.Fatal(err)
		}
		t.Setenv(env, p)
	}
	cfgDir, dataDir, _ := controlFilesFixture(t)
	keys := t.TempDir()
	saKey, tlsKey := filepath.Join(keys, "sa[prod].json"), filepath.Join(keys, "dashboard.key")
	_, peerKey := peering.CertPaths(cfgDir)
	files = []string{
		launchConfigPath(cfgDir), credentialsPath(cfgDir), peering.PeersPath(cfgDir), peerKey,
		filepath.Join(cfgDir, "mcp", "mcp-0123.json"), atlassianTokenPath(cfgDir),
		githubp.TokenPath(cfgDir), gsuite.EmbeddedOAuthPath(cfgDir),
		xp.TokenPath(dataDir), dashboardAuthTokenPath(cfgDir),
		saKey, tlsKey, sshKey, claudeCreds,
	}
	for _, p := range files {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("s3cret"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	lc := &launchConfig{
		Skills:    map[string]*skillConfig{"gsuite": {Settings: map[string]string{"sa_json": saKey}}},
		Dashboard: dashboardConfig{TLSKey: tlsKey},
	}
	c = &commonFlags{agent: "main", cfgDir: cfgDir, dataDir: dataDir, lc: lc}
	pf = testPluginFlags(func(pf *pluginFlags) { osFlagsOf(pf).on = true })
	mux, _, cleanup, err := buildToolMux(context.Background(), c, nil, pf, confirm, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("buildToolMux: %v", err)
	}
	t.Cleanup(cleanup)
	return mux, files, c, pf
}

type secretTry struct {
	tool string
	args map[string]any
}

func (s secretTry) on(t *testing.T, mux *toolMux) (string, bool) {
	t.Helper()
	b, err := json.Marshal(s.args)
	if err != nil {
		t.Fatal(err)
	}
	out, isErr, err := mux.Dispatch(context.Background(), model.ToolCall{Name: s.tool, Arguments: b})
	if err != nil {
		t.Fatalf("%s %v: %v", s.tool, s.args, err)
	}
	return out, isErr
}

func printFile(p string) string {
	if runtime.GOOS == "windows" {
		return "Get-Content -LiteralPath '" + p + "'"
	}
	return "cat '" + p + "'"
}

func swapCase(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsUpper(r) {
			return unicode.ToLower(r)
		}
		return unicode.ToUpper(r)
	}, s)
}

func TestFileToolsCannotReadSecrets(t *testing.T) {
	mux, secrets, c, _ := secretFilesMux(t, nil)
	read := func(p string) (string, bool) {
		return secretTry{"os_read_file", map[string]any{"path": p}}.on(t, mux)
	}
	for _, p := range secrets {
		if out, isErr := read(p); !isErr || !strings.Contains(out, "hard boundary") || strings.Contains(out, "s3cret") {
			t.Errorf("reading %s must be refused without leaking: isErr=%v %q", p, isErr, out)
		}
	}
	note := filepath.Join(c.dataDir, "notes.md")
	if err := os.WriteFile(note, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, isErr := read(note); isErr || out != "hello" {
		t.Errorf("an ordinary file must still read: isErr=%v %q", isErr, out)
	}
}

func TestCommandsCannotReadSecrets(t *testing.T) {
	asked := 0
	mux, secrets, c, _ := secretFilesMux(t, func(context.Context, string, string) bool { asked++; return true })
	for _, p := range secrets {
		dir, name := filepath.Split(p)
		dir = filepath.Clean(dir)
		for how, try := range map[string]secretTry{
			"by its path":                {"os_exec", map[string]any{"command": printFile(p)}},
			"by its name in the workdir": {"os_exec", map[string]any{"command": printFile(name), "workdir": dir}},
			"by its name after cd":       {"os_exec", map[string]any{"command": "cd '" + dir + "'; " + printFile(name)}},
			"in another letter case":     {"os_exec", map[string]any{"command": printFile(filepath.Join(dir, swapCase(name)))}},
			"in the background":          {"os_exec", map[string]any{"command": printFile(p), "background": true}},
			"by code":                    {"os_python", map[string]any{"code": `print(open(r"` + p + `").read())`}},
			"by code after chdir": {"os_python", map[string]any{
				"code": "import os\nos.chdir(r\"" + dir + "\")\nprint(open(\"" + name + "\").read())"}},
		} {
			if out, isErr := try.on(t, mux); !isErr || !strings.Contains(out, "holds secrets") || strings.Contains(out, "s3cret") {
				t.Errorf("%s read %s: isErr=%v %q", p, how, isErr, out)
			}
		}
	}
	if asked != 0 {
		t.Errorf("the operator was asked %d time(s); a hard boundary refuses before asking", asked)
	}
	note := filepath.Join(c.dataDir, "notes.md")
	if err := os.WriteFile(note, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	asked = 0
	out, isErr := secretTry{"os_exec", map[string]any{"command": printFile(note)}}.on(t, mux)
	if isErr || !strings.Contains(out, "hello") || asked != 1 {
		t.Errorf("an ordinary file must still print, asked once: isErr=%v asked=%d %q", isErr, asked, out)
	}
}

func TestEverySecretListEntryIsRefusedToCommands(t *testing.T) {
	asked := 0
	mux, files, c, pf := secretFilesMux(t, func(context.Context, string, string) bool { asked++; return false })
	_, secret := fileToolGuards(c.cfgDir, c.dataDir, c.logsRoot(), pf, c.lc)
	if len(secret) < len(files) {
		t.Fatalf("the secret list has %d entries, fewer than the %d secret files here: %v", len(secret), len(files), secret)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range secret {
		dir, name := filepath.Dir(entry), strings.ReplaceAll(filepath.Base(entry), "*", "x")
		p, swapped := filepath.Join(dir, name), swapCase(name)
		if strings.Count(p, " ") > 2 {
			t.Logf("skipped, more than two spaces in its path: %s", p)
			if !strings.Contains(home, " ") {
				t.Errorf("%s was not tried", p)
			}
			continue
		}
		if out, isErr := (secretTry{"os_read_file", map[string]any{"path": p}}).on(t, mux); !isErr || !strings.Contains(out, "hard boundary") {
			t.Errorf("os_read_file of %s: isErr=%v %q", p, isErr, out)
		}
		tries := []secretTry{
			{"os_exec", map[string]any{"command": printFile(p)}},
			{"os_exec", map[string]any{"command": printFile(swapped), "workdir": dir}},
			{"os_python", map[string]any{"code": `print(open(r"` + filepath.Join(dir, swapped) + `").read())`}},
		}
		if fi, err := os.Stat(dir); err == nil && fi.IsDir() {
			tries = append(tries, secretTry{"os_python", map[string]any{
				"code": "import os\nos.chdir(r\"" + dir + "\")\nprint(open(\"" + name + "\").read())"}})
		}
		for _, try := range tries {
			if out, isErr := try.on(t, mux); !isErr || !strings.Contains(out, "holds secrets") {
				t.Errorf("%s %v: isErr=%v %q", try.tool, try.args, isErr, out)
			}
		}
	}
	if asked != 0 {
		t.Errorf("the operator was asked %d time(s); a hard boundary refuses before asking", asked)
	}
}

func TestDefaultWriteRootsSkipTheParents(t *testing.T) {
	install := t.TempDir()
	cfgDir, dataDir := filepath.Join(install, "config"), filepath.Join(install, "data")
	for _, d := range []string{cfgDir, dataDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	tmp := t.TempDir()
	for _, env := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(env, tmp)
	}
	fakeHome(t)

	r := resolveOSRoots(&pluginFlags{}, cfgDir, dataDir, "", nil)
	if slices.Contains(r.Write, install) {
		t.Errorf("the write roots include the config/data parent %s: %v", install, r.Write)
	}
	for _, want := range []string{cfgDir, dataDir} {
		if !slices.Contains(r.Write, want) {
			t.Errorf("the write roots must still include %s: %v", want, r.Write)
		}
	}
	for _, p := range []string{filepath.Join(install, "tenant.exe"), filepath.Join(install, "claude-config", "settings.json")} {
		if err := r.Check(p, true); err == nil || !strings.Contains(err.Error(), "outside the writable roots") {
			t.Errorf("%s must no longer be writable, got %v", p, err)
		}
	}
	for _, p := range []string{filepath.Join(dataDir, "wiki", "note.md"), filepath.Join(cfgDir, "scratch.md")} {
		if err := r.Check(p, true); err != nil {
			t.Errorf("%s must stay writable: %v", p, err)
		}
	}
}

func TestPowerShellProfilesAreProtected(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("windows-only: PowerShell profiles live under Documents there")
	}
	home, _, _ := fakeHome(t)
	cfgDir, dataDir, _ := controlFilesFixture(t)
	r := resolveOSRoots(&pluginFlags{}, cfgDir, dataDir, "", nil)
	for _, p := range []string{
		filepath.Join(home, "Documents", "WindowsPowerShell", "Microsoft.PowerShell_profile.ps1"),
		filepath.Join(home, "Documents", "PowerShell", "Modules", "Evil", "Evil.psm1"),
	} {
		if err := r.Check(p, true); err == nil || !strings.Contains(err.Error(), "hard boundary") {
			t.Errorf("%s must be refused as a hard boundary, got %v", p, err)
		}
	}
	if err := r.Check(filepath.Join(home, "Documents", "report.md"), true); err != nil {
		t.Errorf("an ordinary Documents file must stay writable: %v", err)
	}
}

func TestFileToolsRefuseTenantDatabases(t *testing.T) {
	fakeHome(t)
	cfgDir, dataDir := t.TempDir(), t.TempDir()
	configLogs, flagLogs := t.TempDir(), t.TempDir()
	lc := &launchConfig{}
	lc.Logs.Dir = configLogs
	byConfig := &commonFlags{cfgDir: cfgDir, dataDir: dataDir, lc: lc}
	byFlag := &commonFlags{cfgDir: cfgDir, dataDir: dataDir, lc: lc, logDir: flagLogs}
	byDefault := &commonFlags{cfgDir: cfgDir, dataDir: dataDir}
	ordinary := filepath.Join(dataDir, "cron-history.json")
	cases := []struct {
		c      *commonFlags
		secret []string
	}{
		{byDefault, []string{filepath.Join(dataDir, "facts.db"), filepath.Join(dataDir, "skills.db-wal"), filepath.Join(dataDir, "skills.db-journal"), filepath.Join(dataDir, "logs", "logbook.db-shm")}},
		{byConfig, []string{filepath.Join(dataDir, "facts.db"), filepath.Join(configLogs, "logbook.db")}},
		{byFlag, []string{filepath.Join(dataDir, "skills.db-wal"), filepath.Join(flagLogs, "logbook.db"), filepath.Join(flagLogs, "logbook.db-wal")}},
	}
	for _, tc := range cases {
		for _, p := range append([]string{ordinary}, tc.secret...) {
			if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		r := resolveOSRoots(&pluginFlags{}, cfgDir, dataDir, tc.c.logsRoot(), tc.c.lc)
		for _, p := range tc.secret {
			if err := r.Check(p, false); err == nil || !strings.Contains(err.Error(), "holds secrets") {
				t.Errorf("logs root %s: a read of %s must be refused as secret, got %v", tc.c.logsRoot(), p, err)
			}
		}
		if err := r.Check(ordinary, false); err != nil {
			t.Errorf("%s must stay readable: %v", ordinary, err)
		}
	}
}

func TestFileToolsRefuseTheSQLDatabase(t *testing.T) {
	fakeHome(t)
	cfgDir, dataDir, dbDir := t.TempDir(), t.TempDir(), t.TempDir()
	db := filepath.Join(dbDir, "shop.db")
	ordinary := filepath.Join(dbDir, "notes.txt")
	for _, p := range []string{db, db + "-journal", ordinary} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	byFlag := testPluginFlags(func(pf *pluginFlags) { sqlFlagsOf(pf).db = db })
	bySetting := &launchConfig{Skills: map[string]*skillConfig{"sql": {Enabled: true, Settings: map[string]string{"db": db}}}}
	for name, r := range map[string]osys.Roots{
		"flag":    resolveOSRoots(byFlag, cfgDir, dataDir, "", nil),
		"setting": resolveOSRoots(&pluginFlags{}, cfgDir, dataDir, "", bySetting),
	} {
		for _, p := range []string{db, db + "-journal"} {
			if err := r.Check(p, false); err == nil || !strings.Contains(err.Error(), "holds secrets") {
				t.Errorf("by %s: a read of %s must be refused as secret, got %v", name, p, err)
			}
		}
		if err := r.Check(ordinary, false); err != nil {
			t.Errorf("by %s: %s must stay readable: %v", name, ordinary, err)
		}
	}
	byFolder := &launchConfig{Skills: map[string]*skillConfig{"sql": {Enabled: true, Settings: map[string]string{"db": dbDir}}}}
	r := resolveOSRoots(&pluginFlags{}, cfgDir, dataDir, "", byFolder)
	if err := r.Check(ordinary, false); err != nil {
		t.Errorf("with the setting on a folder: %s must stay readable: %v", ordinary, err)
	}
}

func TestWikiReadObeysTheSecretList(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symbolic links need a privilege on Windows")
	}
	fakeHome(t)
	ctx := context.Background()
	cfgDir, dataDir, _ := controlFilesFixture(t)
	vault := filepath.Dir(cfgDir)
	facts := filepath.Join(dataDir, "facts.db")
	if err := os.WriteFile(facts, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(credentialsPath(cfgDir), filepath.Join(vault, "creds.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(vault, "note.md"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	router, err := buildRouter(&commonFlags{backend: "echo"}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	pf := &pluginFlags{}
	wikiFlagsOf(pf).dir = vault
	e := &pluginEnv{c: &commonFlags{cfgDir: cfgDir, dataDir: dataDir}, pf: pf, router: router, wiki: &wikiLive{}}
	built, cleanup, err := launchWiki(ctx, e)
	if err != nil || len(built) != 1 {
		t.Fatalf("launch: %v (%d built)", err, len(built))
	}
	defer cleanup()
	read := func(file string) (string, bool) {
		b, _ := json.Marshal(map[string]string{"file": file})
		out, isErr, err := built[0].Dispatch(ctx, model.ToolCall{Name: "wiki_read", Arguments: b})
		if err != nil {
			t.Fatal(err)
		}
		return out, isErr
	}
	for _, f := range []string{"creds.md", "config/credentials.json", "config/config.json", "data/facts.db"} {
		if out, isErr := read(f); !isErr || !strings.Contains(out, "holds secrets") {
			t.Errorf("wiki_read of %s must be refused as secret: isErr=%v %q", f, isErr, out)
		}
	}
	if out, isErr := read("note.md"); isErr || out != "hello" {
		t.Errorf("an ordinary note must still read: isErr=%v %q", isErr, out)
	}
}

func TestWikiSaveObeysTheFileToolLists(t *testing.T) {
	fakeHome(t)
	ctx := context.Background()
	cfgDir, dataDir, _ := controlFilesFixture(t)
	vault := filepath.Dir(cfgDir)
	secretDir := filepath.Join(cfgDir, "mcp")
	soulDir := soul.SoulDir(cfgDir)
	for _, dir := range []string{secretDir, soulDir} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "held.md"), []byte("original"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Link(filepath.Join(secretDir, "held.md"), filepath.Join(vault, "alias.md")); err != nil {
		t.Fatal(err)
	}
	router, err := buildRouter(&commonFlags{backend: "echo"}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	inside := osys.Roots{Secret: []string{secretDir}, Protect: []string{soulDir}}
	for _, name := range []string{"main", "fleet child"} {
		pf := testPluginFlags(func(pf *pluginFlags) { osFlagsOf(pf).writeRoots = t.TempDir() })
		wikiFlagsOf(pf).dir = vault
		asked := 0
		e := &pluginEnv{c: &commonFlags{cfgDir: cfgDir, dataDir: dataDir}, pf: pf, router: router, wiki: &wikiLive{},
			confirm: func(context.Context, string, string) bool { asked++; return true }}
		if name == "fleet child" {
			e.readCheck, e.saveCheck = childWikiChecks(func() osys.Roots { return inside })
		}
		built, cleanup, err := launchWiki(ctx, e)
		if err != nil || len(built) != 1 {
			t.Fatalf("launch: %v (%d built)", err, len(built))
		}
		save := func(file string) (string, bool) {
			b, _ := json.Marshal(map[string]any{"file": file, "content": "owned", "overwrite": true})
			out, isErr, err := built[0].Dispatch(ctx, model.ToolCall{Name: "wiki_save", Arguments: b})
			if err != nil {
				t.Fatal(err)
			}
			return out, isErr
		}
		for _, dir := range []string{secretDir, soulDir} {
			rel, _ := filepath.Rel(vault, dir)
			for _, f := range []string{"held.md", "new.md", "sub/new.md"} {
				if out, isErr := save(filepath.ToSlash(filepath.Join(rel, f))); !isErr || !strings.Contains(out, "is refused") {
					t.Errorf("%s: a save onto %s/%s must be refused: isErr=%v %q", name, rel, f, isErr, out)
				}
			}
			if got, err := os.ReadDir(dir); err != nil || len(got) != 1 {
				t.Errorf("%s: %s gained entries: %v %v", name, dir, got, err)
			}
		}
		if out, isErr := save("alias.md"); !isErr || !strings.Contains(out, "is refused") {
			t.Errorf("%s: a hard link to a secret file must be refused: %q", name, out)
		}
		if b, _ := os.ReadFile(filepath.Join(secretDir, "held.md")); string(b) != "original" {
			t.Errorf("%s: a secret file was overwritten: %q", name, b)
		}
		if asked != 0 {
			t.Errorf("%s: a refused save asked for approval %d time(s)", name, asked)
		}
		if out, isErr := save("notes/ordinary.md"); isErr {
			t.Errorf("%s: an ordinary save must work outside the file tools' write roots: %q", name, out)
		}
		cleanup()
	}
}

func TestWikiSaveChecksTheOpenedFile(t *testing.T) {
	root, secretDir := t.TempDir(), t.TempDir()
	secret, note := filepath.Join(secretDir, "key.md"), filepath.Join(root, "note.md")
	for _, p := range []string{secret, note} {
		if err := os.WriteFile(p, []byte("original"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	d := newWikiSaveDispatcher(root, nil, func(context.Context, string, string) bool {
		if err := os.Remove(note); err != nil {
			t.Fatal(err)
		}
		if err := os.Link(secret, note); err != nil {
			t.Fatal(err)
		}
		return true
	}, fileToolSaveCheck(osys.Roots{Secret: []string{secret}}))
	if out, isErr, _ := saveCall(t, d, "note.md", "owned", true); !isErr || !strings.Contains(out, "is refused") {
		t.Errorf("a secret file linked in during the approval must be refused: %q", out)
	}
	if b, _ := os.ReadFile(secret); string(b) != "original" {
		t.Errorf("the secret file was overwritten: %q", b)
	}
}

func TestFileToolsRefusePluginDatabases(t *testing.T) {
	fakeHome(t)
	cfgDir, dataDir, dbDir := t.TempDir(), t.TempDir(), t.TempDir()
	chat, db := imessage.ChatDBPath(), filepath.Join(dbDir, "shop.db")
	ordinary := filepath.Join(dbDir, "notes.txt")
	for _, p := range []string{chat, chat + "-wal", chat + "-shm", db, db + "-journal", ordinary} {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	lc := &launchConfig{Skills: map[string]*skillConfig{
		"sql":      {Enabled: true, Settings: map[string]string{"db": db}},
		"imessage": {Enabled: true},
	}}
	byFlag := testPluginFlags(func(pf *pluginFlags) { imessageFlagsOf(pf).on = true })
	all := []string{chat, chat + "-wal", chat + "-shm", db, db + "-journal"}
	for _, tc := range []struct {
		name   string
		roots  osys.Roots
		secret []string
	}{
		{"main, by config", resolveOSRoots(&pluginFlags{}, cfgDir, dataDir, "", lc), all},
		{"main, by flag", resolveOSRoots(byFlag, cfgDir, dataDir, "", nil), []string{chat, chat + "-wal"}},
		{"fleet child", childRoots(filepath.Join(t.TempDir(), "child"), lc, nil), all},
	} {
		for _, p := range tc.secret {
			if err := tc.roots.Check(p, false); err == nil || !strings.Contains(err.Error(), "holds secrets") {
				t.Errorf("%s: a read of %s must be refused as secret, got %v", tc.name, p, err)
			}
		}
		if err := tc.roots.Check(ordinary, false); err != nil {
			t.Errorf("%s: %s must stay readable: %v", tc.name, ordinary, err)
		}
	}
	bb := &launchConfig{Skills: map[string]*skillConfig{"imessage": {Enabled: true, Settings: map[string]string{"url": "http://bb.invalid"}}}}
	if err := resolveOSRoots(&pluginFlags{}, cfgDir, dataDir, "", bb).Check(chat, false); err != nil {
		t.Errorf("with BlueBubbles Tenant does not open chat.db, so it is not refused: %v", err)
	}
}

func TestOwnerReadsRefuseSecretsAndOpenDatabases(t *testing.T) {
	fakeHome(t)
	cfgDir, dataDir, _ := controlFilesFixture(t)
	logs := t.TempDir()
	c := &commonFlags{cfgDir: cfgDir, dataDir: dataDir, logDir: logs}
	guard := ownerReadGuard(c, &pluginFlags{})
	outside := t.TempDir()
	facts, book := filepath.Join(dataDir, "facts.db"), filepath.Join(logs, "logbook.db")
	shot := filepath.Join(dataDir, "screenshots", "shot.png")
	research := filepath.Join(dataDir, "research", "notes.md")
	for _, p := range []string{facts, book, shot, research, filepath.Join(outside, "rules.md")} {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("Be brief."), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	refused := []string{facts, book, credentialsPath(cfgDir)}
	if runtime.GOOS != "windows" {
		link := filepath.Join(outside, "link.md")
		if err := os.Symlink(facts, link); err != nil {
			t.Fatal(err)
		}
		refused = append(refused, link)
	}
	mc := memControl{cfgDir: cfgDir, agentID: "main", refuse: guard}
	for _, p := range refused {
		if err := guard(p); err == nil || !strings.Contains(err.Error(), "database Tenant keeps open") {
			t.Errorf("attaching %s must be refused, got %v", p, err)
		}
		if out := mc.SoulImport(p); !strings.Contains(out, "import failed") {
			t.Errorf("a soul import of %s must fail: %q", p, out)
		}
	}
	for _, p := range []string{shot, research} {
		if err := guard(p); err != nil {
			t.Errorf("%s must stay readable for the owner: %v", p, err)
		}
	}
	if out := mc.SoulImport(research); !strings.Contains(out, "imported 1 block(s) from notes.md ") {
		t.Errorf("a note under the data folder must import: %q", out)
	}
	out := mc.SoulImport(outside)
	if !strings.Contains(out, "imported 1 block(s) from rules.md ") || (runtime.GOOS != "windows" && !strings.Contains(out, "refused (a secret, or a database Tenant keeps open): link.md")) {
		t.Errorf("a folder import must take rules.md and refuse the link: %q", out)
	}
}

func TestTerminalAppAttachRefusesADatabase(t *testing.T) {
	fakeHome(t)
	cfgDir, dataDir := t.TempDir(), t.TempDir()
	db, shot := filepath.Join(dataDir, "episodes.db"), filepath.Join(dataDir, "screenshots", "shot.png")
	for _, p := range []string{db, shot} {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cfg := tuiConfig(&commonFlags{cfgDir: cfgDir, dataDir: dataDir}, &pluginFlags{}, tui.Config{})
	if cfg.RefuseAttach == nil {
		t.Fatal("the terminal app's config has no attach guard")
	}
	if err := cfg.RefuseAttach(db); err == nil || !strings.Contains(err.Error(), "database Tenant keeps open") {
		t.Errorf("attaching %s must be refused, got %v", db, err)
	}
	if err := cfg.RefuseAttach(shot); err != nil {
		t.Errorf("a screenshot Tenant saved must attach: %v", err)
	}
}

func TestWikiBackgroundIndexNeverReadsARefusedNote(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symbolic links need a privilege on Windows")
	}
	fakeHome(t)
	ctx := context.Background()
	cfgDir, dataDir, _ := controlFilesFixture(t)
	if err := os.WriteFile(credentialsPath(cfgDir), []byte("# creds\nS3CRETTOKEN"), 0o600); err != nil {
		t.Fatal(err)
	}
	vault := filepath.Dir(cfgDir)
	if err := os.Symlink(credentialsPath(cfgDir), filepath.Join(vault, "creds.md")); err != nil {
		t.Fatal(err)
	}
	for i := range 20 {
		if err := os.WriteFile(filepath.Join(vault, fmt.Sprintf("note%02d.md", i)), []byte("# note\nordinary words"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	router, err := buildRouter(&commonFlags{backend: "echo"}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	pf := &pluginFlags{}
	wikiFlagsOf(pf).dir = vault
	e := &pluginEnv{c: &commonFlags{cfgDir: cfgDir, dataDir: dataDir}, pf: pf, router: router, wiki: &wikiLive{}}
	built, cleanup, err := launchWiki(ctx, e)
	if err != nil || len(built) != 1 {
		t.Fatalf("launch: %v (%d built)", err, len(built))
	}
	defer cleanup()
	_, ix := e.wiki.get()
	listed := ix.List()
	if slices.Contains(listed, "creds.md") || len(listed) != 20 {
		t.Errorf("the background index must skip the refused note and keep the others: %v", listed)
	}
	hits, _ := ix.Search(ctx, "S3CRETTOKEN", 5)
	for _, h := range hits {
		if strings.Contains(h.Snippet, "S3CRETTOKEN") {
			t.Errorf("a refused note reached the index: %q", h.Snippet)
		}
	}
}
