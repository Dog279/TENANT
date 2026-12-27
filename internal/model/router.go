package model

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"

	"tenant/internal/logs/event"
)

type BackendFactory func(ctx context.Context, p Profile, log *slog.Logger) (any, error)

type Router struct {
	reg       *Registry
	factories map[string]BackendFactory
	log       *slog.Logger

	mu       sync.RWMutex
	llmsByID map[string]LLM
	embsByID map[string]Embedder

	rolePref map[Role]string

	fallbackChains   map[Role][]string
	fallbackLLMs     map[Role]LLM
	failoverObserver func(FailoverEvent)

	health HealthConfig
}

func NewRouter(reg *Registry, log *slog.Logger) *Router {
	if log == nil {
		log = slog.Default()
	}
	r := &Router{
		reg:       reg,
		factories: make(map[string]BackendFactory),
		log:       log,
		llmsByID:  make(map[string]LLM),
		embsByID:  make(map[string]Embedder),
		rolePref:  make(map[Role]string),

		fallbackChains: make(map[Role][]string),
		fallbackLLMs:   make(map[Role]LLM),
	}
	for _, id := range reg.IDs() {
		p, _ := reg.ByID(id)
		if _, set := r.rolePref[p.Role]; !set {
			r.rolePref[p.Role] = id
		}
	}
	return r
}

func (r *Router) RegisterBackend(kind string, f BackendFactory) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.factories[kind] = f
}

func (r *Router) PinRole(role Role, profileID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.reg.ByID(profileID); !ok {
		return fmt.Errorf("PinRole: %w: %s", ErrInvalidProfile, profileID)
	}
	r.rolePref[role] = profileID
	delete(r.fallbackLLMs, role)
	return nil
}

func (r *Router) SetProfiles(profiles []Profile) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, p := range profiles {
		if err := r.reg.Upsert(p); err != nil {
			return err
		}
		delete(r.llmsByID, p.ID)
		delete(r.embsByID, p.ID)
		r.rolePref[p.Role] = p.ID
	}
	r.fallbackLLMs = make(map[Role]LLM)
	return nil
}

func (r *Router) SetFailoverObserver(fn func(FailoverEvent)) {
	r.mu.Lock()
	r.failoverObserver = fn
	r.mu.Unlock()
}

func (r *Router) SetHealthGating(cfg HealthConfig) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.health = cfg
	for _, llm := range r.fallbackLLMs {
		if fb, ok := llm.(*FallbackLLM); ok {
			fb.SetHealthGating(cfg)
		}
	}
}

func (r *Router) HealthGating() HealthConfig {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.health
}

func (r *Router) AddFallbackProfiles(profiles ...Profile) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, p := range profiles {
		if err := r.reg.Upsert(p); err != nil {
			return err
		}
		delete(r.llmsByID, p.ID)
	}
	r.fallbackLLMs = make(map[Role]LLM)
	return nil
}

func (r *Router) SetFallbackChain(role Role, profileIDs []string) {
	r.mu.Lock()
	if len(profileIDs) == 0 {
		delete(r.fallbackChains, role)
	} else {
		r.fallbackChains[role] = append([]string(nil), profileIDs...)
	}
	delete(r.fallbackLLMs, role)
	r.mu.Unlock()
}

func (r *Router) SetPlanLoopCeiling(n int) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	count := 0
	for _, role := range []Role{RolePlanner, RoleExecutor, RoleSummarizer} {
		id, ok := r.rolePref[role]
		if !ok {
			continue
		}
		p, ok := r.reg.ByID(id)
		if !ok {
			continue
		}
		p.PlanLoopCeiling = n
		if r.reg.Upsert(p) == nil {
			count++
		}
	}
	return count
}

func (r *Router) ForRole(role Role) (Profile, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	id, ok := r.rolePref[role]
	if !ok {
		return Profile{}, fmt.Errorf("%w: %s", ErrRoleNotRegistered, role)
	}
	p, _ := r.reg.ByID(id)
	return p, nil
}

func (r *Router) ProfileByID(profileID string) (Profile, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.reg.ByID(profileID)
}

func (r *Router) Profiles() []Profile {
	r.mu.RLock()
	defer r.mu.RUnlock()
	ids := r.reg.IDs()
	out := make([]Profile, 0, len(ids))
	for _, id := range ids {
		if p, ok := r.reg.ByID(id); ok {
			out = append(out, p)
		}
	}
	return out
}

func (r *Router) ProfilesForRole(role Role) ([]Profile, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	id, ok := r.rolePref[role]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrRoleNotRegistered, role)
	}
	primary, ok := r.reg.ByID(id)
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrInvalidProfile, id)
	}
	out := []Profile{primary}
	for _, fallbackID := range r.fallbackChains[role] {
		if p, found := r.reg.ByID(fallbackID); found {
			out = append(out, p)
		}
	}
	return out, nil
}

type ProfileFilter func(Profile) bool

func (r *Router) LLMForRole(ctx context.Context, role Role) (LLM, Profile, error) {
	return r.LLMForRoleFiltered(ctx, role, nil)
}

func (r *Router) LLMForRoleFiltered(ctx context.Context, role Role, allow ProfileFilter) (LLM, Profile, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	id, ok := r.rolePref[role]
	if !ok {
		return nil, Profile{}, fmt.Errorf("%w: %s", ErrRoleNotRegistered, role)
	}
	p, ok := r.reg.ByID(id)
	if !ok {
		return nil, Profile{}, fmt.Errorf("%w: %s", ErrInvalidProfile, id)
	}
	if allow != nil && !allow(p) {
		return nil, Profile{}, fmt.Errorf("profile %q rejected by role policy", p.ID)
	}
	llm, err := r.llmForLocked(ctx, p)
	if err != nil {
		return nil, Profile{}, err
	}
	chain := append([]string(nil), r.fallbackChains[role]...)
	cached := r.fallbackLLMs[role]
	obs := r.failoverObserver
	if len(chain) == 0 {
		return llm, p, nil
	}
	if allow == nil && cached != nil {
		return cached, p, nil
	}
	links := []fbLink{{llm: llm, label: p.ID}}
	for _, id := range chain {
		fp, ok := r.reg.ByID(id)
		if !ok {
			LinkSkipped.Log(ctx, "profile", id, "role", string(role), "err", "not registered")
			continue
		}
		if allow != nil && !allow(fp) {
			continue
		}
		flm, ferr := r.llmForLocked(ctx, fp)
		if ferr != nil {
			LinkSkipped.Log(ctx, "profile", id, "role", string(role), "err", ferr)
			continue
		}
		links = append(links, fbLink{llm: flm, label: id})
	}
	if len(links) < 2 {
		return llm, p, nil
	}
	fb := NewFallbackLLM(links, obs)
	fb.SetHealthGating(r.health)
	if allow == nil {
		r.fallbackLLMs[role] = fb
	}
	return fb, p, nil
}

func (r *Router) LLMWithEffort(ctx context.Context, base Profile, baseLLM LLM, effort string) (LLM, bool) {
	effort = strings.ToLower(strings.TrimSpace(effort))
	if effort == "" || baseLLM == nil || strings.EqualFold(base.ReasoningEffort, effort) {
		return nil, false
	}
	variant := base
	variant.ID = base.ID + "#effort=" + effort
	variant.ReasoningEffort = effort
	r.mu.Lock()
	f, ok := r.factories[variant.Backend]
	obs := r.failoverObserver
	r.mu.Unlock()
	if !ok {
		return nil, false
	}
	inst, err := f(ctx, variant, r.log)
	if err != nil {
		EffortUnavailable.Log(ctx, "profile", base.ID, "effort", effort, "err", err)
		return nil, false
	}
	llm, isLLM := inst.(LLM)
	if !isLLM {
		return nil, false
	}
	return NewFallbackLLM([]fbLink{
		{llm: &metered{llm, variant}, label: variant.ID},
		{llm: baseLLM, label: base.ID + " (effort fallback)"},
	}, obs), true
}

func (r *Router) EmbedderForRole(ctx context.Context, role Role) (Embedder, Profile, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	id, ok := r.rolePref[role]
	if !ok {
		return nil, Profile{}, fmt.Errorf("%w: %s", ErrRoleNotRegistered, role)
	}
	p, ok := r.reg.ByID(id)
	if !ok {
		return nil, Profile{}, fmt.Errorf("%w: %s", ErrInvalidProfile, id)
	}
	emb, err := r.embedderForLocked(ctx, p)
	if err != nil {
		return nil, Profile{}, err
	}
	return emb, p, nil
}

func (r *Router) llmForLocked(ctx context.Context, p Profile) (LLM, error) {
	if llm, ok := r.llmsByID[p.ID]; ok {
		return llm, nil
	}
	f, ok := r.factories[p.Backend]
	if !ok {
		return nil, fmt.Errorf("no factory registered for backend %q", p.Backend)
	}
	inst, err := f(ctx, p, r.log)
	if err != nil {
		return nil, fmt.Errorf("constructing %s: %w", p.ID, err)
	}
	llm, ok := inst.(LLM)
	if !ok {
		return nil, fmt.Errorf("backend %q for profile %s does not implement LLM", p.Backend, p.ID)
	}
	llm = &metered{llm, p}
	r.llmsByID[p.ID] = llm
	r.log.Debug("router: constructed LLM", "profile", p.ID, "backend", p.Backend, "endpoint", p.Endpoint)
	return llm, nil
}

func (r *Router) embedderForLocked(ctx context.Context, p Profile) (Embedder, error) {
	if e, ok := r.embsByID[p.ID]; ok {
		return e, nil
	}
	f, ok := r.factories[p.Backend]
	if !ok {
		return nil, fmt.Errorf("no factory registered for backend %q", p.Backend)
	}
	inst, err := f(ctx, p, r.log)
	if err != nil {
		return nil, fmt.Errorf("constructing %s: %w", p.ID, err)
	}
	emb, ok := inst.(Embedder)
	if !ok {
		return nil, fmt.Errorf("backend %q for profile %s does not implement Embedder", p.Backend, p.ID)
	}
	r.embsByID[p.ID] = emb
	r.log.Debug("router: constructed Embedder", "profile", p.ID, "backend", p.Backend, "endpoint", p.Endpoint)
	return emb, nil
}

type metered struct {
	LLM
	p Profile
}

func (m metered) Generate(ctx context.Context, req GenerateRequest) (resp *GenerateResponse, err error) {
	ctx, act := event.Start(ctx, Call, m.kv()...)
	defer func() { m.end(ctx, act, err) }()
	resp, err = m.LLM.Generate(ctx, req)
	if err == nil {
		m.usage(ctx, resp.Usage)
		noteAnswered(ctx, m, m.p)
	}
	return resp, err
}

func (m metered) GenerateStream(ctx context.Context, req GenerateRequest) (<-chan StreamChunk, error) {
	ctx, act := event.Start(ctx, Call, m.kv()...)
	in, err := m.LLM.GenerateStream(ctx, req)
	if err != nil {
		m.end(ctx, act, err)
		return nil, err
	}
	out := make(chan StreamChunk)
	go func() {
		defer close(out)
		var err error
		for c := range in {
			if c.Error != nil {
				err = c.Error
			}
			if c.Usage != nil {
				m.usage(ctx, *c.Usage)
			}
			out <- c
		}
		if err == nil {
			noteAnswered(ctx, m, m.p)
		}
		m.end(ctx, act, err)
	}()
	return out, nil
}

func (m metered) kv() []any {
	return []any{"profile", m.p.ID, "backend", m.p.Backend, "model", m.p.Model}
}

func (m metered) usage(ctx context.Context, u Usage) {
	if u.PromptTokens > 0 || u.CompletionTokens > 0 {
		CallUsage.Log(ctx, append(m.kv(), "prompt_tokens", u.PromptTokens, "completion_tokens", u.CompletionTokens)...)
	}
}

func (m metered) end(ctx context.Context, act *event.Activity, err error) {
	if errors.Is(err, ErrCancelled) || errors.Is(err, context.Canceled) {
		err = nil
	}
	if FailoverAction(err) {
		Unavailable.Log(ctx, append(m.kv(), "reason", failoverReason(err), "err", err)...)
	}
	act.End(&err)
}

type visionProber interface {
	ProbeAtStart(all bool) <-chan struct{}
}

func (r *Router) ProbeVision(ctx context.Context, wait bool) {
	r.mu.Lock()
	ids := map[string]bool{}
	for _, id := range r.rolePref {
		ids[id] = true
	}
	for _, chain := range r.fallbackChains {
		for _, id := range chain {
			ids[id] = true
		}
	}
	var probers []visionProber
	for id := range ids {
		p, ok := r.reg.ByID(id)
		if !ok || p.Role == RoleEmbedder {
			continue
		}
		llm, err := r.llmForLocked(ctx, p)
		if err != nil {
			continue
		}
		if m, ok := llm.(*metered); ok {
			llm = m.LLM
		}
		if pr, ok := llm.(visionProber); ok {
			probers = append(probers, pr)
		}
	}
	r.mu.Unlock()
	for _, pr := range probers {
		if done := pr.ProbeAtStart(wait); wait && done != nil {
			select {
			case <-done:
			case <-ctx.Done():
				return
			}
		}
	}
}
