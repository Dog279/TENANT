package main

import (
	"context"
	"fmt"
	"hash/fnv"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"tenant/internal/memory/episodic"
	"tenant/internal/memory/semantic"
	"tenant/internal/memory/skills"
	"tenant/internal/plugins/gsuite"
	xp "tenant/internal/plugins/x"
	"tenant/internal/sandbox"
	"tenant/internal/secrets"
)

func TestDoctor_CheckExecSandbox(t *testing.T) {
	resetExecProfiles(t)
	e := &doctorEnv{c: &commonFlags{cfgDir: t.TempDir(), dataDir: t.TempDir(), agent: "main"}}
	withBuiltinExec(t, "host", "no restricted backend on linux: restricted is macOS-only")
	r := checkExecSandbox(context.Background(), e)
	if r.Status != statusWarn || !strings.Contains(r.Detail, "local, discord, telegram, imessage, cron-exec, cron-shell: host, unconfined (restricted can't run here: no restricted backend") ||
		!strings.Contains(r.Fix, `set "backend": "container" under "default"`) {
		t.Fatalf("fallback: %s %q", r.Status.tag(), r.Detail)
	}

	stg := &settings{ExecProfiles: map[string]execProfileSetting{"default": {Backend: "host"}}}
	if err := stg.Save(e.c.cfgDir, "main"); err != nil {
		t.Fatal(err)
	}
	if r := checkExecSandbox(context.Background(), e); r.Status != statusOK || strings.Contains(r.Detail, "can't run here") {
		t.Fatalf("an explicit host is the operator's choice: %s %q", r.Status.tag(), r.Detail)
	}

	if _, err := sandbox.Restricted(); err == nil {
		t.Skip("this OS has a restricted backend; the missing-backend case needs one without")
	}
	stg.ExecProfiles = map[string]execProfileSetting{"cron-shell": {Backend: "restricted"}}
	if err := stg.Save(e.c.cfgDir, "main"); err != nil {
		t.Fatal(err)
	}
	if r := checkExecSandbox(context.Background(), e); r.Status != statusFail || !strings.Contains(r.Detail, "UNAVAILABLE") {
		t.Fatalf("enforcing and missing: %s %q", r.Status.tag(), r.Detail)
	}
}

func TestDoctor_CheckContainerSandbox(t *testing.T) {
	resetExecProfiles(t)
	e := &doctorEnv{c: &commonFlags{cfgDir: t.TempDir(), dataDir: t.TempDir(), agent: "main"}}
	ctx := context.Background()
	if r := checkContainerSandbox(ctx, e); r.Status != statusSkip {
		t.Fatalf("no container surface: %s %q", r.Status.tag(), r.Detail)
	}

	sandbox.SetContainerDefaults(sandbox.ContainerOptions{CLI: "definitely-not-a-docker-binary-" + t.Name()})
	t.Cleanup(func() { sandbox.SetContainerDefaults(sandbox.ContainerOptions{}) })
	stg := &settings{ExecProfiles: map[string]execProfileSetting{"cron-shell": {Backend: "container"}}}
	if err := stg.Save(e.c.cfgDir, "main"); err != nil {
		t.Fatal(err)
	}
	r := checkContainerSandbox(ctx, e)
	if r.Status != statusFail || !strings.Contains(r.Detail, "cron-shell: commands do not run") || !strings.Contains(r.Detail, "CLI was not found") {
		t.Fatalf("container surface, no CLI: %s %q", r.Status.tag(), r.Detail)
	}
	if !strings.Contains(r.Fix, "install Docker Desktop") {
		t.Fatalf("the fix should be the one for a missing CLI: %q", r.Fix)
	}
}

func TestDoctor_CheckLaunchConfig(t *testing.T) {
	cases := []struct {
		name       string
		setupLC    *launchConfig
		writeRaw   string
		wantStatus checkStatus
		mustDetail string
	}{
		{
			name:       "no config file",
			setupLC:    nil,
			wantStatus: statusOK,
			mustDetail: "no active provider",
		},
		{
			name: "valid active provider",
			setupLC: &launchConfig{
				Provider: "p1",
				Providers: map[string]*providerConfig{
					"p1": {Kind: "vllm", Endpoint: "http://x", Model: "m"},
				},
			},
			wantStatus: statusOK,
			mustDetail: "active=p1/vllm",
		},
		{
			name: "active provider missing from map",
			setupLC: &launchConfig{
				Provider:  "ghost",
				Providers: map[string]*providerConfig{"p1": {Kind: "vllm"}},
			},
			wantStatus: statusFail,
			mustDetail: "not in the providers map",
		},
		{
			name: "unknown kind",
			setupLC: &launchConfig{
				Provider:  "p1",
				Providers: map[string]*providerConfig{"p1": {Kind: "frobnoz"}},
			},
			wantStatus: statusFail,
			mustDetail: "unknown kind",
		},
		{
			name:       "corrupt JSON",
			writeRaw:   "this is not json {",
			wantStatus: statusFail,
			mustDetail: "unparseable",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			if c.setupLC != nil {
				if err := c.setupLC.Save(dir); err != nil {
					t.Fatal(err)
				}
			}
			if c.writeRaw != "" {
				_ = os.WriteFile(launchConfigPath(dir), []byte(c.writeRaw), 0o644)
			}
			e := &doctorEnv{c: &commonFlags{cfgDir: dir, dataDir: t.TempDir(), agent: "main"}}
			r := checkLaunchConfig(context.Background(), e)
			if r.Status != c.wantStatus {
				t.Errorf("status = %v, want %v (detail=%q)", r.Status, c.wantStatus, r.Detail)
			}
			if c.mustDetail != "" && !strings.Contains(r.Detail, c.mustDetail) {
				t.Errorf("detail %q should contain %q", r.Detail, c.mustDetail)
			}
		})
	}
}

func TestDoctor_CheckSecretProtection(t *testing.T) {
	t.Run("no secret files", func(t *testing.T) {
		r := checkSecretProtection(context.Background(), &doctorEnv{c: &commonFlags{cfgDir: t.TempDir()}})
		if r.Status != statusOK || !strings.Contains(r.Detail, "no at-rest secret files") {
			t.Fatalf("unexpected result: %+v", r)
		}
	})

	t.Run("protected credential", func(t *testing.T) {
		dir := t.TempDir()
		if err := secrets.WriteFile(credentialsPath(dir), []byte(`{"secrets":{}}`)); err != nil {
			t.Fatal(err)
		}
		r := checkSecretProtection(context.Background(), &doctorEnv{c: &commonFlags{cfgDir: dir}})
		if r.Status != statusOK || !strings.Contains(r.Detail, "1 secret file") || !strings.Contains(r.Detail, "protected") {
			t.Fatalf("unexpected result: %+v", r)
		}
	})

	t.Run("invalid secret path", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.Mkdir(credentialsPath(dir), 0o700); err != nil {
			t.Fatal(err)
		}
		r := checkSecretProtection(context.Background(), &doctorEnv{c: &commonFlags{cfgDir: dir}})
		if r.Status != statusFail || !strings.Contains(r.Detail, "not a regular file") {
			t.Fatalf("unexpected result: %+v", r)
		}
	})

	t.Run("loose X token cache in the data dir fails", func(t *testing.T) {
		cfg, data := t.TempDir(), filepath.Join(t.TempDir(), "data")
		if err := os.MkdirAll(data, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(xp.TokenPath(data), []byte(`{}`), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(xp.TokenPath(data), 0o644); err != nil {
			t.Fatal(err)
		}
		r := checkSecretProtection(context.Background(), &doctorEnv{c: &commonFlags{cfgDir: cfg, dataDir: data}})
		if r.Status != statusFail || !strings.Contains(r.Detail, "x-token.json") {
			t.Fatalf("unexpected result: %+v", r)
		}
	})

	t.Run("protected X token cache counts", func(t *testing.T) {
		cfg, data := t.TempDir(), t.TempDir()
		if err := secrets.WriteFile(xp.TokenPath(data), []byte(`{}`)); err != nil {
			t.Fatal(err)
		}
		r := checkSecretProtection(context.Background(), &doctorEnv{c: &commonFlags{cfgDir: cfg, dataDir: data}})
		if r.Status != statusOK || !strings.Contains(r.Detail, "1 secret file") {
			t.Fatalf("unexpected result: %+v", r)
		}
	})
}

func TestManagedSecretsWithABracketInTheConfigDir(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "cfg[dev]")
	cache := filepath.Join(mcpCacheDir(cfg), "mcp-0123.json")
	if err := os.MkdirAll(filepath.Dir(cache), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cache, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	managed, err := managedSecrets(cfg, "")
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, m := range managed {
		found = found || (m.path == cache && m.label == "mcp/mcp-0123.json")
	}
	if !found {
		t.Fatalf("MCP cache under %s missing from %+v", cfg, managed)
	}
}

func TestInstallGSuiteOAuthWritesAProtectedFile(t *testing.T) {
	src := filepath.Join(t.TempDir(), "client.json")
	client := `{"installed":{"client_id":"fake.apps.googleusercontent.com","client_secret":"fake",` +
		`"auth_uri":"https://accounts.google.com/o/oauth2/v2/auth","token_uri":"https://oauth2.googleapis.com/token",` +
		`"redirect_uris":["http://localhost"]}}`
	if err := os.WriteFile(src, []byte(client), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := t.TempDir()
	if err := installGSuiteOAuthSilent(cfg, src); err != nil {
		t.Fatal(err)
	}
	path := gsuite.EmbeddedOAuthPath(cfg)
	if b, err := os.ReadFile(path); err != nil || string(b) != client {
		t.Fatalf("installed client = %q, %v", b, err)
	}
	if report := secrets.Probe(path); !report.Protected {
		t.Fatalf("installed OAuth client is not protected: %+v", report)
	}
}

func TestDoctor_CheckPrivatePermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX modes do not represent Windows DACLs; TEN-325")
	}
	dataDir := filepath.Join(t.TempDir(), "data")
	cfgDir := filepath.Join(t.TempDir(), "config")
	for _, dir := range []string{dataDir, cfgDir} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		name := "episodes.db"
		if dir == cfgDir {
			name = "config.json"
		}
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("sensitive"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	e := &doctorEnv{c: &commonFlags{dataDir: dataDir, cfgDir: cfgDir}}
	if r := checkPrivatePermissions(context.Background(), e); r.Status != statusWarn || r.Fixed {
		t.Fatalf("audit result = %+v, want unfixed WARN", r)
	}
	e.fix = true
	if r := checkPrivatePermissions(context.Background(), e); r.Status != statusWarn || !r.Fixed {
		t.Fatalf("fix result = %+v, want fixed WARN", r)
	}
	for _, path := range []string{
		dataDir, cfgDir,
		filepath.Join(dataDir, "episodes.db"), filepath.Join(cfgDir, "config.json"),
	} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		maximum := os.FileMode(0o600)
		if info.IsDir() {
			maximum = 0o700
		}
		if extra := info.Mode().Perm() &^ maximum; extra != 0 {
			t.Errorf("%s mode = %v, exceeds %v", path, info.Mode().Perm(), maximum)
		}
	}
	unrelated := filepath.Join(dataDir, "unrelated.txt")
	if err := os.WriteFile(unrelated, []byte("operator-owned"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(unrelated, 0o644); err != nil {
		t.Fatal(err)
	}
	if r := checkPrivatePermissions(context.Background(), e); r.Status != statusOK {
		t.Fatalf("unrelated file should not enter the migration: %+v", r)
	}
	info, err := os.Stat(unrelated)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0o044 == 0 {
		t.Fatalf("unrelated file was unexpectedly tightened: %v", info.Mode().Perm())
	}
}

func TestDoctor_CheckCredentials(t *testing.T) {
	t.Run("corrupt json", func(t *testing.T) {
		dir := t.TempDir()
		_ = os.WriteFile(credentialsPath(dir), []byte("{bad"), 0o600)
		e := &doctorEnv{c: &commonFlags{cfgDir: dir}}
		r := checkCredentials(context.Background(), e)
		if r.Status != statusFail {
			t.Errorf("status = %v, want FAIL", r.Status)
		}
		if !strings.Contains(r.Detail, "unparseable") {
			t.Errorf("detail: %q", r.Detail)
		}
	})

	t.Run("keyed provider with missing secret warns", func(t *testing.T) {
		dir := t.TempDir()
		lc := &launchConfig{
			Provider: "zai",
			Providers: map[string]*providerConfig{
				"zai": {Kind: "zai", Endpoint: "https://api.z.ai", Auth: authCfg{Mode: "apikey", Stored: true}},
			},
		}
		_ = lc.Save(dir)
		e := &doctorEnv{c: &commonFlags{cfgDir: dir}, lc: lc}
		r := checkCredentials(context.Background(), e)
		if r.Status != statusWarn {
			t.Errorf("status = %v, want WARN", r.Status)
		}
		if !strings.Contains(r.Detail, "zai") || !strings.Contains(r.Detail, "stored secret missing") {
			t.Errorf("warn detail wrong: %q", r.Detail)
		}
	})

	t.Run("env-var ref without env present warns", func(t *testing.T) {
		_ = os.Unsetenv("FAKE_TEST_API_KEY_NOT_SET")
		dir := t.TempDir()
		lc := &launchConfig{
			Provider: "fake",
			Providers: map[string]*providerConfig{
				"fake": {Kind: "zai", Auth: authCfg{Mode: "apikey", KeyEnv: "FAKE_TEST_API_KEY_NOT_SET"}},
			},
		}
		_ = lc.Save(dir)
		e := &doctorEnv{c: &commonFlags{cfgDir: dir}, lc: lc}
		r := checkCredentials(context.Background(), e)
		if r.Status != statusWarn {
			t.Errorf("status = %v, want WARN", r.Status)
		}
		if !strings.Contains(r.Detail, "FAKE_TEST_API_KEY_NOT_SET") {
			t.Errorf("warn should name the missing env var: %q", r.Detail)
		}
	})

	t.Run("happy path", func(t *testing.T) {
		dir := t.TempDir()
		lc := &launchConfig{
			Provider: "zai",
			Providers: map[string]*providerConfig{
				"zai": {Kind: "zai", Auth: authCfg{Mode: "apikey", Stored: true}},
			},
		}
		_ = lc.Save(dir)
		creds := &credentials{Secrets: map[string]string{"zai": "sk-real"}}
		_ = creds.Save(dir)
		e := &doctorEnv{c: &commonFlags{cfgDir: dir}, lc: lc}
		r := checkCredentials(context.Background(), e)
		if r.Status != statusOK {
			t.Errorf("happy path status = %v: %q", r.Status, r.Detail)
		}
	})
}

func TestDoctor_CheckAgentProfiles(t *testing.T) {
	dir := t.TempDir()
	lc := &launchConfig{
		Provider: "good",
		Providers: map[string]*providerConfig{
			"good":     {Kind: "vllm", Endpoint: "http://x", Model: "m"},
			"keyed":    {Kind: "zai", Auth: authCfg{Mode: "apikey", Stored: true}},
			"no-model": {Kind: "vllm", Endpoint: "http://x"},
		},
		Agents: map[string]*agentProfile{
			"valid":            {Provider: "good", Description: "ok"},
			"ghost-provider":   {Provider: "nonexistent"},
			"keyed-no-secret":  {Provider: "keyed", Model: "glm-4.6"},
			"unresolvable-mdl": {Provider: "no-model"},
		},
	}
	_ = lc.Save(dir)
	e := &doctorEnv{c: &commonFlags{cfgDir: dir}, lc: lc}
	r := checkAgentProfiles(context.Background(), e)
	if r.Status != statusFail {
		t.Errorf("status = %v, want FAIL (3 broken profiles)", r.Status)
	}
	for _, want := range []string{
		"ghost-provider", "missing",
		"keyed-no-secret", "no resolvable API key",
		"unresolvable-mdl", "no model resolvable",
	} {
		if !strings.Contains(r.Detail, want) {
			t.Errorf("detail missing %q:\n%s", want, r.Detail)
		}
	}
	if !strings.Contains(r.Detail, "1 valid") {
		t.Errorf("should report the 1 valid profile: %q", r.Detail)
	}
}

func TestDoctor_CheckAgentProfiles_NoAgents(t *testing.T) {
	dir := t.TempDir()
	lc := &launchConfig{Providers: map[string]*providerConfig{"x": {Kind: "vllm"}}}
	_ = lc.Save(dir)
	e := &doctorEnv{c: &commonFlags{cfgDir: dir}, lc: lc}
	r := checkAgentProfiles(context.Background(), e)
	if r.Status != statusSkip {
		t.Errorf("no agents → SKIP, got %v", r.Status)
	}
}

func TestDoctor_CheckDBIntegrity(t *testing.T) {
	t.Run("clean stores", func(t *testing.T) {
		dir := t.TempDir()
		ep, err := episodic.Open(filepath.Join(dir, "episodes.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer ep.Close()
		sm, err := semantic.Open(filepath.Join(dir, "facts.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer sm.Close()
		sk, err := skills.Open(filepath.Join(dir, "skills.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer sk.Close()
		e := &doctorEnv{
			c: &commonFlags{dataDir: dir}, episodic: ep, semantic: sm, skills: sk,
		}
		r := checkDBIntegrity(context.Background(), e)
		if r.Status != statusOK {
			t.Errorf("clean DBs should be OK, got %v: %q", r.Status, r.Detail)
		}
	})

	t.Run("corrupt episodes.db → FAIL", func(t *testing.T) {
		dir := t.TempDir()
		_ = os.WriteFile(filepath.Join(dir, "episodes.db"), []byte("not a sqlite file"), 0o644)
		ep, _ := episodic.Open(filepath.Join(dir, "episodes.db"))
		defer func() {
			if ep != nil {
				ep.Close()
			}
		}()
		e := &doctorEnv{c: &commonFlags{dataDir: dir}, episodic: ep}
		r := checkDBIntegrity(context.Background(), e)
		if r.Status == statusOK {
			t.Errorf("corrupt DB should NOT be OK, got %v: %q", r.Status, r.Detail)
		}
	})
}

func TestDoctor_RunIntegrityCheck(t *testing.T) {
	dir := t.TempDir()
	ep, err := episodic.Open(filepath.Join(dir, "episodes.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer ep.Close()
	if msg := runIntegrityCheck(context.Background(), ep.DB()); msg != "" {
		t.Errorf("fresh DB integrity_check = %q, want empty", msg)
	}
	if msg := runIntegrityCheck(context.Background(), nil); msg == "" {
		t.Errorf("nil DB should produce a useful error, got empty")
	}
}

func TestDoctor_CheckResearchStore(t *testing.T) {
	dir := t.TempDir()
	e := &doctorEnv{c: &commonFlags{dataDir: dir}}
	r := checkResearchStore(context.Background(), e)
	if r.Status != statusOK {
		t.Errorf("empty research store → OK, got %v: %q", r.Status, r.Detail)
	}
}

func TestDoctor_CheckWikiDir(t *testing.T) {
	t.Run("not configured", func(t *testing.T) {
		e := &doctorEnv{c: &commonFlags{}, lc: &launchConfig{}}
		r := checkWikiDir(context.Background(), e)
		if r.Status != statusSkip {
			t.Errorf("unconfigured → SKIP, got %v", r.Status)
		}
	})
	t.Run("configured + present", func(t *testing.T) {
		wikiDir := t.TempDir()
		_ = os.WriteFile(filepath.Join(wikiDir, "test.md"), []byte("# t"), 0o644)
		e := &doctorEnv{c: &commonFlags{}, lc: &launchConfig{
			Skills: map[string]*skillConfig{"wiki": {Settings: map[string]string{"dir": wikiDir}}},
		}}
		r := checkWikiDir(context.Background(), e)
		if r.Status != statusOK {
			t.Errorf("present → OK, got %v: %q", r.Status, r.Detail)
		}
		if !strings.Contains(r.Detail, "1 markdown") {
			t.Errorf("md count missing: %q", r.Detail)
		}
	})
	t.Run("configured but missing", func(t *testing.T) {
		e := &doctorEnv{c: &commonFlags{}, lc: &launchConfig{
			Skills: map[string]*skillConfig{"wiki": {Settings: map[string]string{"dir": "/definitely/not/a/path/xyz"}}},
		}}
		r := checkWikiDir(context.Background(), e)
		if r.Status != statusFail {
			t.Errorf("missing dir → FAIL, got %v", r.Status)
		}
	})
	t.Run("configured but empty → WARN", func(t *testing.T) {
		wikiDir := t.TempDir()
		e := &doctorEnv{c: &commonFlags{}, lc: &launchConfig{
			Skills: map[string]*skillConfig{"wiki": {Settings: map[string]string{"dir": wikiDir}}},
		}}
		r := checkWikiDir(context.Background(), e)
		if r.Status != statusWarn {
			t.Errorf("empty dir → WARN, got %v: %q", r.Status, r.Detail)
		}
		if !strings.Contains(r.Detail, "no markdown files") {
			t.Errorf("empty-dir detail should explain the problem: %q", r.Detail)
		}
		if r.Fix == "" {
			t.Errorf("empty-dir WARN should carry a Fix hint")
		}
	})
}

func TestDoctor_CheckChrome(t *testing.T) {
	t.Run("web disabled", func(t *testing.T) {
		e := &doctorEnv{c: &commonFlags{}, lc: &launchConfig{
			Skills: map[string]*skillConfig{"web": {Enabled: false}},
		}}
		r := checkChrome(context.Background(), e)
		if r.Status != statusSkip {
			t.Errorf("web disabled → SKIP, got %v", r.Status)
		}
	})
	t.Run("web enabled — non-flaky existence check", func(t *testing.T) {
		e := &doctorEnv{c: &commonFlags{}, lc: &launchConfig{
			Skills: map[string]*skillConfig{"web": {Enabled: true}},
		}}
		r := checkChrome(context.Background(), e)
		if r.Status != statusOK && r.Status != statusFail {
			t.Errorf("web enabled → OK or FAIL, got %v", r.Status)
		}
	})
}

func TestDoctor_CheckGSuite_OAuthModeAccepted(t *testing.T) {
	t.Run("oauth + no creds anywhere → FAIL with actionable Fix", func(t *testing.T) {
		dir := t.TempDir()
		e := &doctorEnv{
			c: &commonFlags{cfgDir: dir},
			lc: &launchConfig{
				Skills: map[string]*skillConfig{
					"gsuite": {
						Enabled:  true,
						Settings: map[string]string{"auth": "oauth"},
					},
				},
			},
		}
		r := checkGSuite(context.Background(), e)
		if r.Status != statusFail {
			t.Errorf("oauth without any creds should FAIL; got %v: %q", r.Status, r.Detail)
		}
		if !strings.Contains(r.Fix, "oauth-setup") && !strings.Contains(r.Fix, "configure gsuite") {
			t.Errorf("Fix should point at oauth-setup OR /configure; got %q", r.Fix)
		}
	})
	t.Run("oauth + operator-supplied creds_json → proceeds to probe", func(t *testing.T) {
		dir := t.TempDir()
		e := &doctorEnv{
			c: &commonFlags{cfgDir: dir},
			lc: &launchConfig{
				Skills: map[string]*skillConfig{
					"gsuite": {
						Enabled: true,
						Settings: map[string]string{
							"auth":             "oauth",
							"oauth_creds_json": "/fake/path",
						},
					},
				},
			},
		}
		r := checkGSuite(context.Background(), e)
		if r.Status == statusFail && strings.Contains(r.Detail, "auth mode") {
			t.Errorf("oauth with operator creds should pass auth-mode check; got FAIL: %q", r.Detail)
		}
	})
}

func TestDoctor_CheckOSProcesses(t *testing.T) {
	r := checkOSProcesses(context.Background(), &doctorEnv{c: &commonFlags{}})
	if r.Status != statusOK && r.Status != statusWarn {
		t.Errorf("expected OK or WARN, got %v: %q", r.Status, r.Detail)
	}
	if r.Status == statusWarn && r.Fix == "" {
		t.Errorf("WARN should carry a Fix hint, got empty")
	}
	if r.Status == statusOK {
		if !strings.Contains(r.Detail, " at ") {
			t.Errorf("OK detail should report 'tool at /path/...': %q", r.Detail)
		}
	}
}

func TestDoctor_CheckDiscord(t *testing.T) {
	t.Run("not configured", func(t *testing.T) {
		e := &doctorEnv{c: &commonFlags{}, lc: &launchConfig{}}
		r := checkDiscord(context.Background(), e)
		if r.Status != statusSkip {
			t.Errorf("unconfigured → SKIP, got %v: %q", r.Status, r.Detail)
		}
	})
	t.Run("configured but disabled", func(t *testing.T) {
		e := &doctorEnv{c: &commonFlags{}, lc: &launchConfig{
			Skills: map[string]*skillConfig{"discord": {Enabled: false}},
		}}
		r := checkDiscord(context.Background(), e)
		if r.Status != statusSkip {
			t.Errorf("disabled → SKIP, got %v", r.Status)
		}
	})
	t.Run("enabled but no token", func(t *testing.T) {
		t.Setenv("DISCORD_BOT_TOKEN", "")
		e := &doctorEnv{c: &commonFlags{cfgDir: t.TempDir()}, lc: &launchConfig{
			Skills: map[string]*skillConfig{"discord": {Enabled: true}},
		}}
		r := checkDiscord(context.Background(), e)
		if r.Status != statusFail {
			t.Errorf("enabled w/o token → FAIL, got %v: %q", r.Status, r.Detail)
		}
		if !strings.Contains(r.Fix, "DISCORD_BOT_TOKEN") {
			t.Errorf("fix should reference DISCORD_BOT_TOKEN env var; got %q", r.Fix)
		}
	})
}

func TestDoctor_CheckX(t *testing.T) {
	t.Run("not configured", func(t *testing.T) {
		e := &doctorEnv{c: &commonFlags{}, lc: &launchConfig{}}
		if r := checkX(context.Background(), e); r.Status != statusSkip {
			t.Errorf("unconfigured → SKIP, got %v: %q", r.Status, r.Detail)
		}
	})
	t.Run("configured but disabled", func(t *testing.T) {
		e := &doctorEnv{c: &commonFlags{}, lc: &launchConfig{
			Skills: map[string]*skillConfig{"x": {Enabled: false}},
		}}
		if r := checkX(context.Background(), e); r.Status != statusSkip {
			t.Errorf("disabled → SKIP, got %v", r.Status)
		}
	})
	t.Run("enabled but no bearer", func(t *testing.T) {
		t.Setenv("X_BEARER_TOKEN", "")
		e := &doctorEnv{c: &commonFlags{cfgDir: t.TempDir()}, lc: &launchConfig{
			Skills: map[string]*skillConfig{"x": {Enabled: true}},
		}}
		r := checkX(context.Background(), e)
		if r.Status != statusFail {
			t.Errorf("enabled w/o bearer → FAIL, got %v: %q", r.Status, r.Detail)
		}
		if !strings.Contains(r.Fix, "X_BEARER_TOKEN") {
			t.Errorf("fix should reference X_BEARER_TOKEN env var; got %q", r.Fix)
		}
	})
}

func TestDoctor_CheckDashboard(t *testing.T) {
	t.Run("explicitly disabled → SKIP", func(t *testing.T) {
		e := &doctorEnv{c: &commonFlags{}, lc: &launchConfig{Dashboard: dashboardConfig{Enabled: boolPtr(false)}}}
		r := checkDashboard(context.Background(), e)
		if r.Status != statusSkip {
			t.Errorf("disabled → SKIP, got %v: %q", r.Status, r.Detail)
		}
	})

	t.Run("default-on (nil) probes → WARN when down", func(t *testing.T) {
		e := &doctorEnv{c: &commonFlags{}, lc: &launchConfig{Dashboard: dashboardConfig{Addr: "127.0.0.1:1"}}}
		r := checkDashboard(context.Background(), e)
		if r.Status != statusWarn {
			t.Errorf("nil Enabled (default on) with nothing serving → WARN, got %v: %q", r.Status, r.Detail)
		}
	})

	t.Run("reachable + 200 → OK", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		}))
		defer srv.Close()
		e := &doctorEnv{
			c:     &commonFlags{},
			httpc: srv.Client(),
			lc:    &launchConfig{Dashboard: dashboardConfig{Enabled: boolPtr(true), Addr: hostPort(t, srv.URL)}},
		}
		r := checkDashboard(context.Background(), e)
		if r.Status != statusOK {
			t.Errorf("200 → OK, got %v: %q", r.Status, r.Detail)
		}
		if !strings.Contains(r.Detail, "healthy") {
			t.Errorf("OK detail should say 'healthy': %q", r.Detail)
		}
	})

	t.Run("reachable + 401 → FAIL", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
		}))
		defer srv.Close()
		e := &doctorEnv{
			c:     &commonFlags{},
			httpc: srv.Client(),
			lc:    &launchConfig{Dashboard: dashboardConfig{Enabled: boolPtr(true), Addr: hostPort(t, srv.URL), Auth: "wrong"}},
		}
		r := checkDashboard(context.Background(), e)
		if r.Status != statusFail {
			t.Errorf("401 → FAIL, got %v: %q", r.Status, r.Detail)
		}
		if !strings.Contains(r.Detail, "auth token mismatch") {
			t.Errorf("401 detail should mention token mismatch: %q", r.Detail)
		}
	})

	t.Run("non-loopback without TLS → FAIL (config lint)", func(t *testing.T) {
		e := &doctorEnv{
			c:  &commonFlags{},
			lc: &launchConfig{Dashboard: dashboardConfig{Enabled: boolPtr(true), Addr: "0.0.0.0:9770"}},
		}
		r := checkDashboard(context.Background(), e)
		if r.Status != statusFail {
			t.Errorf("non-loopback w/o TLS → FAIL, got %v: %q", r.Status, r.Detail)
		}
		if !strings.Contains(r.Detail, "non-loopback") || !strings.Contains(r.Detail, "TLS") {
			t.Errorf("config-lint detail should explain the fail-closed reason: %q", r.Detail)
		}
		if r.Fix == "" {
			t.Errorf("config-lint FAIL should carry a Fix hint")
		}
	})

	t.Run("non-loopback with TLS+auth passes the lint", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		e := &doctorEnv{
			c: &commonFlags{},
			lc: &launchConfig{Dashboard: dashboardConfig{
				Enabled: boolPtr(true), Addr: "192.168.1.50:9770",
				TLSCert: "c.pem", TLSKey: "k.pem", Auth: "tok",
			}},
		}
		r := checkDashboard(ctx, e)
		if r.Status == statusFail && strings.Contains(r.Detail, "non-loopback") {
			t.Errorf("TLS+auth should pass the bind lint; got config-lint FAIL: %q", r.Detail)
		}
	})
}

func boolPtr(b bool) *bool { return &b }

func hostPort(t *testing.T, rawURL string) string {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("parse %q: %v", rawURL, err)
	}
	return u.Host
}

func TestDoctor_CheckWikiFreshness(t *testing.T) {
	t.Run("not configured", func(t *testing.T) {
		e := &doctorEnv{c: &commonFlags{dataDir: t.TempDir()}, lc: &launchConfig{}}
		r := checkWikiFreshness(context.Background(), e)
		if r.Status != statusSkip {
			t.Errorf("unconfigured → SKIP, got %v", r.Status)
		}
	})

	t.Run("no sidecar yet — first launch is OK", func(t *testing.T) {
		wikiDir := t.TempDir()
		_ = os.WriteFile(filepath.Join(wikiDir, "test.md"), []byte("# t"), 0o644)
		e := &doctorEnv{
			c:  &commonFlags{dataDir: t.TempDir()},
			lc: &launchConfig{Skills: map[string]*skillConfig{"wiki": {Settings: map[string]string{"dir": wikiDir}}}},
		}
		r := checkWikiFreshness(context.Background(), e)
		if r.Status != statusOK {
			t.Errorf("no sidecar → OK, got %v: %q", r.Status, r.Detail)
		}
		if !strings.Contains(r.Detail, "not present") {
			t.Errorf("detail should mention not-present sidecar: %q", r.Detail)
		}
	})

	t.Run("sidecar present + all files older → OK", func(t *testing.T) {
		wikiDir := t.TempDir()
		dataDir := t.TempDir()
		mdPath := filepath.Join(wikiDir, "test.md")
		_ = os.WriteFile(mdPath, []byte("# t"), 0o644)
		past := time.Now().Add(-1 * time.Hour)
		_ = os.Chtimes(mdPath, past, past)
		sidecarPath := sidecarPathFor(wikiDir, dataDir)
		_ = os.MkdirAll(filepath.Dir(sidecarPath), 0o755)
		_ = os.WriteFile(sidecarPath, []byte("{}"), 0o644)

		e := &doctorEnv{
			c:  &commonFlags{dataDir: dataDir},
			lc: &launchConfig{Skills: map[string]*skillConfig{"wiki": {Settings: map[string]string{"dir": wikiDir}}}},
		}
		r := checkWikiFreshness(context.Background(), e)
		if r.Status != statusOK {
			t.Errorf("fresh → OK, got %v: %q", r.Status, r.Detail)
		}
		if !strings.Contains(r.Detail, "fresh") {
			t.Errorf("detail should say 'fresh': %q", r.Detail)
		}
	})

	t.Run("file newer than sidecar → WARN with file in detail", func(t *testing.T) {
		wikiDir := t.TempDir()
		dataDir := t.TempDir()
		sidecarPath := sidecarPathFor(wikiDir, dataDir)
		_ = os.MkdirAll(filepath.Dir(sidecarPath), 0o755)
		_ = os.WriteFile(sidecarPath, []byte("{}"), 0o644)
		past := time.Now().Add(-1 * time.Hour)
		_ = os.Chtimes(sidecarPath, past, past)
		_ = os.WriteFile(filepath.Join(wikiDir, "research-atlassian.md"), []byte("# research"), 0o644)

		e := &doctorEnv{
			c:  &commonFlags{dataDir: dataDir},
			lc: &launchConfig{Skills: map[string]*skillConfig{"wiki": {Settings: map[string]string{"dir": wikiDir}}}},
		}
		r := checkWikiFreshness(context.Background(), e)
		if r.Status != statusWarn {
			t.Errorf("stale → WARN, got %v: %q", r.Status, r.Detail)
		}
		if !strings.Contains(r.Detail, "research-atlassian.md") {
			t.Errorf("stale file should appear in detail: %q", r.Detail)
		}
		if !strings.Contains(r.Fix, "wiki reindex") {
			t.Errorf("fix should mention reindex: %q", r.Fix)
		}
	})
}

func sidecarPathFor(wikiDir, dataDir string) string {
	absVault, _ := filepath.Abs(wikiDir)
	h := fnv.New64a()
	_, _ = h.Write([]byte(absVault))
	return filepath.Join(dataDir, "wiki", fmt.Sprintf("%x.json", h.Sum64()))
}

func TestDoctor_CheckDashboardShortKey(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
	defer srv.Close()
	e := &doctorEnv{c: &commonFlags{cfgDir: t.TempDir()}, httpc: srv.Client(),
		lc: &launchConfig{Dashboard: dashboardConfig{Enabled: boolPtr(true), Addr: hostPort(t, srv.URL), Auth: "hunter2"}}}
	r := checkDashboard(context.Background(), e)
	if r.Status != statusWarn || !strings.Contains(r.Detail, "7 characters") {
		t.Fatalf("short key → WARN naming the length, got %v: %q", r.Status, r.Detail)
	}
}
