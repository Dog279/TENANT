package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"tenant/internal/agent"
	"tenant/internal/memory/episodic"
	"tenant/internal/model"
	"tenant/internal/route"
	"tenant/internal/runtrace"
)

type routeRuntime struct {
	mu                 sync.RWMutex
	cfg                resolvedRouteConfig
	cfgMu              sync.Mutex
	pendingSuggestions map[string]string
	engine             *route.Engine
	cfgDir             string
	dataDir            string
	router             *model.Router
	log                *slog.Logger
	plannerCloudNotice bool
	configuredSmall    route.Target
	configuredBig      route.Target
	classifier         *swappableClassifier
	feed               atomic.Pointer[func(agent.Event)]
}

type swappableClassifier struct {
	p atomic.Pointer[route.Supra]
}

func (s *swappableClassifier) store(cfg resolvedRouteConfig) {
	budget := time.Duration(cfg.TimeoutMS) * time.Millisecond
	sup := route.NewSupra(cfg.Endpoint, cfg.Model, budget)
	s.p.Store(sup)
	agent.SetActiveRouteBudget(budget)
	if cfg.Endpoint != "" {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
			defer cancel()
			if err := sup.Warm(ctx); err != nil && cfg.Enabled {
				route.WarmFailed.Log(ctx, "endpoint", safeDisplayEndpoint(cfg.Endpoint), "model", cfg.Model, "err", err)
			}
		}()
	}
}

func (s *swappableClassifier) Classify(ctx context.Context, query string) (route.Signal, error) {
	return s.p.Load().Classify(ctx, query)
}

func (s *swappableClassifier) warm(ctx context.Context) error {
	sup := s.p.Load()
	if sup == nil {
		return nil
	}
	return sup.Warm(ctx)
}

func (r *routeRuntime) refreshClassifier(prev, cur resolvedRouteConfig) {
	if r.classifier == nil {
		return
	}
	if prev.Endpoint == cur.Endpoint && prev.Model == cur.Model && prev.TimeoutMS == cur.TimeoutMS {
		return
	}
	r.classifier.store(cur)
	if r.log != nil {
		r.log.Info("route: classifier rebuilt", "endpoint", safeDisplayEndpoint(cur.Endpoint), "model", cur.Model)
	}
}

func newRouteRuntime(lc *launchConfig, cfgDir, dataDir string, router *model.Router, log *slog.Logger) (*routeRuntime, error) {
	cfg, err := resolveRouteConfig(lc)
	if err != nil {
		return nil, err
	}
	if log == nil {
		log = slog.Default()
	}
	classifier := &swappableClassifier{}
	classifier.store(cfg)
	rt := &routeRuntime{
		cfg: cfg, cfgDir: cfgDir, dataDir: dataDir, router: router, log: log,
		classifier: classifier,
		engine:     route.NewEngine(classifier, dataDir, 0), pendingSuggestions: make(map[string]string),
	}
	if lc != nil {
		rt.configuredSmall, rt.configuredBig = configuredRouteTargets(lc, cfg)
		if pc := lc.Active(); pc != nil {
			pk, known := providerKinds[pc.Kind]
			rt.plannerCloudNotice = !known || !pk.Local
		}
	}
	rt.engine.SetRetention(cfg.LogRetentionDays)
	if router != nil {
		if _, dropped, err := rt.engine.Prune(); err != nil {
			route.PruneFailed.Log(context.Background(), "err", err)
		} else if dropped > 0 {
			log.Info("route: retention pruned decision log", "dropped", dropped, "retention_days", cfg.LogRetentionDays)
		}
	}
	return rt, nil
}

func (r *routeRuntime) warnRuleCapabilities() {
	if r == nil || len(r.cfg.Rules) == 0 {
		return
	}
	for i, rule := range r.cfg.Rules {
		if r.router == nil {
			break
		}
		ctx := context.Background()
		p, err := r.router.ForRole(rule.Role)
		if err != nil {
			route.RuleWeak.Log(ctx, "rule", i, "role", string(rule.Role),
				"problem", "no bound profile, so it degrades to the tier decision ("+err.Error()+")")
			continue
		}
		if rule.When.Code != nil && *rule.When.Code && !capabilityAtLeastMedium(p.Capabilities, "code_quality") {
			route.RuleWeak.Log(ctx, "rule", i, "role", string(rule.Role), "profile", p.ID,
				"problem", "it sends code turns to "+p.ID+", whose code_quality is low")
		}
		if rule.When.Math != nil && *rule.When.Math && !capabilityAtLeastMedium(p.Capabilities, "math_quality") {
			route.RuleWeak.Log(ctx, "rule", i, "role", string(rule.Role), "profile", p.ID,
				"problem", "it sends math turns to "+p.ID+", whose math_quality is low")
		}
	}
}

func capabilityAtLeastMedium(caps map[string]any, key string) bool {
	v, ok := caps[key]
	if !ok {
		return true
	}
	switch x := v.(type) {
	case string:
		return !strings.EqualFold(x, "low")
	case bool:
		return x
	default:
		return true
	}
}

func configuredRouteTargets(lc *launchConfig, cfg resolvedRouteConfig) (route.Target, route.Target) {
	small := route.Target{Tier: route.TierSmall, Role: model.RolePlanner}
	big := route.Target{Tier: route.TierBig, Role: plannerBigRole}
	fill := func(target *route.Target, providerName string, namespaced bool) {
		if lc == nil || strings.TrimSpace(providerName) == "" {
			return
		}
		pc := lc.Providers[providerName]
		if pc == nil {
			return
		}
		if ids := generationProfileIDs(pc); len(ids) > 0 {
			target.ProfileID = ids[0]
			if namespaced {
				target.ProfileID = providerName + "/" + target.ProfileID
			}
		}
		kind, known := providerKinds[pc.Kind]
		target.Local = known && kind.Local
	}
	fill(&small, strings.TrimSpace(lc.Provider), false)
	fill(&big, strings.TrimSpace(cfg.BigRole), true)
	return small, big
}

func (r *routeRuntime) Hook() agent.RouteHook {
	if r == nil {
		return nil
	}
	return func(ctx context.Context, req agent.RouteRequest) agent.RouteObservation {
		cfg, mode := r.effective(req)
		if !cfg.Enabled || r.engine == nil {
			return agent.RouteObservation{}
		}
		assistedAcceptance := cfg.Assist && mode == route.ModeShadow && req.Active &&
			req.Surface.Interactive() && req.Override == agent.RouteOverrideBig
		if assistedAcceptance {
			r.confirmPendingSuggestion(req.AgentID, req.SessionID)
		} else if cfg.Assist && mode == route.ModeShadow {
			r.clearPendingSuggestion(req.AgentID, req.SessionID)
		}
		if mode == route.ModeActive && !req.Active {
			mode = route.ModeShadow
		}
		willRun := tierForRole(req.PlannerRole)
		if willRun == "" {
			willRun = route.TierSmall
		}
		small, big, force := r.targets(cfg, req.PlannerRole)
		input := route.PolicyInput{
			Small: small, Big: big, Force: force,
			Override: route.Override(req.Override), NeverCloud: cfg.NeverCloud,
			MinComplexityForBig: cfg.MinComplexityForBig, StickySession: cfg.StickySession,
			PriorTier: tierForRole(req.PreviousRole), StickyTier: tierForRole(req.StickyRole),
			RunningContextTokens: req.ContextTokens, RunningContextKnown: req.ContextKnown,
		}
		d, decideErr := r.engine.DecideWithPolicy(ctx, route.PolicyDecisionRequest{
			AgentID: req.AgentID, SessionID: req.SessionID, Prompt: req.UserQuery,
			Mode: mode, Surface: string(req.Surface),
			Assist: cfg.Assist && !assistedAcceptance, WillRun: willRun, Input: input,
			RefreshInput: func(in *route.PolicyInput) {
				small, big, force := r.targets(cfg, req.PlannerRole)
				in.Small = small
				in.Big = big
				in.Force = force
			},
			AnnotateDecision: func(d *route.Decision) {
				if len(cfg.Rules) > 0 && d.ClassifierAttempted && d.PolicyReason == string(route.ReasonClassifierLabel) {
					if rule, ok := cfg.Rules.Match(d.Signal()); ok {
						d.RuleRole = string(rule.Role)
					}
				}
				effortRole := model.Role(d.SelectedRole)
				if d.RuleRole != "" {
					effortRole = model.Role(d.RuleRole)
				}
				if p, err := r.roleProfile(effortRole); err == nil {
					kind := providerKinds[p.ProviderKind]
					d.EffortHint = route.EffortHintFor(d.Signal(), routeRaisesEffort(kind), p.ReasoningEffort)
				}
			},
		})
		obs := agent.RouteObservation{
			Text: d.Summary(), Tags: d.Tags(), StickySession: cfg.StickySession,
		}
		applyDecision := mode == route.ModeActive || assistedAcceptance
		if decideErr == nil && applyDecision && d.SelectedRole != "" {
			role := model.Role(d.SelectedRole)
			allowed, primary, constraintErr := r.profileConstraints(role, cfg, d)
			if constraintErr != nil {
				route.RoleUnavailable.Log(ctx, "decision_id", d.ID, "role", role, "fallback", "the planner", "err", constraintErr)
			} else {
				obs.Role = role
				obs.Applied = true
				obs.ConstrainProfiles = true
				obs.AllowedProfiles = allowed
				obs.ExpectedProfileID = primary.ID
				obs.ExpectedProviderKind = primary.ProviderKind
			}
		}
		if obs.Applied && d.RuleRole != "" && d.RuleRole != string(obs.Role) {
			ruleRole := model.Role(d.RuleRole)
			if allowed, primary, ruleErr := r.ruleConstraints(ruleRole, cfg, d); ruleErr != nil {
				route.RoleUnavailable.Log(ctx, "decision_id", d.ID, "role", ruleRole, "fallback", "the tier decision", "err", ruleErr)
			} else {
				obs.Role = ruleRole
				obs.AllowedProfiles = allowed
				obs.ExpectedProfileID = primary.ID
				obs.ExpectedProviderKind = primary.ProviderKind
				obs.Tags = append(obs.Tags, "route:rule="+d.RuleRole)
			}
		}
		if obs.Applied && d.EffortHint != "" {
			if p, err := r.roleProfile(obs.Role); err == nil {
				kind := providerKinds[p.ProviderKind]
				if hint := route.EffortHintFor(d.Signal(), routeRaisesEffort(kind), p.ReasoningEffort); hint != "" {
					obs.EffortHint = hint
					obs.Tags = append(obs.Tags, "route:effort="+hint)
				}
			}
		}
		if obs.Applied {
			obs.Tags = append(obs.Tags, route.TagApplied)
		}
		if d.AssistedSuggestion && d.SelectedTier == route.TierBig && req.Surface.Interactive() {
			r.rememberSuggestion(req.AgentID, req.SessionID, d.ID)
			obs.Text = "router would send this big — prefix the next prompt with !big to accept"
		}
		if d.PrivacyPierced {
			route.ForceUsed.Log(ctx, "decision_id", d.ID, "agent", req.AgentID, "profile", d.SelectedProfileID, "role", d.SelectedRole)
		}
		return obs
	}
}

func routeRaisesEffort(kind providerKind) bool {
	return kind.SupportsReasoning && !kind.Local
}

func (r *routeRuntime) rememberSuggestion(agentID, sessionID, decisionID string) {
	if r == nil || decisionID == "" {
		return
	}
	r.mu.Lock()
	if r.pendingSuggestions == nil {
		r.pendingSuggestions = make(map[string]string)
	}
	r.pendingSuggestions[agentID+"\x00"+sessionID] = decisionID
	r.mu.Unlock()
}

func (r *routeRuntime) confirmPendingSuggestion(agentID, sessionID string) {
	if r == nil || r.engine == nil {
		return
	}
	key := agentID + "\x00" + sessionID
	r.mu.Lock()
	id := r.pendingSuggestions[key]
	delete(r.pendingSuggestions, key)
	r.mu.Unlock()
	if id != "" {
		go func() {
			if err := r.engine.Confirm(id); err != nil {
				route.ConfirmFailed.Log(context.Background(), "decision_id", id, "err", err)
			}
		}()
	}
}

func (r *routeRuntime) clearPendingSuggestion(agentID, sessionID string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	delete(r.pendingSuggestions, agentID+"\x00"+sessionID)
	r.mu.Unlock()
}

func (r *routeRuntime) roleProfile(role model.Role) (model.Profile, error) {
	if r == nil || r.router == nil {
		return model.Profile{}, fmt.Errorf("model router unavailable")
	}
	return r.router.ForRole(role)
}

func (r *routeRuntime) ruleConstraints(role model.Role, cfg resolvedRouteConfig, d route.Decision) (map[string]string, model.Profile, error) {
	if r == nil || r.router == nil {
		return nil, model.Profile{}, fmt.Errorf("model router unavailable")
	}
	profiles, err := r.router.ProfilesForRole(role)
	if err != nil {
		return nil, model.Profile{}, err
	}
	if len(profiles) == 0 {
		return nil, model.Profile{}, fmt.Errorf("role %q has no profiles", role)
	}
	primary := profiles[0]
	restrictLocal := cfg.NeverCloud && !d.PrivacyPierced
	allowed := make(map[string]string, len(profiles))
	for _, p := range profiles {
		if !restrictLocal || routeProfileLocal(p) {
			allowed[p.ID] = p.ProviderKind
		}
	}
	if _, ok := allowed[primary.ID]; !ok {
		return nil, model.Profile{}, fmt.Errorf("profile %q is not allowed by never_cloud", primary.ID)
	}
	return allowed, primary, nil
}

func (r *routeRuntime) profileConstraints(role model.Role, cfg resolvedRouteConfig, d route.Decision) (map[string]string, model.Profile, error) {
	if r == nil || r.router == nil {
		return nil, model.Profile{}, fmt.Errorf("model router unavailable")
	}
	profiles, err := r.router.ProfilesForRole(role)
	if err != nil {
		return nil, model.Profile{}, err
	}
	if len(profiles) == 0 {
		return nil, model.Profile{}, fmt.Errorf("role %q has no profiles", role)
	}
	primary := profiles[0]
	if role != routeForceRole && d.SelectedProfileID != "" && primary.ID != d.SelectedProfileID {
		return nil, model.Profile{}, fmt.Errorf("profile changed from %q to %q", d.SelectedProfileID, primary.ID)
	}
	restrictLocal := cfg.NeverCloud && !d.PrivacyPierced
	allowed := make(map[string]string, len(profiles))
	for _, p := range profiles {
		if !restrictLocal || routeProfileLocal(p) {
			allowed[p.ID] = p.ProviderKind
		}
	}
	if _, ok := allowed[primary.ID]; !ok {
		return nil, model.Profile{}, fmt.Errorf("profile %q is not allowed by never_cloud", primary.ID)
	}
	return allowed, primary, nil
}

func (r *routeRuntime) SpawnRole(ctx context.Context, task string) (model.Role, bool) {
	if r == nil || r.engine == nil {
		return "", false
	}
	r.mu.RLock()
	cfg := r.cfg
	r.mu.RUnlock()
	if !cfg.Enabled || len(cfg.Rules) == 0 {
		return "", false
	}
	if cfg.Mode != route.ModeActive && cfg.Mode != route.ModeEverywhere {
		return "", false
	}
	cfg.NeverCloud = true
	small, big, force := r.targets(cfg, model.RolePlanner)
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Duration(cfg.TimeoutMS)*time.Millisecond)
	defer cancel()
	d, err := r.engine.DecideWithPolicy(ctx, route.PolicyDecisionRequest{
		AgentID: "team-spawn", Prompt: task,
		Mode: route.ModeShadow, Surface: "spawn",
		Input: route.PolicyInput{
			Small: small, Big: big, Force: force,
			NeverCloud:          cfg.NeverCloud,
			MinComplexityForBig: cfg.MinComplexityForBig,
		},
	})
	if feed := r.feed.Load(); feed != nil {
		(*feed)(agent.Event{Kind: agent.EventRoute, TraceID: runtrace.IDFromContext(ctx), Text: "spawn · " + d.Summary()})
	}
	if err != nil || d.Status != route.StatusOK || !d.ClassifierAttempted || d.Label == "" {
		return "", false
	}
	rule, ok := cfg.Rules.Match(d.Signal())
	if !ok {
		return "", false
	}
	if _, _, cerr := r.ruleConstraints(rule.Role, cfg, d); cerr != nil {
		return "", false
	}
	return rule.Role, true
}

func (r *routeRuntime) Active(req agent.RouteRequest) bool {
	if r == nil {
		return false
	}
	cfg, mode := r.effective(req)
	if !cfg.Enabled {
		return false
	}
	if mode == route.ModeActive {
		return true
	}
	return cfg.Assist && mode == route.ModeShadow && req.Surface.Interactive() && req.Override == agent.RouteOverrideBig
}

func (r *routeRuntime) Sticky(req agent.RouteRequest) bool {
	if r == nil {
		return false
	}
	cfg, mode := r.effective(req)
	active := mode == route.ModeActive ||
		(cfg.Assist && mode == route.ModeShadow && req.Surface.Interactive() && req.Override == agent.RouteOverrideBig)
	return cfg.Enabled && active && cfg.StickySession
}

func (r *routeRuntime) effective(req agent.RouteRequest) (resolvedRouteConfig, string) {
	r.mu.RLock()
	cfg := r.cfg
	r.mu.RUnlock()
	mode := cfg.Mode
	if mode == route.ModeEverywhere {
		mode = route.ModeActive
	}
	explicitMode := false
	if override, ok := cfg.Agents[req.AgentID]; ok {
		if override.Mode != "" {
			mode = override.Mode
			explicitMode = true
		}
		if override.NeverCloud != nil {
			cfg.NeverCloud = *override.NeverCloud
		}
	}
	if !req.Surface.Interactive() && cfg.Mode != route.ModeEverywhere && !explicitMode {
		mode = route.ModeShadow
	}
	if req.Surface == agent.RouteSurfaceRelay {
		if override, ok := cfg.Agents[req.AgentID]; !ok || override.NeverCloud == nil {
			cfg.NeverCloud = true
		}
	}
	return cfg, mode
}

func (r *routeRuntime) targets(cfg resolvedRouteConfig, plannerRole model.Role) (route.Target, route.Target, *route.Target) {
	if plannerRole == "" {
		plannerRole = model.RolePlanner
	}
	small := r.configuredSmall
	big := r.configuredBig
	small.Tier, small.Role = route.TierSmall, plannerRole
	big.Tier, big.Role = route.TierBig, plannerBigRole
	if r.router != nil {
		if p, err := r.router.ForRole(plannerRole); err == nil {
			small.ProfileID = p.ID
			small.Local = routeProfileLocal(p)
			small.OperationalBudget = p.OperationalBudget()
		}
		if p, err := r.router.ForRole(plannerBigRole); err == nil {
			big.ProfileID = p.ID
			big.Local = routeProfileLocal(p)
			big.OperationalBudget = p.OperationalBudget()
		}
	}
	if cfg.ForceProfile == "" || r.router == nil {
		return small, big, nil
	}
	p, err := r.router.ForRole(routeForceRole)
	if err != nil {
		return small, big, nil
	}
	force := route.Target{
		Tier: route.TierBig, Role: routeForceRole, ProfileID: cfg.ForceProfile,
		Local: routeProfileLocal(p), OperationalBudget: p.OperationalBudget(),
	}
	return small, big, &force
}

func routeProfileLocal(p model.Profile) bool {
	if p.ProviderKind == "echo" {
		return true
	}
	kind, known := providerKinds[p.ProviderKind]
	return known && kind.Local
}

func tierForRole(role model.Role) route.Tier {
	switch role {
	case plannerBigRole, routeForceRole:
		return route.TierBig
	case "":
		return ""
	default:
		return route.TierSmall
	}
}

func (r *routeRuntime) bindForce(profileID string) error {
	if r == nil || r.router == nil {
		return fmt.Errorf("model router unavailable")
	}
	p, ok := r.router.ProfileByID(strings.TrimSpace(profileID))
	if !ok {
		return fmt.Errorf("unknown profile %q", profileID)
	}
	if p.Role == model.RoleEmbedder || p.Role == model.RoleJudge {
		return fmt.Errorf("profile %q is not a generation profile", profileID)
	}
	p.ID = "route-force-binding"
	if err := r.router.AddFallbackProfiles(p); err != nil {
		return fmt.Errorf("register forced profile: %w", err)
	}
	if err := r.router.PinRole(routeForceRole, p.ID); err != nil {
		return fmt.Errorf("pin forced profile: %w", err)
	}
	route.ForceArmed.Log(context.Background(), "profile", profileID, "binding", p.ID)
	return nil
}

func (r *routeRuntime) ensureForceProfile(lc *launchConfig, profileID string) error {
	if r == nil || r.router == nil {
		return fmt.Errorf("model router unavailable")
	}
	if _, ok := r.router.ProfileByID(profileID); ok {
		return nil
	}
	providerName, _, ok := strings.Cut(profileID, "/")
	if !ok || providerName == "" || lc == nil || lc.Providers[providerName] == nil {
		return fmt.Errorf("unknown profile %q", profileID)
	}
	profiles, factories, err := providerGenProfiles(r.cfgDir, lc, providerName, lc.PlanLoopCeiling)
	if err != nil {
		return fmt.Errorf("build forced provider %q: %w", providerName, err)
	}
	var selected model.Profile
	for _, p := range profiles {
		if p.ID == profileID {
			selected = p
			break
		}
	}
	if selected.ID == "" {
		return fmt.Errorf("provider %q has no generation profile %q", providerName, profileID)
	}
	for kind, factory := range factories {
		r.router.RegisterBackend(kind, factory)
	}
	if err := r.router.AddFallbackProfiles(selected); err != nil {
		return fmt.Errorf("register forced profile %q: %w", profileID, err)
	}
	return nil
}

func (r *routeRuntime) BindConfiguredForce() error {
	if r == nil {
		return nil
	}
	r.warnRuleCapabilities()
	r.mu.RLock()
	profileID := r.cfg.ForceProfile
	r.mu.RUnlock()
	if profileID == "" {
		return nil
	}
	lc, err := loadLaunchConfig(r.cfgDir)
	if err != nil {
		return err
	}
	canonical, canonicalErr := canonicalConfiguredRouteProfileID(lc, profileID)
	if canonicalErr != nil {
		if _, ok := r.router.ProfileByID(profileID); !ok {
			return canonicalErr
		}
		canonical = profileID
	}
	if err := r.ensureForceProfile(lc, canonical); err != nil {
		return err
	}
	if err := r.bindForce(canonical); err != nil {
		return err
	}
	if canonical != profileID {
		lc.Route.ForceProfile = canonical
		if err := lc.Save(r.cfgDir); err != nil {
			return fmt.Errorf("persist stable forced profile: %w", err)
		}
		cfg, err := resolveRouteConfig(lc)
		if err != nil {
			return err
		}
		r.mu.Lock()
		r.cfg = cfg
		r.mu.Unlock()
	}
	return nil
}

func (r *routeRuntime) Status(ctx context.Context) string {
	if r == nil {
		return "Prompt router\n  enabled: false\n  mode: shadow\n  classifier: unavailable"
	}
	r.mu.RLock()
	cfg := r.cfg
	r.mu.RUnlock()
	var b strings.Builder
	b.WriteString("Prompt router\n")
	fmt.Fprintf(&b, "  enabled: %t\n", cfg.Enabled)
	displayMode := cfg.Mode
	modeNote := "shadow; telemetry only"
	if !cfg.Enabled {
		displayMode = route.ModeOff
		modeNote = "disabled; turns use the planner"
	} else if cfg.Assist {
		modeNote = "assisted; suggestions only until !big acceptance"
	} else if cfg.Mode == route.ModeActive {
		modeNote = "active-interactive; relays and cron remain shadow"
	} else if cfg.Mode == route.ModeEverywhere {
		modeNote = "active everywhere, including relays and cron"
	}
	fmt.Fprintf(&b, "  mode: %s (%s)\n", displayMode, modeNote)
	fmt.Fprintf(&b, "  assist: %t\n", cfg.Assist)
	fmt.Fprintf(&b, "  policy: never_cloud=%t min_complexity_for_big=%d sticky_session=%t\n",
		cfg.NeverCloud, cfg.MinComplexityForBig, cfg.StickySession)
	if len(cfg.Rules) > 0 {
		fmt.Fprintf(&b, "  rules: %d N-way rule(s), first match wins, no match = 2-way\n", len(cfg.Rules))
	}
	fmt.Fprintf(&b, "  log retention: %s\n", retentionDisplay(cfg.LogRetentionDays))
	if len(cfg.Agents) > 0 {
		ids := make([]string, 0, len(cfg.Agents))
		for id := range cfg.Agents {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for _, id := range ids {
			override := cfg.Agents[id]
			mode := override.Mode
			if mode == "" {
				mode = cfg.Mode
			}
			neverCloud := cfg.NeverCloud
			privacyNote := ""
			if override.NeverCloud != nil {
				neverCloud = *override.NeverCloud
				if !neverCloud {
					privacyNote = " PRIVACY OPT-IN"
				}
			}
			fmt.Fprintf(&b, "  agent %s: mode=%s never_cloud=%t%s\n", id, mode, neverCloud, privacyNote)
		}
	}
	small, big, force := r.targets(cfg, model.RolePlanner)
	fmt.Fprintf(&b, "  small: %s (role %s, local=%t)\n", routeDash(small.ProfileID), small.Role, small.Local)
	fmt.Fprintf(&b, "  big: %s (role %s, local=%t)\n", routeDash(big.ProfileID), big.Role, big.Local)
	if cfg.ForceProfile != "" {
		binding := "resolved at runtime"
		if force != nil {
			binding = string(force.Role)
		}
		fmt.Fprintf(&b, "  FORCE: %s (%s; privacy override; audit-logged)\n", cfg.ForceProfile, binding)
	}
	cloudNotice := r.plannerCloudNotice
	if small.ProfileID != "" {
		cloudNotice = !small.Local
	}
	if cloudNotice {
		b.WriteString("  NOTICE: the default planner is cloud-backed; never_cloud cannot undo the operator's baseline /model selection\n")
	}
	if r.engine != nil {
		fmt.Fprintf(&b, "  breaker: %s\n", r.engine.BreakerState())
	}
	if !cfg.Enabled || r.engine == nil {
		b.WriteString("  classifier: not probed (disabled)")
		return b.String()
	}
	fmt.Fprintf(&b, "  provider: %s @ %s\n", cfg.Model, safeDisplayEndpoint(cfg.Endpoint))
	sig, err := r.engine.Probe(ctx)
	if err != nil && r.classifier != nil {
		warmCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		if werr := r.classifier.warm(warmCtx); werr == nil {
			sig, err = r.engine.Probe(ctx)
		}
		cancel()
	}
	if err != nil {
		fmt.Fprintf(&b, "  classifier: unhealthy (%s)", err)
		return b.String()
	}
	fmt.Fprintf(&b, "  classifier: healthy (parseable; %s, complexity %d, %dms)",
		sig.Label, sig.Complexity, sig.Latency.Milliseconds())
	return b.String()
}

func (r *routeRuntime) Stats() string {
	if r == nil || r.engine == nil {
		return "Route stats\n  decisions: 0\nGraduation gate: FAIL\n  [FAIL] data: missing (router unavailable)"
	}
	s := r.engine.StatsWithOutcomes(r.turnOutcomes())
	var b strings.Builder
	fmt.Fprintf(&b, "Route stats\n  decisions: %d\n  big rate: %.1f%%\n  shadow disagreement: %.1f%%\n  parse failure: %.1f%%\n  classify latency p50/p95: %s / %s\n  breaker trips: %d",
		s.TotalDecisions, 100*s.BigRate, 100*s.ShadowDisagreementRate,
		100*s.ParseFailureRate, s.P50ClassifyLatency, s.P95ClassifyLatency, s.BreakerTrips)
	verdict := "FAIL"
	if s.Graduation.Pass {
		verdict = "PASS"
	}
	fmt.Fprintf(&b, "\nGraduation gate: %s", verdict)
	for _, criterion := range s.Graduation.Criteria {
		mark := "FAIL"
		if criterion.Pass {
			mark = "PASS"
		}
		fmt.Fprintf(&b, "\n  [%s] %s: %s (threshold %s)", mark, criterion.Name, criterion.Actual, criterion.Threshold)
		if criterion.Detail != "" {
			fmt.Fprintf(&b, " — %s", criterion.Detail)
		}
	}
	return b.String()
}

func (r *routeRuntime) turnOutcomes() []route.TurnOutcome {
	if r == nil || r.dataDir == "" {
		return nil
	}
	path := filepath.Join(r.dataDir, "episodes.db")
	if _, err := os.Stat(path); err != nil {
		return nil
	}
	store, err := episodic.Open(path)
	if err != nil {
		return nil
	}
	defer store.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	episodes, err := store.List(ctx, episodic.ListFilter{})
	if err != nil {
		return nil
	}
	out := make([]route.TurnOutcome, 0, len(episodes))
	for _, episode := range episodes {
		if joined, ok := route.TurnOutcomeFromTags(episode.Tags, episode.Outcome); ok {
			out = append(out, joined)
		}
	}
	return out
}

func (r *routeRuntime) SetMode(mode string) (string, error) {
	if r == nil || r.cfgDir == "" {
		return "", fmt.Errorf("config persistence unavailable")
	}
	r.cfgMu.Lock()
	defer r.cfgMu.Unlock()
	lc, err := loadLaunchConfig(r.cfgDir)
	if err != nil {
		return "", err
	}
	if lc.Route == nil {
		lc.Route = &routeConfig{}
	}
	normalized := strings.ToLower(strings.TrimSpace(mode))
	switch normalized {
	case "on":
		lc.Route.Enabled = true
		lc.Route.Mode = route.ModeActive
		lc.Route.Assist = false
		lc.Route.ForceProfile = ""
	case "off":
		lc.Route.Enabled = false
		lc.Route.Assist = false
		lc.Route.ForceProfile = ""
	case "shadow":
		lc.Route.Enabled = true
		lc.Route.Mode = route.ModeShadow
		lc.Route.Assist = false
		lc.Route.ForceProfile = ""
	case "assisted":
		lc.Route.Enabled = true
		lc.Route.Mode = route.ModeShadow
		lc.Route.Assist = true
		lc.Route.ForceProfile = ""
	case "everywhere":
		if r.engine == nil || !r.engine.StatsWithOutcomes(r.turnOutcomes()).Graduation.Pass {
			return "", fmt.Errorf("graduation gate FAIL; run /route stats and satisfy every criterion before enabling active-everywhere")
		}
		lc.Route.Enabled = true
		lc.Route.Mode = route.ModeEverywhere
		lc.Route.Assist = false
		lc.Route.ForceProfile = ""
	default:
		return "", fmt.Errorf("unknown mode %q", mode)
	}
	cfg, err := resolveRouteConfig(lc)
	if err != nil {
		return "", err
	}
	if cfg.Enabled && r.router != nil {
		if err := installRouteBigRole(r.router, r.cfgDir, lc, lc.PlanLoopCeiling, r.log); err != nil {
			return "", fmt.Errorf("route: install planner-big binding: %w", err)
		}
		installFallbackChain(r.router, r.cfgDir, lc, lc.PlanLoopCeiling, r.log)
	}
	if err := lc.Save(r.cfgDir); err != nil {
		return "", err
	}
	r.mu.Lock()
	prev := r.cfg
	r.cfg = cfg
	r.mu.Unlock()
	r.refreshClassifier(prev, cfg)
	if !cfg.Enabled {
		return "prompt routing off (persisted; next turns use the planner)", nil
	}
	if cfg.Mode == route.ModeShadow {
		if cfg.Assist {
			return "prompt routing assisted (persisted; suggestions only; prefix the next prompt with !big to accept)", nil
		}
		return "prompt routing shadow (persisted; model selection unchanged)", nil
	}
	if cfg.Mode == route.ModeEverywhere {
		return "prompt routing active everywhere (persisted; TUI, dashboard, relays, and cron)", nil
	}
	return "prompt routing active for TUI/dashboard (persisted; relays/cron remain shadow)", nil
}

func (r *routeRuntime) Force(profileID string) (string, error) {
	profileID = strings.TrimSpace(profileID)
	if profileID == "" {
		return "", fmt.Errorf("profile id is required")
	}
	r.cfgMu.Lock()
	defer r.cfgMu.Unlock()
	lc, err := loadLaunchConfig(r.cfgDir)
	if err != nil {
		return "", err
	}
	if lc.Route == nil {
		lc.Route = &routeConfig{}
	}
	canonical, err := canonicalConfiguredRouteProfileID(lc, profileID)
	if err != nil {
		if _, ok := r.router.ProfileByID(profileID); !ok {
			return "", err
		}
		canonical = profileID
	}
	if err := r.ensureForceProfile(lc, canonical); err != nil {
		return "", err
	}
	oldEnabled, oldMode, oldForce := lc.Route.Enabled, lc.Route.Mode, lc.Route.ForceProfile
	lc.Route.Enabled = true
	lc.Route.Mode = route.ModeActive
	lc.Route.Assist = false
	lc.Route.ForceProfile = canonical
	if err := lc.Save(r.cfgDir); err != nil {
		return "", err
	}
	if err := r.bindForce(canonical); err != nil {
		lc.Route.Enabled, lc.Route.Mode, lc.Route.ForceProfile = oldEnabled, oldMode, oldForce
		if serr := lc.Save(r.cfgDir); serr != nil {
			return "", fmt.Errorf("%w; and config.json still forces %s (rollback not saved: %v)", err, canonical, serr)
		}
		return "", err
	}
	cfg, err := resolveRouteConfig(lc)
	if err != nil {
		return "", err
	}
	r.mu.Lock()
	prev := r.cfg
	r.cfg = cfg
	r.mu.Unlock()
	r.refreshClassifier(prev, cfg)
	return fmt.Sprintf("WARNING: route forced to profile %q; this explicitly pierces never_cloud and is audit-logged", canonical), nil
}

func (r *routeRuntime) Why(n int) string {
	if n < 1 {
		n = 1
	}
	if r == nil || r.engine == nil {
		return "route: no decisions (shadow routing is disabled)"
	}
	d, ok := r.engine.NthRecent(n)
	if !ok {
		return fmt.Sprintf("route: decision #%d is not available", n)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Route decision #%d (most recent = 1)\n", n)
	fmt.Fprintf(&b, "  time: %s\n", d.Timestamp.Local().Format("2006-01-02 15:04:05.000 MST"))
	fmt.Fprintf(&b, "  agent/session: %s / %s\n", routeDash(d.AgentID), routeDash(d.SessionID))
	fmt.Fprintf(&b, "  prompt hash: %s\n", d.PromptHash)
	fmt.Fprintf(&b, "  estimated tokens: %d\n", d.EstTokens)
	fmt.Fprintf(&b, "  mode/status: %s / %s\n", d.Mode, d.Status)
	if d.Error != "" {
		fmt.Fprintf(&b, "  error: %s\n", d.Error)
	}
	if d.Domain != "" || d.Label != "" {
		fmt.Fprintf(&b, "  domain: %s\n", routeDash(d.Domain))
		fmt.Fprintf(&b, "  complexity: %d\n", d.Complexity)
		fmt.Fprintf(&b, "  math/code: %t / %t\n", d.Math, d.Code)
		fmt.Fprintf(&b, "  label: %s\n", routeDash(d.Label))
		fmt.Fprintf(&b, "  latency: %dms\n", d.LatencyMS)
		fmt.Fprintf(&b, "  justification: %s\n", routeDash(d.Justification))
	}
	if d.SelectedTier != "" {
		fmt.Fprintf(&b, "  selected: %s via role %s / profile %s\n",
			d.SelectedTier, routeDash(d.SelectedRole), routeDash(d.SelectedProfileID))
		fmt.Fprintf(&b, "  policy: %s (clamped=%t)\n", routeDash(d.PolicyReason), d.PolicyClamped)
	}
	if d.PrivacyPierced {
		b.WriteString("  WARNING: explicit force pierced never_cloud\n")
	}
	if d.BreakerTripped || d.BreakerState != "" {
		fmt.Fprintf(&b, "  breaker: %s (tripped=%t)\n", routeDash(string(d.BreakerState)), d.BreakerTripped)
	}
	if d.Status == route.StatusError && d.Raw != "" {
		fmt.Fprintf(&b, "  raw output: %s\n", d.Raw)
	}
	fmt.Fprintf(&b, "  outcome hint: %s", routeDash(d.OutcomeHint))
	return b.String()
}

func routeDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	return s
}

func retentionDisplay(days int) string {
	if days <= 0 {
		return "disabled"
	}
	return fmt.Sprintf("%d days", days)
}
