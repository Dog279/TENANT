package main

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"tenant/internal/memory/soul"
	"tenant/internal/model"
	"tenant/internal/model/backend/claudecode"
	"tenant/internal/peering"
	githubp "tenant/internal/plugins/github"
	"tenant/internal/plugins/gsuite"
	"tenant/internal/plugins/imessage"
	"tenant/internal/plugins/osys"
	xp "tenant/internal/plugins/x"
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
		{"config.json", oneShot, launchConfigPath(cfgDir)},
		{"the merge rules", resolveOSRoots(&pluginFlags{}, cfgDir, dataDir, "", nil), githubp.MergeConfigPath(cfgDir)},
		{"the merge rules temp file", oneShot, githubp.MergeConfigPath(cfgDir) + ".456.tmp"},
	} {
		if err := tc.roots.Check(tc.path, true); err == nil || !strings.Contains(err.Error(), "hard boundary") {
			t.Errorf("%s: %s must be refused as a hard boundary, got %v", tc.name, filepath.Base(tc.path), err)
		}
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

func TestFileToolsCannotReadSecrets(t *testing.T) {
	_, sshKey, claudeCreds := fakeHome(t)
	cfgDir, dataDir, _ := controlFilesFixture(t)
	keys := t.TempDir()
	saKey, tlsKey := filepath.Join(keys, "sa[prod].json"), filepath.Join(keys, "dashboard.key")
	_, peerKey := peering.CertPaths(cfgDir)
	secrets := []string{
		launchConfigPath(cfgDir), credentialsPath(cfgDir), peering.PeersPath(cfgDir), peerKey,
		filepath.Join(cfgDir, "mcp", "mcp-0123.json"), atlassianTokenPath(cfgDir),
		githubp.TokenPath(cfgDir), gsuite.EmbeddedOAuthPath(cfgDir),
		xp.TokenPath(dataDir), dashboardAuthTokenPath(cfgDir),
		saKey, tlsKey, sshKey, claudeCreds,
	}
	for _, p := range secrets {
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
	c := &commonFlags{agent: "main", cfgDir: cfgDir, dataDir: dataDir, lc: lc}
	mux, _, cleanup, err := buildToolMux(context.Background(), c, nil, testPluginFlags(func(pf *pluginFlags) { osFlagsOf(pf).on = true }), nil,
		slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("buildToolMux: %v", err)
	}
	defer cleanup()
	read := func(p string) (string, bool) {
		b, _ := json.Marshal(map[string]string{"path": p})
		out, isErr, err := mux.Dispatch(context.Background(), model.ToolCall{Name: "os_read_file", Arguments: b})
		if err != nil {
			t.Fatal(err)
		}
		return out, isErr
	}
	for _, p := range secrets {
		if out, isErr := read(p); !isErr || !strings.Contains(out, "hard boundary") || strings.Contains(out, "s3cret") {
			t.Errorf("reading %s must be refused without leaking: isErr=%v %q", p, isErr, out)
		}
	}
	note := filepath.Join(dataDir, "notes.md")
	if err := os.WriteFile(note, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, isErr := read(note); isErr || out != "hello" {
		t.Errorf("an ordinary file must still read: isErr=%v %q", isErr, out)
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

func TestOwnerReadsRefuseTheDataAndLogsFolders(t *testing.T) {
	cfgDir, dataDir, logs := t.TempDir(), t.TempDir(), t.TempDir()
	c := &commonFlags{cfgDir: cfgDir, dataDir: dataDir, logDir: logs}
	guard := ownerReadGuard(c)
	soulDir := t.TempDir()
	for _, p := range []string{filepath.Join(dataDir, "facts.db"), filepath.Join(logs, "logbook.db"), filepath.Join(soulDir, "rules.md")} {
		if err := os.WriteFile(p, []byte("Be brief."), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []string{filepath.Join(dataDir, "facts.db"), filepath.Join(logs, "logbook.db")} {
		if err := guard(p); err == nil {
			t.Errorf("%s must be refused", p)
		}
	}
	if runtime.GOOS != "windows" {
		if err := os.Symlink(filepath.Join(dataDir, "facts.db"), filepath.Join(soulDir, "link.md")); err != nil {
			t.Fatal(err)
		}
	}
	mc := memControl{cfgDir: cfgDir, agentID: "main", refuse: guard}
	if out := mc.SoulImport(filepath.Join(dataDir, "facts.db")); !strings.Contains(out, "import failed") {
		t.Errorf("a soul import from the data folder must fail: %q", out)
	}
	out := mc.SoulImport(soulDir)
	if !strings.Contains(out, "imported 1 block(s) from rules.md ") || (runtime.GOOS != "windows" && !strings.Contains(out, "refused (inside Tenant's data or logs folder): link.md")) {
		t.Errorf("a folder import must take rules.md only: %q", out)
	}
	if err := guard(filepath.Join(soulDir, "rules.md")); err != nil {
		t.Errorf("a file elsewhere must stay readable: %v", err)
	}
}

func TestFileToolsRefuseAQuarantinedLogBook(t *testing.T) {
	fakeHome(t)
	cfgDir, dataDir, logs := t.TempDir(), t.TempDir(), t.TempDir()
	moved := filepath.Join(logs, "logbook.db.corrupt-20261219-120000")
	ordinary := filepath.Join(logs, "logbook.txt")
	for _, p := range []string{moved, moved + "-wal", moved + "-shm", moved + "-journal", ordinary} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	c := &commonFlags{cfgDir: cfgDir, dataDir: dataDir, logDir: logs}
	r := resolveOSRoots(testPluginFlags(func(pf *pluginFlags) { osFlagsOf(pf).writeRoots = logs }), cfgDir, dataDir, c.logsRoot(), nil)
	for _, p := range []string{moved, moved + "-wal", moved + "-shm", moved + "-journal"} {
		for _, write := range []bool{false, true} {
			if err := r.Check(p, write); err == nil || !strings.Contains(err.Error(), "holds secrets") {
				t.Errorf("%s (write=%v) must be refused as secret, got %v", filepath.Base(p), write, err)
			}
		}
	}
	if err := r.Check(ordinary, true); err != nil {
		t.Errorf("%s must stay writable: %v", ordinary, err)
	}
}
