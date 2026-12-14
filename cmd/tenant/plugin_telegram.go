package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"tenant/internal/model"
	"tenant/internal/plugins/telegram"
	"time"
)

// telegramPlugin declares the Telegram plugin (TEN-526): one tool, a message
// to the operator. The relay on the same bot token (telegramrelay.go) is a
// channel, not this plugin.
func telegramPlugin() *pluginDescriptor {
	return &pluginDescriptor{
		ID:           "telegram",
		OnConfigured: onTelegramConfigured,
		Connector:    true,
		Keys: []keySpec{{CredID: "skill:telegram:token", Name: "Telegram bot token", Category: "Integration",
			EnvVars: []string{"TELEGRAM_BOT_TOKEN"}, Required: true, Kind: keyDirect}},
		Flags:       bindTelegramFlags,
		On:          func(pf *pluginFlags) bool { return telegramFlagsOf(pf).on },
		ApplyConfig: applyTelegramConfig,
		Grants:      telegramGrants,
		Launch:      launchTelegram,
		Relaunch:    true, // config edits apply on /disable → /enable
		Title:       "Telegram (bot)",
		Version:     1,
		Tools:       func() []model.ToolSpec { return telegram.NewDispatcher(nil, nil, telegram.Policy{}).Tools() },
		Configure:   telegramSkillKind,
		SetupOrder:  7,
		Actions:     map[string]string{telegram.ActionSendMessage: catSend},
		StubHint:    "run /configure telegram, or relaunch with --telegram --telegram-bot-token=<token>",
		Doctor:      []doctorCheck{{"telegram (if enabled)", checkTelegram}},
	}
}

// telegramFlags are the Telegram plugin's launch flags.
type telegramFlags struct {
	on        bool
	token     string
	allowSend bool
}

func telegramFlagsOf(pf *pluginFlags) *telegramFlags { return flagsOf[telegramFlags](pf, "telegram") }

func bindTelegramFlags(fs *flag.FlagSet) any {
	f := &telegramFlags{}
	fs.BoolVar(&f.on, "telegram", false, "enable the Telegram plugin (telegram_send_message to the operator)")
	fs.StringVar(&f.token, "telegram-bot-token", "", "Telegram bot token (or $TELEGRAM_BOT_TOKEN)")
	fs.BoolVar(&f.allowSend, "telegram-allow-send", false, "permit telegram_send_message without asking")
	return f
}

func applyTelegramConfig(pf *pluginFlags, s savedConfig) {
	f := telegramFlagsOf(pf)
	if !s.set["telegram"] {
		f.on = true
	}
	if !s.set["telegram-bot-token"] {
		f.token = firstNonEmpty(f.token, s.secret("token"))
	}
}

// telegramGrants: the allow flag ungates the tool and pre-approves the send
// category, as --discord-allow-send does.
func telegramGrants(pf *pluginFlags) map[string]string {
	if telegramFlagsOf(pf).allowSend {
		return map[string]string{catSend: "--telegram-allow-send"}
	}
	return nil
}

// launchTelegram builds the plugin from the launch flags (the token from the
// flag, else $TELEGRAM_BOT_TOKEN). The operator is read from config.json at
// each send, so /telegram allow reaches the tool without a rebuild.
func launchTelegram(_ context.Context, e *pluginEnv) ([]plugin, func(), error) {
	f := telegramFlagsOf(e.pf)
	if !f.on {
		return nil, nil, nil
	}
	c, err := telegram.New(telegram.Config{Token: cmp.Or(strings.TrimSpace(f.token), strings.TrimSpace(os.Getenv("TELEGRAM_BOT_TOKEN")))})
	if err != nil {
		return nil, nil, fmt.Errorf("telegram plugin: %w", err)
	}
	cfgDir := e.c.cfgDir
	operator := func() (string, error) {
		lc, err := loadLaunchConfig(cfgDir)
		if err != nil {
			return "", err
		}
		return lc.Telegram.OperatorID, nil
	}
	return []plugin{telegram.NewDispatcher(c, operator, telegram.Policy{AllowSend: e.gateAllow(f.allowSend), Confirm: e.confirm})}, nil, nil
}

// checkTelegram verifies the bot token when the plugin or the relay is on.
// Tiers, as checkDiscord's: skip (neither on), FAIL (no token, or Telegram
// refuses it), WARN (Telegram unreachable or another error), OK (getMe
// answers). Nothing it prints carries the token: the client strips it.
func checkTelegram(ctx context.Context, e *doctorEnv) checkResult {
	skipped := checkResult{Status: statusSkip, Detail: "telegram not enabled"}
	if e.lc == nil {
		return skipped
	}
	if sk := e.lc.Skills["telegram"]; !e.lc.Telegram.Enabled && (sk == nil || !sk.Enabled) {
		return skipped
	}
	token := cmp.Or(strings.TrimSpace(e.resolveSecret(skillSecretID("telegram", "token"), authCfg{Stored: true})),
		strings.TrimSpace(os.Getenv("TELEGRAM_BOT_TOKEN")))
	if token == "" {
		return checkResult{Status: statusFail, Detail: "telegram enabled but the bot token is missing",
			Fix: "run /configure telegram (or `tenant setup`), or set $TELEGRAM_BOT_TOKEN"}
	}
	if err := validateTelegramToken(token); err != nil {
		return checkResult{Status: statusFail, Detail: "the bot token is malformed: " + err.Error(),
			Fix: "paste the token @BotFather gave you again: /configure telegram"}
	}
	probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	who, err := probeTelegramAt(probeCtx, token, "")
	switch {
	case errors.Is(err, telegram.ErrUnauthorized):
		return checkResult{Status: statusFail, Detail: "Telegram refused the bot token (401): it is wrong or was revoked",
			Fix: "get the token from @BotFather (/token, or /revoke for a new one), then run /configure telegram"}
	case err != nil:
		return checkResult{Status: statusWarn, Detail: "token present but getMe failed: " + err.Error(),
			Fix: "if intentionally offline, ignore; else check that api.telegram.org is reachable from this host"}
	}
	return checkResult{Status: statusOK, Detail: "bot token valid; " + who + " answers"}
}

// onTelegramConfigured hands the Telegram relay the new token, and the
// operator when one was given, and persists the relay on so it starts with
// every launch. With no operator the relay still runs: it answers /start
// with the sender's id, for /telegram allow. A failure is a warning: the
// token and the operator are already saved.
func onTelegramConfigured(sc *skillCfgControl, lc *launchConfig, creds *credentials, out *strings.Builder) {
	if sc.onTelegramConfigured == nil {
		return
	}
	operatorID := ""
	if sk := lc.Skills["telegram"]; sk != nil {
		operatorID = strings.TrimSpace(sk.Settings["operator_id"])
	}
	lc.Telegram.Enabled = true
	if operatorID != "" {
		lc.Telegram.OperatorID = operatorID
	}
	if err := lc.Save(sc.cfgDir); err != nil {
		fmt.Fprintf(out, "  ! could not persist the Telegram relay config: %v\n", err)
	}
	if err := sc.onTelegramConfigured(creds.Get(skillSecretID("telegram", "token")), operatorID); err != nil {
		fmt.Fprintf(out, "  ! relay: %v\n", err)
		return
	}
	if lc.Telegram.OperatorID == "" {
		out.WriteString("  ✓ Telegram relay on with no operator yet: message your bot /start in Telegram; " +
			"it answers with your user id, then run /telegram allow <id>\n")
	}
}
