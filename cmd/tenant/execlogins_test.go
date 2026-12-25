package main

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"tenant/internal/sandbox"
)

func loginHome(t *testing.T) (home string) {
	t.Helper()
	resetExecProfiles(t)
	withBuiltinExec(t, "restricted", "")
	t.Setenv(agentVar, "")
	home, _, _ = fakeHome(t)
	put := func(name, body string) {
		t.Helper()
		f := filepath.Join(home, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(f), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	put(".ssh/config", "Host x\n")
	put(".ssh/known_hosts", "x ssh-ed25519 AAAA\n")
	put(".ssh/id_ed25519.pub", "ssh-ed25519 AAAA op\n")
	put(".ssh/config.d/work", "Host y\n")
	put(".config/gh/hosts.yml", "example.com:\n    oauth_token: made-up\n")
	put(".config/gh/config.yml", "version: 1\n")
	put(".git-credentials", "https://op:made-up@git.example.com\n")
	put(".aws/credentials", "S3CRET-AWS\n")
	return home
}

func agentSocket(t *testing.T) (path string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("no unix socket to name here")
	}
	path = filepath.Join(shortDir(t), "s")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	t.Setenv(agentVar, path)
	return path
}

func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "a")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return resolvedPath(dir)
}

func loadProfiles(t *testing.T, in map[string]execProfileSetting) {
	t.Helper()
	if _, skipped := defaultExecProfiles.Load(in); len(skipped) != 0 {
		t.Fatal(skipped)
	}
}

func loginsFor(surface, command string) sandbox.Policy {
	return withLogins(resolveExecProfile(surface, "", "", ""), surface, command).Policy
}

func opened(pol sandbox.Policy, tail string) bool {
	return slices.ContainsFunc(pol.Opens, func(p string) bool { return strings.HasSuffix(filepath.ToSlash(p), "/"+tail) })
}

func TestWithLogins(t *testing.T) {
	loginHome(t)
	sock := agentSocket(t)
	for _, surface := range execSurfaces {
		pol := loginsFor(surface, "git push")
		for _, f := range []string{".ssh/config", ".ssh/known_hosts", ".ssh/id_ed25519.pub", ".ssh/config.d/work", ".config/gh/hosts.yml", ".config/gh/config.yml", ".git-credentials"} {
			if !opened(pol, f) {
				t.Errorf("%s: git push cannot read %s: %v", surface, f, pol.Opens)
			}
		}
		if opened(pol, ".ssh/id_ed25519") || !slices.Contains(pol.Opens, sock) || !slices.Contains(pol.Env.Pass, agentVar) || !slices.Contains(pol.DenyRoots, sock) {
			t.Errorf("%s: the key or the agent: %v pass=%v", surface, pol.Opens, pol.Env.Pass)
		}
		if pol := loginsFor(surface, "git push | sh"); len(pol.Opens) != 0 || pol.Logins != sandbox.LoginsOffered || slices.Contains(pol.Env.Pass, agentVar) {
			t.Errorf("%s: another command got the logins: %v", surface, pol.Opens)
		}
	}
	plain := filepath.Join(t.TempDir(), "plain")
	if err := os.WriteFile(plain, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(agentVar, plain)
	if pol := loginsFor(surfaceLocal, "git push"); slices.Contains(pol.Opens, plain) || slices.Contains(pol.Env.Pass, agentVar) {
		t.Errorf("a plain file was passed as the agent: %v", pol.Opens)
	}
}

func TestWithLogins_Settings(t *testing.T) {
	loginHome(t)
	on, off := true, false
	type profiles = map[string]execProfileSetting
	for name, tc := range map[string]struct {
		in   profiles
		want bool
	}{
		"nothing set":                         {nil, true},
		"off on the surface":                  {profiles{"local": {GitLogins: &off}}, false},
		"off in default":                      {profiles{"default": {GitLogins: &off}}, false},
		"off in default, entry on surface":    {profiles{"default": {GitLogins: &off}, "local": {EnvPass: []string{"X"}}}, false},
		"on on the surface, off in default":   {profiles{"default": {GitLogins: &off}, "local": {GitLogins: &on}}, true},
		"enforce true":                        {profiles{"default": {Enforce: &on}}, false},
		"enforce true, on":                    {profiles{"default": {Enforce: &on, GitLogins: &on}}, false},
		"enforce false":                       {profiles{"default": {Enforce: &off}}, true},
		"named restricted":                    {profiles{"default": {Backend: "restricted", GitLogins: &on}}, false},
		"host":                                {profiles{"default": {Backend: "host", GitLogins: &on}}, false},
		"network none":                        {profiles{"default": {Network: "none", GitLogins: &on}}, false},
		"network full":                        {profiles{"default": {Network: "full"}}, true},
		"another surface's switch is its own": {profiles{"discord": {GitLogins: &off}}, true},
	} {
		loadProfiles(t, tc.in)
		if pol := loginsFor(surfaceLocal, "git push"); (len(pol.Opens) != 0) != tc.want || (pol.Logins == sandbox.LoginsGiven) != tc.want || (loginsFor(surfaceLocal, "ls").Logins == sandbox.LoginsOffered) != tc.want {
			t.Errorf("%s: opens %v, logins %v, want any: %v", name, pol.Opens, pol.Logins, tc.want)
		}
	}
	loadProfiles(t, nil)
	if p := withLogins(withBackend(resolveExecProfile(surfaceLocal, "", "", ""), "container"), surfaceLocal, "git push"); len(p.Policy.Opens) != 0 {
		t.Errorf("a forced container got the logins: %v", p.Policy.Opens)
	}
}

func TestWithLogins_WhatElseIsClosedStaysClosed(t *testing.T) {
	home := loginHome(t)
	loadProfiles(t, map[string]execProfileSetting{"default": {DenyRoots: []string{"~/.config/gh"}}})
	if pol := loginsFor(surfaceLocal, "git push"); opened(pol, "hosts.yml") || opened(pol, "config.yml") || !opened(pol, ".git-credentials") {
		t.Errorf("deny_roots does not win: %v", pol.Opens)
	}
	loadProfiles(t, nil)
	defaultExecProfiles.SetSecrets([]string{filepath.Join(home, ".config", "gh", "hosts.yml")})
	if pol := loginsFor(surfaceLocal, "git push"); opened(pol, "hosts.yml") || !opened(pol, ".git-credentials") {
		t.Errorf("a plugin's key file was opened: %v", pol.Opens)
	}
	defaultExecProfiles.SetSecrets(nil)
	data := t.TempDir()
	cfg := filepath.Join(home, ".ssh", "config")
	if err := os.WriteFile(filepath.Join(data, "facts"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(cfg); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(data, "facts"), cfg); err != nil {
		t.Skip(err)
	}
	p := withLogins(resolveExecProfile(surfaceLocal, "", data, ""), surfaceLocal, "git push")
	if opened(p.Policy, ".ssh/config") || !opened(p.Policy, "known_hosts") {
		t.Errorf("a link into Tenant's folder was opened: %v", p.Policy.Opens)
	}
}

func TestOnlyGitAndGhGetTheAgent(t *testing.T) {
	loginHome(t)
	sock := filepath.Join(t.TempDir(), "none-here")
	t.Setenv(agentVar, sock)
	on := true
	for name, tc := range map[string]struct {
		o    execProfileSetting
		want bool
	}{
		"built-in":               {execProfileSetting{}, true},
		"env_pass":               {execProfileSetting{EnvPass: []string{agentVar}}, false},
		"env_set":                {execProfileSetting{EnvSet: map[string]string{agentVar: sock}}, false},
		"env_set, another agent": {execProfileSetting{EnvSet: map[string]string{agentVar: sock + "2"}}, true},
		"env_set wins over pass": {execProfileSetting{EnvPass: []string{agentVar}, EnvSet: map[string]string{agentVar: sock + "2"}}, true},
		"env_set, empty":         {execProfileSetting{EnvSet: map[string]string{agentVar: ""}}, true},
		"enforce true":           {execProfileSetting{Enforce: &on}, false},
		"restricted":             {execProfileSetting{Backend: "restricted"}, false},
		"host":                   {execProfileSetting{Backend: "host"}, false},
	} {
		loadProfiles(t, map[string]execProfileSetting{"default": tc.o})
		for _, surface := range execSurfaces {
			if got := slices.Contains(resolveExecProfile(surface, "", "", "").Policy.DenyRoots, sock); got != tc.want {
				t.Errorf("%s, %s: the agent's socket is closed: %v, want %v", name, surface, got, tc.want)
			}
		}
	}
}

func TestAnotherAgentsLinkKeepsTenantsAgentClosed(t *testing.T) {
	loginHome(t)
	sock := agentSocket(t)
	link := filepath.Join(t.TempDir(), "deploy")
	if err := os.Symlink(sock, link); err != nil {
		t.Skip(err)
	}
	set := func(path string) {
		loadProfiles(t, map[string]execProfileSetting{"default": {EnvSet: map[string]string{agentVar: path}}})
	}
	set(link)
	if pol := loginsFor(surfaceLocal, "ls"); !slices.Contains(pol.DenyRoots, sock) {
		t.Errorf("a link that a command could have pointed at Tenant's agent opened it: %v", pol.DenyRoots)
	}
	t.Setenv(agentVar, link)
	set(sock)
	if pol := loginsFor(surfaceLocal, "ls"); slices.Contains(pol.DenyRoots, link) {
		t.Errorf("env_set names the socket of Tenant's agent, which must stay open: %v", pol.DenyRoots)
	}
}

func TestAForcedContainerIsNotRefusedForTheAgent(t *testing.T) {
	home := loginHome(t)
	sock := agentSocket(t)
	extra := filepath.Join(home, "extra")
	loadProfiles(t, map[string]execProfileSetting{"default": {WriteRoots: []string{extra}}})
	p := withBackend(resolveExecProfile(surfaceLocal, "", "", ""), "container")
	if !slices.Contains(p.Policy.DenyRoots, sock) || !slices.Equal(p.Policy.WriteRoots, []string{extra}) {
		t.Errorf("a forced container: write %v, deny %v", p.Policy.WriteRoots, p.Policy.DenyRoots)
	}
	if grant, denied, bad := sandbox.GrantOverlapsDeny(p.Policy.WriteRoots, p.Policy.DenyRoots); bad {
		t.Errorf("a forced container is refused: %s overlaps %s", grant, denied)
	}
}

func TestLoginFiles(t *testing.T) {
	home := loginHome(t)
	ssh := filepath.Join(home, ".ssh")
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(ssh, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	const key = "-----BEGIN OPENSSH PRIVATE KEY-----\nxx\n"
	write("id_work", key)
	write("sneaky.pub", key)
	write("config.d/key", key)
	write("big.pub", strings.Repeat("x", loginFileBytes+1))
	files := loginFiles(home)
	has := func(tail string) bool { return opened(sandbox.Policy{Opens: files}, tail) }
	for _, f := range []string{"id_ed25519", "id_work", "sneaky.pub", "config.d/key", "big.pub"} {
		if has(f) {
			t.Errorf("%s would be opened", f)
		}
	}
	for _, f := range []string{"id_ed25519.pub", "config.d/work", "gh/hosts.yml", "gh/config.yml"} {
		if !has(f) {
			t.Errorf("%s would stay closed: %v", f, files)
		}
	}
	if err := os.WriteFile(filepath.Join(home, ".config", "gh", "hosts.yml"), []byte("example.com:\n    user: op\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if files = loginFiles(home); has("gh/hosts.yml") || has("gh/config.yml") {
		t.Errorf("gh's files hold no token and would be opened: %v", files)
	}
}

func TestGitLoginsOffIsLive(t *testing.T) {
	loginHome(t)
	cfg := t.TempDir()
	rules := newToolRules()
	broker := newApprovalBroker(nil)
	broker.SetRules(rules)
	var mu sync.Mutex
	stg := &settings{Tools: map[string]bool{}}
	if len(loginsFor(surfaceLocal, "git push").Opens) == 0 {
		t.Fatal("the default gives no logins")
	}
	if err := os.WriteFile(settingsPath(cfg, "main"), []byte(`{"tools":{},"exec_profiles":{"default":{"git_logins":false}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	applySettingsFile(cfg, "main", broker, rules, &mu, stg)
	for _, surface := range execSurfaces {
		if pol := loginsFor(surface, "git push"); len(pol.Opens) != 0 {
			t.Errorf("%s after the switch: %v", surface, pol.Opens)
		}
	}
}

func TestDoctorSaysGhAsksOnlyWhereTheSandboxEnforces(t *testing.T) {
	restrictedOrSkip(t)
	home := loginHome(t)
	if err := os.WriteFile(filepath.Join(home, ".config", "gh", "hosts.yml"), []byte("example.com:\n    user: op\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	off := false
	for name, c := range map[string]struct {
		profiles map[string]execProfileSetting
		want     bool
	}{
		"built-in":            {nil, true},
		"dry run":             {map[string]execProfileSetting{"default": {Enforce: &off}}, false},
		"dry run on one only": {map[string]execProfileSetting{"local": {Enforce: &off}}, true},
	} {
		cfg := t.TempDir()
		if err := (&settings{ExecProfiles: c.profiles}).Save(cfg, "main"); err != nil {
			t.Fatal(err)
		}
		r := checkExecSandbox(context.Background(), &doctorEnv{c: &commonFlags{cfgDir: cfg, dataDir: t.TempDir(), agent: "main"}})
		if got := strings.Contains(r.Detail, ghAsksText); got != c.want {
			t.Errorf("%s: doctor says gh asks each time: %v, want %v\n%s", name, got, c.want, r.Detail)
		}
	}
	defaultExecProfiles.Load(nil)
}

func TestProbeNamesTheLogins(t *testing.T) {
	restrictedOrSkip(t)
	home := loginHome(t)
	if err := os.WriteFile(filepath.Join(home, ".config", "gh", "hosts.yml"), []byte("example.com:\n    user: op\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, data := t.TempDir(), t.TempDir()
	e := &doctorEnv{c: &commonFlags{cfgDir: cfg, dataDir: data, agent: "main"}}
	const state = "; git and gh may use your logins (git_logins)"
	off := false
	for _, want := range []bool{true, false} {
		if !want {
			stg := &settings{ExecProfiles: map[string]execProfileSetting{"default": {GitLogins: &off}}}
			if err := stg.Save(cfg, "main"); err != nil {
				t.Fatal(err)
			}
		}
		var text, js strings.Builder
		if err := sandboxProbe(context.Background(), []string{"--config", cfg, "--data", data}, &text); err != nil {
			t.Fatal(err)
		}
		if err := sandboxProbe(context.Background(), []string{"--config", cfg, "--data", data, "--json"}, &js); err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(text.String(), "logins "+loginsText); got != want {
			t.Errorf("probe names the logins: %v, want %v\n%s", got, want, text.String())
		}
		var rep probeReport
		if err := json.Unmarshal([]byte(js.String()), &rep); err != nil {
			t.Fatal(err)
		}
		for _, s := range rep.Surfaces {
			if s.GitLogins != want || strings.HasSuffix(execProfileState(s), state) != want {
				t.Errorf("%s: git_logins=%v %q, want %v", s.Surface, s.GitLogins, execProfileState(s), want)
			}
		}
		r := checkExecSandbox(context.Background(), e)
		if strings.Contains(r.Detail, ghAsksText) != want || strings.Contains(r.Detail, state) != want || r.Status != statusOK {
			t.Errorf("doctor (logins %v): %s %s", want, r.Status.tag(), r.Detail)
		}
	}
	defaultExecProfiles.Load(nil)
	if err := os.Remove(filepath.Join(home, ".config", "gh", "hosts.yml")); err != nil {
		t.Fatal(err)
	}
	if lines := ghLoginLines([]surfaceProbe{{GitLogins: true, Mode: refusalMode(true)}}); len(lines) != 0 {
		t.Errorf("gh is not logged in at all: %v", lines)
	}
}
