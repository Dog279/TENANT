package main

import (
	"context"
	"encoding/json"
	"log/slog"
	"sort"
	"sync"

	"tenant/internal/approval"
)

type (
	approvalBroker = approval.Broker
	permMode       = approval.Mode
	toolRules      = approval.Rules
)

const (
	catExec        = approval.CatExec
	catWrite       = approval.CatWrite
	catDestructive = approval.CatDestructive
	catWeb         = approval.CatWeb
	catSend        = approval.CatSend
	catEgress      = approval.CatEgress
	catMCP         = approval.CatMCP
	catSandbox     = approval.CatSandbox
	catComputer    = approval.CatComputer

	modeAsk   = approval.ModeAsk
	modeAllow = approval.ModeAllow
	modeDeny  = approval.ModeDeny
)

var (
	catOrder         = approval.Categories
	defaultToolRules = approval.DefaultRules
	defaultFleet     = approval.NewFleet(categorize)
)

func loadFleetSettings(stg *settings, mu *sync.Mutex, cfgDir, agentID string, tell func(string)) {
	_, problems := defaultFleet.Load(stg.FleetSchemes, stg.FleetRules)
	_, more := defaultFleet.LoadLayers(stg.FleetPermissions, stg.FleetGroups)
	for _, p := range append(problems, more...) {
		tell("permissions: " + p)
	}
	defaultFleet.SetPersist(func(snapshot func() (map[string]json.RawMessage, json.RawMessage)) {
		mu.Lock()
		defer mu.Unlock()
		stg.FleetSchemes, stg.FleetRules = snapshot()
		saveSettingsOrTell(stg, cfgDir, agentID, tell)
	})
	defaultFleet.SetPersistLayers(func(snapshot func() (json.RawMessage, json.RawMessage)) {
		mu.Lock()
		defer mu.Unlock()
		stg.FleetPermissions, stg.FleetGroups = snapshot()
		saveSettingsOrTell(stg, cfgDir, agentID, tell)
	})
}

var readOnlyExec func(command string) bool

func newApprovalBroker(log *slog.Logger) *approvalBroker {
	b := approval.NewBroker(log, categorize)
	b.SetReadOnly(readOnlyExec)
	return b
}

func newOffsiteApprovalBroker(log *slog.Logger, host *approvalBroker) *approvalBroker {
	return approval.NewOffsiteBroker(log, host)
}

func newDiscordApprovalBroker(log *slog.Logger) *approvalBroker {
	b := approval.NewDiscordBroker(log, categorize)
	b.SetReadOnly(readOnlyExec)
	return b
}

func newToolRules() *toolRules { return approval.NewRules() }

func parseMode(s string) (permMode, bool) { return approval.ParseMode(s) }

func savedModes(saved map[string]string) map[string]permMode { return approval.SavedModes(saved) }

var hostActionCategories = map[string]string{
	actionExecUnsandboxed: catSandbox,
	actionAroundFleet:     catExec,

	"mcp_add": catMCP, "mcp_remove": catMCP, "mcp_trust": catMCP,

	"cron_add": catWrite, "cron_edit": catWrite, "cron_set_enabled": catWrite, "cron_run_now": catWrite,
	"cron_remove": catDestructive,

	"sensitive_egress": catEgress,

	actionMCPChanged: catDestructive,
}

const actionMCPChanged = "mcp_changed"

func init() {
	for _, a := range []string{"cron_add", "cron_edit", "cron_set_enabled", "cron_run_now", "cron_remove", actionMCPChanged, actionAroundFleet} {
		approval.RequireExplicit(a)
	}
}

func allActionCategories() map[string]string {
	out := plugins().Actions()
	for action, cat := range hostActionCategories {
		out[action] = cat
	}
	return out
}

func categorize(action string) string {
	return approval.Categorize(action, hostActionCategory, plugins().ActionCategory)
}

func hostActionCategory(action string) (string, bool) {
	cat, ok := hostActionCategories[action]
	return cat, ok
}

func launchFlagGrants(pf *pluginFlags) map[string]string {
	grants := map[string]string{}
	if pf == nil {
		return grants
	}
	for _, d := range plugins().All() {
		if d.Grants == nil {
			continue
		}
		g := d.Grants(pf)
		cats := make([]string, 0, len(g))
		for cat := range g {
			cats = append(cats, cat)
		}
		sort.Strings(cats)
		for _, cat := range cats {
			if _, ok := grants[cat]; !ok {
				grants[cat] = g[cat]
			}
		}
	}
	return grants
}

func savedEgressConfirm(cfgDir, agentID, origin string, log *slog.Logger) func(context.Context, string, string) bool {
	broker := newApprovalBroker(log)
	if stg, err := loadSettings(cfgDir, agentID); err == nil {
		broker.LoadModes(stg.Permissions, stg.KnownCategories)
	}
	return func(ctx context.Context, action, detail string) bool {
		allow := broker.SurfaceMode(action) == modeAllow && unattendedEgress(detail)
		return approval.Verdict(ctx, categorize(action), action, detail, origin, "saved permission", allow)
	}
}

func seedFromFlags(b *approvalBroker, pf *pluginFlags) {
	for cat := range launchFlagGrants(pf) {
		b.Allow(cat)
	}
}
