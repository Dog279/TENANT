package main

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"tenant/internal/agent"
	"tenant/internal/dashboard"
	"tenant/internal/plugins/onepassword"
)

func opCreds(secrets map[string]string) *credentials {
	return &credentials{Secrets: secrets}
}

// The settings choose how the plugin signs in; an environment variable only
// supplies the credential for the mode chosen.
func TestOnePasswordSignInModeComesFromTheSettings(t *testing.T) {
	for _, k := range []string{"OP_SERVICE_ACCOUNT_TOKEN", "OP_CONNECT_HOST", "OP_CONNECT_TOKEN"} {
		t.Setenv(k, "")
	}
	// A service account is the default, and what a config from before the
	// setting means.
	if _, err := onepasswordBackendFrom(opCreds(nil), map[string]string{}); !errors.Is(err, errNotConfigured) {
		t.Errorf("no token: %v", err)
	}

	// Connect needs its address and its token.
	connect := map[string]string{"auth": "connect", "connect_host": "https://connect.example.test:8443"}
	if _, err := onepasswordBackendFrom(opCreds(nil), connect); !errors.Is(err, errNotConfigured) {
		t.Errorf("connect with no token: %v", err)
	}
	stored := opCreds(map[string]string{"skill:onepassword:connect_token": "eyJstored", "skill:onepassword:token": "ops_unused"})
	be, err := onepasswordBackendFrom(stored, connect)
	c, ok := be.(*onepassword.Connect)
	if err != nil || !ok || c.Host() != "https://connect.example.test:8443" {
		t.Fatalf("connect: %T %v", be, err)
	}

	// A Connect variable in the environment does not switch a service-account
	// install over to Connect.
	t.Setenv("OP_CONNECT_HOST", "https://elsewhere.example.test")
	t.Setenv("OP_CONNECT_TOKEN", "eyJenv")
	if _, err := onepasswordBackendFrom(opCreds(nil), map[string]string{}); !errors.Is(err, errNotConfigured) {
		t.Errorf("the environment chose the mode: %v", err)
	}
	// In Connect mode the environment's pair wins as a pair.
	be, err = onepasswordBackendFrom(stored, connect)
	if c, ok := be.(*onepassword.Connect); err != nil || !ok || c.Host() != "https://elsewhere.example.test" {
		t.Errorf("the environment's pair: %T %v", be, err)
	}
	// Half a pair is not used: the stored token never goes to an address that
	// only the environment named.
	t.Setenv("OP_CONNECT_TOKEN", "")
	be, err = onepasswordBackendFrom(stored, connect)
	if c, ok := be.(*onepassword.Connect); err != nil || !ok || c.Host() != "https://connect.example.test:8443" {
		t.Errorf("half a pair from the environment: %T %v", be, err)
	}
}

// Desktop sign-in reaches the whole account, so it will not start without
// the vault allowlist.
func TestOnePasswordDesktopSignInNeedsTheVaultAllowlist(t *testing.T) {
	_, err := onepasswordBackendFrom(opCreds(nil), map[string]string{"auth": "desktop", "account": "my.1password.com"})
	if !errors.Is(err, errNotConfigured) || !strings.Contains(err.Error(), "vaults") {
		t.Errorf("desktop with no allowlist: %v", err)
	}
}

// With desktop sign-in only an operator's turn has a person to approve: one
// the terminal app or a signed-in dashboard started. Cron, the relays, a
// script with the API key and a turn nobody marked (an alert's
// investigation, an eval, an MCP client) are refused before op is started
// (TEN-634).
func TestOnePasswordDesktopSignInIsForTheOperatorsTurnOnly(t *testing.T) {
	op := agent.ByOperator(context.Background())
	for surface, want := range map[string]bool{surfaceLocal: true, surfaceCronExec: false, surfaceCronShell: false, surfaceDiscord: false, surfaceIMessage: false} {
		if got := onepasswordPresent(withExecSurface(op, surface)); got != want {
			t.Errorf("%s: present=%v, want %v", surface, got, want)
		}
	}
	if onepasswordPresent(context.Background()) {
		t.Error("a turn nobody marked has a person at the machine")
	}
	if onepasswordPresent(dashboard.ScriptTurn(op)) {
		t.Error("a script with the dashboard's API key has a person at the machine")
	}
}

func TestOnePasswordSchemaAsksOnlyForTheChosenModesFields(t *testing.T) {
	k := onepasswordSkillKind()
	shown := func(settings map[string]string) string {
		var keys []string
		for _, f := range k.Fields {
			if f.ShowIf == nil || f.ShowIf(settings) {
				keys = append(keys, f.Key)
			}
		}
		return strings.Join(keys, ",")
	}
	for auth, want := range map[string]string{
		"":                "auth,token,vaults,op_path,allow_write",
		"service_account": "auth,token,vaults,op_path,allow_write",
		"connect":         "auth,connect_host,connect_token,vaults,allow_write",
		"desktop":         "auth,account,vaults,op_path,allow_write",
	} {
		if got := shown(map[string]string{"auth": auth}); got != want {
			t.Errorf("auth=%q asks for %s, want %s", auth, got, want)
		}
	}
	if err := validateOnePasswordToken("eyJabc"); err == nil || !strings.Contains(err.Error(), "Connect") {
		t.Errorf("a Connect token in the service account field: %v", err)
	}
	if err := validateConnectToken("ops_abc"); err == nil {
		t.Errorf("a service account token in the Connect field is accepted")
	}
	for in, ok := range map[string]bool{"https://c.example.test:8443": true, "http://localhost:8080": true, "": true, "c.example.test": false, "ftp://c.example.test": false} {
		if err := validateConnectHost(in); (err == nil) != ok {
			t.Errorf("connect host %q: %v", in, err)
		}
	}
}

func TestOnePasswordDoctorHelpers(t *testing.T) {
	for host, want := range map[string]bool{
		"http://10.0.0.5:8080":             true,
		"http://connect.example.test:8080": true,
		"http://localhost:8080":            false,
		"http://127.0.0.1:8080":            false,
		"http://[::1]:8080":                false,
		"https://connect.example.test":     false,
	} {
		if got := plainHTTPOffHost(host); got != want {
			t.Errorf("plainHTTPOffHost(%q) = %v, want %v", host, got, want)
		}
	}
	accounts := []onepassword.Account{{URL: "team.1password.com", ID: "A1", UserID: "U1"}}
	for want, ok := range map[string]bool{"": true, "team.1password.com": true, "https://Team.1password.com/": true, "a1": true, "U1": true, "other.1password.com": false} {
		if got := accountOffered(accounts, want); got != ok {
			t.Errorf("accountOffered(%q) = %v, want %v", want, got, ok)
		}
	}
	if accountOffered(nil, "") {
		t.Errorf("an app with no accounts offers one")
	}
}

// An install is configured when the chosen mode's own required fields are
// set: another mode's token is not missing. A config from before the auth
// setting (a token and nothing else) is still a configured service account.
func TestOnePasswordIsConfiguredForTheChosenModeOnly(t *testing.T) {
	kind := onepasswordSkillKind()
	kind.Probe = func(context.Context, *credentials, map[string]string, func() error) (string, error) { return "ok", nil }
	kinds := map[string]skillKind{"onepassword": kind}
	for name, args := range map[string][]string{
		"service account": {"onepassword", "token=ops_test_token_1234567890"},
		"connect":         {"onepassword", "auth=connect", "connect_host=https://connect.example.test:8443", "connect_token=eyJtest"},
		"desktop":         {"onepassword", "auth=desktop", "vaults=Ops"},
	} {
		sc := newSkillCfgControl(t.TempDir(), kinds, nil)
		if _, err := sc.SkillConfigure(args, true); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !sc.isConfigured("onepassword", kind) {
			t.Errorf("%s: saved, but reported as not configured", name)
		}
	}
	if sc := newSkillCfgControl(t.TempDir(), kinds, nil); sc.isConfigured("onepassword", kind) {
		t.Errorf("nothing saved, but reported as configured")
	}
	// Connect chosen with no address or token is refused at configure time.
	sc := newSkillCfgControl(t.TempDir(), kinds, nil)
	if _, err := sc.SkillConfigure([]string{"onepassword", "auth=connect"}, true); err == nil {
		t.Errorf("Connect with no address or token was saved")
	}
}

// fakeSetup replaces the two seams setupOnePassword goes through.
type fakeSetup struct {
	created []string // names of the service accounts asked for
	grants  [][]onepassword.ServiceAccountGrant
	minted  string
	mintErr error
	whoErrs []error // answered in turn; nil after they run out
	whoami  int
}

func (f *fakeSetup) install(t *testing.T) {
	t.Helper()
	oldCreate, oldWho, oldWait := onepasswordCreateServiceAccount, onepasswordWhoAmI, onepasswordFirstSignInWait
	t.Cleanup(func() {
		onepasswordCreateServiceAccount, onepasswordWhoAmI, onepasswordFirstSignInWait = oldCreate, oldWho, oldWait
	})
	t.Setenv("OP_SERVICE_ACCOUNT_TOKEN", "")
	onepasswordFirstSignInWait = time.Millisecond
	onepasswordCreateServiceAccount = func(_ context.Context, _, _, name string, grants []onepassword.ServiceAccountGrant) (string, error) {
		f.created = append(f.created, name)
		f.grants = append(f.grants, grants)
		return f.minted, f.mintErr
	}
	onepasswordWhoAmI = func(_ context.Context, creds *credentials, settings map[string]string) (string, error) {
		f.whoami++
		if _, err := onepasswordBackendFrom(creds, settings); err != nil {
			return "", err
		}
		if len(f.whoErrs) > 0 {
			err := f.whoErrs[0]
			f.whoErrs = f.whoErrs[1:]
			if err != nil {
				return "", err
			}
		}
		return "service_account at team.1password.com", nil
	}
}

func setupSettings() map[string]string {
	return map[string]string{"auth": "desktop_setup", "vaults": "IT, Ops", "access": "read", "op_path": os.Args[0]} // any binary stands in for op
}

// One approval makes a service account; its token is stored and saved, and
// the plugin then signs in with it like any service account.
func TestSetupOnceCreatesAServiceAccountAndKeepsItsToken(t *testing.T) {
	f := &fakeSetup{minted: "ops_minted_for_tenant"}
	f.install(t)
	creds := opCreds(map[string]string{})
	saves := 0
	identity, err := setupOnePassword(context.Background(), creds, setupSettings(), func() error { saves++; return nil })
	if err != nil {
		t.Fatalf("setup: %v", err)
	}
	if len(f.created) != 1 || saves != 1 || creds.Get("skill:onepassword:token") != "ops_minted_for_tenant" {
		t.Fatalf("created %v, saves %d, token %q", f.created, saves, creds.Get("skill:onepassword:token"))
	}
	if g := f.grants[0]; len(g) != 2 || g[0].Vault != "IT" || g[1].Vault != "Ops" || g[0].Write || g[1].Write {
		t.Errorf("grants: %+v", g)
	}
	if !strings.Contains(identity, "created service account") {
		t.Errorf("identity: %q", identity)
	}
	be, err := onepasswordBackendFrom(creds, setupSettings())
	if cli, ok := be.(*onepassword.CLI); err != nil || !ok || cli.Desktop() {
		t.Fatalf("after setup the plugin must sign in with the token, not the app: %T %v", be, err)
	}

	// Configuring again for the same vaults and access keeps that account.
	if _, err := setupOnePassword(context.Background(), creds, setupSettings(), func() error { saves++; return nil }); err != nil || len(f.created) != 1 {
		t.Fatalf("second configure: created %v, %v", f.created, err)
	}
	// Asking for writes needs a new account: 1Password fixes the access.
	rw := setupSettings()
	rw["access"] = "read_write"
	f.minted = "ops_second_token"
	identity, err = setupOnePassword(context.Background(), creds, rw, func() error { return nil })
	if err != nil || len(f.created) != 2 || !f.grants[1][0].Write || creds.Get("skill:onepassword:token") != "ops_second_token" {
		t.Fatalf("read_write: created %v grants %+v err %v", f.created, f.grants, err)
	}
	if !strings.Contains(identity, "revoke") {
		t.Errorf("a replaced token is not mentioned: %q", identity)
	}
}

func TestSetupOnceFailuresLeaveClearSteps(t *testing.T) {
	f := &fakeSetup{}
	f.install(t)
	// No vaults: nothing is asked of the app.
	noVaults := setupSettings()
	noVaults["vaults"] = ""
	if _, err := setupOnePassword(context.Background(), opCreds(map[string]string{}), noVaults, func() error { return nil }); !errors.Is(err, errNotConfigured) || len(f.created) != 0 {
		t.Errorf("no vaults: %v, created %v", err, f.created)
	}
	// Before setup has run, the mode is not configured.
	if _, err := onepasswordBackendFrom(opCreds(nil), setupSettings()); !errors.Is(err, errNotConfigured) {
		t.Errorf("no token yet: %v", err)
	}
	// A dismissed prompt stores nothing.
	f.mintErr = onepassword.ErrNotApproved
	creds := opCreds(map[string]string{})
	if _, err := setupOnePassword(context.Background(), creds, setupSettings(), func() error { return nil }); !errors.Is(err, onepassword.ErrNotApproved) || creds.Get("skill:onepassword:token") != "" {
		t.Errorf("dismissed: %v, token %q", err, creds.Get("skill:onepassword:token"))
	}
	// A brand-new token refused for a moment is tried again.
	f.mintErr, f.minted, f.whoami = nil, "ops_slow_to_appear", 0
	f.whoErrs = []error{onepassword.ErrAuth, onepassword.ErrAuth, nil}
	if _, err := setupOnePassword(context.Background(), creds, setupSettings(), func() error { return nil }); err != nil || f.whoami != 3 {
		t.Errorf("first sign-in retry: %v after %d tries", err, f.whoami)
	}
	// A token that cannot be saved is reported with the account to revoke.
	f.whoErrs = nil
	settings := setupSettings()
	settings["vaults"] = "Other"
	_, err := setupOnePassword(context.Background(), creds, settings, func() error { return errors.New("disk full") })
	if err == nil || !strings.Contains(err.Error(), "revoke") {
		t.Errorf("save failure: %v", err)
	}
}
