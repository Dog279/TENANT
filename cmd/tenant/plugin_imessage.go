package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"tenant/internal/cmdreg"
	"tenant/internal/model"
	"tenant/internal/plugins/imessage"
)

func imessagePlugin() *pluginDescriptor {
	return &pluginDescriptor{
		ID:             "imessage",
		Connector:      true,
		PointedSecrets: imessageDatabaseFiles,
		Flags:          bindIMessageFlags,
		On:             func(pf *pluginFlags) bool { return imessageFlagsOf(pf).on },
		ApplyConfig:    applyIMessageConfig,
		Grants:         imessageGrants,
		Launch:         launchIMessage,
		Activate:       activateIMessage,
		Relaunch:       true,
		Title:          "iMessage",
		Version:        1,
		Tools:          func() []model.ToolSpec { return imessage.NewDispatcher(nil, imessage.Policy{}).Tools() },
		Configure: func() skillKind {
			return skillKind{ID: "imessage", Label: "iMessage", Wired: true, Fields: []skillKindField{
				{Key: "url", Prompt: "BlueBubbles server URL (leave blank on a Mac to read Messages directly)"},
				{Key: "password", Prompt: "BlueBubbles password (blank on a Mac without BlueBubbles)", Secret: true},
			}}
		},
		SetupOnly:  true,
		SetupOrder: 5,
		Actions:    map[string]string{"imessage_send": catSend},
		StubHint:   "relaunch with --imessage (native chat.db on macOS; or --bb-url for BlueBubbles)",
		Doctor: []doctorCheck{
			{"imessage (if configured)", checkIMessage},
		},
		CLI: []*cliCommand{
			{Names: []string{"imessage"}, Section: "plugins", Run: cmdIMessage,
				Summary: "the agent uses iMessage (Messages on this Mac, or a BlueBubbles server)",
				Rows:    []cmdreg.Row{{Syntax: `imessage "<task>"`, Desc: "the agent uses iMessage: Messages on this Mac, or BlueBubbles with --bb-url (read; --allow-send to act)"}}},
		},
	}
}

type imessageFlags struct {
	on        bool
	url       string
	pass      string
	private   bool
	allowSend bool
}

func imessageFlagsOf(pf *pluginFlags) *imessageFlags {
	return flagsOf[imessageFlags](pf, "imessage")
}

func bindIMessageFlags(fs *flag.FlagSet) any {
	f := &imessageFlags{}
	fs.BoolVar(&f.on, "imessage", false, "enable iMessage (native chat.db on macOS; --bb-url switches to BlueBubbles)")
	fs.StringVar(&f.url, "bb-url", "", "BlueBubbles URL (or $BLUEBUBBLES_URL)")
	fs.StringVar(&f.pass, "bb-password", "", "BlueBubbles password (or $BLUEBUBBLES_PASSWORD)")
	fs.BoolVar(&f.private, "bb-private-api", false, "use BlueBubbles private-api send method")
	fs.BoolVar(&f.allowSend, "imessage-allow-send", false, "permit imessage_send/new_chat")
	return f
}

func applyIMessageConfig(pf *pluginFlags, s savedConfig) {
	f := imessageFlagsOf(pf)
	if !s.set["imessage"] {
		f.on = true
	}
	if !s.set["bb-url"] {
		f.url = firstNonEmpty(f.url, s.get("url"))
	}
	if !s.set["bb-password"] {
		f.pass = firstNonEmpty(f.pass, s.secret("password"))
	}
}

func imessageDatabaseFiles(pf *pluginFlags, settings map[string]string) []string {
	f := imessageFlagsOf(pf)
	if (!f.on && settings == nil) || firstNonEmpty(f.url, settings["url"], os.Getenv("BLUEBUBBLES_URL")) != "" {
		return nil
	}
	if db := imessage.ChatDBPath(); db != "" {
		return []string{db, db + "-wal", db + "-shm", db + "-journal"}
	}
	return nil
}

func imessageGrants(pf *pluginFlags) map[string]string {
	if imessageFlagsOf(pf).allowSend {
		return map[string]string{catSend: "--imessage-allow-send"}
	}
	return nil
}

func launchIMessage(_ context.Context, e *pluginEnv) ([]plugin, func(), error) {
	f := imessageFlagsOf(e.pf)
	if !f.on {
		return nil, nil, nil
	}
	p, cleanup, err := buildIMessage(e, f)
	if err != nil {
		return nil, nil, err
	}
	return []plugin{p}, cleanup, nil
}

func activateIMessage(_ context.Context, e *pluginEnv) (plugin, func(), error) {
	f := *imessageFlagsOf(e.pf)
	if lc, err := loadLaunchConfig(e.c.cfgDir); err == nil && f.url == "" {
		if sc := lc.Skills["imessage"]; sc != nil && sc.Settings["url"] != "" {
			f.url = sc.Settings["url"]
			f.pass = resolveSecretWith(e.c.credentialsLoader(), e.c.cfgDir, skillSecretID("imessage", "password"), authCfg{Stored: true})
		}
	}
	return buildIMessage(e, &f)
}

func buildIMessage(e *pluginEnv, f *imessageFlags) (plugin, func(), error) {
	b, _, err := openIMessage(f)
	if err != nil {
		return nil, nil, fmt.Errorf("imessage plugin: %w", err)
	}
	pol := imessage.Policy{AllowSend: e.gateAllow(f.allowSend), Confirm: e.confirm}
	return imessage.NewDispatcher(b, pol), func() { _ = b.Close() }, nil
}

func openIMessage(f *imessageFlags) (b imessage.Backend, desc string, err error) {
	url, pass := f.url, f.pass
	if url == "" {
		url = os.Getenv("BLUEBUBBLES_URL")
	}
	if pass == "" {
		pass = os.Getenv("BLUEBUBBLES_PASSWORD")
	}
	desc = "native (chat.db + AppleScript)"
	if url != "" {
		desc = "BlueBubbles " + url
	}
	b, err = imessage.OpenBackend(imessage.Config{URL: url, Password: pass, PrivateAPI: f.private})
	return b, desc, err
}

func imessageBBURL(lc *launchConfig) string {
	if lc != nil {
		if ic := lc.Skills["imessage"]; ic != nil {
			if u := strings.TrimSpace(ic.Settings["url"]); u != "" {
				return u
			}
		}
	}
	return os.Getenv("BLUEBUBBLES_URL")
}

func checkIMessage(_ context.Context, e *doctorEnv) checkResult {
	if e.lc == nil || e.lc.Skills == nil {
		return checkResult{Status: statusSkip, Detail: "imessage not configured"}
	}
	icfg := e.lc.Skills["imessage"]
	if icfg == nil {
		return checkResult{Status: statusSkip, Detail: "imessage not configured"}
	}
	url := imessageBBURL(e.lc)
	if url != "" {
		return checkResult{Status: statusOK, Detail: "BlueBubbles transport configured (url=" + url + ")"}
	}
	if runtime.GOOS != "darwin" {
		return checkResult{Status: statusSkip,
			Detail: "native iMessage is macOS-only; set a BlueBubbles --bb-url to use iMessage on this host"}
	}
	if _, err := exec.LookPath("osascript"); err != nil {
		return checkResult{Status: statusWarn,
			Detail: "osascript not found — iMessage sends will fail",
			Fix:    "osascript ships with macOS at /usr/bin/osascript; verify your PATH / system integrity"}
	}
	nat, err := imessage.OpenNative(imessage.NativeConfig{})
	if err != nil {
		return checkResult{Status: statusWarn,
			Detail: "native transport selected but Messages chat.db is unreadable: " + err.Error(),
			Fix:    "grant Full Disk Access to your terminal (or the tenant binary) in System Settings → Privacy & Security → Full Disk Access, then rerun"}
	}
	_ = nat.Close()
	return checkResult{Status: statusOK,
		Detail: "native chat.db readable (Full Disk Access granted); Automation is prompted on first send"}
}
