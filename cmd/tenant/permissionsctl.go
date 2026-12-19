package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"slices"
	"sort"
	"strings"

	"tenant/internal/approval"
)

const (
	permissionSurfaceLocal    = "local"
	permissionSurfaceDiscord  = "discord"
	permissionSurfaceTelegram = "telegram"
	permissionSurfaceIMessage = "imessage"
)

type effectiveCategory struct {
	Mode   string `json:"mode"`
	Source string `json:"source"`
}

type effectiveExecution struct {
	Backend  string       `json:"backend"`
	Isolated bool         `json:"isolated"`
	Enabled  bool         `json:"enabled"`
	Profile  surfaceProbe `json:"profile"`
}

func surfaceExecution(c *commonFlags, surface string, enabled bool) effectiveExecution {
	p := probeSurface(context.Background(), surface, c.cfgDir, c.dataDir)
	return effectiveExecution{Backend: p.Backend, Isolated: p.Caps != nil && !p.unconfined(), Enabled: enabled, Profile: p}
}

type effectiveRemoteMCP struct {
	Servers          int  `json:"servers"`
	TrustAnnotations bool `json:"trust_annotations"`
	AllowWrite       bool `json:"allow_write_without_approval"`
}

type effectivePermissions struct {
	Agent            string                       `json:"agent"`
	Surface          string                       `json:"surface"`
	Preset           string                       `json:"preset,omitempty"`
	Categories       map[string]effectiveCategory `json:"categories"`
	ToolRules        map[string]string            `json:"tool_rules"`
	ConfiguredTools  []string                     `json:"configured_tool_groups"`
	ToolOverrides    map[string]bool              `json:"tool_overrides"`
	Execution        effectiveExecution           `json:"execution"`
	RemoteMCP        effectiveRemoteMCP           `json:"remote_mcp"`
	Integrations     []effectiveIntegration       `json:"integrations"`
	AvailablePresets []string                     `json:"available_presets"`
}

var permissionPresets = map[string]map[string]string{
	"safe":     uniformPreset(modeDeny),
	"balanced": uniformPreset(modeAsk),
	"full":     fullPreset(),
}

func fullPreset() map[string]string {
	p := uniformPreset(modeAllow)
	p[catSandbox], p[catComputer] = modeAsk.String(), modeAsk.String()
	return p
}

func uniformPreset(m permMode) map[string]string {
	p := make(map[string]string, len(catOrder))
	for _, c := range catOrder {
		p[c] = m.String()
	}
	return p
}

func cmdPermissions(_ context.Context, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: tenant permissions <effective|preset> [flags]")
	}
	switch args[0] {
	case "effective":
		return cmdPermissionsEffective(args[1:])
	case "preset":
		return cmdPermissionsPreset(args[1:])
	default:
		return fmt.Errorf("unknown permissions command %q (want effective or preset)", args[0])
	}
}

func cmdPermissionsEffective(args []string) error {
	fs := flag.NewFlagSet("permissions effective", flag.ContinueOnError)
	c := bindCommon(fs)
	pf := bindPluginFlags(fs)
	surface := fs.String("surface", permissionSurfaceLocal, "authority surface: local|discord|telegram|imessage")
	asJSON := fs.Bool("json", false, "machine-readable output")
	if err := fs.Parse(args); err != nil {
		return err
	}
	c.auditOnly = true
	if err := c.resolve(); err != nil {
		return err
	}
	applyPluginConfig(c, pf)
	_, _, _ = loadExecProfilesFromSettings(c.cfgDir, c.dataDir, c.agent)
	report, err := composeEffectivePermissions(c, pf, *surface)
	if err != nil {
		return err
	}
	if *asJSON {
		b, err := json.MarshalIndent(report, "", "  ")
		if err != nil {
			return err
		}
		fmt.Println(string(b))
		return nil
	}
	printEffectivePermissions(report)
	return nil
}

func cmdPermissionsPreset(args []string) error {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return fmt.Errorf("usage: tenant permissions preset <safe|balanced|full> --surface <surface> [--agent <id>]")
	}
	name := strings.ToLower(strings.TrimSpace(args[0]))
	modes, ok := permissionPresets[name]
	if !ok {
		return fmt.Errorf("unknown permission preset %q (want safe, balanced, or full)", name)
	}
	fs := flag.NewFlagSet("permissions preset", flag.ContinueOnError)
	c := bindCommon(fs)
	surface := fs.String("surface", permissionSurfaceLocal, "authority surface: local|discord|telegram|imessage")
	asJSON := fs.Bool("json", false, "machine-readable output")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if err := c.resolve(); err != nil {
		return err
	}
	normalized, err := normalizePermissionSurface(*surface)
	if err != nil {
		return err
	}
	if err := applyPermissionPreset(c, normalized, name, modes); err != nil {
		return err
	}
	if *asJSON {
		b, _ := json.MarshalIndent(map[string]string{"agent": c.agent, "surface": normalized, "preset": name}, "", "  ")
		fmt.Println(string(b))
	} else {
		fmt.Printf("applied %s permission preset to agent=%s surface=%s\n", name, c.agent, normalized)
	}
	return nil
}

func composeEffectivePermissions(c *commonFlags, pf *pluginFlags, surface string) (effectivePermissions, error) {
	normalized, err := normalizePermissionSurface(surface)
	if err != nil {
		return effectivePermissions{}, err
	}
	if pf == nil {
		pf = &pluginFlags{}
	}
	lc := c.lc
	if lc == nil {
		lc = &launchConfig{}
	}
	stg, err := loadSettings(c.cfgDir, c.agent)
	if err != nil {
		return effectivePermissions{}, err
	}
	rules := newToolRules()
	rules.Load(stg.ToolRules)

	var locked func(action, cat string) bool
	lockSource := ""
	switch {
	case normalized == permissionSurfaceDiscord && !lc.Relay.AllowExec:
		locked, lockSource = relayExecLocks, "relay.allow_exec=false"
	case normalized == permissionSurfaceTelegram && !lc.Telegram.AllowExec:
		locked, lockSource = telegramExecLocks, "telegram.allow_exec=false"
	}
	categories := foldAuthority(surfaceModes(normalized, pf, stg, lc), rules, locked, lockSource)

	toolOverrides := stg.Tools
	if toolOverrides == nil {
		toolOverrides = map[string]bool{}
	}
	tools := configuredToolGroups(c, pf, toolOverrides)
	report := effectivePermissions{
		Agent:           c.agent,
		Surface:         normalized,
		Categories:      categories,
		ToolRules:       rules.Snapshot(),
		ConfiguredTools: tools,
		ToolOverrides:   toolOverrides,
		Execution: surfaceExecution(c, normalized,
			containsString(tools, "os") && categories[catExec].Mode != modeDeny.String()),
		RemoteMCP: effectiveRemoteMCP{
			Servers: len(lc.MCPRemotes) + len(pf.mcpRemotes), TrustAnnotations: pf.mcpTrustAnnotations,
			AllowWrite: pf.mcpAllowWrite,
		},
		Integrations:     effectiveIntegrations(tools, lc, append(append([]string{}, lc.MCPRemotes...), pf.mcpRemotes...), c.cfgDir, c.dataDir),
		AvailablePresets: []string{"safe", "balanced", "full"},
	}
	report.Preset = matchingPermissionPreset(categories)
	return report, nil
}

func surfaceModes(surface string, pf *pluginFlags, stg *settings, lc *launchConfig) map[string]effectiveCategory {
	var (
		b                 *approvalBroker
		base, savedSource string
		saved             map[string]string
		known             []string
		flags             map[string]string
	)
	switch surface {
	case permissionSurfaceDiscord:
		b, base = newDiscordApprovalBroker(nil), "discord default"
		saved, known, savedSource = lc.Relay.Permissions, lc.Relay.KnownCategories, "relay.permissions"
	case permissionSurfaceTelegram:
		b, base = newDiscordApprovalBroker(nil), "telegram default"
		saved, known, savedSource = lc.Telegram.Permissions, lc.Telegram.KnownCategories, "telegram.permissions"
	case permissionSurfaceIMessage:
		b, base = newOffsiteApprovalBroker(nil, newApprovalBroker(nil)), "imessage deny-by-default"
		saved, known, savedSource = lc.IMessage.Permissions, lc.IMessage.KnownCategories, "imessage.permissions"
	default:
		b, base = newApprovalBroker(nil), "local default"
		saved, known, savedSource = stg.Permissions, stg.KnownCategories, "settings permissions"
		flags = launchFlagGrants(pf)
		seedFromFlags(b, pf)
	}
	b.LoadModes(saved, known)
	modes, persisted := b.Modes(), savedModes(saved)
	out := make(map[string]effectiveCategory, len(catOrder))
	for _, cat := range catOrder {
		source := base
		if flag, ok := flags[cat]; ok {
			source = "launch flag " + flag
		}
		if _, ok := persisted[cat]; ok {
			source = savedSource
		}
		out[cat] = effectiveCategory{Mode: modes[cat], Source: source}
	}
	return out
}

var openCategories = map[string]bool{catDestructive: true, catWeb: true}

func foldAuthority(modes map[string]effectiveCategory, rules *toolRules, locked func(action, cat string) bool, lockSource string) map[string]effectiveCategory {
	actions := map[string][]string{}
	for action, cat := range allActionCategories() {
		actions[cat] = append(actions[cat], action)
	}
	type outcome struct {
		effectiveCategory
		priority int
	}
	out := make(map[string]effectiveCategory, len(catOrder))
	for _, cat := range catOrder {
		var best outcome
		found, lockedSome := false, false
		consider := func(o outcome) {
			if !found || modeRank(o.Mode) > modeRank(best.Mode) ||
				(modeRank(o.Mode) == modeRank(best.Mode) && o.priority > best.priority) {
				best, found = o, true
			}
		}
		decide := func(action string, checkRules bool) {
			if locked != nil && locked(action, cat) {
				lockedSome = true
				consider(outcome{effectiveCategory{Mode: modeDeny.String(), Source: lockSource}, 2})
				return
			}
			explicit := approval.IsExplicit(action)
			if checkRules {
				if mode, pattern, ok := rules.Lookup(action); ok && (!explicit || pattern == action || mode == modeDeny.String()) {
					consider(outcome{effectiveCategory{Mode: mode, Source: "tool rule " + pattern}, 0})
					return
				}
			}
			if explicit && modes[cat].Mode == modeAllow.String() {
				consider(outcome{effectiveCategory{Mode: modeAsk.String(), Source: "asks every time"}, -1})
				return
			}
			consider(outcome{modes[cat], 1})
		}
		sort.Strings(actions[cat])
		for _, action := range actions[cat] {
			decide(action, true)
		}
		if openCategories[cat] {
			decide("", false)
		}
		result := best.effectiveCategory
		if lockedSome && result.Source != lockSource {
			result.Source += "; other actions refused by " + lockSource
		}
		out[cat] = result
	}
	return out
}

func modeRank(mode string) int {
	switch mode {
	case "allow":
		return 2
	case "ask":
		return 1
	}
	return 0
}

type authoritySurface struct {
	Surface string `json:"surface"`
	Active  bool   `json:"active"`
	Reason  string `json:"reason"`
}

func authoritySurfaces(lc *launchConfig, goos string) []authoritySurface {
	if lc == nil {
		lc = &launchConfig{}
	}
	out := []authoritySurface{{Surface: permissionSurfaceLocal, Active: true, Reason: "the TUI, dashboard and serve chat at this host"}}

	relay := authoritySurface{Surface: permissionSurfaceDiscord, Reason: "relay.enabled=false"}
	if lc.Relay.Enabled {
		relay.Active, relay.Reason = true, "relay.enabled=true"
	}
	out = append(out, relay)

	tg := authoritySurface{Surface: permissionSurfaceTelegram, Reason: "telegram.enabled=false"}
	switch {
	case lc.Telegram.Enabled && lc.Telegram.OperatorID == "":
		tg.Reason = "telegram.enabled=true, but no operator: it answers /start and drives nobody"
	case lc.Telegram.Enabled:
		tg.Active, tg.Reason = true, "telegram.enabled=true"
	}
	out = append(out, tg)

	imsg := authoritySurface{Surface: permissionSurfaceIMessage}
	switch {
	case !lc.IMessage.Enabled:
		imsg.Reason = "imessage.enabled=false"
	case goos != "darwin" && imessageBBURL(lc) == "":
		imsg.Reason = "imessage.enabled=true, but the responder needs macOS or a BlueBubbles server"
	case lc.IMessage.Passive:
		imsg.Reason = "imessage.passive=true: the responder reads texts and answers none"
	case len(lc.IMessage.AllowFrom) == 0:
		imsg.Reason = "imessage.enabled=true, but imessage.allow_from is empty, so nobody can drive it"
	default:
		imsg.Active = true
		imsg.Reason = fmt.Sprintf("imessage.enabled=true, %d allowed handle(s)", len(lc.IMessage.AllowFrom))
	}
	return append(out, imsg)
}

func normalizePermissionSurface(surface string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(surface)) {
	case "", "local", "host", "tui", "dashboard", "serve":
		return permissionSurfaceLocal, nil
	case "discord", "relay":
		return permissionSurfaceDiscord, nil
	case "telegram":
		return permissionSurfaceTelegram, nil
	case "imessage", "message":
		return permissionSurfaceIMessage, nil
	default:
		return "", fmt.Errorf("unknown permission surface %q (want local, discord, telegram, or imessage)", surface)
	}
}

func applyPermissionPreset(c *commonFlags, surface, name string, modes map[string]string) error {
	copyModes, known := cloneStringMap(modes), slices.Clone(catOrder)
	switch surface {
	case permissionSurfaceLocal:
		stg, err := loadSettings(c.cfgDir, c.agent)
		if err != nil {
			return err
		}
		stg.Permissions, stg.KnownCategories = copyModes, known
		return stg.Save(c.cfgDir, c.agent)
	case permissionSurfaceDiscord:
		c.lc.Relay.Permissions, c.lc.Relay.KnownCategories = copyModes, known
		c.lc.Relay.AllowExec = name != "safe"
	case permissionSurfaceTelegram:
		c.lc.Telegram.Permissions, c.lc.Telegram.KnownCategories = copyModes, known
		c.lc.Telegram.AllowExec = name != "safe"
	case permissionSurfaceIMessage:
		c.lc.IMessage.Permissions, c.lc.IMessage.KnownCategories = copyModes, known
	}
	return c.lc.Save(c.cfgDir)
}

func configuredToolGroups(c *commonFlags, pf *pluginFlags, toolOverrides map[string]bool) []string {
	configured := map[string]bool{"memory": true}
	for _, d := range plugins().All() {
		if d.On != nil && d.On(pf) {
			configured[d.ID] = true
		}
	}
	if len(c.lc.MCPRemotes)+len(pf.mcpRemotes) > 0 {
		configured["remote-mcp"] = true
	}
	for tool, enabled := range toolOverrides {
		if !enabled {
			continue
		}
		if id, ok := plugins().OwnerOfTool(tool); ok {
			configured[id] = true
		} else if strings.HasPrefix(tool, "memory_") {
			configured["memory"] = true
		}
	}
	groups := make([]string, 0, len(configured))
	for group := range configured {
		groups = append(groups, group)
	}
	sort.Strings(groups)
	return groups
}

func matchingPermissionPreset(categories map[string]effectiveCategory) string {
	for _, name := range []string{"safe", "balanced", "full"} {
		preset := permissionPresets[name]
		match := true
		for _, category := range catOrder {
			if categories[category].Mode != preset[category] {
				match = false
				break
			}
		}
		if match {
			return name
		}
	}
	return "custom"
}

func cloneStringMap(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func printEffectivePermissions(report effectivePermissions) {
	fmt.Printf("effective permissions — agent=%s surface=%s preset=%s\n", report.Agent, report.Surface, report.Preset)
	for _, category := range catOrder {
		p := report.Categories[category]
		fmt.Printf("  %-12s %-5s  (%s)\n", category, p.Mode, p.Source)
	}
	if len(report.ToolRules) > 0 {
		patterns := make([]string, 0, len(report.ToolRules))
		for pattern := range report.ToolRules {
			patterns = append(patterns, pattern)
		}
		sort.Strings(patterns)
		fmt.Println("  tool rules (every surface; checked before the category):")
		for _, pattern := range patterns {
			fmt.Printf("    %-40s %s\n", pattern, report.ToolRules[pattern])
		}
	}
	fmt.Printf("  tools: %s\n", strings.Join(report.ConfiguredTools, ", "))
	fmt.Printf("  execution: %s (isolated=%t, enabled=%t)\n", report.Execution.Backend, report.Execution.Isolated, report.Execution.Enabled)
	fmt.Println("    " + execProfileState(report.Execution.Profile))
	if len(report.Execution.Profile.Exceptions) > 0 {
		fmt.Println("    exceptions (exec_exceptions; delete one there to remove it):")
		for _, e := range report.Execution.Profile.Exceptions {
			fmt.Println("      " + e)
		}
	}
	fmt.Printf("  remote MCP: %d server(s), trust_annotations=%t, allow_write=%t\n",
		report.RemoteMCP.Servers, report.RemoteMCP.TrustAnnotations, report.RemoteMCP.AllowWrite)
	if len(report.Integrations) > 0 {
		fmt.Println("  integrations (where their code runs):")
		for _, in := range report.Integrations {
			fmt.Println("    " + integrationLine(in))
		}
	}
}
