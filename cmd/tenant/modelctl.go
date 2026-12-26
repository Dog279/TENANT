package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"tenant/internal/agent"
	"tenant/internal/config"
	usagestore "tenant/internal/memory/usage"
	"tenant/internal/model"
	"tenant/internal/model/backend/claudecode"
	"tenant/internal/tui"
)

type modelControl struct {
	mu                sync.Mutex
	cfgDir            string
	dataDir           string
	agentID           string
	ag                *agent.Agent
	log               *slog.Logger
	degraded          *degradedState
	reinstallEmbedder func(context.Context)
	judge             *judgeLoop
}

func (mc *modelControl) ModelList() []tui.ModelInfo {
	mc.mu.Lock()
	defer mc.mu.Unlock()
	lc, err := loadLaunchConfig(mc.cfgDir)
	if err != nil {
		return nil
	}
	return modelInfos(lc, mc.degraded)
}

func modelInfos(lc *launchConfig, degraded *degradedState) []tui.ModelInfo {
	names := make([]string, 0, len(lc.Providers))
	for name := range lc.Providers {
		names = append(names, name)
	}
	sort.Strings(names)
	deg := degraded.Degraded()
	out := make([]tui.ModelInfo, 0, len(names))
	for _, name := range names {
		p := lc.Providers[name]
		active := name == lc.Provider
		out = append(out, tui.ModelInfo{
			Name: name, Kind: p.Kind, Endpoint: safeDisplayEndpoint(p.Endpoint), Model: p.Model,
			Active:   active,
			Degraded: deg && active,
		})
	}
	return out
}

func (mc *modelControl) UseModel(name, modelOverride string) (string, string, error) {
	mc.mu.Lock()
	defer mc.mu.Unlock()
	lc, err := loadLaunchConfig(mc.cfgDir)
	if err != nil {
		return "", "", err
	}
	if lc.Providers[name] == nil {
		return "", "", fmt.Errorf("no backend named %q (see /model)", name)
	}
	if mo := strings.TrimSpace(modelOverride); mo != "" {
		lc.Providers[name].Model = mo
	}
	lc.Provider = name
	if err := lc.Save(mc.cfgDir); err != nil {
		return "", "", err
	}
	c2 := &commonFlags{cfgDir: mc.cfgDir, dataDir: mc.dataDir, agent: mc.agentID, embedDim: defaultEmbedDim}
	if err := c2.resolve(); err != nil {
		return "", "", err
	}
	gen, factories, err := genProfiles(c2)
	if err != nil {
		return "", "", err
	}
	r := mc.ag.Router()
	if r == nil {
		return "", "", fmt.Errorf("no active router")
	}
	for kind, f := range factories {
		r.RegisterBackend(kind, f)
	}
	if err := r.SetProfiles(gen); err != nil {
		return "", "", err
	}
	if err := installRouteBigRole(r, mc.cfgDir, lc, c2.planCeiling, mc.log); err != nil {
		return "", "", err
	}
	installFallbackChain(r, mc.cfgDir, lc, c2.planCeiling, mc.log)
	r.ProbeVision(context.Background(), false)
	if mc.reinstallEmbedder != nil {
		go mc.reinstallEmbedder(context.Background())
	}
	active := c2.vllmModel
	if active == "" {
		active = name
	}
	model.Switched.Log(context.Background(), "provider", name, "model", active, "backend", c2.backend,
		"endpoint", safeDisplayEndpoint(c2.vllmEndpoint))
	status := probeSwap(name, active, c2)
	if mc.degraded.Degraded() && strings.HasPrefix(status, "✓") {
		mc.degraded.clear()
		status += "  (self-improvement / cron resumed)"
	}
	return status, active, nil
}

func (mc *modelControl) Fallback() []string {
	lc, err := loadLaunchConfig(mc.cfgDir)
	if err != nil {
		return nil
	}
	return lc.Fallbacks
}

func (mc *modelControl) HealthGating() string {
	lc, err := loadLaunchConfig(mc.cfgDir)
	if err != nil {
		return "unknown (config.json unreadable)"
	}
	return describeHealthGating(lc.HealthGating.ModelConfig())
}

func (mc *modelControl) SetFallback(names []string) (string, error) {
	mc.mu.Lock()
	defer mc.mu.Unlock()
	lc, err := loadLaunchConfig(mc.cfgDir)
	if err != nil {
		return "", err
	}
	valid := make([]string, 0, len(names))
	for _, n := range names {
		n = strings.TrimSpace(n)
		if n == "" {
			continue
		}
		if lc.Providers[n] == nil {
			return "", fmt.Errorf("no provider %q (see /model)", n)
		}
		if n == lc.Provider {
			return "", fmt.Errorf("%q is the active model — a fallback must be a DIFFERENT provider", n)
		}
		valid = append(valid, n)
	}
	lc.Fallbacks = valid
	if err := lc.Save(mc.cfgDir); err != nil {
		return "", err
	}
	if r := mc.ag.Router(); r != nil {
		if err := installRouteBigRole(r, mc.cfgDir, lc, lc.PlanLoopCeiling, mc.log); err != nil {
			return "", err
		}
		installFallbackChain(r, mc.cfgDir, lc, lc.PlanLoopCeiling, mc.log)
		r.ProbeVision(context.Background(), false)
	}
	if len(valid) == 0 {
		return "model fallback cleared", nil
	}
	return "model fallback: " + lc.Provider + " → " + strings.Join(valid, " → "), nil
}

func (mc *modelControl) ReloadKeys() (string, error) {
	lc, err := loadLaunchConfig(mc.cfgDir)
	if err != nil {
		return "", err
	}
	active := strings.TrimSpace(lc.Provider)
	if active == "" {
		return "", nil
	}
	status, _, err := mc.UseModel(active, "")
	return status, err
}

func probeSwap(name, active string, c2 *commonFlags) string {
	switch c2.backend {
	case "echo":
		return fmt.Sprintf("✓ now using %q (echo, offline) — live, no restart", name)
	case "anthropic":
		return fmt.Sprintf("✓ now using %q — %s (Anthropic) — live, no restart", name, active)
	case "claudecode":
		return fmt.Sprintf("✓ now using %q — %s (Claude Code CLI) — live, no restart", name, active)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	ms, err := fetchModels(ctx, c2.vllmEndpoint, c2.genAPIKey)
	if err != nil {
		model.SwapUnready.Log(ctx, "provider", name, "model", active, "endpoint", safeDisplayEndpoint(c2.vllmEndpoint),
			"problem", "its endpoint is unreachable: "+err.Error())
		return fmt.Sprintf("⚠ switched to %q but the endpoint is UNREACHABLE at %s (%v) — start the server, then send a message to retry",
			name, c2.vllmEndpoint, err)
	}
	served := make([]string, 0, len(ms))
	for _, m := range ms {
		served = append(served, m.ID)
		if m.ID == active {
			return fmt.Sprintf("✓ now using %q — connected: %s @ %s (live, no restart)", name, active, c2.vllmEndpoint)
		}
	}
	model.SwapUnready.Log(ctx, "provider", name, "model", active, "endpoint", safeDisplayEndpoint(c2.vllmEndpoint),
		"problem", "it does not serve "+active+" (it serves: "+strings.Join(served, ", ")+")")
	return fmt.Sprintf("⚠ now using %q @ %s, but it does not serve model %q (it serves: %s) — calls may 404; fix with `/model` or set model to \"\" for auto-detect",
		name, c2.vllmEndpoint, active, strings.Join(served, ", "))
}

func (mc *modelControl) ListProviderModels(name string) ([]string, error) {
	mc.mu.Lock()
	defer mc.mu.Unlock()
	lc, err := loadLaunchConfig(mc.cfgDir)
	if err != nil {
		return nil, err
	}
	target := strings.TrimSpace(name)
	if target == "" {
		target = lc.Provider
	}
	if target == "" {
		return nil, fmt.Errorf("no active provider — switch with /model use <name> first")
	}
	pc := lc.Providers[target]
	if pc == nil {
		return nil, fmt.Errorf("no backend named %q (see /model)", target)
	}
	if pc.Kind == "claudecode" {
		return []string{"fable", "haiku", "opus", "sonnet"}, nil
	}
	endpoint := strings.TrimSpace(pc.Endpoint)
	if endpoint == "" {
		if pk, ok := providerKinds[pc.Kind]; ok {
			endpoint = pk.DefaultEndpoint
		}
	}
	if endpoint == "" {
		return nil, fmt.Errorf("provider %q has no endpoint configured", target)
	}
	apiKey := resolveSecret(mc.cfgDir, target, pc.Auth)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	ms, err := fetchModels(ctx, endpoint, apiKey)
	if err != nil {
		return nil, fmt.Errorf("list models: %w", err)
	}
	ids := make([]string, 0, len(ms))
	for _, m := range ms {
		ids = append(ids, m.ID)
	}
	sort.Strings(ids)
	return ids, nil
}

func (mc *modelControl) LoopCeiling() int {
	r := mc.ag.Router()
	if r == nil {
		return 0
	}
	if p, err := r.ForRole(model.RolePlanner); err == nil {
		return p.PlanLoopCeiling
	}
	return 0
}

func (mc *modelControl) SetLoopCeiling(n int) (string, error) {
	mc.mu.Lock()
	defer mc.mu.Unlock()
	if n < 0 {
		return "", fmt.Errorf("ceiling must be 0 (no limit) or a positive number")
	}
	r := mc.ag.Router()
	if r == nil {
		return "", fmt.Errorf("no active router")
	}
	updated := r.SetPlanLoopCeiling(n)
	lc, err := loadLaunchConfig(mc.cfgDir)
	if err == nil {
		lc.PlanLoopCeiling = n
		err = lc.Save(mc.cfgDir)
	}
	if err != nil {
		return "", errNotSaved(fmt.Sprintf("loop ceiling %d", n), err)
	}
	shown := strconv.Itoa(n)
	if n == 0 {
		shown = "no limit"
	}
	return fmt.Sprintf("loop ceiling → %s (updated %d role(s); applies next turn, incl. newly spawned sub-agents)", shown, updated), nil
}

func (mc *modelControl) RepeatGuard() int { return agent.RepeatGuard() }

func (mc *modelControl) SetRepeatGuard(n int) (string, error) {
	mc.mu.Lock()
	defer mc.mu.Unlock()
	if n == 1 || n > 200 {
		return "", fmt.Errorf("repeat guard must be between 2 and 200 (0 = default %d, off = disabled)", agent.DefaultRepeatGuard)
	}
	agent.SetRepeatGuard(n)
	lc, err := loadLaunchConfig(mc.cfgDir)
	if err == nil {
		lc.RepeatGuard = n
		err = lc.Save(mc.cfgDir)
	}
	status := fmt.Sprintf("repeat guard → %d identical rounds (applies next round, all agents)", agent.RepeatGuard())
	if agent.RepeatGuard() <= 0 {
		status = "repeat guard → off (only the loop ceiling ends a turn)"
	}
	if err != nil {
		return "", errNotSaved(status, err)
	}
	return status, nil
}

var (
	fuguReasoningLevels   = []string{"high", "xhigh"}
	claudeReasoningLevels = []string{"low", "medium", "high", "xhigh", "max"}
	vllmReasoningLevels   = []string{"none", "minimal", "low", "medium", "high", "xhigh", "max"}
)

func reasoningLevelsForKind(kind string) []string {
	switch kind {
	case "claudecode":
		return claudeReasoningLevels
	case "vllm":
		return vllmReasoningLevels
	}
	return fuguReasoningLevels
}

func effortInForce(kind, effort string) string {
	e := strings.ToLower(strings.TrimSpace(effort))
	if kind == "vllm" && !slices.Contains(vllmReasoningLevels, e) {
		return ""
	}
	return e
}

func configuredEffort(provider, kind, effort string) string {
	used := effortInForce(kind, effort)
	if e := strings.ToLower(strings.TrimSpace(effort)); e != used {
		model.EffortUnavailable.Log(context.Background(), "profile", provider, "effort", e[:min(len(e), 32)],
			"err", "not one of "+strings.Join(vllmReasoningLevels, ", ")+"; nothing is sent")
	}
	return used
}

func (mc *modelControl) ReasoningSupported() bool {
	mc.mu.Lock()
	defer mc.mu.Unlock()
	lc, err := loadLaunchConfig(mc.cfgDir)
	if err != nil || lc.Providers[lc.Provider] == nil {
		return false
	}
	return providerKinds[lc.Providers[lc.Provider].Kind].SupportsReasoning
}

func (mc *modelControl) ReasoningEffort() string {
	mc.mu.Lock()
	defer mc.mu.Unlock()
	lc, err := loadLaunchConfig(mc.cfgDir)
	if err != nil || lc.Providers[lc.Provider] == nil {
		return ""
	}
	pc := lc.Providers[lc.Provider]
	return effortInForce(pc.Kind, pc.Reasoning)
}

func (mc *modelControl) ReasoningLevels() []string {
	mc.mu.Lock()
	defer mc.mu.Unlock()
	lc, err := loadLaunchConfig(mc.cfgDir)
	if err != nil || lc.Providers[lc.Provider] == nil {
		return fuguReasoningLevels
	}
	return reasoningLevelsForKind(lc.Providers[lc.Provider].Kind)
}

func (mc *modelControl) SetReasoningEffort(effort string) (string, error) {
	mc.mu.Lock()
	defer mc.mu.Unlock()
	effort = strings.ToLower(strings.TrimSpace(effort))
	lc, err := loadLaunchConfig(mc.cfgDir)
	if err != nil {
		return "", err
	}
	pc := lc.Providers[lc.Provider]
	if pc == nil {
		return "", fmt.Errorf("no active provider (see /model)")
	}
	if !providerKinds[pc.Kind].SupportsReasoning {
		return "", fmt.Errorf("provider %q (%s) doesn't support reasoning effort — Sakana Fugu, a provider of kind vllm, and claudecode do", lc.Provider, pc.Kind)
	}
	levels := reasoningLevelsForKind(pc.Kind)
	if effort == "off" || effort == "default" || (effort == "none" && !slices.Contains(levels, "none")) {
		effort = ""
	}
	if effort == "max" && !slices.Contains(levels, "max") {
		effort = "xhigh"
	}
	if effort != "" && !slices.Contains(levels, effort) {
		return "", fmt.Errorf("unknown reasoning effort %q (one of: %s, or 'off' to clear)", effort, strings.Join(levels, ", "))
	}
	pc.Reasoning = effort
	if err := lc.Save(mc.cfgDir); err != nil {
		return "", err
	}
	if err := mc.rebuildActiveLocked(lc); err != nil {
		return "", err
	}
	if effort == "" {
		return fmt.Sprintf("reasoning effort cleared for %s (applies next turn)", lc.Provider), nil
	}
	return fmt.Sprintf("reasoning effort → %s for %s (applies next turn, incl. sub-agents)", effort, lc.Provider), nil
}

func (mc *modelControl) rebuildActiveLocked(lc *launchConfig) error {
	c2 := &commonFlags{cfgDir: mc.cfgDir, dataDir: mc.dataDir, agent: mc.agentID, embedDim: defaultEmbedDim}
	if err := c2.resolve(); err != nil {
		return err
	}
	gen, factories, err := genProfiles(c2)
	if err != nil {
		return err
	}
	r := mc.ag.Router()
	if r == nil {
		return fmt.Errorf("no active router")
	}
	for kind, f := range factories {
		r.RegisterBackend(kind, f)
	}
	if err := r.SetProfiles(gen); err != nil {
		return err
	}
	if err := installRouteBigRole(r, mc.cfgDir, lc, c2.planCeiling, mc.log); err != nil {
		return err
	}
	installFallbackChain(r, mc.cfgDir, lc, c2.planCeiling, mc.log)
	r.ProbeVision(context.Background(), false)
	return nil
}

func (mc *modelControl) Vision() string {
	mc.mu.Lock()
	defer mc.mu.Unlock()
	setting := "auto"
	if lc, err := loadLaunchConfig(mc.cfgDir); err == nil && lc.Providers[lc.Provider] != nil && lc.Providers[lc.Provider].Vision != "" {
		setting = lc.Providers[lc.Provider].Vision
	}
	r := mc.ag.Router()
	if r == nil {
		return "vision: " + setting
	}
	p, err := r.ForRole(model.RolePlanner)
	if err != nil {
		return "vision: " + setting
	}
	sees := "can't see images"
	if model.CanSee(p) {
		sees = "can see images"
	}
	if setting == "auto" && p.Backend == "vllm" {
		return fmt.Sprintf("vision: auto (probe: %s), %s %s", model.VisionOf(model.VisionKeyOf(p)), p.Model, sees)
	}
	return fmt.Sprintf("vision: %s, %s %s", setting, p.Model, sees)
}

func (mc *modelControl) SetVision(v string) (string, error) {
	v = strings.ToLower(strings.TrimSpace(v))
	switch v {
	case "auto", "":
		v = ""
	case "on", "off":
	default:
		return "", fmt.Errorf("vision must be on, off or auto")
	}
	mc.mu.Lock()
	lc, err := loadLaunchConfig(mc.cfgDir)
	if err != nil {
		mc.mu.Unlock()
		return "", err
	}
	pc := lc.Providers[lc.Provider]
	if pc == nil {
		mc.mu.Unlock()
		return "", fmt.Errorf("no active provider (see /model)")
	}
	pc.Vision = v
	if err := lc.Save(mc.cfgDir); err != nil {
		mc.mu.Unlock()
		return "", errNotSaved("vision "+firstNonEmpty(v, "auto"), err)
	}
	err = mc.rebuildActiveLocked(lc)
	mc.mu.Unlock()
	if err != nil {
		return "", err
	}
	return mc.Vision() + " (applies next turn)", nil
}

func looksLikeURL(s string) bool { return config.LooksLikeURL(s) }

func safeDisplayEndpoint(s string) string { return config.SafeDisplayEndpoint(s) }

func clipSecret(s string) string {
	s = strings.TrimSpace(s)
	if len(s) <= 8 {
		return fmt.Sprintf("%q", s)
	}
	return fmt.Sprintf("%q (%d chars; redacted — looked like a token, not a URL)", s[:6]+"…", len(s))
}

func (mc *modelControl) AddModel(name, endpoint, toolFormat string) (string, error) {
	mc.mu.Lock()
	defer mc.mu.Unlock()
	name = strings.TrimSpace(name)
	endpoint = strings.TrimRight(strings.TrimSpace(endpoint), "/")
	if name == "" {
		return "", fmt.Errorf("name and endpoint are required")
	}
	if endpoint == "" {
		if pk, ok := providerKinds[name]; ok && !pk.NeedsKey && pk.Wired && pk.DefaultEndpoint != "" {
			return mc.addKeylessCatalogProvider(name)
		}
		return "", fmt.Errorf("name and endpoint are required (only keyless catalog kinds like `claudecode` may omit the endpoint)")
	}
	if !looksLikeURL(endpoint) {
		safe := clipSecret(endpoint)
		if _, isKind := providerKinds[name]; isKind {
			return "", fmt.Errorf("endpoint %s is not a URL — did you mean `/model add-cloud %s <api-key>`? "+
				"`/model add` is for self-hosted vLLM endpoints; cloud providers use `add-cloud`",
				safe, name)
		}
		return "", fmt.Errorf("endpoint must be an http:// or https:// URL; got %s", safe)
	}
	lc, err := loadLaunchConfig(mc.cfgDir)
	if err != nil {
		return "", err
	}
	if lc.Providers == nil {
		lc.Providers = map[string]*providerConfig{}
	}
	lc.Providers[name] = &providerConfig{Kind: "vllm", Endpoint: endpoint, ToolFmt: strings.TrimSpace(toolFormat)}
	if lc.Embed == nil {
		lc.Embed = &providerConfig{Kind: "ollama", Endpoint: defaultEmbedEndpoint, Model: defaultEmbedModel, EmbedDim: defaultEmbedDim}
	}
	if err := lc.Save(mc.cfgDir); err != nil {
		return "", err
	}
	return fmt.Sprintf("added vLLM backend %q → %s — switch with `/model use %s`. "+
		"Router bind hint: set `route.big_role` to %q, then use `/route on`.", name, endpoint, name, name), nil
}

func (mc *modelControl) AddCloudModel(kindID, apiKey string) (string, error) {
	return mc.addCloudModel(kindID, apiKey, surfaceTUI)
}

func (mc *modelControl) addCloudModel(kindID, apiKey, surface string) (string, error) {
	mc.mu.Lock()
	defer mc.mu.Unlock()
	kindID = strings.TrimSpace(kindID)
	apiKey = strings.TrimSpace(apiKey)
	pk, ok := providerKinds[kindID]
	if !ok {
		return "", fmt.Errorf("unknown provider kind %q (known: %s)", kindID, strings.Join(providerOrder, ", "))
	}
	if !pk.NeedsKey {
		status, err := mc.addKeylessCatalogProvider(kindID)
		if err == nil && apiKey != "" {
			status += " (note: this provider takes no API key — the value you passed was not stored)"
		}
		return status, err
	}
	if !pk.Wired {
		return "", fmt.Errorf("%s is in the catalog but its backend is not yet implemented", pk.Label)
	}
	if apiKey == "" {
		return "", fmt.Errorf("an API key is required for %s (passed as the second arg)", pk.Label)
	}
	if pk.DefaultEndpoint == "" {
		return "", fmt.Errorf("internal: %s has no DefaultEndpoint in the catalog", pk.Label)
	}
	lc, err := loadLaunchConfig(mc.cfgDir)
	if err != nil {
		return "", err
	}
	if lc.Providers == nil {
		lc.Providers = map[string]*providerConfig{}
	}
	existing := lc.Providers[kindID]
	model := pk.DefaultModel
	if existing != nil && existing.Model != "" {
		model = existing.Model
	}
	lc.Providers[kindID] = &providerConfig{
		Kind: kindID, Endpoint: pk.DefaultEndpoint, Model: model,
		ToolFmt: pk.DefaultToolFmt,
		Auth:    authCfg{Mode: "apikey", Stored: true},
	}
	if lc.Embed == nil {
		lc.Embed = &providerConfig{Kind: "ollama", Endpoint: defaultEmbedEndpoint, Model: defaultEmbedModel, EmbedDim: defaultEmbedDim}
	}
	if err := lc.Save(mc.cfgDir); err != nil {
		return "", err
	}
	creds, _ := loadCredentials(mc.cfgDir)
	creds.Set(kindID, apiKey)
	if err := saveCredentials(mc.cfgDir, creds, surface); err != nil {
		return "", fmt.Errorf("save credentials: %w", err)
	}
	return fmt.Sprintf("added %s backend %q → %s (key stored with owner-only protection). Switch with `/model use %s`. "+
		"Router bind hint: set `route.big_role` to %q, then use `/route on`.",
		pk.Label, kindID, pk.DefaultEndpoint, kindID, kindID), nil
}

func (mc *modelControl) addKeylessCatalogProvider(kindID string) (string, error) {
	pk, ok := providerKinds[kindID]
	if !ok {
		return "", fmt.Errorf("unknown provider kind %q (known: %s)", kindID, strings.Join(providerOrder, ", "))
	}
	if pk.NeedsKey {
		return "", fmt.Errorf("%s requires an API key — use `/model add-cloud %s <api-key>`", pk.Label, kindID)
	}
	if !pk.Wired {
		return "", fmt.Errorf("%s is in the catalog but its backend is not yet implemented", pk.Label)
	}
	if pk.DefaultEndpoint == "" {
		return "", fmt.Errorf("%s does not use an API key — use `/model add %s <endpoint>` for self-hosted backends", pk.Label, kindID)
	}
	lc, err := loadLaunchConfig(mc.cfgDir)
	if err != nil {
		return "", err
	}
	if lc.Providers == nil {
		lc.Providers = map[string]*providerConfig{}
	}
	existing := lc.Providers[kindID]
	model := pk.DefaultModel
	if existing != nil && existing.Model != "" {
		model = existing.Model
	}
	lc.Providers[kindID] = &providerConfig{
		Kind: kindID, Endpoint: pk.DefaultEndpoint, Model: model,
		ToolFmt: pk.DefaultToolFmt,
	}
	if lc.Embed == nil {
		lc.Embed = &providerConfig{Kind: "ollama", Endpoint: defaultEmbedEndpoint, Model: defaultEmbedModel, EmbedDim: defaultEmbedDim}
	}
	if err := lc.Save(mc.cfgDir); err != nil {
		return "", err
	}
	note := ""
	if pk.Backend == "claudecode" {
		if bin, derr := claudecode.DiscoverBinary(pk.DefaultEndpoint); derr == nil {
			note = fmt.Sprintf(" Claude CLI: %s (billing: your subscription).", bin)
		} else {
			note = " ⚠ Claude CLI not found — install it, run `claude` → /login once, or set TENANT_CLAUDE_BIN to the binary."
		}
	}
	return fmt.Sprintf("added %s as %q (model %s, no API key).%s Switch with `/model use %s`. "+
		"Router bind hint: set the big leg to %q via /route configure.",
		pk.Label, kindID, model, note, kindID, kindID), nil
}

func (mc *modelControl) RemoveModel(name string) (string, error) {
	return mc.removeModel(name, surfaceTUI)
}

func (mc *modelControl) removeModel(name, surface string) (string, error) {
	mc.mu.Lock()
	defer mc.mu.Unlock()
	lc, err := loadLaunchConfig(mc.cfgDir)
	if err != nil {
		return "", err
	}
	if lc.Providers[name] == nil {
		return "", fmt.Errorf("no backend named %q (see /model)", name)
	}
	if lc.Provider == name {
		return "", fmt.Errorf("%q is the active model — `/model use <other>` first, then remove it", name)
	}
	delete(lc.Providers, name)
	if err := forgetProviderSecret(mc.cfgDir, name, surface); err != nil {
		return "", err
	}
	if err := lc.Save(mc.cfgDir); err != nil {
		return "", err
	}
	return fmt.Sprintf("removed backend %q", name), nil
}

func forgetProviderSecret(cfgDir, name, surface string) error {
	creds, err := loadCredentials(cfgDir)
	if err != nil {
		return fmt.Errorf("forget the %s key: %w", name, err)
	}
	if _, ok := creds.Secrets[name]; !ok {
		return nil
	}
	delete(creds.Secrets, name)
	if err := saveCredentials(cfgDir, creds, surface); err != nil {
		return fmt.Errorf("forget the %s key: %w", name, err)
	}
	return nil
}

func cmdModel(_ context.Context, args []string) error {
	if len(args) == 0 {
		args = []string{"list"}
	}
	sub, rest := args[0], args[1:]
	var name, posModel string
	if len(rest) > 0 && !strings.HasPrefix(rest[0], "-") {
		name, rest = rest[0], rest[1:]
	}
	if len(rest) > 0 && !strings.HasPrefix(rest[0], "-") {
		posModel, rest = rest[0], rest[1:]
	}
	fs := flag.NewFlagSet("model "+sub, flag.ContinueOnError)
	c := bindCommon(fs)
	var endpoint, kind, mdl, toolFmt string
	if sub == "add" {
		fs.StringVar(&endpoint, "endpoint", "", "backend base URL (no /v1 suffix)")
		fs.StringVar(&kind, "kind", "vllm", "backend kind: "+strings.Join(providerOrder, "|"))
		fs.StringVar(&mdl, "model", "", "model id (blank = auto-detect at launch)")
		fs.StringVar(&toolFmt, "tool-format", "", "qwen|gemma|llama|mistral|glm|openai")
	}
	if err := fs.Parse(rest); err != nil {
		return err
	}
	c.cfgDir = expandPath(c.cfgDir)
	if err := c.resolveDirs(); err != nil {
		return err
	}
	defer fileEvents(c)()
	lc, err := loadLaunchConfig(c.cfgDir)
	if err != nil {
		return err
	}
	if lc.Providers == nil {
		lc.Providers = map[string]*providerConfig{}
	}
	if name == "" && fs.NArg() > 0 {
		name = fs.Arg(0)
	}

	switch sub {
	case "list", "ls":
		printModelList(lc)
		return nil
	case "show":
		p := lc.Active()
		if p == nil {
			fmt.Println("no active model backend (run `tenant setup` or `tenant model add`)")
			return nil
		}
		fmt.Printf("active: %s\n  kind:     %s\n  endpoint: %s\n  model:    %s\n  tool fmt: %s\n",
			lc.Provider, p.Kind, orDash(safeDisplayEndpoint(p.Endpoint)), orDash(p.Model), orDash(p.ToolFmt))
		return nil
	case "use":
		if name == "" {
			return fmt.Errorf("usage: tenant model use <name> [<model>]   (model optional — pins a variant, e.g. `tenant model use zai glm-5.1`)")
		}
		if lc.Providers[name] == nil {
			return fmt.Errorf("no backend named %q (see `tenant model list`)", name)
		}
		if posModel != "" {
			lc.Providers[name].Model = posModel
		}
		lc.Provider = name
		if err := lc.Save(c.cfgDir); err != nil {
			return err
		}
		extra := ""
		if posModel != "" {
			extra = " (model pinned: " + posModel + ")"
		}
		fmt.Printf("primary model → %q%s (restart tenant, or use `/model use %s` in the TUI for a live swap)\n", name, extra, name)
		return nil
	case "models", "model-list", "list-models":
		target := name
		if target == "" {
			target = lc.Provider
		}
		if target == "" {
			return fmt.Errorf("no active provider — switch with `tenant model use <name>` first")
		}
		pc := lc.Providers[target]
		if pc == nil {
			return fmt.Errorf("no backend named %q (see `tenant model list`)", target)
		}
		if pc.Kind == "claudecode" {
			fmt.Printf("4 model alias(es) for %q (claude -p; full Claude model IDs also accepted):\n", target)
			for _, id := range []string{"fable", "haiku", "opus", "sonnet"} {
				fmt.Printf("  · %s\n", id)
			}
			return nil
		}
		endpoint := strings.TrimSpace(pc.Endpoint)
		if endpoint == "" {
			if pk, ok := providerKinds[pc.Kind]; ok {
				endpoint = pk.DefaultEndpoint
			}
		}
		if endpoint == "" {
			return fmt.Errorf("provider %q has no endpoint configured", target)
		}
		apiKey := resolveSecret(c.cfgDir, target, pc.Auth)
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		ms, err := fetchModels(ctx, endpoint, apiKey)
		if err != nil {
			return fmt.Errorf("list models from %s: %w", endpoint, err)
		}
		fmt.Printf("%d model(s) served by %q (%s):\n", len(ms), target, endpoint)
		ids := make([]string, 0, len(ms))
		for _, m := range ms {
			ids = append(ids, m.ID)
		}
		sort.Strings(ids)
		for _, id := range ids {
			fmt.Printf("  · %s\n", id)
		}
		if posModel != "" {
			fmt.Fprintf(os.Stderr, "\n(hint: to switch + pin a variant, use: tenant model use %s %s)\n", target, posModel)
		}
		return nil
	case "add":
		if name == "" {
			return fmt.Errorf("usage: tenant model add <name> --endpoint URL [--kind ...] [--tool-format ...]   (keyless: tenant model add claudecode)")
		}
		if kind == "vllm" && name != "vllm" {
			if nk, isKind := providerKinds[name]; isKind && !nk.NeedsKey && nk.Backend != "vllm" && nk.DefaultEndpoint != "" {
				kind = name
			}
		}
		pk, ok := providerKinds[kind]
		if !ok {
			return fmt.Errorf("unknown kind %q (one of %s)", kind, strings.Join(providerOrder, ", "))
		}
		if endpoint == "" {
			endpoint = pk.DefaultEndpoint
		}
		if endpoint == "" {
			return fmt.Errorf("--endpoint is required for kind %q", kind)
		}
		if pk.Backend == "vllm" && toolFmt == "" {
			toolFmt = selectOne("Tool format for "+name, toolFormatOpts(), firstNonEmpty(pk.DefaultToolFmt, defaultVLLMToolFmt))
		}
		pc := &providerConfig{Kind: kind, Endpoint: strings.TrimRight(endpoint, "/"), Model: mdl, ToolFmt: toolFmt}
		if c.genAPIKey != "" {
			creds, _ := loadCredentials(c.cfgDir)
			creds.Set(name, c.genAPIKey)
			if err := saveCredentials(c.cfgDir, creds, surfaceCLI); err != nil {
				return err
			}
			pc.Auth = authCfg{Mode: "apikey", Stored: true}
		}
		lc.Providers[name] = pc
		if lc.Embed == nil {
			lc.Embed = &providerConfig{Kind: "ollama", Endpoint: defaultEmbedEndpoint, Model: defaultEmbedModel, EmbedDim: defaultEmbedDim}
		}
		if err := lc.Save(c.cfgDir); err != nil {
			return err
		}
		fmt.Printf("added backend %q (kind=%s endpoint=%s) — `tenant model use %s` to make it primary; "+
			"set route.big_role to %q to use it as the prompt-router big target\n",
			name, kind, safeDisplayEndpoint(pc.Endpoint), name, name)
		return nil
	case "remove", "rm", "delete":
		if name == "" {
			return fmt.Errorf("usage: tenant model remove <name>")
		}
		if lc.Providers[name] == nil {
			return fmt.Errorf("no backend named %q", name)
		}
		if lc.Provider == name {
			return fmt.Errorf("%q is the active model — `tenant model use <other>` first, then remove it", name)
		}
		delete(lc.Providers, name)
		if err := forgetProviderSecret(c.cfgDir, name, surfaceCLI); err != nil {
			return err
		}
		if err := lc.Save(c.cfgDir); err != nil {
			return err
		}
		fmt.Printf("removed backend %q\n", name)
		return nil
	default:
		return fmt.Errorf("unknown subcommand %q (list|show|use|add|remove)", sub)
	}
}

func printModelList(lc *launchConfig) {
	infos := modelInfos(lc, nil)
	if len(infos) == 0 {
		fmt.Println("no model backends configured — `tenant model add <name> --endpoint URL` or run `tenant setup`")
		return
	}
	for _, mi := range infos {
		mark := " "
		if mi.Active {
			mark = "*"
		}
		model := mi.Model
		if model == "" {
			model = "(auto)"
		}
		fmt.Printf("%s %-16s %-10s %-22s %s\n", mark, mi.Name, mi.Kind, model, mi.Endpoint)
	}
}

func recordUsage(ctx context.Context, s *usagestore.Store, c *commonFlags, in, out int, traceID string) {
	name := c.vllmModel
	if c.backend == "echo" || name == "" {
		name = c.backend
	}
	if err := s.Record(ctx, c.agent, name, in, out, traceID); err != nil {
		model.UsageUnrecorded.Log(ctx, "model", name, "err", err)
	}
}
