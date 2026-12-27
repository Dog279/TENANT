package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"tenant/internal/agent"
	"tenant/internal/config"
	"tenant/internal/logs/event"
	"tenant/internal/memory/archive"
	"tenant/internal/memory/episodic"
	"tenant/internal/memory/skills"
	"tenant/internal/memory/soul"
	"tenant/internal/memory/userprofile"
	"tenant/internal/memory/working"
	"tenant/internal/model"
	"tenant/internal/orchestra"
	"tenant/internal/plugins/web"
	"tenant/internal/runtrace"
	"tenant/internal/script"
	"tenant/internal/tui"
)

type member struct {
	id, role, task string
	status         string
	result         string
	conv, turn     string
	forget         bool
	started        time.Time
	flow           agent.Flow
	done           chan struct{}
	cancel         context.CancelFunc
}

type TeamConfig struct {
	Bus                    *orchestra.Bus
	BaseCtx                context.Context
	Router                 *model.Router
	Stores                 *stores
	Shared                 *toolMux
	Skills                 *skills.Store
	Embedder               model.Embedder
	EmbedderID             string
	Compressor             agent.Compactor
	Profile                *userprofile.Profile
	OrchID                 string
	Log                    *slog.Logger
	MaxConcurrent          int
	Observe                func(agentID string, e agent.Event)
	ConfirmSensitiveEgress func(context.Context, string, string) bool
	Budgets                orchestra.Budgets

	Web       bool
	WebConfig web.Config
	WebPolicy web.Policy
	Shots     string

	AgentProfiles map[string]*agentProfile
	LazyTools     *bool
	SpawnRole     func(ctx context.Context, task string) (model.Role, bool)
	CfgDir        string
	EmbedProfile  model.Profile

	LocalRestore  map[string]bool
	LocalOnChange func(map[string]bool)
}

type TeamRuntime struct {
	cfg    TeamConfig
	budget *orchestra.Governor

	budgetsOnDisk func() (orchestra.Budgets, error)

	mu      sync.Mutex
	order   []string
	agents  map[string]*member
	seq     int
	changed chan struct{}

	cleanMu  sync.Mutex
	cleanups []func()

	routerMu       sync.Mutex
	profileRouters map[string]*model.Router
}

func newTeamRuntime(cfg TeamConfig) *TeamRuntime {
	if cfg.Log != nil {
		cfg.Log = cfg.Log.With("source", "subagents")
	}
	r := &TeamRuntime{
		cfg:            cfg,
		agents:         map[string]*member{},
		profileRouters: map[string]*model.Router{},
	}
	var (
		obsMu      sync.Mutex
		lastEmit   time.Time
		lastAgents int
		lastBrowse int
		lastTerm   string
	)
	r.budget = orchestra.NewGovernor(cfg.Budgets, func(st orchestra.BudgetStatus) {
		if r.cfg.Bus != nil {
			r.cfg.Bus.SetHistoryCap(st.Limits.BusHistoryCap)
		}
		if r.cfg.Observe == nil {
			return
		}
		obsMu.Lock()
		significant := st.TerminationReason != lastTerm ||
			st.ActiveSubagents != lastAgents || st.BrowserInstances != lastBrowse ||
			time.Since(lastEmit) >= 10*time.Second
		if significant {
			lastEmit, lastAgents, lastBrowse, lastTerm = time.Now(), st.ActiveSubagents, st.BrowserInstances, st.TerminationReason
		}
		obsMu.Unlock()
		if !significant {
			return
		}
		r.cfg.Observe(r.cfg.OrchID, agent.Event{Kind: agent.EventTeamBudget, Text: st.String(), TeamBudget: &st})
	})
	if cfg.CfgDir != "" {
		r.budgetsOnDisk = budgetsOnDisk(cfg.CfgDir)
		r.budget.Follow(func() (orchestra.Budgets, error) {
			b, err := r.budgetsOnDisk()
			if err != nil && cfg.Log != nil {
				cfg.Log.Info("run limits: config.json could not be read, so the last ones stay", "err", err)
			}
			return b, err
		})
	}
	return r
}

func budgetsOnDisk(cfgDir string) func() (orchestra.Budgets, error) {
	read := followLaunchConfig(cfgDir)
	return func() (orchestra.Budgets, error) {
		lc, err := read()
		return configuredBudgets(lc), err
	}
}

func (r *TeamRuntime) SetAgentProfiles(profiles map[string]*agentProfile) {
	r.routerMu.Lock()
	r.cfg.AgentProfiles = profiles
	r.profileRouters = map[string]*model.Router{}
	r.routerMu.Unlock()
}

func (r *TeamRuntime) AgentProfiles() map[string]*agentProfile {
	r.routerMu.Lock()
	defer r.routerMu.Unlock()
	out := make(map[string]*agentProfile, len(r.cfg.AgentProfiles))
	for k, v := range r.cfg.AgentProfiles {
		out[k] = v
	}
	return out
}

func (r *TeamRuntime) routerForProfile(role string) (*model.Router, *agentProfile) {
	r.routerMu.Lock()
	ap := r.cfg.AgentProfiles[role]
	if ap == nil {
		for name, p := range r.cfg.AgentProfiles {
			if strings.EqualFold(name, role) {
				ap = p
				break
			}
		}
	}
	if ap == nil {
		r.routerMu.Unlock()
		return r.cfg.Router, nil
	}
	if ap.Provider == "" {
		r.routerMu.Unlock()
		return r.cfg.Router, ap
	}
	if cached := r.profileRouters[role]; cached != nil {
		r.routerMu.Unlock()
		return cached, ap
	}
	r.routerMu.Unlock()

	lc, err := loadLaunchConfig(r.cfg.CfgDir)
	if err != nil {
		orchestra.ProfileRouterFailed.Log(context.Background(), "profile", role, "err", err)
		return r.cfg.Router, ap
	}
	pr, err := buildProfileRouter(role, ap, lc, r.cfg.CfgDir, r.cfg.EmbedProfile, r.cfg.Log)
	if err != nil {
		orchestra.ProfileRouterFailed.Log(context.Background(), "profile", role, "err", err)
		return r.cfg.Router, ap
	}
	r.routerMu.Lock()
	if existing := r.profileRouters[role]; existing != nil {
		r.routerMu.Unlock()
		return existing, ap
	}
	r.profileRouters[role] = pr
	r.routerMu.Unlock()
	return pr, ap
}

func (r *TeamRuntime) spawnStaysInternal(call model.ToolCall) bool {
	if call.Name != "spawn_agent" || r.cfg.CfgDir == "" {
		return false
	}
	var a struct {
		Role string `json:"role"`
	}
	if err := json.Unmarshal(call.Arguments, &a); err != nil {
		return false
	}
	lc, err := loadLaunchConfig(r.cfg.CfgDir)
	if err != nil {
		return false
	}
	router, _ := r.routerForProfile(a.Role)
	if router == nil {
		return false
	}
	profiles := router.Profiles()
	for _, p := range profiles {
		if lc.ScopeOf(p.ProviderKind, p.Endpoint) != config.ScopeInternal {
			return false
		}
	}
	return len(profiles) > 0
}

func spawnRoleSafely(ctx context.Context, fn func(context.Context, string) (model.Role, bool), task string) (role model.Role, ok bool) {
	defer func() {
		if v := recover(); v != nil {
			orchestra.ClassifierPanicked.Log(ctx, "panic", v, "stack", string(debug.Stack()))
			role, ok = "", false
		}
	}()
	return fn(ctx, task)
}

func (r *TeamRuntime) addCleanup(fn func()) {
	r.cleanMu.Lock()
	r.cleanups = append(r.cleanups, fn)
	r.cleanMu.Unlock()
}

func (r *TeamRuntime) Close() {
	r.budget.End()
	r.cleanMu.Lock()
	cs := r.cleanups
	r.cleanups = nil
	r.cleanMu.Unlock()
	for i := len(cs) - 1; i >= 0; i-- {
		cs[i]()
	}
}

func (r *TeamRuntime) addWebTool(local *toolMux, agentID string) {
	if !r.cfg.Web {
		return
	}
	cfg := r.cfg.WebConfig
	upstream := cfg.ReaderObserver
	cfg.ReaderObserver = func(a web.ReaderActivity) {
		if upstream != nil {
			upstream(a)
		}
		r.emit(agentID, readerActivityEvent(a))
	}
	local.Add("web", newLazyWeb(cfg, r.cfg.WebPolicy, r.cfg.Shots, r.addCleanup, r.budget.AcquireBrowser, r.cfg.Log))
}

type composite struct {
	shared  *toolMux
	local   *toolMux
	budget  *orchestra.Governor
	agentID string
	refresh func()

	router           *model.Router
	scriptsSomewhere func() bool
	hardTurnsRouted  func() bool
}

var _ agent.RankingReporter = composite{}

var _ agent.CoreToolLister = composite{}

func (c composite) SetMCPAuthNotifier(fn func(label, url string, needsReauth bool, err string)) {
	for _, m := range []*toolMux{c.shared, c.local} {
		if m != nil {
			m.SetMCPAuthNotifier(fn)
		}
	}
}

func (c composite) RemoteMCPAuthProblems() []mcpServerStatus {
	var out []mcpServerStatus
	seen := map[string]bool{}
	for _, m := range []*toolMux{c.shared, c.local} {
		if m == nil {
			continue
		}
		for _, s := range m.RemoteMCPAuthProblems() {
			if !seen[s.Label] {
				seen[s.Label] = true
				out = append(out, s)
			}
		}
	}
	return out
}

func (c composite) Get(name string) (model.ToolSpec, bool) {
	if s, ok := c.local.Get(name); ok {
		return s, true
	}
	if c.shared != nil {
		return c.shared.Get(name)
	}
	return model.ToolSpec{}, false
}

func (c composite) Search(ctx context.Context, emb []float32, k int) ([]model.ToolSpec, error) {
	if c.refresh != nil {
		c.refresh()
	}
	out := c.local.All()
	if c.shared != nil {
		s, err := c.shared.Search(ctx, emb, k)
		if err != nil {
			return nil, err
		}
		out = append(out, s...)
	}
	return out, nil
}

func (c composite) CoreTools() []model.ToolSpec {
	out := c.local.CoreTools()
	if c.shared == nil {
		return out
	}
	for _, s := range c.shared.CoreTools() {
		if _, dup := c.local.Get(s.Name); !dup {
			out = append(out, s)
		}
	}
	return out
}

func (c composite) All() []model.ToolSpec {
	out := c.local.All()
	if c.shared != nil {
		out = append(out, c.shared.All()...)
	}
	return out
}

func (c composite) Dispatch(ctx context.Context, call model.ToolCall) (string, bool, error) {
	if c.budget != nil {
		turn := c.agentID + "/" + agent.Conversation(ctx) + "/" + runtrace.IDFromContext(ctx)
		if err := c.budget.AcquireToolCall(ctx, turn); err != nil {
			return err.Error(), true, nil
		}
	}
	if _, ok := c.local.Get(call.Name); ok {
		return c.local.Dispatch(ctx, call)
	}
	if c.shared != nil {
		return c.shared.Dispatch(ctx, call)
	}
	return "unknown tool: " + call.Name, true, nil
}

func (c composite) Refuses(ctx context.Context, call model.ToolCall) (string, bool) {
	if _, ok := c.local.Get(call.Name); ok {
		return c.local.Refuses(ctx, call)
	}
	if c.shared != nil {
		return c.shared.Refuses(ctx, call)
	}
	return "", false
}

var _ agent.ToolRefuser = composite{}

func (c composite) ToolList() []tui.ToolInfo {
	if c.refresh != nil {
		c.refresh()
	}
	out := c.local.ToolList()
	if c.shared != nil {
		out = append(out, c.shared.ToolList()...)
	}
	c.noteGates(out)
	return out
}

func gateNote(gate string) string {
	switch gate {
	case script.Gate:
		return "this model needs script_tools on in config.json"
	case recallGate:
		return "this model's context is too small for it"
	}
	return "not offered to this model"
}

func (c composite) gateOpenElsewhere(gate string) bool {
	if gate == script.Gate && c.scriptsSomewhere != nil && c.scriptsSomewhere() {
		return true
	}
	if c.hardTurnsRouted != nil && !c.hardTurnsRouted() {
		return false
	}
	big, err := c.router.ForRole(plannerBigRole)
	return err == nil && big.AllowsTool(gate)
}

func (c composite) noteGates(list []tui.ToolInfo) {
	if c.router == nil {
		return
	}
	p, err := c.router.ForRole(model.RolePlanner)
	if err != nil {
		return
	}
	for i := range list {
		gate := list[i].Gate
		if gate == "" || p.AllowsTool(gate) {
			continue
		}
		list[i].Enabled = list[i].Enabled && c.gateOpenElsewhere(gate)
		list[i].Note = gateNote(gate)
	}
}

func (c composite) SetEnabled(target string, on bool) (int, string, error) {
	if n, scope, err := c.local.SetEnabled(target, on); n > 0 || err != nil {
		return n, scope, err
	}
	if c.shared != nil {
		return c.shared.SetEnabled(target, on)
	}
	return 0, "", nil
}

func (c composite) SetPluginEnabled(label string, on bool) (int, string, error) {
	nLocal, _, err := c.local.SetPluginEnabled(label, on)
	if err != nil {
		return nLocal, "plugin", err
	}
	nShared := 0
	if c.shared != nil {
		nShared, _, err = c.shared.SetPluginEnabled(label, on)
		if err != nil {
			return nLocal + nShared, "plugin", err
		}
	}
	total := nLocal + nShared
	scope := ""
	if total > 0 {
		scope = "plugin"
	}
	return total, scope, nil
}

func (c composite) Plugins() []string {
	seen := map[string]bool{}
	var out []string
	for _, p := range c.local.Plugins() {
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	if c.shared != nil {
		for _, p := range c.shared.Plugins() {
			if !seen[p] {
				seen[p] = true
				out = append(out, p)
			}
		}
	}
	sort.Strings(out)
	return out
}

func (c composite) RankingStatus() (ranked bool, surfaced, catalog int, reason string, ok bool) {
	if c.shared == nil {
		return false, 0, 0, "", false
	}
	return c.shared.RankingStatus()
}

const keepFinishedDefault = 16

func (r *TeamRuntime) maxConcurrent() int {
	if r.cfg.MaxConcurrent > 0 {
		return r.cfg.MaxConcurrent
	}
	return r.budget.Limits().MaxConcurrentSubagents
}

func (r *TeamRuntime) Spawn(ctx context.Context, role, task string, own ...*toolMux) (string, error) {
	role = strings.TrimSpace(role)
	task = strings.TrimSpace(task)
	if role == "" || task == "" {
		return "", fmt.Errorf("spawn needs both a role and a task")
	}
	base := r.cfg.BaseCtx
	if base == nil {
		base = context.Background()
	}
	runCtx, releaseAgent, err := r.budget.EnsureAgent(base)
	if err != nil {
		orchestra.SpawnRefused.Log(ctx, "role", role, "err", err)
		return "", err
	}
	keep := r.budget.Limits().MaxAgentsPerRun
	if keep <= 0 {
		keep = keepFinishedDefault
	}

	r.mu.Lock()
	live := 0
	for _, m := range r.agents {
		if m.status == "running" {
			live++
		}
	}
	if max := r.maxConcurrent(); live >= max {
		r.mu.Unlock()
		releaseAgent()
		err := fmt.Errorf("refused: %d sub-agents are already running (limit %d) — await or collect the running ones before spawning more", live, max)
		orchestra.SpawnRefused.Log(ctx, "role", role, "err", err)
		return "", err
	}
	conv := agent.Conversation(ctx)
	extra := -keep
	for _, m := range r.agents {
		if m.conv == conv && m.status != "running" {
			extra++
		}
	}
	r.dropLocked(func(m *member) bool {
		if extra <= 0 || m.conv != conv || m.status == "running" {
			return false
		}
		extra--
		return true
	})
	r.seq++
	id := fmt.Sprintf("%s-%s-%d", r.cfg.OrchID, slug(role), r.seq)
	agCtx, cancel := context.WithCancel(inheritExecSurface(runCtx, ctx))
	m := &member{id: id, role: role, task: task, status: "running", conv: conv, turn: runtrace.IDFromContext(ctx),
		done: make(chan struct{}), cancel: cancel, started: time.Now()}
	r.agents[id] = m
	r.order = append(r.order, id)
	r.mu.Unlock()

	r.cfg.Bus.Register(id)

	router, profile := r.routerForProfile(role)
	sl := roleSoul(r.cfg.Stores.soul, id, role)
	systemPrompt := memberPrompt(id, role, r.cfg.OrchID)
	if profile != nil {
		systemPrompt = profileSystemPrompt(id, role, r.cfg.OrchID, profile.Soul)
	}
	tools, closeTools := r.agentTools(id, own...)

	subTrace := runtrace.NewID()
	_, act := event.Start(ctx, orchestra.SubagentRun, "agent", id, "role", role, "run", subTrace, "prompt", task)

	plannerRole := model.Role("")
	if r.cfg.SpawnRole != nil && (profile == nil || profile.Provider == "") {
		if suggested, ok := spawnRoleSafely(ctx, r.cfg.SpawnRole, task); ok && suggested != "" {
			if _, err := router.ForRole(suggested); err == nil {
				plannerRole = suggested
				if r.cfg.Log != nil {
					r.cfg.Log.Info("team: spawn routed by rule", "agent", id, "role", string(suggested))
				}
			} else {
				orchestra.SpawnRoleUnbound.Log(ctx, "agent", id, "role", string(suggested))
			}
		}
	}

	ag, err := agent.New(agent.Config{
		LazyTools:              r.cfg.LazyTools,
		AgentID:                id,
		PlannerRole:            plannerRole,
		Router:                 router,
		Soul:                   sl,
		Working:                working.New(),
		Archive:                r.cfg.Stores.archive,
		Origin:                 archive.OriginSubAgent,
		Episodic:               r.cfg.Stores.episodic,
		Semantic:               r.cfg.Stores.semantic,
		Runs:                   r.cfg.Stores.runs,
		Tools:                  tools,
		Dispatcher:             tools,
		ConfirmSensitiveEgress: r.cfg.ConfirmSensitiveEgress,
		InboundFlow:            agent.DispatchFlow(ctx),
		Logger:                 r.cfg.Log,
		SystemPrompt:           systemPrompt,
		Observer:               func(e agent.Event) { r.emit(id, e) },
		Skills:                 r.skillRetriever(id),
		Compactor:              r.cfg.Compressor,
		UserProfile:            r.cfg.Profile,
		EpisodeVisibility:      episodic.VisibilityShared,
	})
	if err != nil {
		closeTools()
		releaseAgent()
		act.End(&err)
		r.finish(m, "error", "failed to start: "+err.Error(), agent.Flow{})
		return "", err
	}

	parentTrace := runtrace.IDFromContext(ctx)
	stopWithTurn := func() bool { return false }
	if r.cfg.BaseCtx == nil {
		stopWithTurn = context.AfterFunc(ctx, cancel)
	}
	go func() {
		defer stopWithTurn()
		defer cancel()
		defer releaseAgent()
		defer closeTools()
		res, terr := ag.Turn(agCtx, agent.TurnRequest{UserQuery: task + fleetHandover(agCtx, tools), ParentTraceID: parentTrace, TraceID: subTrace})
		var status, result string
		var endErr error
		switch {
		case context.Cause(agCtx) != nil && r.budget.Status().TerminationReason != "":
			status, result = "terminated", "terminated: "+r.budget.Status().TerminationReason
			endErr = errors.New(result)
		case terr != nil:
			status, result = "error", "error: "+terr.Error()
			endErr = terr
		case res != nil && strings.TrimSpace(res.Response) != "":
			status, result = "done", res.Response
		default:
			status, result = "done", "(no result)"
		}
		_ = r.cfg.Bus.Send(orchestra.Message{From: id,
			Content: "DONE — " + clip(result, 600)})
		flow := ag.FlowFor(result)
		act.End(&endErr)
		releaseAgent()
		r.finish(m, status, result, flow)
	}()

	return id, nil
}

func (r *TeamRuntime) agentTools(id string, own ...*toolMux) (composite, func()) {
	local := newToolMux()
	local.Add("team", orchestra.CommsTool{Bus: r.cfg.Bus, Self: id})
	local.Add("memory", memoryTool{sem: r.cfg.Stores.semantic, emb: r.cfg.Embedder, embedderID: r.cfg.EmbedderID, agentID: id})
	if r.cfg.Skills != nil {
		local.Add("skills", skillTool{st: r.cfg.Skills, emb: r.cfg.Embedder, agentID: id, readAs: r.cfg.OrchID})
	}
	closeTools := func() {}
	if r.cfg.Web {
		cfg := r.cfg.WebConfig
		upstream := cfg.ReaderObserver
		cfg.ReaderObserver = func(a web.ReaderActivity) {
			if upstream != nil {
				upstream(a)
			}
			r.emit(id, readerActivityEvent(a))
		}
		lw := newLazyWeb(cfg, r.cfg.WebPolicy, r.cfg.Shots, nil, r.budget.AcquireBrowser, r.cfg.Log)
		local.Add("web", lw)
		closeTools = lw.Close
	}
	if id == r.cfg.OrchID {
		if len(r.cfg.LocalRestore) > 0 {
			_ = local.Restore(r.cfg.LocalRestore)
		}
		if r.cfg.LocalOnChange != nil {
			local.SetOnChange(r.cfg.LocalOnChange)
		}
	}
	if len(own) > 0 && own[0] != nil {
		fleetToolView(local, own[0])
	}
	return composite{shared: r.cfg.Shared, local: local, budget: r.budget, agentID: id}, closeTools
}

func (r *TeamRuntime) lacks(task string, own *toolMux) []string {
	if own == nil {
		return nil
	}
	helper, done := r.agentTools(r.cfg.OrchID+"-probe", own)
	defer done()
	return slices.DeleteFunc(toolsNotOffered(task, composite{shared: r.cfg.Shared, local: own}, helper), fanOut)
}

func (r *TeamRuntime) skillRetriever(id string) agent.SkillRetriever {
	if r.cfg.Skills == nil {
		return nil
	}
	return skillRetriever{st: r.cfg.Skills, agentID: cmp.Or(r.cfg.OrchID, id)}
}

func (r *TeamRuntime) finish(m *member, status, result string, flow agent.Flow) {
	r.cfg.Bus.Unregister(m.id)
	r.mu.Lock()
	m.status, m.result, m.flow = status, result, flow
	if r.changed != nil {
		close(r.changed)
		r.changed = nil
	}
	if m.forget {
		r.dropLocked(func(x *member) bool { return x == m })
	}
	r.mu.Unlock()
	close(m.done)
}

func (r *TeamRuntime) Forget(ids []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, id := range ids {
		if m := r.agents[id]; m != nil {
			m.forget = true
		}
	}
	r.dropLocked(func(m *member) bool { return m.forget && m.status != "running" })
}

func (r *TeamRuntime) dropLocked(gone func(*member) bool) {
	kept := r.order[:0]
	for _, id := range r.order {
		if gone(r.agents[id]) {
			delete(r.agents, id)
		} else {
			kept = append(kept, id)
		}
	}
	clear(r.order[len(kept):])
	r.order = kept
}

func (r *TeamRuntime) emit(id string, e agent.Event) {
	if e.Kind == agent.EventUsage {
		_ = r.budget.RecordUsage(e.PromptTokens, e.CompletionTokens)
	}
	if r.cfg.Observe != nil {
		r.cfg.Observe(id, e)
	}
}

func (r *TeamRuntime) BeginRun(ctx context.Context) { r.budget.Begin(ctx) }

func (r *TeamRuntime) EndRun(reason ...string) {
	if len(reason) > 0 && reason[0] != "" {
		r.budget.EndWithReason(reason[0])
		return
	}
	r.budget.End()
}

func (r *TeamRuntime) BudgetStatus() orchestra.BudgetStatus { return r.budget.Status() }

func (r *TeamRuntime) Running() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, id := range r.order {
		if m := r.agents[id]; m != nil && m.status == "running" {
			out = append(out, m.id+" ("+m.role+")")
		}
	}
	return out
}

func (r *TeamRuntime) ObserveMain(e agent.Event, next func(agent.Event)) {
	if e.Kind == agent.EventUsage {
		_ = r.budget.RecordUsage(e.PromptTokens, e.CompletionTokens)
	}
	if next != nil {
		next(e)
	}
}

func (r *TeamRuntime) Await(ctx context.Context, timeout time.Duration) string {
	reason := r.wait(ctx, timeout, func(*member) bool { return true }, false)
	r.mu.Lock()
	defer r.mu.Unlock()
	all := make([]*member, 0, len(r.order))
	for _, id := range r.order {
		all = append(all, r.agents[id])
	}
	out, _ := r.summaryLocked(all, reason == wokeCeiling || reason == wokeCancel)
	return out
}

func (r *TeamRuntime) report(ctx context.Context, timeout time.Duration) (string, agent.Flow) {
	conv, turn := agent.Conversation(ctx), runtrace.IDFromContext(ctx)
	ours := func(m *member) bool { return m.conv == conv }
	reason := r.wait(ctx, timeout, ours, true)
	r.mu.Lock()
	defer r.mu.Unlock()
	finished, running := r.sortLocked(ours, turn)
	if len(finished) == 0 && len(running) == 0 {
		return r.summaryLocked(nil, false)
	}
	var msgs []orchestra.Message
	if ctx.Err() == nil {
		msgs = r.takeMailLocked(ours, finished)
	}
	out := awaitReport(reason, finished, msgs, running)
	flows := make([]agent.Flow, 0, len(finished))
	for _, m := range finished {
		flows = append(flows, m.flow)
	}
	if r.cfg.Log != nil {
		r.cfg.Log.Info("team_await woke", "reason", string(reason), "finished", len(finished), "messages", len(msgs), "running", len(running))
	}
	if ctx.Err() == nil {
		r.dropLocked(func(m *member) bool { return ours(m) && m.status != "running" })
	}
	return out, agent.JoinFlows(flows...)
}

func (r *TeamRuntime) sortLocked(ours func(*member) bool, turn string) (finished, running []*member) {
	var earlier []*member
	for _, id := range r.order {
		switch m := r.agents[id]; {
		case !ours(m):
		case m.status == "running":
			running = append(running, m)
		case m.turn == turn:
			finished = append(finished, m)
		default:
			earlier = append(earlier, m)
		}
	}
	return append(finished, earlier...), running
}

func (r *TeamRuntime) takeMailLocked(ours func(*member) bool, finished []*member) []orchestra.Message {
	if r.cfg.Bus == nil {
		return nil
	}
	done := make(map[string]bool, len(finished))
	for _, m := range finished {
		done[m.id] = true
	}
	var msgs []orchestra.Message
	for _, m := range r.cfg.Bus.Take(r.cfg.OrchID, r.mailFromLocked(ours)) {
		if !done[m.From] || !strings.HasPrefix(m.Content, "DONE — ") {
			msgs = append(msgs, m)
		}
	}
	return msgs
}

func awaitReport(reason waitReason, finished []*member, msgs []orchestra.Message, running []*member) string {
	var b strings.Builder
	switch reason {
	case wokeCeiling:
		b.WriteString("(timed out waiting; reporting current state)\n\n")
	case wokeCancel:
		b.WriteString("(cancelled; reporting current state)\n\n")
	}
	for _, m := range finished {
		fmt.Fprintf(&b, "## %s (%s) [%s]\n%s\n\n", m.id, m.role, m.status, strings.TrimSpace(m.result))
	}
	if len(msgs) > 0 {
		b.WriteString("## messages to you\n")
		for _, m := range msgs {
			fmt.Fprintf(&b, "- %s: %s\n", m.From, strings.TrimSpace(m.Content))
		}
		b.WriteString("\n")
	}
	if len(running) > 0 {
		names := make([]string, len(running))
		for i, m := range running {
			names[i] = fmt.Sprintf("%s (%s)", m.id, m.role)
			if !m.started.IsZero() {
				names[i] = fmt.Sprintf("%s (%s, %s)", m.id, m.role, time.Since(m.started).Round(time.Second))
			}
		}
		b.WriteString("still running: " + strings.Join(names, ", "))
		b.WriteString(". Call team_await again when you need their results; do your own independent work first if you have any.\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

func (r *TeamRuntime) mailFromLocked(of func(*member) bool) func(orchestra.Message) bool {
	ours := make(map[string]bool, len(r.agents))
	helper := make(map[string]bool, len(r.agents))
	for id, m := range r.agents {
		helper[id] = true
		if of(m) {
			ours[id] = true
		}
	}
	return func(m orchestra.Message) bool { return ours[m.From] || !helper[m.From] }
}

type waitReason string

const (
	wokeIdle     waitReason = "idle"
	wokeFinished waitReason = "finished"
	wokeMessage  waitReason = "message"
	wokeCeiling  waitReason = "ceiling"
	wokeCancel   waitReason = "cancelled"

	awaitCeiling = 30 * time.Minute
	busPoll      = 500 * time.Millisecond
)

func (r *TeamRuntime) wait(ctx context.Context, timeout time.Duration, of func(*member) bool, onNews bool) waitReason {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	var tick <-chan time.Time
	if onNews && r.cfg.Bus != nil {
		t := time.NewTicker(busPoll)
		defer t.Stop()
		tick = t.C
	}
	mailbox := r.mailPending(of)
	waits, picked := r.pick(of)
	if picked == 0 {
		return wokeIdle
	}
	if onNews && len(waits) < picked {
		return wokeFinished
	}
	for {
		running, changed := r.stillRunning(waits)
		if running == 0 || (onNews && running < len(waits)) {
			return wokeFinished
		}
		select {
		case <-changed:
		case <-tick:
			if r.mailPending(of) > mailbox {
				return wokeMessage
			}
		case <-timer.C:
			return wokeCeiling
		case <-ctx.Done():
			return wokeCancel
		}
	}
}

func (r *TeamRuntime) mailPending(of func(*member) bool) int {
	if r.cfg.Bus == nil {
		return 0
	}
	r.mu.Lock()
	keep := r.mailFromLocked(of)
	r.mu.Unlock()
	return r.cfg.Bus.PendingWhere(r.cfg.OrchID, keep)
}

func (r *TeamRuntime) pick(of func(*member) bool) (waits []*member, picked int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, id := range r.order {
		m := r.agents[id]
		if !of(m) {
			continue
		}
		picked++
		if m.status == "running" {
			waits = append(waits, m)
		}
	}
	return waits, picked
}

func (r *TeamRuntime) stillRunning(waits []*member) (int, <-chan struct{}) {
	r.mu.Lock()
	defer r.mu.Unlock()
	running := 0
	for _, m := range waits {
		if m.status == "running" {
			running++
		}
	}
	if r.changed == nil {
		r.changed = make(chan struct{})
	}
	return running, r.changed
}

func (r *TeamRuntime) CancelStuck(grace time.Duration) int {
	r.mu.Lock()
	var stuck []*member
	for _, id := range r.order {
		if m := r.agents[id]; m.status == "running" && m.cancel != nil {
			stuck = append(stuck, m)
		}
	}
	r.mu.Unlock()
	for _, m := range stuck {
		m.cancel()
	}
	if len(stuck) == 0 || grace <= 0 {
		return len(stuck)
	}
	deadline := time.Now().Add(grace)
	for _, m := range stuck {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			break
		}
		timer := time.NewTimer(remaining)
		select {
		case <-m.done:
		case <-timer.C:
		}
		timer.Stop()
	}
	return len(stuck)
}

type TeamResult struct {
	ID, Role, Task, Status, Result string
}

func (r *TeamRuntime) Results() []TeamResult {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]TeamResult, 0, len(r.order))
	for _, id := range r.order {
		m := r.agents[id]
		out = append(out, TeamResult{ID: m.id, Role: m.role, Task: m.task, Status: m.status, Result: m.result})
	}
	return out
}

func (r *TeamRuntime) ResultsFor(ids []string) []TeamResult {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]TeamResult, 0, len(ids))
	for _, id := range ids {
		if m, ok := r.agents[id]; ok {
			out = append(out, TeamResult{ID: m.id, Role: m.role, Task: m.task, Status: m.status, Result: m.result})
		}
	}
	return out
}

func (r *TeamRuntime) summaryLocked(ms []*member, timedOut bool) (string, agent.Flow) {
	if len(ms) == 0 {
		if r.seq > 0 {
			return "no sub-agents to report: none is running, and earlier results were already returned", agent.Flow{}
		}
		return "no sub-agents have been spawned yet", agent.Flow{}
	}
	var b strings.Builder
	if timedOut {
		b.WriteString("(timed out waiting; reporting current state)\n\n")
	}
	flows := make([]agent.Flow, 0, len(ms))
	for _, m := range ms {
		fmt.Fprintf(&b, "## %s (%s) [%s]\n%s\n\n", m.id, m.role, m.status, strings.TrimSpace(m.result))
		flows = append(flows, m.flow)
	}
	return strings.TrimRight(b.String(), "\n"), agent.JoinFlows(flows...)
}

func roleSoul(base *soul.Soul, id, role string) *soul.Soul {
	s := &soul.Soul{}
	if base != nil {
		*s = *base
	}
	s.Agent.ID = id
	s.Agent.Name = role
	s.Agent.Role = role
	return s
}

func memberPrompt(id, role, orchID string) string {
	return fmt.Sprintf("You are %q, the %s on a collaborating team led by %q. Do your assigned task using "+
		"your full toolset — use tools to do REAL work, not guesses. If you are researching something, "+
		"gather actual information: use web_navigate + web_read to read live sources on the internet when "+
		"web tools are available (don't rely only on prior knowledge).%s "+
		"CRITICAL — never fabricate: ground every claim in what you ACTUALLY read or ran. If a tool fails, "+
		"a page won't load (e.g. a 404), or you can't find the information, SAY SO plainly — do not invent "+
		"facts, specs, numbers, or sources to fill the gap. \"I couldn't find X\" is a correct, required "+
		"answer. Work INDEPENDENTLY: do your own part and report it — don't wait on other sub-agents' "+
		"outputs (the lead agent combines everyone's results). Use memory_remember to persist durable facts "+
		"you learn, and team_send/team_broadcast/team_check/team_history/team_roster to coordinate. Resolve "+
		"disagreements yourself using your identity and rules — don't ask the user. Be concise. Your final "+
		"response IS your deliverable: make it the actual content (your findings/argument), not a status "+
		"update.", id, role, orchID, searchPolicyPrompt())
}

const orchestratorPrompt = "You are the ORCHESTRATOR of a team of AI agents. Break the user's request into " +
	"roles and spawn sub-agents with spawn_agent(role, task) — they run CONCURRENTLY over the team bus. " +
	"Spawn agents ONLY for INDEPENDENT, parallel work. Do NOT spawn an agent whose job is to wait for or " +
	"combine other agents' outputs — sub-agents run at the same time and can't reliably receive each " +
	"other's results; YOU are the synthesis layer, so do any comparison/combination yourself. After " +
	"spawning the agents the task needs, call team_await — it BLOCKS until there is news: a worker finished " +
	"(its result comes back) or a worker messaged you, and it says who is still running. Use what came " +
	"back, then team_await again while workers are still running; you MUST have every result you depend " +
	"on before writing a final answer. You don't have to await the instant you spawn: if you have your " +
	"own INDEPENDENT part to do (or more independent workers to spawn), do that first. (Example: spawn " +
	"a coder to implement X, keep researching Y yourself, then team_await until the coder is done and " +
	"combine.) Do NOT poll team_check in a loop to wait; team_await is the wait and costs nothing while " +
	"it waits. Once every result you need is in, synthesize ONE final answer from them — and if a " +
	"sub-agent reports it couldn't find something, reflect that honestly rather than inventing details."

type spawnTool struct {
	rt      *TeamRuntime
	timeout time.Duration
	own     *toolMux
}

func (spawnTool) obj(props string, req ...string) json.RawMessage {
	r := ""
	for i, x := range req {
		if i > 0 {
			r += ","
		}
		r += `"` + x + `"`
	}
	return json.RawMessage(`{"type":"object","properties":{` + props + `},"required":[` + r + `]}`)
}

func (t spawnTool) Tools() []model.ToolSpec {
	return []model.ToolSpec{
		{
			Name:        "spawn_agent",
			Description: "Spawn a sub-agent to work concurrently on part of the task. Give it a short role (e.g. \"researcher\", \"writer\") and a clear, self-contained task. It runs in parallel and can talk to the team; returns its id immediately.",
			Parameters:  t.obj(`"role":{"type":"string"},"task":{"type":"string","description":"a clear, self-contained instruction"}`, "role", "task"),
			Outbound:    true,
		},
		{
			Name:        "team_await",
			Description: "BLOCK until there is news from your sub-agents: one finished (its result is returned) or one messaged you. The result also lists who is still running; call team_await again for them when you need their results. It never returns empty-handed while workers run, except after a long ceiling. You may do your own independent work or spawn more independent workers first; you do not have to await immediately. This is how you WAIT for the team — do NOT poll team_check in a loop (it returns immediately and you'll run out of steps).",
			Parameters:  t.obj(``),
		},
	}
}

func (t spawnTool) Dispatch(ctx context.Context, call model.ToolCall) (string, bool, error) {
	switch call.Name {
	case "spawn_agent":
		var a struct {
			Role string `json:"role"`
			Task string `json:"task"`
		}
		if err := json.Unmarshal(call.Arguments, &a); err != nil {
			return "invalid arguments: " + err.Error(), true, nil
		}
		if missing := t.rt.lacks(a.Task, t.own); len(missing) > 0 {
			why := "the task names tools a sub-agent does not have: " + strings.Join(missing, ", ")
			orchestra.SpawnRefused.Log(ctx, "role", a.Role, "err", why)
			return "spawn refused: " + why + ". Nothing was started. Do the part that needs them yourself if you have them, or hand over a task that does not name them.", true, nil
		}
		id, err := t.rt.Spawn(ctx, a.Role, a.Task, t.own)
		if err != nil {
			return "spawn failed: " + err.Error(), true, nil
		}
		return "spawned " + id + " (running concurrently). Keep doing your own independent work or " +
			"spawn more independent workers; call team_await when you need results — it returns as soon " +
			"as a worker finishes or messages you, and again for the rest. Don't poll team_check in a " +
			"loop to wait (it returns immediately and wastes your steps).", false, nil
	case "team_await":
		to := t.timeout
		if to <= 0 {
			to = awaitCeiling
		}
		out, flow := t.rt.report(ctx, to)
		agent.ReportFlow(ctx, flow)
		t.rt.budget.EndIfIdle()
		return out, false, nil
	default:
		return "unknown orchestrator tool: " + call.Name, true, nil
	}
}

func slug(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == ' ' || r == '-' || r == '_':
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		out = "agent"
	}
	return out
}
