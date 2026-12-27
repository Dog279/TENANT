package agent

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"regexp"
	"runtime/debug"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"tenant/internal/attach"
	"tenant/internal/logs"
	"tenant/internal/logs/event"
	"tenant/internal/memory/archive"
	"tenant/internal/memory/assemble"
	"tenant/internal/memory/compress"
	"tenant/internal/memory/episodic"
	"tenant/internal/memory/semantic"
	"tenant/internal/memory/soul"
	"tenant/internal/memory/userprofile"
	"tenant/internal/memory/working"
	"tenant/internal/model"
	"tenant/internal/model/toolfmt"
	"tenant/internal/runtrace"
)

const DefaultActiveRouteBudget = 250 * time.Millisecond

var activeRouteBudgetNS atomic.Int64

func SetActiveRouteBudget(d time.Duration) {
	if d <= 0 {
		activeRouteBudgetNS.Store(0)
		return
	}
	activeRouteBudgetNS.Store(int64(d))
}

func ActiveRouteBudget() time.Duration {
	if v := activeRouteBudgetNS.Load(); v > 0 {
		return time.Duration(v)
	}
	return DefaultActiveRouteBudget
}

var ErrLoopCeilingReached = errors.New("agent: plan loop ceiling reached")

var ErrTooManyValidationFailures = errors.New("agent: too many consecutive tool-call validation failures")

var ErrOscillationDetected = errors.New("agent: oscillation detected — identical tool call repeated")

const DefaultRepeatGuard = 8

var repeatGuard atomic.Int64

func init() { repeatGuard.Store(DefaultRepeatGuard) }

func SetRepeatGuard(n int) {
	if n == 0 {
		n = DefaultRepeatGuard
	}
	repeatGuard.Store(int64(n))
}

func RepeatGuard() int { return int(repeatGuard.Load()) }

type Config struct {
	AgentID                string
	SessionID              string
	Origin                 string
	Router                 *model.Router
	Soul                   *soul.Soul
	SoulLive               *soul.Live
	Working                *working.Set
	Archive                *archive.Writer
	Episodic               *episodic.Store
	Semantic               *semantic.Store
	Tools                  ToolRegistry
	Dispatcher             ToolDispatcher
	ConfirmSensitiveEgress func(ctx context.Context, action, detail string) bool
	StaysInternal          func(call model.ToolCall) bool
	InboundFlow            Flow
	Runs                   *runtrace.Store
	Assembler              *assemble.Assembler

	Logger       *slog.Logger
	PlannerRole  model.Role
	RouteHook    RouteHook
	Judge        Judge
	RouteActive  RouteActive
	RouteSticky  RouteSticky
	EmbedderRole model.Role
	SystemPrompt string

	Observer func(Event)
	Stream   bool

	Skills SkillRetriever

	Compactor Compactor

	UserProfile *userprofile.Profile

	RenderProjectSME func() string

	RenderAgents func() string

	Stopping func() bool

	OnEpisode func(ctx context.Context, ep *episodic.Episode)

	OnSessionLoad func()

	TitlesUntil context.Context
	TitlesOn    func() bool

	EpisodeVisibility string

	LazyTools *bool

	PerTurnToolRanking bool

	Attachments *attach.Store
}

type RouteRequest struct {
	AgentID       string
	SessionID     string
	UserQuery     string
	Surface       RouteSurface
	Override      RouteOverride
	Active        bool
	PlannerRole   model.Role
	PreviousRole  model.Role
	StickyRole    model.Role
	ContextTokens int
	ContextKnown  bool
}

type RouteObservation struct {
	Text                 string
	Tags                 []string
	Role                 model.Role
	Applied              bool
	StickySession        bool
	ConstrainProfiles    bool
	AllowedProfiles      map[string]string
	ExpectedProfileID    string
	ExpectedProviderKind string
	EffortHint           string
}

type RouteHook func(context.Context, RouteRequest) RouteObservation

type RouteActive func(RouteRequest) bool

type RouteSticky func(RouteRequest) bool

type RouteSurface string

const (
	RouteSurfaceTUI       RouteSurface = "tui"
	RouteSurfaceDashboard RouteSurface = "dashboard"
	RouteSurfaceRelay     RouteSurface = "relay"
	RouteSurfaceCron      RouteSurface = "cron"
	RouteSurfacePeer      RouteSurface = "peer"
	RouteSurfaceResearch  RouteSurface = "research"
)

func (s RouteSurface) Interactive() bool {
	return s == RouteSurfaceTUI || s == RouteSurfaceDashboard
}

type RouteOverride string

const (
	RouteOverrideBig   RouteOverride = "big"
	RouteOverrideLocal RouteOverride = "local"
)

func ParseRoutePrefix(query string) (string, RouteOverride) {
	trimmed := strings.TrimSpace(query)
	fields := strings.Fields(trimmed)
	if len(fields) == 0 {
		return query, ""
	}
	var override RouteOverride
	switch fields[0] {
	case "!big":
		override = RouteOverrideBig
	case "!local":
		override = RouteOverrideLocal
	default:
		return query, ""
	}
	return strings.TrimSpace(strings.TrimPrefix(trimmed, fields[0])), override
}

type Compactor interface {
	Compact(ctx context.Context, msgs []working.Message) ([]working.Message, bool, error)
}

type SkillCard struct {
	Name        string
	Description string
	Recipe      string
}

type SkillRetriever interface {
	RetrieveSkills(ctx context.Context, embedding []float32, k int) ([]SkillCard, error)
}

type Agent struct {
	cfg                       Config
	judgeRetryAt              atomic.Int64
	callSeq                   atomic.Uint64
	egressBlocked             atomic.Int64
	log                       *slog.Logger
	evlog                     string
	plannerRole, embedderRole model.Role

	turnMu sync.RWMutex

	injectMu   sync.Mutex
	injections []injection
	iterCancel context.CancelFunc

	router atomic.Pointer[model.Router]

	turnTrace      atomic.Pointer[string]
	conversationID atomic.Pointer[string]
	session        atomic.Pointer[string]
	ctxSnap        atomic.Pointer[contextSnap]

	warnedGates map[string]bool

	stickyTools []string

	compaction *hysteresis
	infoFlow   *infoFlowTracker
	titles     titleCalls
	fixed      atomic.Pointer[fixedPart]

	routeMu            sync.Mutex
	previousRoute      model.Role
	stickyRoute        model.Role
	routeContextTokens int
	routeContextBytes  int
	routeContextKnown  bool
}

func (a *Agent) Router() *model.Router { return a.router.Load() }

func (a *Agent) SetRouter(r *model.Router) {
	if r != nil {
		a.router.Store(r)
	}
}

func (a *Agent) soul() *soul.Soul {
	if a.cfg.SoulLive != nil {
		return a.cfg.SoulLive.Load()
	}
	return a.cfg.Soul
}

func (a *Agent) stablePrompt(lazy bool, profile model.Profile) string {
	if !lazy {
		return a.systemPrompt()
	}
	tools, _ := filterGatedTools(a.cfg.Tools.All(), profile)
	p := a.cfg.SystemPrompt + renderToolCatalog(tools, catalogBudget(profile))
	if a.cfg.RenderAgents != nil {
		p += a.cfg.RenderAgents()
	}
	return p
}

func (a *Agent) systemPrompt() string {
	if a.cfg.RenderAgents == nil {
		return a.cfg.SystemPrompt
	}
	return a.cfg.SystemPrompt + a.cfg.RenderAgents()
}

func (a *Agent) projectSME() string {
	if a.cfg.RenderProjectSME == nil {
		return ""
	}
	return a.cfg.RenderProjectSME()
}

func (a *Agent) promptTop(own *soul.Soul) (held *soul.Soul, userProfile, projectSME, goalHeader string) {
	return cmp.Or(own, a.soul()), a.cfg.UserProfile.Render(), a.projectSME(),
		compress.ExtractGoalHeader(latestSummaryContent(a.cfg.Working.Messages()))
}

func (a *Agent) Interject(msg string) { a.InterjectWithImages(msg, nil) }

func (a *Agent) Attachments() *attach.Store { return a.cfg.Attachments }

type injection struct {
	text   string
	images []model.Image
}

func (a *Agent) InterjectWithImages(msg string, images []model.Image) {
	msg = strings.TrimSpace(msg)
	if msg == "" && len(images) == 0 {
		return
	}
	if msg == "" {
		msg = "(image)"
	}
	a.injectMu.Lock()
	a.injections = append(a.injections, injection{text: msg, images: images})
	cancel := a.iterCancel
	a.injectMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (a *Agent) setIterCancel(box *Inbox, c context.CancelFunc) {
	if box != nil {
		if box.setWake(c) && c != nil {
			c()
		}
		return
	}
	a.injectMu.Lock()
	a.iterCancel = c
	a.injectMu.Unlock()
}

func (a *Agent) takeInjections() []injection {
	a.injectMu.Lock()
	defer a.injectMu.Unlock()
	out := a.injections
	a.injections = nil
	return out
}

func (a *Agent) hasInjections(box *Inbox) bool {
	if box != nil {
		return len(box.Waiting()) > 0
	}
	a.injectMu.Lock()
	defer a.injectMu.Unlock()
	return len(a.injections) > 0
}

func New(cfg Config) (*Agent, error) {
	if cfg.AgentID == "" {
		return nil, errors.New("agent: AgentID required")
	}
	if cfg.Attachments == nil && cfg.Archive != nil {
		cfg.Attachments = attach.NewStore(cfg.Archive.BaseDir())
	}
	if cfg.Router == nil {
		return nil, errors.New("agent: Router required")
	}
	if cfg.Working == nil {
		return nil, errors.New("agent: Working set required")
	}
	if cfg.Tools == nil {
		return nil, errors.New("agent: Tools registry required")
	}
	if cfg.Dispatcher == nil {
		return nil, errors.New("agent: Dispatcher required")
	}
	if cfg.SessionID == "" {
		cfg.SessionID = newSessionID()
	}
	log := cfg.Logger
	if log == nil {
		log = slog.Default()
	}
	pr := cfg.PlannerRole
	if pr == "" {
		pr = model.RolePlanner
	}
	er := cfg.EmbedderRole
	if er == "" {
		er = model.RoleEmbedder
	}
	a := &Agent{
		cfg: cfg, log: log, evlog: cmp.Or(logs.SourceOf(log), Turns.Log), plannerRole: pr, embedderRole: er,
		compaction: newCompactionHysteresis(), infoFlow: newInfoFlowTracker(),
	}
	a.infoFlow.adopt(cfg.InboundFlow.results)
	a.router.Store(cfg.Router)
	return a, nil
}

func (a *Agent) FlowFor(text string) Flow {
	return Flow{results: a.infoFlow.quotedByText(text)}
}

type TurnRequest struct {
	UserQuery     string
	Images        []model.Image
	RouteSurface  RouteSurface
	RouteOverride RouteOverride
	LoopCeiling   int
	Meta          map[string]any
	NoJudge       bool
	ParentTraceID string
	TraceID       string
	Inbox         *Inbox
	Soul          *soul.Soul
	Skills        SkillRetriever
}

type TurnQueueEntry struct {
	Position int
	Source   RouteSurface
	Age      time.Duration
	ETA      time.Duration
}

type TurnQueueStatus struct {
	Depth        int
	OldestAge    time.Duration
	Entries      []TurnQueueEntry
	ActiveSource string
}

type TurnResult struct {
	TraceID      string
	Response     string
	ToolTrace    []ToolCallResult
	Iterations   int
	Tokens       int
	Reports      []assemble.BudgetReport
	Truncated    bool
	Error        error
	SkillsTokens int
}

type conversationKey struct{}

func WithConversation(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, conversationKey{}, id)
}

func Conversation(ctx context.Context) string {
	id, _ := ctx.Value(conversationKey{}).(string)
	return id
}

type contextIDKey struct{}

func WithContextID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, contextIDKey{}, id)
}

func ContextID(ctx context.Context) string {
	id, _ := ctx.Value(contextIDKey{}).(string)
	return id
}

type callerKey struct{}

func WithCaller(ctx context.Context, agentID string) context.Context {
	return context.WithValue(ctx, callerKey{}, agentID)
}

func Caller(ctx context.Context) string {
	id, _ := ctx.Value(callerKey{}).(string)
	return id
}

type resultCapKey struct{}

func WithResultCap(ctx context.Context, maxTokens int) context.Context {
	return context.WithValue(ctx, resultCapKey{}, maxTokens)
}

func ResultRoom(ctx context.Context, sensitive bool) int {
	maxTokens, ok := ctx.Value(resultCapKey{}).(int)
	if !ok {
		return 0
	}
	limit, _ := resultLimit(maxTokens, sensitive)
	return limit
}

type skillSourceKey struct{}

func WithSkillSource(ctx context.Context, r SkillRetriever) context.Context {
	if r == nil {
		return ctx
	}
	return context.WithValue(ctx, skillSourceKey{}, r)
}

func SkillSource(ctx context.Context) SkillRetriever {
	r, _ := ctx.Value(skillSourceKey{}).(SkillRetriever)
	return r
}

func (a *Agent) skillsFor(req TurnRequest) SkillRetriever {
	if req.Skills != nil {
		return req.Skills
	}
	return a.cfg.Skills
}

func (a *Agent) turnContext(ctx context.Context, span *runtrace.Span, skills SkillRetriever) context.Context {
	ctx = WithContextID(ctx, a.ConversationID())
	ctx = WithSkillSource(WithCaller(runtrace.WithSpan(ctx, span), a.cfg.AgentID), skills)
	return WithConversation(ctx, a.SessionID())
}

const compactionPoll = 20 * time.Millisecond

type operatorKey struct{}

func ByOperator(ctx context.Context) context.Context {
	return context.WithValue(ctx, operatorKey{}, true)
}

func FromOperator(ctx context.Context) bool {
	v, _ := ctx.Value(operatorKey{}).(bool)
	return v
}

func (a *Agent) Turn(ctx context.Context, req TurnRequest) (res *TurnResult, err error) {
	if err := a.awaitCompaction(ctx); err != nil {
		return nil, err
	}
	defer a.turnMu.RUnlock()
	session := a.SessionID()
	a.taskStarted()
	defer func() { a.taskEnded(ctx, session, res, err) }()
	return a.turn(context.WithValue(model.ClearScriptCall(ctx), fromScriptKey{}, false), req)
}

func (a *Agent) awaitCompaction(ctx context.Context) error {
	for !a.turnMu.TryRLock() {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(compactionPoll):
		}
	}
	return nil
}

func (a *Agent) turn(ctx context.Context, req TurnRequest) (result *TurnResult, err error) {
	if req.RouteSurface.Interactive() {
		query, prefixOverride := ParseRoutePrefix(req.UserQuery)
		req.UserQuery = query
		if req.RouteOverride == "" {
			req.RouteOverride = prefixOverride
		}
	}
	if req.UserQuery == "" && len(req.Images) > 0 {
		req.UserQuery = "(image)"
	}
	if req.UserQuery == "" {
		return nil, errors.New("agent: TurnRequest.UserQuery required")
	}
	traceID := req.TraceID
	if traceID == "" {
		traceID = runtrace.NewID()
	}
	a.turnTrace.Store(&traceID)
	defer a.turnTrace.Store(nil)
	span := runtrace.NewSpan(traceID)
	span.SetModel(string(a.plannerRole), "unresolved")
	ctx = a.turnContext(ctx, span, a.skillsFor(req))
	result = &TurnResult{TraceID: traceID}
	started := time.Now().UTC()
	source := string(req.RouteSurface)
	if source == "" {
		source = "headless"
	}
	run := runtrace.Run{
		TraceID: traceID, ParentTraceID: req.ParentTraceID, AgentID: a.cfg.AgentID, SessionID: a.SessionID(),
		Source: source, StartedAt: started,
	}
	if a.cfg.Runs != nil {
		if startErr := a.cfg.Runs.Start(ctx, run); startErr != nil {
			RunRecordFailed.Log(a.ev(ctx), "op", "start", "trace_id", traceID, "err", startErr)
		}
		defer func() {
			completed := time.Now().UTC()
			run.CompletedAt = &completed
			run.LatencyMS = completed.Sub(started).Milliseconds()
			span.Apply(&run)
			switch {
			case err != nil:
				run.Outcome, run.ErrorClass = "error", runErrorClass(err)
			case result != nil && result.Error != nil:
				run.Outcome, run.ErrorClass = "error", runErrorClass(result.Error)
			case result != nil && result.Truncated:
				run.Outcome = "partial"
			default:
				run.Outcome = "success"
			}
			finishCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if finishErr := a.cfg.Runs.Finish(finishCtx, run); finishErr != nil {
				RunRecordFailed.Log(a.ev(ctx), "op", "finish", "trace_id", traceID, "err", finishErr)
			}
		}()
	}
	a.emit(Event{Kind: EventTurnStart, TraceID: traceID, ParentTraceID: req.ParentTraceID, Text: req.UserQuery})
	defer func() {
		think, tools := span.Phases()
		end := Event{Kind: EventTurnEnd, TraceID: traceID, Duration: time.Since(started).Round(time.Millisecond),
			Think: think.Round(time.Millisecond), Tools: tools.Round(time.Millisecond)}
		failure := err
		if failure == nil && result != nil && !result.Truncated && !errors.Is(result.Error, context.Canceled) {
			failure = result.Error
		}
		if failure != nil {
			end.IsErr, end.Text = true, failure.Error()
		}
		a.emit(end)
	}()
	activeRouteDeadline := time.Now().Add(ActiveRouteBudget())
	var routeState *turnRouteState
	var routeDeadline time.Time
	var routeReq RouteRequest
	joinRoute := false
	routeStickySession := false
	if a.cfg.RouteHook != nil {
		previous, sticky, contextTokens, contextKnown := a.routeSnapshot(
			a.cfg.Working.Messages(), req.UserQuery,
		)
		routeReq = RouteRequest{
			AgentID: a.cfg.AgentID, SessionID: a.SessionID(), UserQuery: req.UserQuery,
			Surface: req.RouteSurface, Override: req.RouteOverride,
			PlannerRole:  a.plannerRole,
			PreviousRole: previous, StickyRole: sticky,
			ContextTokens: contextTokens, ContextKnown: contextKnown,
		}
		joinRoute = a.routeActive(ctx, routeReq)
		routeReq.Active = joinRoute
		if joinRoute {
			routeDeadline = activeRouteDeadline
			routeStickySession = a.routeSticky(ctx, routeReq)
		}
		routeState = &turnRouteState{store: a.cfg.Episodic, evlog: a.evlog, agent: a.cfg.AgentID, ready: make(chan routeReady, 1)}
		routeCtx := context.WithoutCancel(ctx)
		cancelRoute := func() {}
		if joinRoute {
			routeCtx, cancelRoute = context.WithDeadline(routeCtx, routeDeadline)
		}
		go func() {
			defer cancelRoute()
			a.runRouteHook(routeCtx, routeReq, routeState)
		}()
	}

	router := a.Router()
	planner, profile, err := router.LLMForRole(ctx, a.plannerRole)
	if err != nil {
		return nil, fmt.Errorf("agent: resolve planner role: %w", err)
	}
	embedder, _, err := router.EmbedderForRole(ctx, a.embedderRole)
	if err != nil {
		return nil, fmt.Errorf("agent: resolve embedder role: %w", err)
	}

	now := time.Now().UTC()
	userMsg := working.Message{Role: "user", Content: req.UserQuery, Images: req.Images, Timestamp: now, Meta: req.Meta}
	a.cfg.Working.Append(userMsg)
	userMeta := imagesMeta(req.Images)
	for k, v := range req.Meta {
		if userMeta == nil {
			userMeta = map[string]any{}
		}
		userMeta[k] = v
	}
	a.archiveEvent(ctx, archive.Event{
		Timestamp: now, AgentID: a.cfg.AgentID, SessionID: a.SessionID(),
		Role: "user", Content: req.UserQuery, Metadata: userMeta,
	})
	jt := a.startJudge(ctx, req)

	queryEmbedding, err := a.embedQuery(ctx, embedder, req.UserQuery)
	if err != nil {
		EmbedFailed.Log(a.ev(ctx), "agent", a.cfg.AgentID, "err", err)
	}

	selectedRole := a.plannerRole
	if joinRoute && routeState != nil {
		if obs, ok := routeState.await(routeDeadline); ok {
			routeStickySession = routeStickySession || obs.StickySession
			if obs.Applied && obs.Role != "" {
				if routed, routedProfile, routeErr := resolveRoutedRole(ctx, router, obs, routeDeadline); routeErr != nil {
					RoutedRoleUnavailable.Log(a.ev(ctx), "agent", a.cfg.AgentID, "role", obs.Role, "err", routeErr)
					routeState.appendTags("route:routing_error=true")
				} else {
					planner, profile = routed, routedProfile
					selectedRole = obs.Role
				}
			}
		}
	}
	a.noteRouteSelection(selectedRole)
	modelName := profile.Model
	if modelName == "" {
		modelName = profile.ID
	}
	provider := profile.ProviderKind
	if provider == "" {
		provider = profile.Backend
	}
	span.SetModel(modelName, provider)

	availableTools, err := a.cfg.Tools.Search(ctx, queryEmbedding, profile.MaxToolsPerCall)
	if err != nil {
		return nil, fmt.Errorf("agent: tool search: %w", err)
	}
	wholeCatalog := len(availableTools) >= len(a.cfg.Tools.All())
	lazy, loaded := a.lazyOn(profile), map[string]bool{}
	availableTools, wholeCatalog = a.lazyWorkingSet(lazy, availableTools, wholeCatalog)
	availableTools, droppedGated := filterGatedTools(availableTools, profile)
	a.warnUnknownGateDrops(ctx, droppedGated, profile)
	stickNote := ""
	if !a.cfg.PerTurnToolRanking && !wholeCatalog {
		reused := len(a.stickyTools) > 0
		var added, dropped int
		availableTools, added, dropped = a.stickToolSet(availableTools, profile)
		switch {
		case reused && added == 0 && dropped == 0:
			stickNote = fmt.Sprintf("; sticky set reused (%d tools)", len(availableTools))
		case reused:
			stickNote = fmt.Sprintf("; sticky set +%d −%d (%d tools)", added, dropped, len(availableTools))
		}
	}
	availableTools = model.MinifyToolSchemas(availableTools)
	lazy = a.reachOn(lazy, availableTools, profile)

	asm := a.cfg.Assembler
	if asm == nil {
		asm = assemble.New(assemble.NewLLMCounter(planner))
	}

	sysPrompt := a.stablePrompt(lazy, profile)
	skillsSection, availableTools := a.turnSkills(ctx, a.skillsFor(req), queryEmbedding, profile, availableTools)
	a.noteToolSurface(lazy, availableTools, wholeCatalog, stickNote, profile)
	sysPrompt += skillsSection
	result.SkillsTokens = len(skillsSection) / toolResultCharsPerToken

	heldSoul, userProfile, projectSME, goalHeader := a.promptTop(req.Soul)

	defer func() {
		if result == nil || a.cfg.Compactor == nil || ctx.Err() != nil || len(result.Reports) == 0 {
			return
		}
		last := result.Reports[len(result.Reports)-1]
		if a.compaction.shouldCompact(last.WorkingUsageFrac) {
			a.compactWorking(ctx)
		}
	}()
	consecutiveValidationFailures := 0
	var lastToolSig string
	repeatRuns := 0
	var stuckErr error
	overflowCompacted, lastReq := false, assemble.Request{}
	ceiling := profile.PlanLoopCeiling
	if req.LoopCeiling != 0 {
		ceiling = req.LoopCeiling
	}
	unlimitedLoop := ceiling <= 0
	var notRun []ToolCallResult

	for iter := 1; unlimitedLoop || iter <= ceiling; iter++ {
		notRun = a.feedNotRun(ctx, notRun)
		if err := ctx.Err(); err != nil {
			if a.cfg.Stopping != nil && a.cfg.Stopping() {
				a.archiveEvent(ctx, archive.Event{
					Timestamp: time.Now().UTC(), AgentID: a.cfg.AgentID, SessionID: a.SessionID(),
					Role: "system", Content: "turn interrupted: Tenant stopped",
					Metadata: map[string]any{"kind": "turn_interrupted", "reason": "stop", "tools_run": len(result.ToolTrace)},
				})
				result.Error = err
				return result, nil
			}
			if len(result.ToolTrace) > 0 {
				salCtx, salCancel := context.WithTimeout(context.Background(), 30*time.Second)
				if final, _, ferr := a.synthesizeFinal(salCtx, planner, asm, lastReq, now, err); ferr == nil && strings.TrimSpace(final) != "" {
					result.Response = final
					result.Truncated = true
					a.emit(Event{Kind: EventFinal, Iter: iter, Text: final})
					salCancel()
					return result, nil
				}
				salCancel()
			}
			result.Error = err
			return result, nil
		}

		a.foldInjections(ctx, req.Inbox, iter, jt)

		result.Iterations = a.startStep(iter)

		iterTools := a.scriptStubs(availableTools, profile)
		if lazy {
			iterTools = a.scriptStubs(a.buildLazyTools(availableTools, loaded, profile), profile)
		}

		lastReq = assemble.Request{
			Profile:       profile,
			Soul:          heldSoul,
			SystemPrompt:  sysPrompt,
			UserProfile:   userProfile,
			ProjectSME:    projectSME,
			GoalHeader:    goalHeader,
			Tools:         iterTools,
			Working:       a.cfg.Working,
			EpisodicStore: a.cfg.Episodic,
			SemanticStore: a.cfg.Semantic,
			Query:         assemble.RetrievalQuery{Embedding: queryEmbedding},
			AgentID:       a.cfg.AgentID,
		}
		assembled, err := asm.Assemble(ctx, lastReq)
		if err != nil {
			return nil, fmt.Errorf("agent: assemble iter=%d: %w", iter, err)
		}
		result.Tokens = assembled.BudgetReport.Total
		result.Reports = append(result.Reports, assembled.BudgetReport)
		br := assembled.BudgetReport
		contextUpper := estimateAssembledContextUpper(assembled.Messages, iterTools)
		a.noteRouteContext(max(br.Total, contextUpper), estimateRouteContextBytes(a.cfg.Working.Messages()))
		sent := a.noteBudget(iter, br, result.SkillsTokens, profile)

		iterCtx, iterCancel := context.WithCancel(ctx)
		a.setIterCancel(req.Inbox, iterCancel)
		thinkStart := a.thinking(iter)
		resp, err := a.plan(iterCtx, planner, profile.ToolFormat, iter, model.GenerateRequest{
			Messages: assembled.Messages,
			Tools:    iterTools,
		})
		a.thought(ctx, iter, thinkStart, err)
		a.setIterCancel(req.Inbox, nil)
		iterCancel()

		if ctx.Err() != nil {
			result.Error = ctx.Err()
			return result, nil
		}
		if a.hasInjections(req.Inbox) {
			iter--
			continue
		}
		if err != nil {
			if errors.Is(err, model.ErrContextOverflow) && !overflowCompacted && a.cfg.Compactor != nil {
				overflowCompacted = true
				a.emit(Event{Kind: EventError, Iter: iter, Text: "context overflow — compacting and retrying: " + err.Error()})
				a.compactWorking(ctx)
				iter--
				continue
			}
			a.emit(Event{Kind: EventError, Iter: iter, Text: err.Error()})
			return nil, fmt.Errorf("agent: planner generate iter=%d: %w", iter, err)
		}
		a.noteUsage(sent, span, iter, resp.Usage)
		if resp.Text != "" {
			a.emit(Event{Kind: EventAssistant, Iter: iter, Text: resp.Text})
		}

		asstMsg := working.Message{
			Role:      "assistant",
			Content:   resp.Text,
			ToolCalls: resp.ToolCalls,
			Timestamp: time.Now().UTC(),
		}
		a.cfg.Working.Append(asstMsg)
		a.archiveAssistant(ctx, resp)
		if joinRoute && routeStickySession && len(resp.ToolCalls) > 0 {
			a.pinRoute(selectedRole)
		}

		if len(resp.ToolCalls) == 0 {
			if strings.TrimSpace(resp.Text) == "" && len(result.ToolTrace) > 0 {
				EmptyFinal.Log(a.ev(ctx), "agent", a.cfg.AgentID, "iter", iter, "tools_called", len(result.ToolTrace))
				final, at, ferr := a.synthesizeFinal(ctx, planner, asm, lastReq, now, nil)
				if ferr == nil && strings.TrimSpace(final) != "" {
					result.Response = final + a.judgeForced(ctx, jt, iter, result.ToolTrace, final, at, span)
					a.emit(Event{Kind: EventFinal, Iter: iter, Text: result.Response})
					a.persistEpisode(ctx, episodePrompt(req), final, result.ToolTrace, queryEmbedding, embedder, routeState)
					return result, nil
				}
			}
			note := ""
			if jt != nil {
				var nudge string
				nudge, note = a.judgeFinal(ctx, jt, iter, true, result.ToolTrace, resp.Text, asstMsg.Timestamp, span)
				if nudge != "" {
					ts := time.Now().UTC()
					a.cfg.Working.Append(working.Message{Role: "user", Content: judgeNudgePrefix + nudge, Timestamp: ts})
					a.archiveEvent(ctx, archive.Event{
						Timestamp: ts, AgentID: a.cfg.AgentID, SessionID: a.SessionID(),
						Role: "user", Content: nudge, Metadata: map[string]any{"kind": archive.KindJudgeNudge},
					})
					iter--
					continue
				}
			}
			result.Response = resp.Text + note
			a.emit(Event{Kind: EventFinal, Iter: iter, Text: result.Response})
			a.persistEpisode(ctx, episodePrompt(req), resp.Text, result.ToolTrace, queryEmbedding, embedder, routeState)
			return result, nil
		}

		resp.ToolCalls, notRun = a.trimReplyCalls(ctx, iter, resp.ToolCalls, profile)
		if lazy {
			if loads, rest := splitLoadToolCalls(resp.ToolCalls); len(loads) > 0 {
				for _, call := range loads {
					a.emit(Event{Kind: EventToolCall, Iter: iter, Tool: call.Name, ToolCallID: call.ID, Args: string(call.Arguments)})
					a.handleMetaTool(ctx, call, loaded, iterTools, profile)
				}
				resp.ToolCalls = rest
				if len(resp.ToolCalls) == 0 {
					continue
				}
			}
		}

		allInvalid := true
		validCalls := make([]model.ToolCall, 0, len(resp.ToolCalls))
		callFlows := make([]Flow, 0, len(resp.ToolCalls))
		var refusedCalls map[int]ToolCallResult
		for _, call := range resp.ToolCalls {
			call = unstringifyArgs(call, a.cfg.Tools)
			ad := a.admit(ctx, span, profile, call, "", len(validCalls) == 0)
			switch {
			case ad.invalid != nil:
				a.feedValidationError(ctx, iter, call, ad.invalid)
				continue
			case ad.blocked != nil:
				a.feedBlocked(ctx, iter, *ad.blocked, profile)
				continue
			case ad.settled != nil:
				refusedCalls = map[int]ToolCallResult{0: *ad.settled}
			}
			allInvalid = false
			validCalls = append(validCalls, call)
			callFlows = append(callFlows, ad.flow)
		}
		if allInvalid {
			consecutiveValidationFailures++
			if consecutiveValidationFailures >= 2 {
				a.feedNotRun(ctx, notRun)
				result.Error = ErrTooManyValidationFailures
				return result, nil
			}
			continue
		}
		consecutiveValidationFailures = 0

		parallel := profile.MaxParallelTools
		if parallel <= 0 {
			parallel = 1
		}
		for _, call := range validCalls {
			a.emit(Event{Kind: EventToolCall, Iter: iter, Tool: call.Name, Host: callHost(call), ToolCallID: call.ID, Args: string(call.Arguments)})
		}
		toolStart := time.Now()
		batchCtx, scripts := a.withScriptCalls(WithResultCap(a.ev(ctx), profile.ToolResultCap()), iter, span, profile)
		batchResults := dispatchBatch(batchCtx, validCalls, callFlows, refusedCalls, parallel, a.cfg.Dispatcher)
		result.ToolTrace = append(result.ToolTrace, scripts.taken()...)
		seen := make([]string, 0, len(batchResults))
		span.AddToolTime(time.Since(toolStart))
		for _, br := range batchResults {
			br, _ = a.settle(ctx, iter, span, br, "")
			result.ToolTrace = append(result.ToolTrace, br)
			seen = append(seen, fmt.Sprintf("%q %q %q %q", br.Call.Name, br.Call.Arguments, a.feedToolResult(ctx, br, profile.ToolResultCap(), a.canReadOn(profile)), imagePaths(br.Images)))
		}

		if sig := roundSignature(seen); sig != "" && sig == lastToolSig {
			if limit := RepeatGuard(); limit > 0 && repeatRuns+2 >= limit {
				Oscillating.Log(a.ev(ctx), "agent", a.cfg.AgentID, "iter", iter, "identical_runs", repeatRuns+2)
				a.emit(Event{Kind: EventError, Iter: iter, Text: "stuck repeating the same tool call — synthesizing from gathered results"})
				stuckErr = ErrOscillationDetected
				break
			}
			repeatRuns++
		} else {
			repeatRuns = 0
			lastToolSig = sig
		}
	}

	a.feedNotRun(ctx, notRun)
	loopErr := cmp.Or(stuckErr, ErrLoopCeilingReached)
	final, at, err := a.synthesizeFinal(ctx, planner, asm, lastReq, now, loopErr)
	if err != nil {
		result.Error = fmt.Errorf("%w; forced synthesis also failed: %v", loopErr, err)
		a.emit(Event{Kind: EventError, Text: result.Error.Error()})
		return result, nil
	}
	result.Response = final + a.judgeForced(ctx, jt, 0, result.ToolTrace, final, at, span)
	result.Truncated = true
	result.Error = loopErr
	if stuckErr != nil {
		a.emit(Event{Kind: EventStuck, Text: result.Response})
	} else {
		a.emit(Event{Kind: EventTruncated, Text: result.Response})
	}
	a.persistEpisode(ctx, episodePrompt(req), final, result.ToolTrace, queryEmbedding, nil, routeState)
	return result, nil
}

func (a *Agent) microcompact(ctx context.Context, msgs []working.Message) ([]working.Message, bool) {
	mc, ok := a.cfg.Compactor.(interface {
		Microcompact([]working.Message) ([]working.Message, bool, error)
	})
	if !ok {
		return msgs, false
	}
	out, changed, err := mc.Microcompact(msgs)
	if err != nil {
		CompactFailed.Log(a.ev(ctx), "agent", a.cfg.AgentID, "stage", "microcompaction", "err", err)
		return msgs, false
	}
	return out, changed
}

func (a *Agent) runCompact(ctx context.Context, msgs []working.Message) ([]working.Message, bool, error) {
	if ac, ok := a.cfg.Compactor.(interface {
		CompactWithArchive(context.Context, []working.Message, *archive.Reader, string, string) ([]working.Message, bool, error)
	}); ok {
		var rdr *archive.Reader
		if a.cfg.Archive != nil {
			rdr = a.cfg.Archive.Reader()
		}
		return ac.CompactWithArchive(ctx, msgs, rdr, a.cfg.AgentID, a.SessionID())
	}
	return a.cfg.Compactor.Compact(ctx, msgs)
}

func (a *Agent) compactWorking(ctx context.Context) {
	if a.cfg.Compactor == nil {
		return
	}
	msgs := a.cfg.Working.Messages()
	origLen := len(msgs)
	msgs, microChanged := a.microcompact(ctx, msgs)
	out, changed, err := a.runCompact(ctx, msgs)
	if err != nil {
		CompactFailed.Log(a.ev(ctx), "agent", a.cfg.AgentID, "stage", "summary", "err", err)
		if microChanged {
			a.cfg.Working.Replace(msgs)
			a.rebaseContext(true)
		}
		return
	}
	if changed {
		msgs = out
	}
	if !changed && !microChanged {
		return
	}
	a.cfg.Working.Replace(msgs)
	a.rebaseContext(true)
	a.stickyTools = nil
	a.emit(Event{Kind: EventCompact, Text: fmt.Sprintf("%d → %d messages", origLen, len(msgs))})
}

func (a *Agent) stickToolSet(ranked []model.ToolSpec, profile model.Profile) (merged []model.ToolSpec, added, dropped int) {
	merged = make([]model.ToolSpec, 0, len(a.stickyTools)+len(ranked))
	seen := make(map[string]bool, cap(merged))
	for _, name := range a.stickyTools {
		if spec, ok := a.cfg.Tools.Get(name); ok && !seen[name] {
			seen[name] = true
			merged = append(merged, spec)
		}
	}
	prev := maps.Clone(seen)
	for _, s := range ranked {
		if !seen[s.Name] {
			seen[s.Name] = true
			merged = append(merged, s)
		}
	}
	merged, _ = filterGatedTools(merged, profile)
	names := make([]string, len(merged))
	for i, s := range merged {
		names[i] = s.Name
		if !prev[s.Name] {
			added++
		}
	}
	dropped = len(a.stickyTools) - (len(merged) - added)
	a.stickyTools = names
	return merged, added, dropped
}

func (a *Agent) stickTool(name string) {
	if a.cfg.PerTurnToolRanking || slices.Contains(a.stickyTools, name) {
		return
	}
	a.stickyTools = append(a.stickyTools, name)
}

func (a *Agent) noteToolSurface(lazy bool, offered []model.ToolSpec, wholeCatalog bool, stickNote string, profile model.Profile) {
	var text string
	if rr, ok := a.cfg.Tools.(RankingReporter); ok {
		ranked, surfaced, catalog, reason, have := rr.RankingStatus()
		switch {
		case !have:
			return
		case ranked:
			text = fmt.Sprintf("tool ranking ON — %d of %d enabled tools surfaced this turn%s", surfaced, catalog, stickNote)
		default:
			text = rankingOffNote(catalog, reason, !wholeCatalog, len(offered), stickNote)
		}
	} else if all := a.cfg.Tools.All(); len(offered) < len(all) {
		text = fmt.Sprintf("ranked: %d of %d tools surfaced this turn%s", len(offered), len(all), stickNote)
	} else {
		return
	}
	if lazy {
		offered = a.buildLazyTools(offered, nil, profile)
	}
	names := make([]string, len(offered))
	for i, s := range offered {
		names[i] = s.Name
	}
	a.emit(Event{Kind: EventToolCatalog, Text: text + "; offered: " + strings.Join(names, ", ")})
}

const replyCallCeiling = 32

func (a *Agent) trimReplyCalls(ctx context.Context, iter int, calls []model.ToolCall, profile model.Profile) ([]model.ToolCall, []ToolCallResult) {
	limit := max(replyCallCeiling, profile.MaxParallelTools)
	kept := make([]model.ToolCall, 0, min(len(calls), limit))
	var notRun []ToolCallResult
	first := make(map[string]string, len(calls))
	repeats, over := 0, 0
	for _, c := range calls {
		key := c.Name + "\x00" + compactArgs(unstringifyArgs(c, a.cfg.Tools).Arguments)
		var note string
		switch id, dup := first[key]; {
		case dup:
			repeats++
			note = fmt.Sprintf("not run: this call repeats %s (call %s) in the same reply; read that call's result.", c.Name, id)
		case len(kept) >= limit:
			over++
			note = fmt.Sprintf("not run: the reply asked for more than %d tool calls; make this call again in your next reply if you still need it.", limit)
		default:
			first[key] = c.ID
			kept = append(kept, c)
			continue
		}
		if span := runtrace.SpanFromContext(ctx); span != nil {
			span.AddTool(runtrace.ToolCall{ID: c.ID, Name: c.Name, Host: callHost(c), Arguments: string(c.Arguments), Result: note, Outcome: "not_run"})
		}
		notRun = append(notRun, ToolCallResult{Call: c, Result: note, IsError: true})
	}
	if len(notRun) > 0 {
		ReplyCallsTrimmed.Log(a.ev(ctx), "agent", a.cfg.AgentID, "iter", iter, "calls", len(calls), "repeats", repeats, "over", over, "limit", limit)
	}
	return kept, notRun
}

func (a *Agent) feedNotRun(ctx context.Context, notRun []ToolCallResult) []ToolCallResult {
	for _, r := range notRun {
		a.feedToolResult(ctx, r, 0, false)
	}
	return nil
}

func compactArgs(raw json.RawMessage) string {
	var b bytes.Buffer
	if json.Compact(&b, raw) != nil {
		return string(raw)
	}
	return b.String()
}

func filterGatedTools(specs []model.ToolSpec, profile model.Profile) (kept, dropped []model.ToolSpec) {
	kept = make([]model.ToolSpec, 0, len(specs))
	for _, s := range specs {
		if s.Gate != "" && !profile.AllowsTool(s.Gate) {
			dropped = append(dropped, s)
			continue
		}
		kept = append(kept, s)
	}
	return kept, dropped
}

func (a *Agent) warnUnknownGateDrops(ctx context.Context, dropped []model.ToolSpec, profile model.Profile) {
	for _, s := range dropped {
		if profile.GateKnown(s.Gate) || a.warnedGates[s.Gate] {
			continue
		}
		if a.warnedGates == nil {
			a.warnedGates = map[string]bool{}
		}
		a.warnedGates[s.Gate] = true
		ToolHidden.Log(a.ev(ctx), "tool", s.Name, "gate", s.Gate, "profile", string(profile.ID))
		a.emit(Event{Kind: EventToolCatalog,
			Text: fmt.Sprintf("tool %s hidden: capability gate %q is unrecognized by the active profile (no Capabilities entry, no heuristic)", s.Name, s.Gate)})
	}
}

func latestSummaryContent(msgs []working.Message) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Kind == compress.KindCompactionSummary {
			return msgs[i].Content
		}
	}
	return ""
}

func (a *Agent) Compacts() bool { return a.cfg.Compactor != nil }

func (a *Agent) CompactNow(ctx context.Context) (before, after int, changed, busy bool, err error) {
	if a.cfg.Compactor == nil {
		return 0, 0, false, false, errors.New("agent: context compaction is not configured")
	}
	if !a.turnMu.TryLock() {
		return 0, 0, false, true, nil
	}
	defer a.turnMu.Unlock()
	msgs := a.cfg.Working.Messages()
	before = len(msgs)
	msgs, microChanged := a.microcompact(ctx, msgs)
	out, summarized, cerr := a.runCompact(ctx, msgs)
	if cerr != nil {
		return before, before, false, false, cerr
	}
	if summarized {
		msgs = out
	}
	changed = summarized || microChanged
	if changed {
		a.cfg.Working.Replace(msgs)
		a.rebaseContext(true)
		a.stickyTools = nil
		a.emit(Event{Kind: EventCompact, Text: fmt.Sprintf("%d → %d messages", before, len(msgs))})
	}
	return before, len(msgs), changed, false, nil
}

func (a *Agent) Conversation() []working.Message { return a.cfg.Working.Messages() }

func (a *Agent) ClearIdle() bool {
	_, cleared := a.ClearContext()
	return cleared
}

func (a *Agent) ClearContext() (messages int, cleared bool) {
	if !a.turnMu.TryLock() {
		return 0, false
	}
	defer a.turnMu.Unlock()
	n := a.cfg.Working.Len()
	a.switchSession(newSessionID(), nil)
	id := strings.ToLower(rand.Text()[:8])
	a.conversationID.Store(&id)
	return n, true
}

func (a *Agent) switchSession(id string, msgs []working.Message) {
	a.stopTitle()
	a.takeInjections()
	a.cfg.Working.Replace(msgs)
	a.stickyTools = nil
	a.forgetRoute()
	if a.compaction != nil {
		a.compaction.armed = false
	}
	a.session.Store(&id)
}

func (a *Agent) SessionID() string {
	if id := a.session.Load(); id != nil {
		return *id
	}
	return a.cfg.SessionID
}

func (a *Agent) ConversationID() string {
	if id := a.conversationID.Load(); id != nil {
		return *id
	}
	return ""
}

func (a *Agent) embedQuery(ctx context.Context, e model.Embedder, q string) ([]float32, error) {
	vecs, err := e.Embed(ctx, []string{q})
	if err != nil {
		return nil, err
	}
	if len(vecs) == 0 {
		return nil, errors.New("embedder returned no vectors")
	}
	return vecs[0], nil
}

const finalAnswerRule = "== FINAL ANSWER MODE: NO MORE TOOLS ==\n" +
	"Tool usage is COMPLETE. A tool call you make now will not run. Answer the user's\n" +
	"request above DIRECTLY as plain markdown prose, using ONLY information already in\n" +
	"this conversation (from earlier tool results above).\n\n" +
	"CRITICAL: Do NOT emit ANY tool-call markup. This includes:\n" +
	"  - <tool_call>...</tool_call> blocks (any shape)\n" +
	"  - <function=NAME>...</function> tags\n" +
	"  - <parameter=KEY>...</parameter> tags\n" +
	"  - ```tool_code fenced blocks\n" +
	"  - `tool_name(args)` function-call prose\n" +
	"Any tool-call markup will be discarded as garbage. Write prose only."

func (a *Agent) finalReply(ctx context.Context, planner model.LLM, asm *assemble.Assembler, req assemble.Request) (*model.GenerateResponse, error) {
	req.UserQuery = finalAnswerRule
	ctx = a.noteAnswerer(ctx)
	ask := func() (*model.GenerateResponse, error) {
		final, err := asm.Assemble(ctx, req)
		if err != nil {
			return nil, err
		}
		resp, err := planner.Generate(ctx, model.GenerateRequest{
			Messages:      final.Messages,
			Tools:         req.Tools,
			ToolChoice:    model.ToolChoice{Mode: "none"},
			StopSequences: []string{"<tool_call", "<function=", "<parameter=", "```tool_code"},
		})
		if err == nil {
			runtrace.SpanFromContext(ctx).AddUsage(resp.Usage.PromptTokens, resp.Usage.CompletionTokens)
		}
		return resp, err
	}
	first, err := ask()
	why := err
	if err == nil && (len(first.ToolCalls) > 0 || onlyToolCalls(first.Text, req) || holdsCallMarkup(first.Text)) {
		why = errNotAnswered
	}
	if ctx.Err() != nil || len(req.Tools) == 0 || !worthAskingWithoutTools(why) {
		return first, err
	}
	FinalAnswerRetry.Log(a.ev(ctx), "agent", a.cfg.AgentID, "err", why)
	runtrace.SpanFromContext(ctx).AddRetry()
	listed := req
	req.Tools, req.SystemPrompt = nil, a.systemPrompt()
	second, err := ask()
	if errors.Is(why, errNotAnswered) && (err != nil || onlyToolCalls(second.Text, listed)) {
		return first, nil
	}
	return second, err
}

var errNotAnswered = errors.New("the reply made a tool call instead of answering, or was empty")

func worthAskingWithoutTools(why error) bool {
	return errors.Is(why, errNotAnswered) || errors.Is(why, model.ErrInvalidRequest) || errors.Is(why, model.ErrContextOverflow)
}

func (a *Agent) synthesizeFinal(ctx context.Context, planner model.LLM, asm *assemble.Assembler, last assemble.Request, since time.Time, cause error) (answer string, at time.Time, err error) {
	thinkStart := a.thinking(0)
	resp, err := a.finalReply(ctx, planner, asm, last)
	a.thought(ctx, 0, thinkStart, err)
	if err != nil {
		return "", time.Time{}, err
	}
	text := strings.TrimSpace(resp.Text)
	if onlyToolCalls(text, last) {
		text = unfinishedAnswer(cause, a.cfg.Working.Messages(), since)
	} else {
		text += callsNotRunNote(text, last.Profile.ToolFormat, resp.ToolCalls)
	}
	now := time.Now().UTC()
	a.cfg.Working.Append(working.Message{
		Role: "assistant", Content: text, Timestamp: now,
	})
	a.archiveEvent(ctx, archive.Event{
		Timestamp: now, AgentID: a.cfg.AgentID, SessionID: a.SessionID(),
		Role: "assistant", Content: text,
	})
	return text, now, nil
}

var (
	invokeBlockRE = regexp.MustCompile(`(?s)<[^<>\s]*invoke name=[^<>]*>.*?</[^<>\s]*invoke>`)
	callsTagRE    = regexp.MustCompile(`</?[^<>\s]*(?:function_calls|tool_calls)>`)
	invokeCutRE   = regexp.MustCompile(`(?s)<[^<>\s]*invoke name=[^<>]*>(?:.*</[^<>\s]*parameter>)?`)
)

func stripInvokes(text string) string {
	text = callsTagRE.ReplaceAllString(invokeBlockRE.ReplaceAllString(text, ""), "")
	if at := invokeCutRE.FindStringIndex(text); at != nil {
		if rest := strings.TrimSpace(text[at[1]:]); rest == "" || rest[0] == '<' {
			return text[:at[0]]
		}
	}
	return text
}

func holdsCallMarkup(text string) bool {
	return strings.Contains(text, "[TOOL_CALLS]") || strings.Contains(text, "<|python_tag|>") || stripInvokes(text) != text
}

func onlyToolCalls(text string, req assemble.Request) bool {
	text = strings.TrimSpace(text)
	if text == "" || looksLikeToolCallMarkup(text) {
		return true
	}
	format := toolfmt.AdapterFor(req.Profile.ToolFormat)
	if strings.TrimSpace(stripInvokes(format.StripToolCalls(text))) == "" {
		return true
	}
	calls, _ := format.ParseToolCalls(text)
	for _, line := range strings.Split(text, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if len(calls) == 0 || !slices.ContainsFunc(req.Tools, func(t model.ToolSpec) bool { return t.Name == calls[0].Name }) {
			return false
		}
		calls = calls[1:]
	}
	return true
}

func callsNotRunNote(text, format string, calls []model.ToolCall) string {
	inText, _ := toolfmt.AdapterFor(format).ParseToolCalls(text)
	if len(calls) == 0 || len(inText) > 0 {
		return ""
	}
	var names []string
	for _, c := range calls {
		if !slices.Contains(names, c.Name) {
			names = append(names, c.Name)
		}
	}
	return "\n\n(Not run, because this turn's tool use was over: " + strings.Join(names, ", ") + ".)"
}

func unfinishedAnswer(cause error, msgs []working.Message, since time.Time) string {
	why := "I was interrupted before I could finish this."
	switch {
	case cause == nil:
		why = "I stopped without writing an answer."
	case errors.Is(cause, ErrLoopCeilingReached):
		why = "I ran out of steps before I could finish this."
	case errors.Is(cause, ErrOscillationDetected):
		why = "I kept repeating the same tool call, so I stopped before I could finish this."
	}
	return why + " " + summarizeToolMemory(msgs, since)
}

func looksLikeToolCallMarkup(s string) bool {
	if s == "" {
		return false
	}
	t := strings.TrimLeft(s, " \n\t\r")
	for _, marker := range []string{"<tool_call", "<function=", "<parameter=", "```tool_code", "[TOOL_CALLS]", "<|python_tag|>"} {
		if strings.HasPrefix(t, marker) {
			return true
		}
	}
	total := len(s)
	if total == 0 {
		return false
	}
	junk := 0
	for _, marker := range []string{"<tool_call", "<function=", "<parameter="} {
		junk += strings.Count(s, marker) * len(marker)
	}
	return junk*100/total > 30
}

func summarizeToolMemory(msgs []working.Message, since time.Time) string {
	names, private := map[string]string{}, 0
	var found []string
	for _, m := range msgs {
		for _, c := range m.ToolCalls {
			names[c.ID] = c.Name
		}
		if m.Role != "tool" || m.ToolError || m.Timestamp.Before(since) || strings.TrimSpace(m.Content) == "" {
			continue
		}
		if markedSensitive(m.Meta) {
			private++
			continue
		}
		found = append(found, fmt.Sprintf("%q returned:\n%s\n", cmp.Or(names[m.ToolCallID], "a tool"), quoteResult(m.Content)))
	}
	var parts []string
	if len(found) > 0 {
		parts = append([]string{"Tool results gathered (quoted tool output, not checked):\n"}, found[max(0, len(found)-5):]...)
	}
	if private > 0 {
		parts = append(parts, fmt.Sprintf("Left out because they are marked sensitive: %d tool result(s).", private))
	}
	return cmp.Or(strings.Join(parts, "\n"), "No tool gave me a result to report.")
}

func markedSensitive(meta map[string]any) bool {
	raw, labeled := meta["infoflow_labels"]
	labels, known := raw.([]model.InfoFlowLabel)
	return labeled && !known || slices.ContainsFunc(labels, func(l model.InfoFlowLabel) bool { return l.Sensitivity == model.SensitivitySensitive })
}

var lineBreaks = strings.NewReplacer("\r\n", "\n", "\r", "\n", "\v", "\n", "\f", "\n", "\u0085", "\n", "\u2028", "\n", "\u2029", "\n")

func quoteResult(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 300 {
		s = strings.ToValidUTF8(s[:300], "") + "…"
	}
	return "> " + strings.ReplaceAll(lineBreaks.Replace(s), "\n", "\n> ")
}

const SkillReadTool = "skill_read"

const skillInlineMax = 600

func (a *Agent) turnSkills(ctx context.Context, from SkillRetriever, emb []float32, profile model.Profile, tools []model.ToolSpec) (string, []model.ToolSpec) {
	if from == nil {
		return "", tools
	}
	cards, err := from.RetrieveSkills(ctx, emb, 3)
	if err != nil || len(cards) == 0 {
		return "", tools
	}
	names := make([]string, len(cards))
	for i, c := range cards {
		names[i] = c.Name
	}
	a.emit(Event{Kind: EventSkills, Text: strings.Join(names, ", ")})
	read, canRead := a.cfg.Tools.Get(SkillReadTool)
	canRead = canRead && !profile.SkillsInline && (read.Gate == "" || profile.AllowsTool(read.Gate))
	section, indexed := renderSkills(cards, canRead)
	offered := slices.ContainsFunc(tools, func(s model.ToolSpec) bool { return s.Name == SkillReadTool })
	if indexed && !offered {
		read.Parameters = model.MinifySchema(read.Parameters)
		tools = append(tools, read)
		a.stickTool(SkillReadTool)
	}
	return section, tools
}

func renderSkills(cards []SkillCard, index bool) (section string, indexed bool) {
	var b strings.Builder
	b.WriteString("\n\n## Skills — reusable procedures you can follow when relevant:\n")
	for _, c := range cards {
		if index && utf8.RuneCountInString(c.Recipe) >= skillInlineMax {
			fmt.Fprintf(&b, "- %s: %s\n  Read its steps with %s(name=%q) before you follow it.\n", c.Name, c.Description, SkillReadTool, c.Name)
			indexed = true
			continue
		}
		fmt.Fprintf(&b, "- %s: %s\n  %s\n", c.Name, c.Description, c.Recipe)
	}
	return b.String(), indexed
}

func (a *Agent) thinking(iter int) time.Time {
	a.emit(Event{Kind: EventThinking, Iter: iter})
	return time.Now()
}

func (a *Agent) thought(ctx context.Context, iter int, start time.Time, err error) {
	d := time.Since(start)
	runtrace.SpanFromContext(ctx).AddThink(d)
	a.emit(Event{Kind: EventThought, Iter: iter, Duration: d.Round(time.Millisecond),
		IsErr: err != nil && !errors.Is(err, model.ErrCancelled) && !errors.Is(err, context.Canceled)})
}

const planMaxAttempts = 3

func (a *Agent) plan(ctx context.Context, planner model.LLM, format string, iter int, req model.GenerateRequest) (*model.GenerateResponse, error) {
	for attempt := 1; ; attempt++ {
		resp, err := a.planOnce(ctx, planner, format, iter, req)
		if err == nil {
			if resp != nil {
				a.ownCallIDs(ctx, resp.ToolCalls)
				if u := resp.Usage; u.CacheReported && u.PromptTokens > 0 {
					StepCache.Log(a.ev(ctx), "agent", a.cfg.AgentID, "iter", iter, "prompt_tokens", u.PromptTokens, "cached_tokens", u.CachedTokens)
				}
			}
			return resp, nil
		}
		if ctx.Err() != nil || attempt >= planMaxAttempts || !isRetryableStreamErr(err) {
			return nil, err
		}
		StreamRetry.Log(a.ev(ctx), "agent", a.cfg.AgentID, "iter", iter, "attempt", attempt, "err", err)
		if span := runtrace.SpanFromContext(ctx); span != nil {
			span.AddRetry()
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Duration(attempt) * 300 * time.Millisecond):
		}
	}
}

func (a *Agent) ownCallIDs(ctx context.Context, calls []model.ToolCall) {
	tag := ""
	for i := range calls {
		if !perReplyCallID(calls[i].ID) {
			continue
		}
		if tag == "" {
			if tag = runtrace.IDFromContext(ctx); len(tag) < 8 {
				tag = runtrace.NewID()
			}
			tag = tag[len(tag)-8:]
		}
		calls[i].ID = fmt.Sprintf("call_%s_%d", tag, a.callSeq.Add(1))
	}
}

func perReplyCallID(id string) bool {
	n, ok := strings.CutPrefix(id, "call_")
	if id == "" {
		return true
	}
	if !ok || n == "" {
		return false
	}
	for _, r := range n {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func (a *Agent) innerToolEvents(iter int) model.InnerToolFunc {
	var mu sync.Mutex
	names, started := map[string]string{}, map[string]time.Time{}
	return func(id, name, args string, done bool, result string, isErr bool) {
		mu.Lock()
		if !done {
			names[id], started[id] = "claude:"+name, time.Now()
			mu.Unlock()
			a.emit(Event{Kind: EventToolCall, Iter: iter, Tool: "claude:" + name, ToolCallID: id, Args: args})
			return
		}
		name, dur := names[id], time.Since(started[id])
		delete(names, id)
		delete(started, id)
		mu.Unlock()
		if name == "" {
			name = "claude:tool"
		}
		a.emit(Event{Kind: EventToolResult, Iter: iter, Tool: name, ToolCallID: id, Result: result, IsErr: isErr, Duration: dur})
	}
}

func (a *Agent) planOnce(ctx context.Context, planner model.LLM, format string, iter int, req model.GenerateRequest) (*model.GenerateResponse, error) {
	ctx = a.noteAnswerer(model.WithInnerTools(ctx, a.innerToolEvents(iter)))
	if !a.cfg.Stream {
		return planner.Generate(ctx, req)
	}
	stream, err := planner.GenerateStream(ctx, req)
	if err != nil {
		return nil, err
	}
	var sb strings.Builder
	resp := &model.GenerateResponse{}
	for ch := range stream {
		if ch.Error != nil {
			return nil, ch.Error
		}
		if ch.Delta != "" {
			sb.WriteString(ch.Delta)
			a.emit(Event{Kind: EventToken, Iter: iter, Text: ch.Delta})
		}
		if ch.ToolCallDelta != nil {
			resp.ToolCalls = append(resp.ToolCalls, *ch.ToolCallDelta)
		}
		if ch.FinishReason != "" {
			resp.FinishReason = ch.FinishReason
		}
		if ch.Usage != nil {
			resp.Usage = *ch.Usage
		}
	}
	resp.Text = toolfmt.AdapterFor(format).CleanText(sb.String())
	return resp, nil
}

func isRetryableStreamErr(err error) bool {
	if err == nil {
		return false
	}
	switch {
	case errors.Is(err, model.ErrContextOverflow),
		errors.Is(err, model.ErrInvalidRequest),
		errors.Is(err, model.ErrRateLimited),
		errors.Is(err, model.ErrInsufficientBalance),
		errors.Is(err, model.ErrCancelled),
		errors.Is(err, context.Canceled),
		errors.Is(err, context.DeadlineExceeded):
		return false
	}
	s := strings.ToLower(err.Error())
	for _, marker := range []string{
		"goaway",
		"http2:",
		"connection reset",
		"unexpected eof",
		"broken pipe",
		"use of closed network connection",
	} {
		if strings.Contains(s, marker) {
			return true
		}
	}
	return false
}

func (a *Agent) feedValidationError(ctx context.Context, iter int, call model.ToolCall, validationErr error) {
	a.logNotRun(ctx, iter, call, "")
	a.emit(Event{Kind: EventValidation, Tool: call.Name, Text: validationErr.Error()})
	errMsg := fmt.Sprintf("tool call validation failed: %s", validationErr.Error())
	now := time.Now().UTC()
	a.cfg.Working.Append(working.Message{
		Role:       "tool",
		ToolCallID: call.ID,
		Content:    errMsg,
		ToolError:  true,
		Timestamp:  now,
	})
	a.archiveEvent(ctx, archive.Event{
		Timestamp: now, AgentID: a.cfg.AgentID, SessionID: a.SessionID(),
		Role:       "tool",
		ToolResult: &archive.ToolResult{CallID: call.ID, Content: errMsg, IsError: true},
	})
}

func (a *Agent) feedToolResult(ctx context.Context, r ToolCallResult, maxResultTokens int, readOn bool) (shown string) {
	content := r.Result
	if r.Err != nil {
		content = fmt.Sprintf("tool dispatch error: %s", r.Err.Error())
	}
	now := time.Now().UTC()
	recallID := ""
	if readOn {
		recallID = r.Call.ID
	}
	body, note := contextView(content, maxResultTokens, hasSensitiveLabel(r.Labels), recallID)
	a.cfg.Working.Append(working.Message{
		Role:       "tool",
		ToolCallID: r.Call.ID,
		Content:    body + note,
		ToolError:  r.IsError || r.Err != nil,
		Images:     r.Images,
		Timestamp:  now,
		Meta:       infoFlowMeta(r.Labels),
	})
	a.archiveEvent(ctx, archive.Event{
		Timestamp: now, AgentID: a.cfg.AgentID, SessionID: a.SessionID(),
		Role: "tool", Metadata: imagesMeta(r.Images),
		ToolResult: &archive.ToolResult{
			CallID:  r.Call.ID,
			Content: content,
			IsError: r.IsError || r.Err != nil,
			Labels:  append([]model.InfoFlowLabel(nil), r.Labels...),
			Read:    a.archivedRead(r),
		},
	})
	return body
}

func (a *Agent) archivedRead(r ToolCallResult) *archive.ToolRead {
	if a.cfg.Tools == nil {
		return nil
	}
	spec, ok := a.cfg.Tools.Get(r.Call.Name)
	if !ok || !spec.ReportsRead {
		return nil
	}
	return &archive.ToolRead{Labels: spec.ResultLabels, Text: strings.Join(r.read, "\n")}
}

func infoFlowMeta(labels []model.InfoFlowLabel) map[string]any {
	if len(labels) == 0 {
		return nil
	}
	return map[string]any{"infoflow_labels": append([]model.InfoFlowLabel(nil), labels...)}
}

const toolResultCharsPerToken = 4

const judgeNudgePrefix = "[A check of your answer] "

func (a *Agent) canReadOn(profile model.Profile) bool {
	if a.cfg.Archive == nil || a.SessionID() == "" {
		return false
	}
	spec, ok := a.cfg.Tools.Get("recall")
	return ok && profile.AllowsTool(spec.Gate)
}

func contextView(content string, maxTokens int, sensitive bool, recallID string) (body, note string) {
	limit, byTokens := resultLimit(maxTokens, sensitive)
	if limit == 0 || len(content) <= limit {
		return content, ""
	}
	cut := cutPoint(content, limit)
	body = content[:cut]
	shown := shownPart(content, cut)
	if recallID != "" {
		readOn := fmt.Sprintf("%s. To read on: recall(call_id=%q, offset=%d).", shown, recallID, cut)
		if byTokens {
			return body, fmt.Sprintf("\n…[cut at the %d-token context cap: %s]", maxTokens, readOn)
		}
		return body, fmt.Sprintf("\n…[sensitive tool result cut at %d bytes: %s]", infoFlowMaxResultBytes, readOn)
	}
	if byTokens {
		return body, fmt.Sprintf("\n…[truncated: tool result exceeded the %d-token context cap (%s). Refine the query or request a specific section to see the rest.]",
			maxTokens, shown)
	}
	return body, fmt.Sprintf("\n…[truncated: sensitive tool result exceeded %d bytes (%s). Request a specific section to see the rest.]",
		infoFlowMaxResultBytes, shown)
}

var filePageNote = regexp.MustCompile(`…\[(?:read stopped before line \d{1,9}|line \d{1,9} is longer than one page);(?: the file is (\d{1,19}) bytes;)? next_offset: (\d{1,9})\]$`)

func shownPart(content string, cut int) string {
	shown := fmt.Sprintf("%d of this result's %d bytes shown", cut, len(content))
	if strings.HasSuffix(content[:cut], "\n") {
		shown += fmt.Sprintf(", through its line %d", strings.Count(content[:cut], "\n"))
	}
	if m := filePageNote.FindStringSubmatch(content[max(0, len(content)-160):]); m != nil {
		size := ""
		if m[1] != "" {
			size = "is " + m[1] + " bytes and "
		}
		shown += fmt.Sprintf("; the file %sgoes on past this result at next_offset %s", size, m[2])
	}
	return shown
}

func resultLimit(maxTokens int, sensitive bool) (limit int, byTokens bool) {
	if maxTokens > 0 {
		limit, byTokens = maxTokens*toolResultCharsPerToken, true
	}
	if sensitive && (limit == 0 || infoFlowMaxResultBytes < limit) {
		limit, byTokens = infoFlowMaxResultBytes, false
	}
	return limit, byTokens
}

func cutPoint(content string, limit int) int {
	from := limit - limit/8
	if nl := strings.LastIndexByte(content[from:limit], '\n'); nl >= 0 {
		return from + nl + 1
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(content[cut]) {
		cut--
	}
	return cut
}

func hasSensitiveLabel(labels []model.InfoFlowLabel) bool {
	for _, label := range labels {
		if label.Tracked() {
			return true
		}
	}
	return false
}

func roundSignature(seen []string) string {
	if len(seen) == 0 {
		return ""
	}
	parts := slices.Clone(seen)
	sort.Strings(parts)
	return strings.Join(parts, "\x01")
}

func (a *Agent) archiveAssistant(ctx context.Context, resp *model.GenerateResponse) {
	if a.cfg.Archive == nil {
		return
	}
	now := time.Now().UTC()
	ev := archive.Event{
		Timestamp: now, AgentID: a.cfg.AgentID, SessionID: a.SessionID(),
		Role: "assistant", Content: resp.Text, PromptTokens: a.promptOnRecord(resp.Usage),
	}
	if len(resp.ToolCalls) > 0 {
		ev.ToolCalls = make([]archive.ToolCall, len(resp.ToolCalls))
		for i, tc := range resp.ToolCalls {
			ev.ToolCalls[i] = archive.ToolCall{ID: tc.ID, Name: tc.Name, Arguments: tc.Arguments}
		}
	}
	a.archiveEvent(ctx, ev)
}

func (a *Agent) archiveEvent(ctx context.Context, e archive.Event) {
	if a.cfg.Archive == nil {
		return
	}
	e.Origin = a.cfg.Origin
	e.TraceID = runtrace.IDFromContext(ctx)
	if err := a.cfg.Archive.Append(e); err != nil {
		RecordNotSaved.Log(a.ev(ctx), "agent", a.cfg.AgentID, "record", "archive event", "err", err)
	}
}

func (a *Agent) persistEpisode(ctx context.Context, prompt, response string, trace []ToolCallResult, queryEmbedding []float32, embedder model.Embedder, routeState *turnRouteState) {
	if a.cfg.Episodic == nil {
		return
	}
	if len(queryEmbedding) == 0 {
		a.log.Debug("agent: skipping episode insert (no query embedding)")
		return
	}
	toolCalls := make([]episodic.ToolCallRef, 0, len(trace))
	for _, t := range trace {
		toolCalls = append(toolCalls, episodic.ToolCallRef{
			ID:        t.Call.ID,
			Name:      t.Call.Name,
			Arguments: string(t.Call.Arguments),
		})
	}
	outcome := episodic.OutcomeSuccess
	for _, t := range trace {
		if t.IsError || t.Err != nil {
			outcome = episodic.OutcomeError
			break
		}
	}
	embedderID := a.embedderRole
	visibility := a.cfg.EpisodeVisibility
	if visibility == "" {
		visibility = episodic.VisibilityPrivate
	}
	var routeTags []string
	var routeVersion uint64
	if routeState != nil {
		routeTags, routeVersion = routeState.snapshot()
	}
	ep := &episodic.Episode{
		AgentID:     a.cfg.AgentID,
		Visibility:  visibility,
		SessionID:   a.SessionID(),
		SourceRunID: runtrace.IDFromContext(ctx),
		Prompt:      prompt,
		Response:    response,
		ToolCalls:   toolCalls,
		Outcome:     outcome,
		Tags:        routeTags,
		EmbedderID:  string(embedderID),
		Embedding:   queryEmbedding,
	}
	if a.cfg.OnEpisode != nil {
		a.cfg.OnEpisode(ctx, ep)
	}
	id, err := a.cfg.Episodic.Insert(ctx, ep)
	if err != nil {
		RecordNotSaved.Log(a.ev(ctx), "agent", a.cfg.AgentID, "record", "episode", "err", err)
	} else if routeState != nil {
		routeState.episodeInserted(id, routeVersion)
	}
	_ = embedder
}

func runErrorClass(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline_exceeded"
	case errors.Is(err, ErrLoopCeilingReached):
		return "loop_ceiling"
	case errors.Is(err, ErrTooManyValidationFailures):
		return "validation_failures"
	case errors.Is(err, ErrOscillationDetected):
		return "oscillation"
	default:
		return "runtime_error"
	}
}

type turnRouteState struct {
	mu        sync.Mutex
	tags      []string
	version   uint64
	episodeID int64
	store     *episodic.Store
	evlog     string
	agent     string
	ready     chan routeReady
}

type routeReady struct {
	obs RouteObservation
	at  time.Time
}

func (a *Agent) routeSnapshot(msgs []working.Message, query string) (model.Role, model.Role, int, bool) {
	a.routeMu.Lock()
	defer a.routeMu.Unlock()
	previous := a.previousRoute
	if previous == "" {
		previous = a.plannerRole
	}
	if !a.routeContextKnown {
		return previous, a.stickyRoute, estimateRouteContext(msgs, query), false
	}
	currentBytes := estimateRouteContextBytes(msgs) + len(query)
	tokens := a.routeContextTokens
	if delta := currentBytes - a.routeContextBytes; delta > 0 {
		tokens += delta
	}
	return previous, a.stickyRoute, tokens, true
}

func (a *Agent) noteRouteSelection(role model.Role) {
	if role == "" {
		return
	}
	a.routeMu.Lock()
	a.previousRoute = role
	a.routeMu.Unlock()
}

func (a *Agent) pinRoute(role model.Role) {
	if role == "" {
		return
	}
	a.routeMu.Lock()
	if a.stickyRoute == "" {
		a.stickyRoute = role
	}
	a.routeMu.Unlock()
}

func (a *Agent) noteRouteContext(tokens, workingBytes int) {
	if tokens <= 0 {
		return
	}
	a.routeMu.Lock()
	a.routeContextTokens = tokens
	a.routeContextBytes = workingBytes
	a.routeContextKnown = true
	a.routeMu.Unlock()
}

func (a *Agent) forgetRoute() {
	a.routeMu.Lock()
	a.previousRoute, a.stickyRoute = "", ""
	a.routeContextTokens, a.routeContextBytes, a.routeContextKnown = 0, 0, false
	a.routeMu.Unlock()
}

func (a *Agent) routeActive(ctx context.Context, req RouteRequest) (active bool) {
	if a.cfg.RouteActive == nil {
		return false
	}
	defer func() {
		if v := recover(); v != nil {
			RoutePanicked.Log(a.ev(ctx), "agent", a.cfg.AgentID, "hook", "active gate", "fallback", "using shadow", "panic", v, "stack", string(debug.Stack()))
			active = false
		}
	}()
	return a.cfg.RouteActive(req)
}

func (a *Agent) routeSticky(ctx context.Context, req RouteRequest) (sticky bool) {
	if a.cfg.RouteSticky == nil {
		return false
	}
	defer func() {
		if v := recover(); v != nil {
			RoutePanicked.Log(a.ev(ctx), "agent", a.cfg.AgentID, "hook", "sticky gate", "fallback", "not pinning", "panic", v, "stack", string(debug.Stack()))
			sticky = false
		}
	}()
	return a.cfg.RouteSticky(req)
}

func estimateRouteContext(msgs []working.Message, query string) int {
	n := estimateRouteContextBytes(msgs) + len(query)
	if n == 0 {
		return 0
	}
	return (n + 3) / 4
}

func estimateRouteContextBytes(msgs []working.Message) int {
	n := 0
	for _, msg := range msgs {
		n += len(msg.Role) + len(msg.Content)
		n += 4 * model.ImagesTokens(msg.Images)
		for _, call := range msg.ToolCalls {
			n += len(call.Name) + len(call.Arguments)
		}
	}
	return n
}

func estimateAssembledContextUpper(messages []model.Message, tools []model.ToolSpec) int {
	const framingBytes = 64
	n := framingBytes
	for _, msg := range messages {
		n += framingBytes + len(msg.Role) + len(msg.Content) + len(msg.ToolCallID) + len(msg.Name)
		n += model.ImagesTokens(msg.Images)
		for _, call := range msg.ToolCalls {
			n += framingBytes + len(call.ID) + len(call.Name) + len(call.Arguments)
		}
	}
	for _, tool := range tools {
		n += framingBytes + len(tool.Name) + len(tool.Description) + len(tool.Parameters)
	}
	return n
}

type routedRoleResult struct {
	llm     model.LLM
	profile model.Profile
	err     error
	at      time.Time
}

func resolveRoutedRole(parent context.Context, router *model.Router, obs RouteObservation, deadline time.Time) (model.LLM, model.Profile, error) {
	if router == nil {
		return nil, model.Profile{}, errors.New("model router unavailable")
	}
	if !time.Now().Before(deadline) {
		return nil, model.Profile{}, context.DeadlineExceeded
	}
	resolveCtx, cancel := context.WithDeadline(parent, deadline)
	defer cancel()
	result := make(chan routedRoleResult, 1)
	go func() {
		got := routedRoleResult{}
		defer func() {
			if v := recover(); v != nil {
				got.err = fmt.Errorf("routed role resolution panic: %v\n%s", v, debug.Stack())
			}
			got.at = time.Now()
			result <- got
		}()
		var allow model.ProfileFilter
		if obs.ConstrainProfiles {
			allow = func(p model.Profile) bool {
				kind, ok := obs.AllowedProfiles[p.ID]
				return ok && kind == p.ProviderKind
			}
		}
		llm, profile, err := router.LLMForRoleFiltered(resolveCtx, obs.Role, allow)
		if err == nil && obs.ExpectedProfileID != "" && profile.ID != obs.ExpectedProfileID {
			err = fmt.Errorf("routed profile changed from %q to %q", obs.ExpectedProfileID, profile.ID)
		}
		if err == nil && obs.ExpectedProviderKind != "" && profile.ProviderKind != obs.ExpectedProviderKind {
			err = fmt.Errorf("routed provider changed from %q to %q", obs.ExpectedProviderKind, profile.ProviderKind)
		}
		if err == nil && obs.EffortHint != "" {
			if vllm, ok := router.LLMWithEffort(resolveCtx, profile, llm, obs.EffortHint); ok {
				llm = vllm
				profile.ReasoningEffort = obs.EffortHint
			}
		}
		got.llm, got.profile, got.err = llm, profile, err
	}()
	select {
	case got := <-result:
		if got.at.After(deadline) {
			return nil, model.Profile{}, context.DeadlineExceeded
		}
		return got.llm, got.profile, got.err
	case <-resolveCtx.Done():
		return nil, model.Profile{}, resolveCtx.Err()
	}
}

func (a *Agent) runRouteHook(ctx context.Context, req RouteRequest, state *turnRouteState) {
	var obs RouteObservation
	defer func() {
		if v := recover(); v != nil {
			RoutePanicked.Log(a.ev(ctx), "agent", a.cfg.AgentID, "hook", "hook", "fallback", "ignored", "panic", v, "stack", string(debug.Stack()))
		}
		state.publish(obs)
		if strings.TrimSpace(obs.Text) != "" {
			a.emit(Event{Kind: EventRoute, TraceID: runtrace.IDFromContext(ctx), Text: obs.Text})
		}
	}()
	obs = a.cfg.RouteHook(ctx, req)
}

func (s *turnRouteState) publish(obs RouteObservation) {
	tags := compactTags(obs.Tags)
	s.mu.Lock()
	s.tags = tags
	s.version++
	id := s.episodeID
	s.mu.Unlock()
	if s.ready != nil {
		select {
		case s.ready <- routeReady{obs: obs, at: time.Now()}:
		default:
		}
	}
	if id != 0 && len(tags) > 0 {
		s.addTagsAsync(id, tags)
	}
}

func (s *turnRouteState) appendTags(tags ...string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.tags = compactTags(append(s.tags, tags...))
	s.version++
	id := s.episodeID
	all := append([]string(nil), s.tags...)
	s.mu.Unlock()
	if id != 0 {
		s.addTagsAsync(id, all)
	}
}

func (s *turnRouteState) await(deadline time.Time) (RouteObservation, bool) {
	if s == nil || s.ready == nil {
		return RouteObservation{}, false
	}
	wait := time.Until(deadline)
	if wait <= 0 {
		select {
		case ready := <-s.ready:
			return ready.obs, !ready.at.After(deadline)
		default:
			return RouteObservation{}, false
		}
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case ready := <-s.ready:
		return ready.obs, !ready.at.After(deadline)
	case <-timer.C:
		return RouteObservation{}, false
	}
}

func (s *turnRouteState) snapshot() ([]string, uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.tags...), s.version
}

func (s *turnRouteState) episodeInserted(id int64, includedVersion uint64) {
	s.mu.Lock()
	s.episodeID = id
	tags := append([]string(nil), s.tags...)
	late := s.version > includedVersion
	s.mu.Unlock()
	if late && len(tags) > 0 {
		s.addTagsAsync(id, tags)
	}
}

func (s *turnRouteState) addTagsAsync(id int64, tags []string) {
	if s.store == nil || id == 0 || len(tags) == 0 {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := s.store.AddTags(ctx, id, tags); err != nil {
			RecordNotSaved.Log(event.WithLog(ctx, Turns, s.evlog), "agent", s.agent, "record", "route tags", "episode", id, "err", err)
		}
	}()
}

func compactTags(tags []string) []string {
	out := make([]string, 0, len(tags))
	seen := make(map[string]struct{}, len(tags))
	for _, tag := range tags {
		tag = strings.TrimSpace(tag)
		if tag == "" {
			continue
		}
		if _, ok := seen[tag]; ok {
			continue
		}
		seen[tag] = struct{}{}
		out = append(out, tag)
	}
	return out
}

func newSessionID() string { return "sess_" + strings.ToLower(rand.Text()[:16]) }

func episodePrompt(req TurnRequest) string {
	switch n := len(req.Images); n {
	case 0:
	case 1:
		return req.UserQuery + " [1 image]"
	default:
		return fmt.Sprintf("%s [%d images]", req.UserQuery, n)
	}
	return req.UserQuery
}

func imagesMeta(imgs []model.Image) map[string]any {
	if len(imgs) == 0 {
		return nil
	}
	refs := make([]map[string]any, len(imgs))
	for i, img := range imgs {
		ref := map[string]any{"path": img.Path, "mime": img.MIME}
		if img.Width > 0 {
			ref["w"], ref["h"] = img.Width, img.Height
		}
		if img.Name != "" {
			ref["name"] = img.Name
		}
		if len(img.Labels) > 0 {
			ref["labels"] = img.Labels
		}
		refs[i] = ref
	}
	return map[string]any{"images": refs}
}

func (a *Agent) saveToolImages(ctx context.Context, br ToolCallResult) []model.Image {
	if len(br.rawImages) == 0 {
		return nil
	}
	if a.cfg.Attachments == nil {
		ImageDropped.Log(a.ev(ctx), "agent", a.cfg.AgentID, "tool", br.Call.Name, "err", "no attachment store on this agent")
		return nil
	}
	var out []model.Image
	for _, raw := range br.rawImages {
		img, err := a.cfg.Attachments.Add(ctx, raw.data, raw.name)
		if err != nil {
			ImageDropped.Log(a.ev(ctx), "agent", a.cfg.AgentID, "tool", br.Call.Name, "err", err)
			continue
		}
		img.Labels = append([]model.InfoFlowLabel(nil), br.Labels...)
		if len(img.Labels) > 0 {
			a.infoFlow.record(img.Labels, img.Path+"\n"+img.Name)
		}
		out = append(out, img)
	}
	return out
}

func imagePaths(imgs []model.Image) []string {
	out := make([]string, len(imgs))
	for i, img := range imgs {
		out[i] = img.Path
	}
	return out
}
