package main

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"tenant/internal/model"
	"tenant/internal/route"
)

const (
	plannerBigRole model.Role = "planner-big"
	routeForceRole model.Role = "route-force"
)

var fallbackGenRoles = []model.Role{model.RolePlanner, model.RoleExecutor, model.RoleSummarizer}

func providerGenProfiles(cfgDir string, lc *launchConfig, name string, planCeiling int) ([]model.Profile, map[string]model.BackendFactory, error) {
	pc := lc.Providers[name]
	if pc == nil {
		return nil, nil, fmt.Errorf("no provider %q", name)
	}
	pk := providerKinds[pc.Kind]
	endpoint := firstNonEmpty(pc.Endpoint, pk.DefaultEndpoint)
	apiKey := resolveSecret(cfgDir, name, pc.Auth)
	mdl := strings.TrimSpace(pc.Model)
	if mdl == "" {
		mdl = pk.DefaultModel
	}
	contextLen := 0
	if m, ok := servedModelFor(pk, endpoint, apiKey, mdl); ok {
		if mdl == "" {
			mdl = m.ID
		}
		contextLen = m.MaxLen
	}
	c := &commonFlags{
		cfgDir:        cfgDir,
		backend:       pk.Backend,
		genKind:       pc.Kind,
		vllmEndpoint:  endpoint,
		vllmModel:     mdl,
		vllmToolFmt:   firstNonEmpty(pc.ToolFmt, pk.DefaultToolFmt),
		genAPIKey:     apiKey,
		contextLen:    contextLen,
		planCeiling:   planCeiling,
		vision:        pc.Vision,
		maxToolResult: pc.MaxToolResultTokens,
		lazyAbove:     pc.LazyToolsAbove,
		skillsInline:  pc.SkillsInline,
		scriptTools:   scriptToolsOn(lc, pc),
	}
	if d, err := requestTimeoutOf(pc); err != nil {
		return nil, nil, err
	} else {
		c.requestTimeout = d
	}
	if pk.SupportsReasoning {
		c.reasoning = configuredEffort(name, pc.Kind, pc.Reasoning)
	}
	gen, factories, err := genProfiles(c)
	if err != nil {
		return nil, nil, err
	}
	for i := range gen {
		gen[i].ID = name + "/" + gen[i].ID
	}
	return gen, factories, nil
}

func installRouteBigRole(r *model.Router, cfgDir string, lc *launchConfig, planCeiling int, log *slog.Logger) error {
	if r == nil {
		return fmt.Errorf("route: bind planner-big: model router is unavailable")
	}
	rc, err := resolveRouteConfig(lc)
	if err != nil {
		return err
	}
	providerName := strings.TrimSpace(rc.BigRole)
	if providerName == "" {
		return nil
	}
	gen, factories, err := providerGenProfiles(cfgDir, lc, providerName, planCeiling)
	if err != nil {
		err = fmt.Errorf("route: build planner-big provider %q: %w", providerName, err)
		if !rc.Enabled {
			route.BigRoleIdle.Log(context.Background(), "provider", providerName, "err", err)
			return nil
		}
		return err
	}
	var planner model.Profile
	for _, p := range gen {
		if p.Role == model.RolePlanner {
			planner = p
			break
		}
	}
	if planner.ID == "" {
		return fmt.Errorf("route: provider %q did not produce a planner profile", providerName)
	}
	for kind, factory := range factories {
		r.RegisterBackend(kind, factory)
	}
	if err := r.AddFallbackProfiles(planner); err != nil {
		return fmt.Errorf("route: register planner-big profile %q: %w", planner.ID, err)
	}
	if err := r.PinRole(plannerBigRole, planner.ID); err != nil {
		return fmt.Errorf("route: pin planner-big profile %q: %w", planner.ID, err)
	}
	if log != nil {
		log.Info("route: bound planner-big role", "provider", providerName, "profile", planner.ID)
	}
	return nil
}

func installFallbackChain(r *model.Router, cfgDir string, lc *launchConfig, planCeiling int, log *slog.Logger) {
	for _, role := range fallbackGenRoles {
		r.SetFallbackChain(role, nil)
	}
	r.SetFallbackChain(plannerBigRole, nil)
	health := lc.HealthGating.ModelConfig()
	r.SetHealthGating(health)
	if len(lc.Fallbacks) == 0 {
		if health.SlowThreshold > 0 {
			model.GatingIdle.Log(context.Background())
		}
		return
	}
	seen := map[string]bool{strings.TrimSpace(lc.Provider): true}
	roleChains := map[model.Role][]string{}
	for _, raw := range lc.Fallbacks {
		name := strings.TrimSpace(raw)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		if lc.Providers[name] == nil {
			model.ProviderSkipped.Log(context.Background(), "provider", name, "err", "not a configured provider")
			continue
		}
		gen, factories, err := providerGenProfiles(cfgDir, lc, name, planCeiling)
		if err != nil {
			model.ProviderSkipped.Log(context.Background(), "provider", name, "err", err)
			continue
		}
		for kind, f := range factories {
			r.RegisterBackend(kind, f)
		}
		if err := r.AddFallbackProfiles(gen...); err != nil {
			model.ProviderSkipped.Log(context.Background(), "provider", name, "err", err)
			continue
		}
		for _, p := range gen {
			roleChains[p.Role] = append(roleChains[p.Role], p.ID)
		}
		log.Info("fallback: registered provider", "name", name, "profiles", len(gen))
	}
	for role, ids := range roleChains {
		r.SetFallbackChain(role, ids)
	}
	if primary, err := r.ForRole(plannerBigRole); err == nil {
		ids := roleChains[model.RolePlanner]
		bigChain := make([]string, 0, len(ids))
		for _, id := range ids {
			if id != primary.ID {
				bigChain = append(bigChain, id)
			}
		}
		r.SetFallbackChain(plannerBigRole, bigChain)
	}
	if health.SlowThreshold > 0 {
		log.Info("fallback: health gating " + describeHealthGating(health))
	}
}

func describeHealthGating(cfg model.HealthConfig) string {
	if cfg.SlowThreshold <= 0 {
		return "off"
	}
	cfg = cfg.Normalized()
	return fmt.Sprintf("on: a model whose average call takes over %s (after %d calls) is skipped for %s",
		cfg.SlowThreshold, cfg.MinSamples, cfg.Cooldown)
}

func fallbackLabelToProvider(label, activeName string) string {
	if i := strings.IndexByte(label, '/'); i >= 0 {
		return label[:i]
	}
	return activeName
}
