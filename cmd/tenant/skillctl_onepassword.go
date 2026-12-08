package main

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"

	"tenant/internal/plugins/onepassword"
)

// onepasswordSkillKind is the plugin's config schema for /configure, the
// Integrations page and `tenant setup`: how it signs in, that mode's own
// fields, the vaults the agent may touch, where op is, and whether writes ask.
func onepasswordSkillKind() skillKind {
	mode := func(want string) func(map[string]string) bool {
		return func(v map[string]string) bool { return onepasswordAuth(v) == want }
	}
	return skillKind{
		ID:    "onepassword",
		Label: "1Password - vaults, items and secrets (a service account, a Connect server or the desktop app)",
		Wired: true,
		SetupHint: "Pick how the agent signs in to 1Password:\n" +
			"  set up once with the desktop app - approve ONE prompt in the 1Password app on this machine;\n" +
			"    Tenant creates a service account for the vaults you name and keeps its token. After that\n" +
			"    nothing asks again, scheduled and remote turns included. Needs a Teams or Business account\n" +
			"    and permission to create service accounts. It can never reach a Private or Personal vault.\n" +
			"  service account - a token scoped to the vaults you grant it; works unattended. Create it in\n" +
			"    1Password (Developer, then Directory). It can never reach a Private, Personal or Employee vault.\n" +
			"  Connect server  - your own server in front of 1Password, with no rate limits; works unattended.\n" +
			"    It cannot archive an item, so op_delete is refused in this mode.\n" +
			"  desktop app     - the 1Password app on THIS machine asks you to approve (Touch ID, Windows Hello).\n" +
			"    For a person at the machine only: scheduled and remote turns are refused. The approval covers\n" +
			"    your whole account, so the vaults the agent may use must be named.\n" +
			"Reading a secret value is gated under the egress category and every read is logged by its\n" +
			"reference, never its value.",
		Fields: []skillKindField{
			{
				// Not Required: a config saved before this setting has none,
				// and blank means a service account.
				Key: "auth", Default: opAuthService,
				Prompt:  "How does the agent sign in to 1Password?",
				Options: []string{opAuthSetup, opAuthService, opAuthConnect, opAuthDesktop},
				OptionLabels: []string{
					"set up once with the desktop app - approve one prompt, then a service account runs unattended (recommended)",
					"service account token - paste one you made in 1Password; unattended, scoped to the vaults you grant",
					"Connect server - your own self-hosted server, unattended, no rate limits",
					"desktop app - the 1Password app on this machine asks you each time",
				},
				Validate: validateOneOf(opAuthSetup, opAuthService, opAuthConnect, opAuthDesktop),
			},
			{
				Key: "token", Prompt: "Service account token (ops_...)", Secret: true, Required: true,
				Validate: validateOnePasswordToken, ShowIf: mode(opAuthService),
			},
			{
				Key: "connect_host", Prompt: "Connect server address (for example https://connect.example.internal:8443)", Required: true,
				Validate: validateConnectHost, ShowIf: mode(opAuthConnect),
			},
			{
				Key: "connect_token", Prompt: "Connect server access token", Secret: true, Required: true,
				Validate: validateConnectToken, ShowIf: mode(opAuthConnect),
			},
			{
				Key:    "account",
				Prompt: "Account to use - its sign-in address, like my.1password.com (blank: the app's only account)",
				ShowIf: func(v map[string]string) bool { a := onepasswordAuth(v); return a == opAuthDesktop || a == opAuthSetup },
			},
			{
				Key:    "vaults",
				Prompt: "Vaults the agent may use - comma-separated names or ids (blank: every vault the sign-in can see; REQUIRED with the desktop app and for set up once)",
			},
			{
				// What the created service account may do. 1Password fixes a
				// service account's vault access when it is created, so a
				// change here creates a new one on the next configure.
				Key: "access", Default: "read",
				Prompt:       "What may the service account do in those vaults?",
				Options:      []string{"read", "read_write"},
				OptionLabels: []string{"read items only (recommended)", "read, create and change items"},
				Validate:     validateOneOf("read", "read_write"),
				ShowIf:       mode(opAuthSetup),
			},
			{
				Key:    "op_path",
				Prompt: "Path to the op binary (blank: found on PATH; set it when Tenant runs as a service account without your PATH)",
				ShowIf: func(v map[string]string) bool { return onepasswordAuth(v) != opAuthConnect },
			},
			{
				Key: "allow_write", Default: "false",
				Prompt:       "Create and edit items WITHOUT a per-action approval prompt? (archiving always asks)",
				Options:      []string{"false", "true"},
				OptionLabels: []string{"no - ask before each write (recommended)", "yes - auto-approve op_create and op_edit"},
				Validate:     validateOneOf("false", "true"),
			},
		},
		Probe: probeOnePassword,
		// Long enough for a person to answer the desktop app's prompt, and
		// for a new service account's first sign-in after it.
		ProbeTimeout: onepassword.DesktopTimeout + 45*time.Second,
	}
}

// validateOnePasswordToken catches the two common pastes that are not a
// service account token: a Connect token (a JWT) and a Secret Key.
func validateOnePasswordToken(v string) error {
	v = strings.TrimSpace(v)
	if v == "" {
		return fmt.Errorf("the token is required")
	}
	if strings.HasPrefix(v, "eyJ") {
		return fmt.Errorf("that looks like a 1Password Connect token (a JWT); pick the Connect server sign-in for it, or paste a service account token, which starts with ops_")
	}
	if strings.HasPrefix(v, "A3-") {
		return fmt.Errorf("that looks like a Secret Key; this plugin needs a service account token, which starts with ops_")
	}
	if !strings.HasPrefix(v, "ops_") {
		return fmt.Errorf("a service account token starts with ops_")
	}
	return nil
}

// validateConnectToken catches a service account token or a Secret Key
// pasted where a Connect token belongs. Blank passes: ShowIf hides the field
// in the other modes.
func validateConnectToken(v string) error {
	v = strings.TrimSpace(v)
	switch {
	case v == "":
		return nil
	case strings.HasPrefix(v, "ops_"):
		return fmt.Errorf("that is a service account token; pick the service account sign-in for it, or paste the Connect server's access token")
	case strings.HasPrefix(v, "A3-"):
		return fmt.Errorf("that looks like a Secret Key; this field needs the Connect server's access token")
	}
	return nil
}

// validateConnectHost wants an http or https address with a host. Blank
// passes: ShowIf hides the field in the other modes.
func validateConnectHost(v string) error {
	v = strings.TrimSpace(v)
	if v == "" {
		return nil
	}
	u, err := url.Parse(v)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("the address must start with http:// or https:// and name the server, like https://connect.example.internal:8443")
	}
	return nil
}

// probeOnePassword signs in the way the settings say and reports who that
// is. With the desktop app this is the one place a prompt is wanted: the
// person configuring the plugin is at the machine and approves it once.
func probeOnePassword(ctx context.Context, creds *credentials, settings map[string]string, save func() error) (string, error) {
	if onepasswordAuth(settings) == opAuthSetup {
		return setupOnePassword(ctx, creds, settings, save)
	}
	be, err := onepasswordBackendFrom(creds, settings)
	if err != nil {
		return "", err
	}
	id, err := be.WhoAmI(ctx)
	if err != nil {
		return "", err
	}
	return onepasswordIdentity(be, id), nil
}

// The seams setupOnePassword goes through; tests replace them.
var (
	// onepasswordCreateServiceAccount asks the 1Password app for a service
	// account, which puts the app's approval prompt on this machine's screen.
	onepasswordCreateServiceAccount = func(ctx context.Context, opPath, account, name string, grants []onepassword.ServiceAccountGrant) (string, error) {
		cli, err := onepassword.NewDesktopCLI(opPath, account)
		if err != nil {
			return "", err
		}
		return cli.CreateServiceAccount(ctx, name, grants)
	}
	// onepasswordWhoAmI signs in the way the settings and credentials say.
	onepasswordWhoAmI = func(ctx context.Context, creds *credentials, settings map[string]string) (string, error) {
		be, err := onepasswordBackendFrom(creds, settings)
		if err != nil {
			return "", err
		}
		id, err := be.WhoAmI(ctx)
		if err != nil {
			return "", err
		}
		return onepasswordIdentity(be, id), nil
	}
	// onepasswordFirstSignInWait is how long setup waits between sign-in tries
	// with a token 1Password has only just issued.
	onepasswordFirstSignInWait = 3 * time.Second
	onepasswordNow             = time.Now
)

// onepasswordSetupScope names what a created service account was made for:
// the account, the access and the vaults. A configure that asks for the same
// keeps the account it has; one that asks for anything else needs a new one,
// because 1Password fixes a service account's vaults when it is created.
func onepasswordSetupScope(settings map[string]string) string {
	vaults := splitVaults(strings.ToLower(settings["vaults"]))
	sort.Strings(vaults)
	return strings.ToLower(strings.TrimSpace(settings["account"])) + "|" + settings["access"] + "|" + strings.Join(vaults, ",")
}

// setupOnePassword is the probe of the set-up-once sign-in. The person
// configuring is at the machine: one approval in the 1Password app creates a
// service account for the named vaults, its token is stored, and from then on
// the plugin signs in with that token and the app is not asked again. A token
// it created before for the same vaults and access is kept while it works, so
// configuring again does not pile up service accounts.
func setupOnePassword(ctx context.Context, creds *credentials, settings map[string]string, save func() error) (string, error) {
	vaults := splitVaults(settings["vaults"])
	if len(vaults) == 0 {
		return "", fmt.Errorf("%w yet - name the vaults the service account may use; run `/configure onepassword`", errNotConfigured)
	}
	tokenID, scopeID := skillSecretID("onepassword", "token"), skillSecretID("onepassword", "setup_scope")
	scope := onepasswordSetupScope(settings)
	if creds.Get(tokenID) != "" && creds.Get(scopeID) == scope {
		identity, err := onepasswordWhoAmI(ctx, creds, settings)
		if err == nil {
			return identity + " (the service account created earlier; nothing new was created)", nil
		}
		if !errors.Is(err, onepassword.ErrAuth) {
			return "", err
		}
		// Revoked or expired: make a new one below.
	}
	write := settings["access"] == "read_write"
	grants := make([]onepassword.ServiceAccountGrant, 0, len(vaults))
	for _, v := range vaults {
		grants = append(grants, onepassword.ServiceAccountGrant{Vault: v, Write: write})
	}
	host, _ := os.Hostname()
	name := fmt.Sprintf("Tenant on %s (%s)", firstNonEmpty(host, "this machine"), onepasswordNow().Format("2006-01-02 15:04"))
	token, err := onepasswordCreateServiceAccount(ctx, settings["op_path"], settings["account"], name, grants)
	if err != nil {
		if errors.Is(err, onepassword.ErrNotApproved) {
			return "", fmt.Errorf("%w; run `/skill probe onepassword` and approve the 1Password app's prompt", err)
		}
		return "", fmt.Errorf("creating the service account: %w", err)
	}
	onepasswordRevealed("service-account-token", token)
	replaced := ""
	if creds.Get(tokenID) != "" {
		replaced = "; the token it replaces still works until you revoke its service account in 1Password (Developer, Directory)"
	}
	creds.Set(tokenID, token)
	creds.Set(scopeID, scope)
	if err := save(); err != nil {
		return "", fmt.Errorf("the service account %q was created but its token could not be saved (%v); revoke it in 1Password (Developer, Directory) and configure again", name, err)
	}
	// A token 1Password has just issued can be refused for a moment.
	var identity string
	for try := 0; ; try++ {
		identity, err = onepasswordWhoAmI(ctx, creds, settings)
		if err == nil || try == 3 || !errors.Is(err, onepassword.ErrAuth) {
			break
		}
		select {
		case <-time.After(onepasswordFirstSignInWait):
		case <-ctx.Done():
			return "", fmt.Errorf("the service account %q was created and its token stored, but its first sign-in did not finish: %w; run `/skill probe onepassword`", name, ctx.Err())
		}
	}
	if err != nil {
		return "", fmt.Errorf("the service account %q was created and its token stored, but signing in with it failed: %w; run `/skill probe onepassword`", name, err)
	}
	return fmt.Sprintf("%s - created service account %q; the 1Password app will not be asked again%s", identity, name, replaced), nil
}
