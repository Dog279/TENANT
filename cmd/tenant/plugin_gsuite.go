package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"golang.org/x/oauth2"

	"tenant/internal/cmdreg"
	"tenant/internal/model"
	"tenant/internal/plugins/gsuite"
)

func gsuitePlugin() *pluginDescriptor {
	return &pluginDescriptor{
		ID:             "gsuite",
		Events:         gsuite.Events,
		AdaptConfigure: func(k skillKind, h configureHost) skillKind { return adaptGSuiteForCfgDir(k, h.cfgDir) },
		Connector:      true,
		ConfigSecrets:  func(cfg string) []string { return []string{gsuite.EmbeddedOAuthPath(cfg)} },
		PointedSecrets: func(pf *pluginFlags, settings map[string]string) []string {
			return []string{gsuiteFlagsOf(pf).saJSON, settings["sa_json"], settings["oauth_creds_json"]}
		},
		Flags:       bindGSuiteFlags,
		On:          func(pf *pluginFlags) bool { return gsuiteFlagsOf(pf).on },
		ApplyConfig: applyGSuiteConfig,
		ExpandPaths: expandGSuitePaths,
		Grants:      gsuiteGrants,
		Launch:      launchGSuite,
		Title:       "Google Workspace (Gmail, Calendar, Drive)",
		Version:     1,
		Tools:       func() []model.ToolSpec { return gsuite.NewDispatcher(nil, gsuite.Policy{}).Tools() },
		Configure:   gsuiteSkillKind,
		SetupOrder:  3,
		Actions:     map[string]string{"gsuite_send": catSend},
		StubHint:    "run `/configure gsuite` and pick a sign-in method (or relaunch with --gsuite gcloud/SA flags)",
		Activate:    activateGSuite,
		Doctor: []doctorCheck{
			{"gsuite (if enabled)", checkGSuite},
		},
		CLI: []*cliCommand{
			{Names: []string{"gsuite"}, Section: "plugins", Run: cmdGSuite,
				Summary: "the agent uses Gmail + Calendar",
				Rows:    []cmdreg.Row{{Syntax: `gsuite "<task>"`, Desc: "the agent uses Gmail + Calendar (read; --allow-send to act)"}}},
			{Names: []string{"oauth-setup"}, Section: "connect", Run: cmdOAuthSetup, Sub: []string{"gsuite"},
				Summary: "set up an OAuth client for Google Workspace",
				Rows:    []cmdreg.Row{{Syntax: "oauth-setup gsuite", Desc: "set up the Google Workspace OAuth client (see docs/SETUP-GSUITE-OAUTH.md)"}}},
		},
	}
}

func activateGSuite(_ context.Context, e *pluginEnv) (plugin, func(), error) {
	lc, err := loadLaunchConfig(e.c.cfgDir)
	if err != nil {
		return nil, nil, fmt.Errorf("gsuite plugin: load config: %w", err)
	}
	sk, ok := lc.Skills["gsuite"]
	if !ok || sk.Settings == nil || sk.Settings["auth"] == "" {
		return nil, nil, fmt.Errorf("gsuite plugin: %w yet — run `/configure gsuite`", errNotConfigured)
	}
	auth := sk.Settings["auth"]
	gcfg := gsuite.Config{Auth: auth, AllowSend: gsuiteFlagsOf(e.pf).allowSend, OAuthOpenBrowser: openBrowser}
	switch auth {
	case "sa":
		saPath := sk.Settings["sa_json"]
		subject := sk.Settings["subject"]
		if saPath == "" || subject == "" {
			return nil, nil, fmt.Errorf("gsuite plugin: auth=sa needs sa_json + subject — re-run `/configure gsuite`")
		}
		b, err := os.ReadFile(saPath)
		if err != nil {
			return nil, nil, fmt.Errorf("gsuite plugin: read sa json: %w", err)
		}
		gcfg.SAJSON = b
		gcfg.Subject = subject
	case "gcloud":
	case "oauth":
		if err := gsuiteRuntimeOAuth(&gcfg, e.c.cfgDir, sk.Settings); err != nil {
			return nil, nil, fmt.Errorf("gsuite plugin: %w", err)
		}
	default:
		return nil, nil, fmt.Errorf("gsuite plugin: auth %q isn't supported in this build — run `/configure gsuite` and pick sa, gcloud, or oauth", auth)
	}
	svc, err := gsuite.Open(gcfg)
	if err != nil {
		return nil, nil, fmt.Errorf("gsuite plugin: %w", err)
	}
	return gsuite.NewDispatcher(svc, gsuite.Policy{
		AllowSend: e.gateAllow(gsuiteFlagsOf(e.pf).allowSend),
		Confirm:   e.confirm,
	}), nil, nil
}

type gsuiteFlags struct {
	on        bool
	auth      string
	saJSON    string
	subject   string
	allowSend bool
}

func gsuiteFlagsOf(pf *pluginFlags) *gsuiteFlags { return flagsOf[gsuiteFlags](pf, "gsuite") }

func bindGSuiteFlags(fs *flag.FlagSet) any {
	f := &gsuiteFlags{}
	fs.BoolVar(&f.on, "gsuite", false, "enable Gmail + Calendar")
	fs.StringVar(&f.auth, "gsuite-auth", "gcloud", "gsuite auth: gcloud|sa")
	fs.StringVar(&f.saJSON, "gsuite-sa-json", "", "gsuite service-account JSON (auth=sa)")
	fs.StringVar(&f.subject, "gsuite-subject", "", "gsuite impersonated user (auth=sa)")
	fs.BoolVar(&f.allowSend, "gsuite-allow-send", false, "permit gmail_send/calendar_create")
	return f
}

func applyGSuiteConfig(pf *pluginFlags, s savedConfig) {
	f := gsuiteFlagsOf(pf)
	if !s.set["gsuite"] {
		f.on = true
	}
	if !s.set["gsuite-auth"] && s.get("auth") != "" {
		f.auth = s.get("auth")
	}
	if !s.set["gsuite-sa-json"] {
		f.saJSON = firstNonEmpty(f.saJSON, s.get("sa_json"))
	}
	if !s.set["gsuite-subject"] {
		f.subject = firstNonEmpty(f.subject, s.get("subject"))
	}
}

func expandGSuitePaths(pf *pluginFlags) { f := gsuiteFlagsOf(pf); f.saJSON = expandPath(f.saJSON) }

func gsuiteGrants(pf *pluginFlags) map[string]string {
	if gsuiteFlagsOf(pf).allowSend {
		return map[string]string{catSend: "--gsuite-allow-send"}
	}
	return nil
}

func launchGSuite(_ context.Context, e *pluginEnv) ([]plugin, func(), error) {
	f := gsuiteFlagsOf(e.pf)
	if !f.on {
		return nil, nil, nil
	}
	gcfg := gsuite.Config{Auth: f.auth, Subject: f.subject, AllowSend: f.allowSend, OAuthOpenBrowser: openBrowser}
	if f.auth == "sa" {
		if f.saJSON == "" {
			return nil, nil, fmt.Errorf("gsuite plugin: --gsuite-auth sa needs --gsuite-sa-json")
		}
		b, err := os.ReadFile(f.saJSON)
		if err != nil {
			return nil, nil, fmt.Errorf("gsuite plugin: read sa json: %w", err)
		}
		gcfg.SAJSON = b
	}
	if f.auth == "oauth" {
		var settings map[string]string
		if lc, err := loadLaunchConfig(e.c.cfgDir); err == nil && lc.Skills["gsuite"] != nil {
			settings = lc.Skills["gsuite"].Settings
		}
		if err := gsuiteRuntimeOAuth(&gcfg, e.c.cfgDir, settings); err != nil {
			return nil, nil, fmt.Errorf("gsuite plugin: %w", err)
		}
	}
	svc, err := gsuite.Open(gcfg)
	if err != nil {
		return nil, nil, fmt.Errorf("gsuite plugin: %w", err)
	}
	return []plugin{gsuite.NewDispatcher(svc, gsuite.Policy{AllowSend: e.gateAllow(f.allowSend), Confirm: e.confirm})}, nil, nil
}

func gsuiteRuntimeOAuth(cfg *gsuite.Config, cfgDir string, settings map[string]string) error {
	client, err := gsuiteOAuthClient(settings, func() ([]byte, error) { return gsuite.LoadEmbeddedOAuth(cfgDir) })
	if err != nil {
		return err
	}
	creds, _ := loadCredentials(cfgDir)
	cfg.OAuthCreds = client
	cfg.OAuthToken = gsuiteCachedToken(creds)
	cfg.OAuthOpenBrowser = openBrowser
	cfg.OAuthSave = func(t *oauth2.Token) error {
		b, err := json.Marshal(t)
		if err != nil {
			return err
		}
		c, err := loadCredentials(cfgDir)
		if err != nil {
			return err
		}
		c.Set(skillSecretID("gsuite", "oauth_token"), string(b))
		return c.Save(cfgDir)
	}
	return nil
}

func checkGSuite(_ context.Context, e *doctorEnv) checkResult {
	if e.lc == nil || e.lc.Skills == nil {
		return checkResult{Status: statusSkip, Detail: "gsuite plugin not configured"}
	}
	gcfg := e.lc.Skills["gsuite"]
	if gcfg == nil || !gcfg.Enabled {
		return checkResult{Status: statusSkip, Detail: "gsuite plugin not enabled"}
	}
	settings := gcfg.Settings
	if settings == nil {
		settings = map[string]string{}
	}
	creds, _ := e.readCredentials()

	auth := settings["auth"]
	if auth == "" {
		auth = "sa"
	}
	switch auth {
	case "gcloud", "sa", "oauth":
	default:
		return checkResult{Status: statusFail,
			Detail: fmt.Sprintf("gsuite auth mode %q invalid (expected oauth, gcloud, or sa)", auth),
			Fix:    "run `/configure gsuite` and pick a sign-in method"}
	}
	if auth == "sa" {
		if settings["sa_json"] == "" || settings["subject"] == "" {
			return checkResult{Status: statusFail,
				Detail: "gsuite auth=sa requires sa_json + subject",
				Fix:    "run `/configure gsuite auth=sa sa_json=/path/to/key.json subject=user@example.com`"}
		}
	}
	if auth == "oauth" {
		hasOperatorCreds := settings["oauth_creds_json"] != ""
		hasEmbedded := gsuite.HasEmbeddedOAuth(e.c.cfgDir)
		if !hasOperatorCreds && !hasEmbedded {
			return checkResult{Status: statusFail,
				Detail: "gsuite auth=oauth needs an OAuth client (none configured)",
				Fix: "if you maintain this build: run `tenant oauth-setup gsuite <path-to-client.json>` (see docs/SETUP-GSUITE-OAUTH.md). " +
					"Otherwise: run `/configure gsuite` and provide an OAuth client JSON path, OR pick a different auth mode."}
		}
	}

	identity, err := runProbe(skillKinds["gsuite"], creds, settings)
	if err != nil {
		return checkResult{Status: statusWarn,
			Detail: "gsuite config looks valid but probe failed: " + err.Error(),
			Fix:    "if intentional offline, ignore; else verify auth setup with `/skill probe gsuite`"}
	}
	return checkResult{Status: statusOK, Detail: "gsuite reachable — " + identity}
}
