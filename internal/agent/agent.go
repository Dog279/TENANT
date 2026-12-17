package agent

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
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

// DefaultActiveRouteBudget bounds the ACTIVE-routing join when the operator has
// not configured `route.timeout_ms`. It is ONE deadline measured from
// EventTurnStart covering BOTH the classifier hook and routed-role resolution —
// so a classifier that eats the whole budget leaves resolveRoutedRole none, and
// it returns DeadlineExceeded without making a single call ("routed role
// unavailable; using planner"). Sized for a warm local classifier (Supra 51M
// measures ~115ms warm, ~2.7s cold from an unloaded Ollama).
const DefaultActiveRouteBudget = 250 * time.Millisecond

// activeRouteBudgetNS holds the operator's configured budget in nanoseconds.
// Package-level and atomic rather than a Config field because EVERY agent in
// the process (main, tenant-discord, tenant-cron, imessage, peers) must share
// the single `route.timeout_ms`, and because `/route` can change it at runtime —
// per-Config copies taken at construction would silently go stale. Set from the
// same choke point that builds the classifier, so the two can never disagree.
var activeRouteBudgetNS atomic.Int64

// SetActiveRouteBudget applies the operator's configured active-routing budget.
// A non-positive duration restores DefaultActiveRouteBudget.
func SetActiveRouteBudget(d time.Duration) {
	if d <= 0 {
		activeRouteBudgetNS.Store(0)
		return
	}
	activeRouteBudgetNS.Store(int64(d))
}

// ActiveRouteBudget reports the budget Turn will apply.
func ActiveRouteBudget() time.Duration {
	if v := activeRouteBudgetNS.Load(); v > 0 {
		return time.Duration(v)
	}
	return DefaultActiveRouteBudget
}

// ErrLoopCeilingReached is set in TurnResult.Error when the agent
// hit Profile.PlanLoopCeiling without the model emitting a final
// response. The runtime forces a final synthesis call (no tools) and
// returns whatever the model produces.
var ErrLoopCeilingReached = errors.New("agent: plan loop ceiling reached")

// ErrTooManyValidationFailures is set when 2 consecutive tool-call
// validation passes failed. The runtime stops the loop rather than
// trying to coax a small model into emitting valid JSON forever.
var ErrTooManyValidationFailures = errors.New("agent: too many consecutive tool-call validation failures")

// ErrOscillationDetected is set when the model makes the same tool calls and
// gets the same results back for RepeatGuard() rounds in a row — a model locked
// in a loop. The runtime stops iterating and forces a synthesis from results
// already gathered, rather than burning the whole loop ceiling. (TEN-261)
var ErrOscillationDetected = errors.New("agent: oscillation detected — identical tool call repeated")

// DefaultRepeatGuard is how many identical rounds in a row (same calls, same
// results) trip the oscillation guard. TEN-261 used 3, which cut deliberate
// wait/poll loops short (TEN-506).
const DefaultRepeatGuard = 8

// repeatGuard is the live threshold, process-wide so a retune reaches the main
// agent, sub-agents and jobs on their next round. <= 0 = guard off.
var repeatGuard atomic.Int64

func init() { repeatGuard.Store(DefaultRepeatGuard) }

// SetRepeatGuard retunes the oscillation guard live: n identical rounds trip
// it, 0 restores DefaultRepeatGuard, < 0 turns it off.
func SetRepeatGuard(n int) {
	if n == 0 {
		n = DefaultRepeatGuard
	}
	repeatGuard.Store(int64(n))
}

// RepeatGuard reports the live threshold (<= 0 = off).
func RepeatGuard() int { return int(repeatGuard.Load()) }

// Config wires the agent. All fields except SystemPrompt are required
// for a useful turn — passing nil where required returns an error
// from Turn rather than crashing.
type Config struct {
	AgentID   string
	SessionID string
	Router    *model.Router
	Soul      *soul.Soul
	// SoulLive, if set, supersedes Soul: the agent re-reads it every turn
	// (Load is concurrency-safe), so an operator soul edit applies next turn
	// without a torn read. Optional — nil keeps the static Soul above.
	SoulLive   *soul.Live
	Working    *working.Set
	Archive    *archive.Writer
	Episodic   *episodic.Store
	Semantic   *semantic.Store
	Tools      ToolRegistry
	Dispatcher ToolDispatcher
	// ConfirmSensitiveEgress reuses the host capability/approval broker for a
	// detected sensitive-result flow into an outbound tool. nil fails closed.
	ConfirmSensitiveEgress func(ctx context.Context, action, detail string) bool
	// InboundFlow seeds the sensitive-data tracker of a sub-agent whose task
	// quoted its parent's sensitive results (see DispatchFlow), so the child's
	// own egress of that data is checked too (TEN-336).
	InboundFlow Flow
	// Runs, when set, durably records each turn. Trace IDs are minted even
	// when no store is configured so callers can always correlate a result.
	Runs      *runtrace.Store
	Assembler *assemble.Assembler // optional; if nil, agent builds one from Router

	Logger      *slog.Logger
	PlannerRole model.Role // default "planner"
	// RouteHook, when set, observes the typed prompt out-of-band. Turn launches
	// it asynchronously immediately after EventTurnStart. In active mode the
	// hook may return a role for this turn; RouteActive gates the bounded join
	// so shadow callers retain phase one's fully asynchronous path.
	RouteHook RouteHook
	// Judge, when set, is the judge in the loop (TEN-510): it triages each
	// turn's prompt and checks a task's final answer, sending it back up to
	// its MaxRounds. Main agents only; nil = no judge.
	Judge        Judge
	RouteActive  RouteActive
	RouteSticky  RouteSticky
	EmbedderRole model.Role // default "embedder"
	SystemPrompt string     // task-level structural rules

	// Observer, if set, receives live Events during a turn (for a TUI
	// feed). Optional — nil means no events emitted.
	Observer func(Event)
	// Stream uses the planner's GenerateStream path so text arrives as
	// tokens (emitted as EventToken). Opt-in: existing callers keep the
	// proven buffered Generate path. Tool-call extraction is identical
	// either way (the backend reassembles tool calls in both paths).
	Stream bool

	// Skills, if set, supplies T4 reusable-procedure recipes retrieved
	// by query similarity and injected into the system prompt. Optional.
	Skills SkillRetriever

	// Compactor, if set, compresses the working set when the assembler
	// reports the budget is filling up (post-turn). Optional — nil keeps
	// the old behavior (oldest turns truncated by the assembler).
	Compactor Compactor

	// UserProfile, if set, is the synthesized always-on model of the user,
	// rendered into the system prompt every turn. The agent reads it fresh
	// each turn (Render is nil-safe), so a background synthesizer can
	// update the SAME pointer in place and the next turn reflects it.
	UserProfile *userprofile.Profile

	// RenderProjectSME, if set, returns the current per-project SME doc
	// (Phase 3 of docs/memory-sme-plan.md) to inject into the system reserve
	// every turn, alongside the user profile. Called fresh each turn and
	// backed by an in-memory cache the background ReflectionJob refreshes, so
	// it's cheap (no per-turn DB read). nil ⇒ no SME injected (additive).
	RenderProjectSME func() string

	// RenderAgents, if set, is called each turn and appended to SystemPrompt:
	// the catalog of helpers the agent can spawn, so ones added, renamed or
	// removed while it runs show up without a restart (TEN-405). nil ⇒ none.
	RenderAgents func() string

	// Stopping, if set, reports whether the process is stopping (TEN-499). A
	// turn cancelled while it is true skips the salvage synthesis (an answer
	// nobody is waiting for, which could hold the teardown for 30 s) and
	// records the interrupted turn in the archive instead. nil ⇒ never.
	Stopping func() bool

	// OnEpisode, if set, sees each turn's episode just before it is written,
	// under the turn's context: it may add tags, and it is where a fleet
	// master hands each machine the part of the turn that is that machine's
	// (TEN-532). It must not block: the turn waits for it. nil ⇒ none.
	OnEpisode func(ctx context.Context, ep *episodic.Episode)

	// EpisodeVisibility overrides the default `private` visibility used
	// when this agent's turns are persisted to the episodic store.
	// Sub-agents spawned by an orchestrator (see cmd/tenant/team.go) set
	// this to `shared` so the parent orchestrator's retrieval can surface
	// their work via the assembler's agent-glob filter (TEN-45). Empty
	// (default) → falls through to `VisibilityPrivate`.
	EpisodeVisibility string

	// LazyTools sets on-demand tool loading (TEN-228): the per-turn tool array
	// carries only the working set plus the `tool_search` and `load_tool`
	// meta-tools, while a cheap CATALOG of every enabled tool goes in the
	// system prompt. The model finds a tool with tool_search or names it to
	// load_tool. Keeps tool tokens flat as the catalog grows AND preserves
	// access to unranked tools. nil = automatic: on when more tools are
	// enabled than the profile's LazyToolsThreshold; true / false = always on
	// / off (TEN-687). Decided per turn, so a model swap re-decides it.
	LazyTools *bool

	// PerTurnToolRanking re-ranks the surfaced tools against every turn's query
	// (the pre-TEN-505 behaviour). Off (the default) keeps a sticky set per
	// session: ranking only ever appends, in a stable order, so the tools array
	// at the top of the prompt stays byte-identical and the model server's
	// prefix cache survives from turn to turn.
	PerTurnToolRanking bool

	// Attachments saves the images tools hand the model (web_screenshot,
	// os_read_image; TEN-493). nil means the store beside Archive (the same
	// data directory); with neither, tool images are dropped and the tool's
	// text result still arrives.
	Attachments *attach.Store
}

// RouteRequest is the agent-owned metadata passed to the optional route hook.
// It deliberately contains no classifier types, keeping agent independent of
// the route package.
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

// RouteObservation is the generic result of an out-of-band route hook. Text is
// suitable for a one-line operator event; Tags are persisted on the episode.
// Applied is set only when Role is an active, policy-approved selection.
type RouteObservation struct {
	Text          string
	Tags          []string
	Role          model.Role
	Applied       bool
	StickySession bool
	// ConstrainProfiles makes AllowedProfiles an exact ID->provider-kind
	// allowlist for the selected primary and its fallback chain. An empty map
	// then denies every routed profile.
	ConstrainProfiles    bool
	AllowedProfiles      map[string]string
	ExpectedProfileID    string
	ExpectedProviderKind string
	// EffortHint asks for a per-request ReasoningEffort variant of the routed
	// profile (TEN-292). Best-effort: an unbuildable variant silently keeps
	// the routed base profile.
	EffortHint string
}

// RouteHook observes one prompt. Agent invokes it in a goroutine and recovers
// hook panics, so routing remains an optional optimization.
type RouteHook func(context.Context, RouteRequest) RouteObservation

// RouteActive reports whether a request is eligible for active routing. It is
// intentionally separate from RouteHook so shadow mode never waits for a
// classifier. The cmd layer owns the rollout-stage and surface policy.
type RouteActive func(RouteRequest) bool

// RouteSticky snapshots the live sticky-session policy independently of a
// classifier result, so a timeout/failure can still pin the planner tier if
// that planner emits tool-call syntax.
type RouteSticky func(RouteRequest) bool

// RouteSurface identifies the caller driving a turn. Rollout policy decides
// which surfaces may actively route; Interactive is also used for prefixes.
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

// RouteOverride is a one-turn operator clamp parsed from !big / !local.
type RouteOverride string

const (
	RouteOverrideBig   RouteOverride = "big"
	RouteOverrideLocal RouteOverride = "local"
)

// ParseRoutePrefix strips one supported one-shot prefix. A bare prefix leaves
// an empty query, which Turn rejects like any other empty user message.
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

// Compactor compresses a working-set message slice — summarizing old
// turns into a handoff and keeping the recent tail. Returns the new slice
// and whether anything changed. Implemented by internal/memory/compress.
type Compactor interface {
	Compact(ctx context.Context, msgs []working.Message) ([]working.Message, bool, error)
}

// SkillCard is one retrieved T4 skill (a reusable recipe).
type SkillCard struct {
	Name        string
	Description string
	Recipe      string
}

// SkillRetriever returns the top-K skills most relevant to a query
// embedding. Implemented by the skills store (kept as an interface so
// the agent doesn't depend on the skills package directly).
type SkillRetriever interface {
	RetrieveSkills(ctx context.Context, embedding []float32, k int) ([]SkillCard, error)
}

// Agent runs the bounded ReAct loop.
type Agent struct {
	cfg                       Config
	judgeRetryAt              atomic.Int64  // unix ns: a judge outage skips judging until then (TEN-510)
	callSeq                   atomic.Uint64 // numbers the tool call ids ownCallIDs mints (TEN-686)
	log                       *slog.Logger
	evlog                     string // the log its turns events go to: its logger's (logs.SourceOf), else turns
	plannerRole, embedderRole model.Role

	// Interjection support: a running turn can accept a mid-flight user
	// message, fold it into the working set, and let the planner decide to
	// address-and-resume or pivot. injectMu guards both fields.
	injectMu   sync.Mutex
	injections []injection
	iterCancel context.CancelFunc // cancels the in-flight planner call; nil between calls

	// router is swappable at runtime (the /model live-switch). Turn reads it
	// once at the top, so a swap applies to the NEXT turn — no mid-turn races.
	router atomic.Pointer[model.Router]

	// turnTrace is the running turn's trace ID; emit stamps it on every event
	// the turn raises, so each log line joins its runs.db record (TEN-362).
	turnTrace atomic.Pointer[string]

	// warnedGates dedupes the unrecognized-capability-gate warning (one per
	// gate per agent lifetime). Mutated only from Turn (turns are serialized
	// per agent), like the compaction state below.
	warnedGates map[string]bool

	// stickyTools is the session's surfaced tool set, by name in the order it
	// was first surfaced (TEN-505). Mutated only from Turn and ClearContext
	// (turns are serialized per agent); emptied by compaction, which
	// invalidates the prefix cache anyway, so the next turn ranks afresh.
	stickyTools []string

	// compaction is the post-turn compaction trigger's hysteresis state
	// (TEN-102). Mutated only from Turn's post-turn defer (turns are serialized
	// per agent).
	compaction *hysteresis
	infoFlow   *infoFlowTracker

	// Active-route continuity is per Agent/SessionID. routeMu keeps diagnostic
	// tests and any accidentally concurrent callers race-free; production turns
	// are serialized by their owning surface.
	routeMu            sync.Mutex
	previousRoute      model.Role
	stickyRoute        model.Role
	routeContextTokens int
	routeContextBytes  int
	routeContextKnown  bool
}

// Router returns the active router. SetRouter swaps it (e.g. when the operator
// changes the primary model on the fly); the change takes effect next turn.
func (a *Agent) Router() *model.Router { return a.router.Load() }

// SetRouter atomically swaps the active router. No-op on nil.
func (a *Agent) SetRouter(r *model.Router) {
	if r != nil {
		a.router.Store(r)
	}
}

// soul returns the soul to render this turn. When a live holder is wired
// it wins (re-read each turn so operator edits apply without a restart or
// a torn read); otherwise the static Config.Soul is used.
func (a *Agent) soul() *soul.Soul {
	if a.cfg.SoulLive != nil {
		return a.cfg.SoulLive.Load()
	}
	return a.cfg.Soul
}

// stablePrompt is the configured prompt, then, when tools load on demand,
// the tool catalog of the tools this profile may use, then this turn's helper
// catalog: the catalog changes only with the enabled tools and the model, so
// it comes before what may change each turn (TEN-687).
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

// systemPrompt is the configured prompt plus this turn's helper catalog.
func (a *Agent) systemPrompt() string {
	if a.cfg.RenderAgents == nil {
		return a.cfg.SystemPrompt
	}
	return a.cfg.SystemPrompt + a.cfg.RenderAgents()
}

// projectSME renders the current per-project SME doc for system-reserve
// injection, or "" if none is configured (Phase 3). nil-safe.
func (a *Agent) projectSME() string {
	if a.cfg.RenderProjectSME == nil {
		return ""
	}
	return a.cfg.RenderProjectSME()
}

// Interject queues a user message to be folded into the currently running
// turn and interrupts the in-flight planner call so it's picked up right away.
// The agent addresses the message alongside its in-progress task and — unless
// the new instruction overrides it — resumes; the model decides, given the
// full in-progress context. No-op when no turn is running (the message is
// just queued and folded at the next iteration boundary).
func (a *Agent) Interject(msg string) { a.InterjectWithImages(msg, nil) }

// Attachments is where this agent saves images (TEN-493): the TUI saves
// pasted images through it too. nil when the agent has no archive.
func (a *Agent) Attachments() *attach.Store { return a.cfg.Attachments }

// injection is one mid-turn message and the images sent with it.
type injection struct {
	text   string
	images []model.Image
}

// InterjectWithImages is Interject with pictures attached (TEN-493): a pasted
// screenshot sent while a turn runs. Interject's own signature stays as it is
// because surfaces' runner interfaces declare it.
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
		cancel() // bail the current planner call so the loop re-plans now
	}
}

func (a *Agent) setIterCancel(c context.CancelFunc) {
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

func (a *Agent) hasInjections() bool {
	a.injectMu.Lock()
	defer a.injectMu.Unlock()
	return len(a.injections) > 0
}

// New constructs an Agent. Returns an error if any required Config
// field is unset (cleaner than panicking deep inside Turn).
func New(cfg Config) (*Agent, error) {
	if cfg.AgentID == "" {
		return nil, errors.New("agent: AgentID required")
	}
	// Tool images are saved beside the archive that names them, in the same
	// data directory, so every agent with an archive can take them (TEN-493).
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

// FlowFor returns the sensitive results this agent recorded that text quotes,
// to hand along with text to another agent: a sub-agent's final answer going
// back to its parent (TEN-336).
func (a *Agent) FlowFor(text string) Flow {
	return Flow{results: a.infoFlow.quotedByText(text)}
}

// TurnRequest is one user-facing call into the agent.
type TurnRequest struct {
	UserQuery string
	// Images are pictures sent with the message (TEN-493): pasted into the
	// TUI, attached on Discord or iMessage. A turn may carry images and no
	// text; "(image)" then stands in for the text.
	Images []model.Image
	// RouteSurface is empty for background/headless callers, which is always
	// shadow-only. TUI and dashboard set their explicit interactive surface.
	RouteSurface  RouteSurface
	RouteOverride RouteOverride
	// LoopCeiling overrides the profile's PlanLoopCeiling for THIS turn only.
	// 0 = inherit the profile default (normal turns; back-compat). >0 = cap
	// planner↔tool iterations at this value. <0 = unlimited (omit the per-turn
	// cap). Used by /goal runs so a long autonomous loop can iterate freely
	// without raising the global ceiling every normal turn shares (TEN-216).
	LoopCeiling int
	// Meta tags the user message and its archive event (TEN-518): a message a
	// component sent carries {"source": "ui_render", "component", "kind"} so
	// both surfaces can show it was a tap or a form, not typed. nil = typed.
	Meta map[string]any
	// NoJudge keeps the judge in the loop out of this turn: a /goal run
	// judges its own turns (TEN-510).
	NoJudge bool
	// ParentTraceID links this turn's run record to the turn that caused it:
	// a sub-agent's, to the turn that spawned it (TEN-368).
	ParentTraceID string
	// TraceID, when set, is this turn's trace instead of a fresh one: a caller
	// that files the turn elsewhere (a cron run's history) mints it first, so
	// the link holds even when Turn fails without a result.
	TraceID string
}

// TurnQueueEntry is the observable, content-free view of one request waiting
// for a shared agent. Position is one-based in the order requests will be
// admitted; ETA is the scheduler's best estimate based on recent turn times.
// UserQuery is deliberately not exposed because dashboard status is an
// operational surface, not a transcript surface.
type TurnQueueEntry struct {
	Position int
	Source   RouteSurface
	Age      time.Duration
	ETA      time.Duration
}

// TurnQueueStatus is a point-in-time snapshot of shared-turn ingress. Depth
// excludes the currently active turn. OldestAge is zero for an empty queue.
// ActiveSource is the RouteSurface of the running turn ("" when idle), so the
// dashboard can say what the agent is busy with.
type TurnQueueStatus struct {
	Depth        int
	OldestAge    time.Duration
	Entries      []TurnQueueEntry
	ActiveSource string
}

// TurnResult summarizes what happened during the turn.
type TurnResult struct {
	TraceID    string
	Response   string
	ToolTrace  []ToolCallResult
	Iterations int
	Tokens     int                     // total prompt tokens used on the LAST iteration
	Reports    []assemble.BudgetReport // per-iteration budget reports
	Truncated  bool                    // true if ceiling forced a synthesis
	Error      error
	// SkillsTokens estimates the skills section of the system prompt, at
	// toolResultCharsPerToken; 0 when no skill was picked (TEN-688).
	SkillsTokens int
}

type conversationKey struct{}

// WithConversation stamps ctx with the conversation its tool calls belong to.
// Turn stamps its agent's session, one per working set, so a tool can tell
// which conversation called it: the team runtime keys sub-agents by it
// (TEN-326). A caller outside any agent's turn may stamp its own.
func WithConversation(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, conversationKey{}, id)
}

// Conversation is the conversation ctx is stamped with, "" when none.
func Conversation(ctx context.Context) string {
	id, _ := ctx.Value(conversationKey{}).(string)
	return id
}

type callerKey struct{}

// WithCaller stamps ctx with the id of the agent whose turn makes the tool
// calls under it. Turn stamps it beside the conversation, so a tool shared by
// several agents (the chat relays share the main agent's tools) can tell whose
// records it may read: recall reads only the caller's (TEN-686).
func WithCaller(ctx context.Context, agentID string) context.Context {
	return context.WithValue(ctx, callerKey{}, agentID)
}

// Caller is the agent id ctx is stamped with, "" when none.
func Caller(ctx context.Context) string {
	id, _ := ctx.Value(callerKey{}).(string)
	return id
}

type resultCapKey struct{}

// WithResultCap stamps ctx with the per-result token cap the calling model's
// context applies to what the tool returns (Profile.ToolResultCap).
func WithResultCap(ctx context.Context, maxTokens int) context.Context {
	return context.WithValue(ctx, resultCapKey{}, maxTokens)
}

// ResultRoom is the most bytes a tool result can be and still reach the
// calling model whole, as contextView measures it; 0 when nothing caps it or
// ctx carries no cap. A tool that pages (recall) sizes its pages by it, so its
// own framing is never cut (TEN-686).
func ResultRoom(ctx context.Context, sensitive bool) int {
	maxTokens, ok := ctx.Value(resultCapKey{}).(int)
	if !ok {
		return 0
	}
	limit, _ := resultLimit(maxTokens, sensitive)
	return limit
}

type skillSourceKey struct{}

// WithSkillSource stamps ctx with the skill retriever of the agent whose turn
// it is (Turn does; nil leaves ctx as it is).
func WithSkillSource(ctx context.Context, r SkillRetriever) context.Context {
	if r == nil {
		return ctx
	}
	return context.WithValue(ctx, skillSourceKey{}, r)
}

// SkillSource is the skill retriever of the agent whose turn ctx belongs to,
// nil when none: skill_read applies the same eligibility as the retriever
// that listed the skill (TEN-688).
func SkillSource(ctx context.Context) SkillRetriever {
	r, _ := ctx.Value(skillSourceKey{}).(SkillRetriever)
	return r
}

// turnContext stamps a turn's ctx with what its tool calls may ask about:
// the run span, the conversation, the calling agent and its skill retriever.
func (a *Agent) turnContext(ctx context.Context, span *runtrace.Span) context.Context {
	ctx = WithSkillSource(WithCaller(runtrace.WithSpan(ctx, span), a.cfg.AgentID), a.cfg.Skills)
	return WithConversation(ctx, a.cfg.SessionID)
}

type operatorKey struct{}

// ByOperator stamps ctx as work a person started and can be asked about: the
// terminal app stamps everything it starts, and the dashboard each turn of a
// signed-in browser. What nobody stamped has nobody behind it, so a tool that
// needs a person, the screen tools first, refuses it (TEN-634).
func ByOperator(ctx context.Context) context.Context {
	return context.WithValue(ctx, operatorKey{}, true)
}

// FromOperator reports whether ctx was stamped by ByOperator.
func FromOperator(ctx context.Context) bool {
	v, _ := ctx.Value(operatorKey{}).(bool)
	return v
}

// Turn runs one full conversational turn: receives the user query,
// loops planner ↔ tools up to PlanLoopCeiling, and returns the
// assistant's final response. Side effects:
//
//   - Working set grows with user/assistant/tool messages
//   - Archive gets one event per message (durable)
//   - Episodic store gets one row at end of turn (the pair)
//   - Soul is read but never mutated (use ProposeEdit out-of-band)
//
// Cancellation: ctx is checked at every loop boundary. A cancelled
// ctx stops the loop and surfaces ctx.Err() in TurnResult.Error.
func (a *Agent) Turn(ctx context.Context, req TurnRequest) (result *TurnResult, err error) {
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
	ctx = a.turnContext(ctx, span)
	result = &TurnResult{TraceID: traceID}
	started := time.Now().UTC()
	source := string(req.RouteSurface)
	if source == "" {
		source = "headless"
	}
	run := runtrace.Run{
		TraceID: traceID, ParentTraceID: req.ParentTraceID, AgentID: a.cfg.AgentID, SessionID: a.cfg.SessionID,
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
	// The turn's end, as its activity's stop or fail (TurnRun). A cancelled
	// turn (Esc, shutdown) or one that was cut short but still answered
	// stops; one that errored fails.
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
			AgentID: a.cfg.AgentID, SessionID: a.cfg.SessionID, UserQuery: req.UserQuery,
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

	// 1. Resolve planner LLM + embedder. Capture the router ONCE so a
	// mid-turn /model swap can't change models under this turn's feet.
	router := a.Router()
	planner, profile, err := router.LLMForRole(ctx, a.plannerRole)
	if err != nil {
		return nil, fmt.Errorf("agent: resolve planner role: %w", err)
	}
	embedder, _, err := router.EmbedderForRole(ctx, a.embedderRole)
	if err != nil {
		return nil, fmt.Errorf("agent: resolve embedder role: %w", err)
	}

	// 2. Append user message to working + archive.
	now := time.Now().UTC()
	// The images ride this working-set message to the model: the assembler
	// copies the working set and is never handed UserQuery (below), so there
	// is one copy of the message, images and all (TEN-493).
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
		Timestamp: now, AgentID: a.cfg.AgentID, SessionID: a.cfg.SessionID,
		Role: "user", Content: req.UserQuery, Metadata: userMeta,
	})
	// The judge triages the prompt while the planner works (TEN-510).
	jt := a.startJudge(ctx, req)

	// 3. Embed the user query for retrieval.
	queryEmbedding, err := a.embedQuery(ctx, embedder, req.UserQuery)
	if err != nil {
		// Retrieval is best-effort; embedding failures shouldn't kill
		// the turn. Log and continue without retrieval.
		EmbedFailed.Log(a.ev(ctx), "agent", a.cfg.AgentID, "err", err)
	}

	// Active selection joins only after embedding, and only until the deadline
	// measured from EventTurnStart. Any timeout, hook failure, or routed-role
	// resolution error keeps the already-resolved planner path exactly intact.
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
	// Track the role actually used, including planner fallbacks caused by a
	// deadline, classifier/policy failure, or routed-role resolution error.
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

	// 4. Resolve which tools to surface this turn (top-K per profile).
	availableTools, err := a.cfg.Tools.Search(ctx, queryEmbedding, profile.MaxToolsPerCall)
	if err != nil {
		return nil, fmt.Errorf("agent: tool search: %w", err)
	}
	// The whole catalog back means ranking didn't trim this turn (small
	// catalog, or a ranker fallback such as a failed query embedding): it is
	// already stable, and must not stick, or one embedder blip would pin the
	// full catalog for the rest of the session (TEN-505).
	wholeCatalog := len(availableTools) >= len(a.cfg.Tools.All())
	// On-demand loading (TEN-228) decides per turn from the profile (TEN-687);
	// with nothing ranked, its working set is the core tools.
	lazy, loaded := a.lazyOn(profile), map[string]bool{}
	availableTools, wholeCatalog = a.lazyWorkingSet(lazy, availableTools, wholeCatalog)
	// Capability gate (TEN-103): only offer tools the active model may use, so a
	// small local planner never sees an augmentation tool like memory_recall.
	availableTools, droppedGated := filterGatedTools(availableTools, profile)
	a.warnUnknownGateDrops(ctx, droppedGated, profile)
	// Sticky tool set (TEN-505): keep what earlier turns surfaced, in the same
	// order, and append this turn's new picks, so the tools array only changes
	// when it grows.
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
	// Minify the SURVIVORS' JSON schemas before they hit the wire (TEN-227):
	// drop pure-doc keywords + compact whitespace + trim paragraph-length
	// property prose, preserving types/enums/required. Applied here (post rank +
	// gate) so it's uniform across backends AND the budget accounting below
	// counts the same minified specs the backend will send. Canonical registry
	// specs are untouched (operates on copies).
	availableTools = model.MinifyToolSchemas(availableTools)
	// Observability for embedding-ranked tool selection (TEN-225). Emit a
	// per-turn line whether ranking TRIMMED or fell back to the full catalog —
	// the silent-fallback case is exactly what hides a fat tool dump in the
	// prompt every message, so it must be VISIBLE, not silent. Prefer the
	// registry's precise reason (RankingReporter); fall back to the count
	// heuristic for registries that don't report it.
	if rr, ok := a.cfg.Tools.(RankingReporter); ok {
		if ranked, surfaced, catalog, reason, have := rr.RankingStatus(); have {
			if ranked {
				a.emit(Event{Kind: EventToolCatalog,
					Text: fmt.Sprintf("tool ranking ON — %d of %d enabled tools surfaced this turn%s", surfaced, catalog, stickNote)})
			} else {
				a.emit(Event{Kind: EventToolCatalog,
					Text: rankingOffNote(catalog, reason, !wholeCatalog, len(availableTools), stickNote)})
			}
		}
	} else if all := a.cfg.Tools.All(); len(availableTools) < len(all) {
		a.emit(Event{
			Kind: EventToolCatalog,
			Text: fmt.Sprintf("ranked: %d of %d tools surfaced this turn%s", len(availableTools), len(all), stickNote),
		})
	}

	// 5. Build the assembler if not provided.
	asm := a.cfg.Assembler
	if asm == nil {
		asm = assemble.New(assemble.NewLLMCounter(planner))
	}

	// 5b. The system prompt: with lazy loading (TEN-228) the tool catalog
	// comes right after the configured prompt, before the helper roster and
	// the skills, which vary from turn to turn, so it stays in a server's
	// cached prefix (TEN-687). Then the relevant T4 skills (reusable recipes)
	// for this turn; a long one is indexed and skill_read joins the tools
	// (TEN-688).
	sysPrompt := a.stablePrompt(lazy, profile)
	skillsSection, availableTools := a.turnSkills(ctx, queryEmbedding, profile, availableTools)
	sysPrompt += skillsSection
	result.SkillsTokens = len(skillsSection) / toolResultCharsPerToken

	// 5c. Derive the persistent goal header (TEN-102) from the latest compaction
	// summary in the DURABLE working set (not the assembler's truncated view, so
	// it survives even after the summary message itself is truncated from the
	// rendered window). Re-injected into the system block every turn, never
	// summarized — drift mitigation (arXiv:2510.07777). Empty before the first
	// compaction (the raw goal is still verbatim in-context then).
	goalHeader := compress.ExtractGoalHeader(latestSummaryContent(a.cfg.Working.Messages()))

	// 6. Run the bounded loop.
	// After the turn (any exit path), compact the working set if the working
	// tier crossed the hysteresis high-watermark — so the NEXT turn starts lean.
	// Best-effort and post-response, so it never blocks the answer. Hysteresis
	// (vs a single line) stops compaction re-firing every turn near the
	// threshold; the agent owns the state because the assembler is per-turn.
	defer func() {
		// result is a NAMED return (TEN-300 named it so the run-trace finish
		// defer can inspect the outcome). The error paths below do `return nil,
		// err`, which sets result to nil before defers run — so this compaction
		// pass MUST nil-check result first or it dereferences nil (a spawned
		// sub-agent whose planner/assemble errors would otherwise crash the app).
		if result == nil || a.cfg.Compactor == nil || ctx.Err() != nil || len(result.Reports) == 0 {
			return
		}
		last := result.Reports[len(result.Reports)-1]
		if a.compaction.shouldCompact(last.WorkingUsageFrac) {
			a.compactWorking(ctx)
		}
	}()
	consecutiveValidationFailures := 0
	// Oscillation guard (TEN-261): track each round's calls + results across
	// iterations so a model that locks onto the same call breaks out instead of
	// burning the whole ceiling. The operator's PlanLoopCeiling stays in force.
	var lastToolSig string
	repeatRuns := 0
	var stuckErr error
	overflowCompacted := false // one-shot emergency compaction on a mid-turn context overflow
	ceiling := profile.PlanLoopCeiling
	if ceiling <= 0 {
		ceiling = 5 // safe default if profile didn't set it
	}
	// A per-turn override (e.g. an active /goal run) decouples THIS turn's
	// iteration budget from the global PlanLoopCeiling every normal turn shares:
	// >0 sets it, <0 = unlimited (omit the cap). 0 leaves the profile default in
	// place (TEN-216).
	if req.LoopCeiling != 0 {
		ceiling = req.LoopCeiling
	}
	unlimitedLoop := ceiling < 0

	for iter := 1; unlimitedLoop || iter <= ceiling; iter++ {
		if err := ctx.Err(); err != nil {
			if a.cfg.Stopping != nil && a.cfg.Stopping() {
				// Tenant is stopping (TEN-499): the cut is recorded where
				// `continue` will find it, and no salvage below — the stop
				// budget is for making the data safe, not for an answer
				// that would never be delivered.
				a.archiveEvent(ctx, archive.Event{
					Timestamp: time.Now().UTC(), AgentID: a.cfg.AgentID, SessionID: a.cfg.SessionID,
					Role: "system", Content: "turn interrupted: Tenant stopped",
					Metadata: map[string]any{"kind": "turn_interrupted", "reason": "stop", "tools_run": len(result.ToolTrace)},
				})
				result.Error = err
				return result, nil
			}
			// Don't return empty — the agent has been gathering tool data
			// (web_read, wiki_search, etc.) and that working memory IS the
			// answer; we just never asked the model to synthesize it. Run
			// a bounded best-effort synthesis on a fresh context so a wave-
			// timeout in the research orchestrator turns into a partial
			// report instead of "(no result)".
			if len(result.ToolTrace) > 0 {
				salCtx, salCancel := context.WithTimeout(context.Background(), 30*time.Second)
				if final, ferr := a.synthesizeFinal(salCtx, planner, profile, asm, queryEmbedding, goalHeader); ferr == nil && strings.TrimSpace(final) != "" {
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

		// Fold any mid-turn user interjections into the working set before
		// assembling, so the planner sees them THIS iteration and decides
		// whether to address-and-resume or pivot.
		for _, inj := range a.takeInjections() {
			ts := time.Now().UTC()
			a.cfg.Working.Append(working.Message{
				Role: "user",
				Content: "[The user interjected mid-task. Address this now, then resume your " +
					"original task — unless it overrides the task.]\n" + inj.text,
				Images:    inj.images,
				Timestamp: ts,
			})
			a.archiveEvent(ctx, archive.Event{
				Timestamp: ts, AgentID: a.cfg.AgentID, SessionID: a.cfg.SessionID,
				Role: "user", Content: inj.text, Metadata: imagesMeta(inj.images),
			})
			a.emit(Event{Kind: EventInterject, Iter: iter, Text: inj.text})
			if jt != nil {
				jt.request.WriteString("\n" + inj.text) // the judge checks the ask as it grew
			}
		}

		result.Iterations = iter

		// Per-iteration tool array. With lazy loading (TEN-228) it's the working
		// set + load_tool + whatever the model has loaded so far, rebuilt each
		// iteration so a just-loaded tool's schema appears on the next step.
		// Otherwise it's the static surfaced set.
		iterTools := availableTools
		if lazy {
			iterTools = a.buildLazyTools(availableTools, loaded, profile)
		}

		assembled, err := asm.Assemble(ctx, assemble.Request{
			Profile:       profile,
			Soul:          a.soul(),
			SystemPrompt:  sysPrompt,
			UserProfile:   a.cfg.UserProfile.Render(),
			ProjectSME:    a.projectSME(),
			GoalHeader:    goalHeader,
			Tools:         iterTools,
			Working:       a.cfg.Working,
			EpisodicStore: a.cfg.Episodic,
			SemanticStore: a.cfg.Semantic,
			Query:         assemble.RetrievalQuery{Embedding: queryEmbedding},
			AgentID:       a.cfg.AgentID,
			// We deliberately DON'T pass UserQuery here — the user
			// query is already in the working set as the first append
			// of this turn. Passing it again would double-stamp.
		})
		if err != nil {
			return nil, fmt.Errorf("agent: assemble iter=%d: %w", iter, err)
		}
		result.Tokens = assembled.BudgetReport.Total
		result.Reports = append(result.Reports, assembled.BudgetReport)
		br := assembled.BudgetReport
		contextUpper := estimateAssembledContextUpper(assembled.Messages, iterTools)
		a.noteRouteContext(max(br.Total, contextUpper), estimateRouteContextBytes(a.cfg.Working.Messages()))
		a.emit(Event{Kind: EventMemory, Iter: iter, Budget: &br})

		// Run the planner under a per-iteration cancel so an Interject can
		// bail this call and re-plan immediately with the new message.
		iterCtx, iterCancel := context.WithCancel(ctx)
		a.setIterCancel(iterCancel)
		thinkStart := a.thinking(iter)
		resp, err := a.plan(iterCtx, planner, profile.ToolFormat, iter, model.GenerateRequest{
			Messages: assembled.Messages,
			Tools:    iterTools,
		})
		a.thought(ctx, iter, thinkStart, err)
		a.setIterCancel(nil)
		iterCancel()

		// Interrupt handling FIRST — independent of how a (possibly
		// streaming) planner call reported cancellation. A cancelled stream
		// can surface as an error OR as a truncated-but-nil-error response, so
		// we must not infer interrupt state from err alone.
		if ctx.Err() != nil {
			// Hard interrupt (Esc / app shutdown): stop the turn cleanly.
			result.Error = ctx.Err()
			return result, nil
		}
		if a.hasInjections() {
			// Soft interrupt: a user message was queued mid-call. Discard this
			// (possibly partial) result and re-plan with it folded in. Free
			// slot — the user steering shouldn't burn the loop budget.
			iter--
			continue
		}
		if err != nil {
			// A mid-turn context overflow means the assembled prompt outgrew the
			// server's window. Accurate token budgeting should prevent this, but a
			// context length misconfigured above the server's real per-request
			// window, or a single oversized turn, can still hit it. Compact the
			// working set once and retry the iteration rather than killing the
			// turn; the one-shot guard stops an unrecoverable overflow from
			// looping. (llama.cpp "Failed to tokenize prompt" turn deaths.)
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
		if resp.Usage.PromptTokens > 0 || resp.Usage.CompletionTokens > 0 {
			span.AddUsage(resp.Usage.PromptTokens, resp.Usage.CompletionTokens)
			a.emit(Event{Kind: EventUsage, Iter: iter,
				PromptTokens: resp.Usage.PromptTokens, CompletionTokens: resp.Usage.CompletionTokens})
		}
		if resp.Text != "" {
			a.emit(Event{Kind: EventAssistant, Iter: iter, Text: resp.Text})
		}

		// Append the assistant message regardless of whether it has
		// tool calls — the model emitted it, archive it.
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
			// Empty-final guard. Merged "thinking" models (aeon-ultimate /
			// qwen-derived merges) sometimes emit a turn with no tool calls
			// AND no visible text — the whole response was a <think> block
			// that got stripped, OR the model just bailed. Returning empty
			// here cascaded into "(no result)" research reports even when
			// the agent had gathered thousands of chars of real page text
			// via web_read. Treat it as a degenerate finish and force a
			// tools-off synthesis from the working memory, same path as
			// loop-ceiling — that gives the model one more chance to write
			// the answer it implicitly already has.
			if strings.TrimSpace(resp.Text) == "" && len(result.ToolTrace) > 0 {
				EmptyFinal.Log(a.ev(ctx), "agent", a.cfg.AgentID, "iter", iter, "tools_called", len(result.ToolTrace))
				final, ferr := a.synthesizeFinal(ctx, planner, profile, asm, queryEmbedding, goalHeader)
				if ferr == nil && strings.TrimSpace(final) != "" {
					result.Response = final + a.judgeForced(ctx, jt, iter, result.ToolTrace, final, span)
					a.emit(Event{Kind: EventFinal, Iter: iter, Text: result.Response})
					a.persistEpisode(ctx, episodePrompt(req), final, result.ToolTrace, queryEmbedding, embedder, routeState)
					return result, nil
				}
				// Synthesis also empty — fall through to the original
				// behavior so we don't loop forever on a stuck model.
			}
			// The judge in the loop (TEN-510): a task's answer is checked, and
			// sent back with a nudge while rounds (and the loop) allow.
			// A send-back gets a free iteration, as an interjection does: the
			// rounds cap bounds it, and a long task's last check can't fall
			// through into the ceiling's forced synthesis.
			note := ""
			if jt != nil {
				var nudge string
				nudge, note = a.judgeFinal(ctx, jt, iter, true, result.ToolTrace, resp.Text, span)
				if nudge != "" {
					ts := time.Now().UTC()
					a.cfg.Working.Append(working.Message{Role: "user", Content: "[A check of your answer] " + nudge, Timestamp: ts})
					a.archiveEvent(ctx, archive.Event{
						Timestamp: ts, AgentID: a.cfg.AgentID, SessionID: a.cfg.SessionID,
						Role: "user", Content: nudge, Metadata: map[string]any{"kind": "judge_nudge"},
					})
					iter--
					continue
				}
			}
			// Final response. Persist episode and return. The judge's note is
			// for the reader, not the record: memory keeps the model's words.
			result.Response = resp.Text + note
			a.emit(Event{Kind: EventFinal, Iter: iter, Text: result.Response})
			a.persistEpisode(ctx, episodePrompt(req), resp.Text, result.ToolTrace, queryEmbedding, embedder, routeState)
			return result, nil
		}

		// Lazy tool loading (TEN-228): intercept load_tool and tool_search
		// calls in-agent — they aren't mux tools (so they would fail
		// validation), and the agent owns the per-turn loaded set. Handle them
		// here, then drop them from the batch. If they were the ONLY calls this
		// iteration, re-plan with the freshly-loaded tools (TEN-687).
		if lazy {
			if loads, rest := splitLoadToolCalls(resp.ToolCalls); len(loads) > 0 {
				for _, call := range loads {
					a.emit(Event{Kind: EventToolCall, Iter: iter, Tool: call.Name, ToolCallID: call.ID, Args: string(call.Arguments)})
					a.handleMetaTool(ctx, call, loaded, iterTools, profile)
				}
				// rest is a FRESH slice — does NOT alias the assistant message's
				// ToolCalls already recorded in the working set (see
				// splitLoadToolCalls).
				resp.ToolCalls = rest
				if len(resp.ToolCalls) == 0 {
					continue // only load_tool this iteration — re-plan with it loaded
				}
			}
		}

		// Validate every tool call. If ANY fail, feed errors back as
		// tool results and continue (giving the model a chance to fix).
		// Two consecutive iterations of all-invalid calls → bail.
		allInvalid := true
		validCalls := make([]model.ToolCall, 0, len(resp.ToolCalls))
		// callFlows[i] is the sensitive provenance validCalls[i] carries once
		// the operator approved the flow; a delegating tool hands it to the
		// agent it starts (DispatchFlow, TEN-336).
		callFlows := make([]Flow, 0, len(resp.ToolCalls))
		// refusedCalls[i] is the result validCalls[i] already has: its tool
		// said it would refuse it, and it is not run (TEN-653).
		var refusedCalls map[int]ToolCallResult
		for _, call := range resp.ToolCalls {
			call = unstringifyArgs(call, a.cfg.Tools)
			if err := validateToolCall(call, a.cfg.Tools); err != nil {
				span.AddTool(runtrace.ToolCall{ID: call.ID, Name: call.Name, Host: callHost(call), Arguments: string(call.Arguments), Result: err.Error(), Outcome: "validation_error"})
				a.feedValidationError(ctx, call, err)
				continue
			}
			// Capability gate (TEN-103) — defense in depth: validation +
			// dispatch route by name against the FULL registry, so a model that
			// emits a gated tool it wasn't offered (hallucination, leakage) would
			// otherwise still reach the dispatcher. Refuse it here with a clean
			// tool error instead.
			if spec, ok := a.cfg.Tools.Get(call.Name); ok && spec.Gate != "" && !profile.AllowsTool(spec.Gate) {
				span.AddTool(runtrace.ToolCall{ID: call.ID, Name: call.Name, Host: callHost(call), Arguments: string(call.Arguments), Outcome: "denied"})
				a.feedToolResult(ctx, ToolCallResult{
					Call:    call,
					Result:  fmt.Sprintf("%q is not available for the current model.", call.Name),
					IsError: true,
				}, profile.ToolResultCap(), a.canReadOn(profile))
				continue
			}
			var flow Flow
			if spec, ok := a.cfg.Tools.Get(call.Name); ok && spec.Outbound {
				leaving := outboundPart(call.Arguments, spec.OutboundArgs)
				if label, matched := a.infoFlow.match(leaving); matched {
					// A call its tool would refuse outright is refused in the
					// tool's words, and the operator is not asked about data
					// that was never going to leave (TEN-653). The tool is asked
					// only here, where there is a question to put, and only for
					// a call nothing in this response runs before: an earlier
					// call can change what a later one meets, and then the
					// answer now is not the answer at its turn. The refusal is
					// the call's result, as if it had been dispatched and
					// refused there; the call itself is never run, since what
					// refused it may be gone by then.
					if len(validCalls) == 0 {
						if res, refused := askRefusal(a.ev(ctx), a.cfg.Dispatcher, call); refused {
							refusedCalls = map[int]ToolCallResult{0: res}
							allInvalid = false
							validCalls = append(validCalls, call)
							callFlows = append(callFlows, Flow{})
							continue
						}
					}
					// Two gates, said on every surface's card (TEN-343): this one asks
					// whether the data may leave; the tool's own permission, checked
					// at dispatch, whether it may run.
					detail := fmt.Sprintf("%s arguments contain %s data from %s. This check is separate from %s's own permission: it asks whether that data may leave, not whether the tool may run.",
						call.Name, label.Sensitivity, label.Provenance, call.Name)
					approved := a.cfg.ConfirmSensitiveEgress != nil &&
						a.cfg.ConfirmSensitiveEgress(ctx, "sensitive_egress", detail)
					if !approved {
						a.feedToolResult(ctx, ToolCallResult{
							Call: call, IsError: true,
							Result: fmt.Sprintf("blocked: %s arguments contain %s data from %s and outbound egress was not approved", call.Name, label.Sensitivity, label.Provenance),
						}, profile.ToolResultCap(), a.canReadOn(profile))
						continue
					}
					flow = Flow{results: a.infoFlow.quotedByArgs(leaving)}
				}
			}
			allInvalid = false
			validCalls = append(validCalls, call)
			callFlows = append(callFlows, flow)
		}
		if allInvalid {
			consecutiveValidationFailures++
			if consecutiveValidationFailures >= 2 {
				result.Error = ErrTooManyValidationFailures
				return result, nil
			}
			continue
		}
		consecutiveValidationFailures = 0

		// Dispatch in bounded parallel.
		parallel := profile.MaxParallelTools
		if parallel <= 0 {
			parallel = 1
		}
		for _, call := range validCalls {
			a.emit(Event{Kind: EventToolCall, Iter: iter, Tool: call.Name, Host: callHost(call), ToolCallID: call.ID, Args: string(call.Arguments)})
		}
		toolStart := time.Now()
		batchResults := dispatchBatch(WithResultCap(a.ev(ctx), profile.ToolResultCap()), validCalls, callFlows, refusedCalls, parallel, a.cfg.Dispatcher)
		seen := make([]string, 0, len(batchResults)) // what the model saw this round, for the repeat guard
		span.AddToolTime(time.Since(toolStart))
		for _, br := range batchResults {
			if spec, ok := a.cfg.Tools.Get(br.Call.Name); ok && br.Err == nil && !br.IsError {
				br.Labels = append([]model.InfoFlowLabel(nil), spec.ResultLabels...)
				// record keeps up to infoFlowMaxResultBytes, the same bound
				// contextView holds a sensitive result to, so every byte the
				// model can see is tracked, even past a token cap that archive-
				// sourced compaction may still summarize from (TEN-336). For a
				// tool that says what it read (ReportsRead), that is what is
				// tracked, and its own words around it are not (TEN-653).
				if spec.ReportsRead {
					a.infoFlow.record(br.Labels, strings.Join(br.read, "\n"))
				} else {
					a.infoFlow.record(br.Labels, br.Result)
				}
				// A delegating tool's result can quote its sub-agents' sensitive
				// reads: track those and label the result with them (TEN-336).
				a.infoFlow.adopt(br.reported.results)
				for _, label := range br.reported.Labels() {
					br.Labels = appendLabel(br.Labels, label)
				}
				br.Images = a.saveToolImages(ctx, br)
			} else {
				// A failed call's text can be somebody else's too (a fleet
				// machine's error is that machine's words): what the tool
				// reported is tracked and labelled all the same (TEN-531), and
				// so is what a refused call had read by then (TEN-653).
				a.infoFlow.adopt(br.reported.results)
				if ok && spec.ReportsRead {
					a.infoFlow.record(spec.ResultLabels, strings.Join(br.read, "\n"))
				}
				for _, label := range br.reported.Labels() {
					br.Labels = appendLabel(br.Labels, label)
				}
				if len(br.rawImages) > 0 {
					// A failed or unregistered call has no result labels to give
					// its images, so they aren't attached; say so (TEN-493).
					ImageDropped.Log(a.ev(ctx), "agent", a.cfg.AgentID, "tool", br.Call.Name, "err", "the tool call failed")
				}
			}
			result.ToolTrace = append(result.ToolTrace, br)
			toolOutcome := "success"
			if br.IsError || br.Err != nil {
				toolOutcome = "error"
			}
			toolResult := br.Result
			if br.Err != nil && toolResult == "" {
				toolResult = br.Err.Error()
			}
			host := callHost(br.Call)
			span.AddTool(runtrace.ToolCall{ID: br.Call.ID, Name: br.Call.Name, Host: host, Arguments: string(br.Call.Arguments), Result: toolResult, Outcome: toolOutcome})
			a.emit(Event{Kind: EventToolResult, Iter: iter, Tool: br.Call.Name, Host: host, ToolCallID: br.Call.ID, Result: toolResult, IsErr: toolOutcome == "error", Duration: br.Duration})
			// The operational record of the call; its payloads are the
			// diagnostic rows above (EntryFor).
			kv := []any{"agent", a.cfg.AgentID, "iter", iter, "tool", br.Call.Name, "duration", br.Duration}
			if host != "" {
				kv = append(kv, "host", host)
			}
			if toolOutcome == "error" {
				if br.Err != nil {
					kv = append(kv, "error", br.Err)
				}
				ToolFailed.Log(a.ev(ctx), kv...)
			} else {
				ToolDone.Log(a.ev(ctx), kv...)
			}
			seen = append(seen, fmt.Sprintf("%q %q %q %q", br.Call.Name, br.Call.Arguments, a.feedToolResult(ctx, br, profile.ToolResultCap(), a.canReadOn(profile)), imagePaths(br.Images)))
		}

		// Oscillation guard (TEN-261): the same calls getting the same results for
		// RepeatGuard() rounds in a row means no new information is arriving, so
		// stop and synthesize instead of looping to the ceiling. A poll whose
		// output changes (a job's CPU time, a growing log) never trips it (TEN-506).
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

	// 7. Loop ended without a final response — ceiling hit, or the oscillation
	// guard broke us out (stuckErr). Either way, force a synthesis from gathered
	// results; the reported error distinguishes the two causes.
	loopErr := ErrLoopCeilingReached
	if stuckErr != nil {
		loopErr = stuckErr
	}
	final, err := a.synthesizeFinal(ctx, planner, profile, asm, queryEmbedding, goalHeader)
	if err != nil {
		result.Error = fmt.Errorf("%w; forced synthesis also failed: %v", loopErr, err)
		a.emit(Event{Kind: EventError, Text: result.Error.Error()})
		return result, nil
	}
	result.Response = final + a.judgeForced(ctx, jt, 0, result.ToolTrace, final, span)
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

// microcompact applies the compactor's no-LLM tool-result elision pass when the
// configured compactor supports one (compress.Compressor does). It shrinks stale
// tool-result BODIES to stubs while the full bodies stay durable in the archive —
// lossless at the system level, so it runs BEFORE the LLM summarizer (and shrinks
// its input too). Best-effort: an error is logged and treated as "no change".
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

// runCompact invokes the configured Compactor. If it supports archive-sourced
// compaction (compress.Compressor does), the agent passes a Reader over its own
// archive + this session's id, so the summarizer works from the raw transcript
// (drift-free) instead of folding a prior summary. Falls back to plain Compact.
func (a *Agent) runCompact(ctx context.Context, msgs []working.Message) ([]working.Message, bool, error) {
	if ac, ok := a.cfg.Compactor.(interface {
		CompactWithArchive(context.Context, []working.Message, *archive.Reader, string) ([]working.Message, bool, error)
	}); ok {
		var rdr *archive.Reader
		if a.cfg.Archive != nil {
			rdr = a.cfg.Archive.Reader()
		}
		return ac.CompactWithArchive(ctx, msgs, rdr, a.cfg.SessionID)
	}
	return a.cfg.Compactor.Compact(ctx, msgs)
}

// compactWorking runs microcompaction (cheap, no LLM) and then the configured
// Compactor over the working set, swapping in the result. Best-effort: errors
// are logged, not propagated (a failed compaction must never break a turn).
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
			// The elision is lossless (bodies live in the archive); keep it even
			// though summarization failed.
			a.cfg.Working.Replace(msgs)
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
	a.stickyTools = nil // the prefix cache is gone anyway: next turn ranks afresh (TEN-505)
	a.emit(Event{Kind: EventCompact, Text: fmt.Sprintf("%d → %d messages", origLen, len(msgs))})
}

// stickToolSet merges this turn's ranked tools into the session's sticky set
// (TEN-505): earlier picks first, in the order they were surfaced, then new
// ones in rank order. Nothing is re-sorted, so the tools array stays identical
// until a tool is added. A sticky tool since disabled, or gated off by a model
// swap, drops out. Returns the merged specs and how many were added and
// dropped this turn.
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

// stickTool appends a tool the model loaded on demand (TEN-228) to the sticky
// set, so later turns keep it without another load_tool round.
func (a *Agent) stickTool(name string) {
	if a.cfg.PerTurnToolRanking || slices.Contains(a.stickyTools, name) {
		return
	}
	a.stickyTools = append(a.stickyTools, name)
}

// filterGatedTools drops specs whose capability gate the active profile
// disallows (Profile.AllowsTool), so the model is only offered tools it may
// actually use. Ungated specs (Gate=="") always pass. (TEN-103)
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

// warnUnknownGateDrops makes deny-by-ignorance VISIBLE. Denying an
// unrecognized gate is the right posture (fail-safe); doing it silently is
// not - a hidden tool reads as "not available" to the model and as "it
// should be there, the code registers it" to the operator, the exact
// shape that cost days on the cron-surface starvation. A gate the profile
// KNOWS and denies (explicit capability, heuristic said no) is deliberate
// and stays quiet. Warned once per gate per agent - turns are serialized
// per agent, so the map needs no lock (same discipline as compaction).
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

// latestSummaryContent returns the Content of the most recent compaction-summary
// message in the working set, or "" if none exists yet. The persistent goal
// header (TEN-102) is re-derived from it each turn — scanning the durable set
// (not a truncated render) is what lets the goal survive after the summary
// message itself is dropped from the rendered window.
func latestSummaryContent(msgs []working.Message) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Kind == compress.KindCompactionSummary {
			return msgs[i].Content
		}
	}
	return ""
}

// CompactNow forces microcompaction + a working-set compaction regardless of the
// budget signal (the manual /compress command). Returns the before/after message
// counts. A no-op (before == after, nothing elided) means there wasn't enough to
// compact.
func (a *Agent) CompactNow(ctx context.Context) (before, after int, err error) {
	if a.cfg.Compactor == nil {
		return 0, 0, errors.New("agent: context compaction is not configured")
	}
	msgs := a.cfg.Working.Messages()
	before = len(msgs)
	msgs, microChanged := a.microcompact(ctx, msgs)
	out, changed, cerr := a.runCompact(ctx, msgs)
	if cerr != nil {
		return before, before, cerr
	}
	if changed {
		msgs = out
	}
	if changed || microChanged {
		a.cfg.Working.Replace(msgs)
		a.stickyTools = nil // as compactWorking: the next turn ranks afresh (TEN-505)
		a.emit(Event{Kind: EventCompact, Text: fmt.Sprintf("%d → %d messages", before, len(msgs))})
	}
	return before, len(msgs), nil
}

// ClearContext wipes the working set — a fresh conversation for THIS session,
// like a terminal `clear` for the agent's short-term memory. Durable layers
// (episodic memory, distilled facts, the archive, the soul) are untouched, so
// recall and learned facts survive. Returns the number of messages cleared.
// Call only between turns (the TUI guards on !busy). (TEN-181)
// Conversation is a copy of the working set: the messages the model sees,
// oldest first, for a surface that shows the conversation so far (TEN-515).
func (a *Agent) Conversation() []working.Message { return a.cfg.Working.Messages() }

func (a *Agent) ClearContext() int {
	n := a.cfg.Working.Len()
	a.cfg.Working.Reset()
	a.stickyTools = nil
	if a.compaction != nil {
		a.compaction.armed = false // disarm; the next turn re-evaluates from ~empty
	}
	return n
}

// embedQuery wraps the embedder call. Returns an empty embedding on
// failure (caller treats nil/empty as "no retrieval").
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

// synthesizeFinal is the "no more tools, give me your best answer"
// fallback when PlanLoopCeiling is reached. Sets Tools to empty so
// the model can't keep stalling.
func (a *Agent) synthesizeFinal(ctx context.Context, planner model.LLM, profile model.Profile, asm *assemble.Assembler, queryEmbedding []float32, goalHeader string) (string, error) {
	final, err := asm.Assemble(ctx, assemble.Request{
		Profile:    profile,
		Soul:       a.soul(),
		GoalHeader: goalHeader,
		SystemPrompt: a.systemPrompt() + "\n\n" +
			"== FINAL ANSWER MODE — NO TOOLS ==\n" +
			"Tool usage is COMPLETE. No tools are available this turn. Write your final\n" +
			"answer DIRECTLY as plain markdown prose, using ONLY information already in\n" +
			"this conversation (from earlier tool results above).\n\n" +
			"CRITICAL: Do NOT emit ANY tool-call markup. This includes:\n" +
			"  - <tool_call>...</tool_call> blocks (any shape)\n" +
			"  - <function=NAME>...</function> tags\n" +
			"  - <parameter=KEY>...</parameter> tags\n" +
			"  - ```tool_code fenced blocks\n" +
			"  - `tool_name(args)` function-call prose\n" +
			"Any tool-call markup will be discarded as garbage. Write prose only.",
		UserProfile:   a.cfg.UserProfile.Render(),
		ProjectSME:    a.projectSME(),
		Tools:         nil, // explicitly no tools
		Working:       a.cfg.Working,
		EpisodicStore: a.cfg.Episodic,
		SemanticStore: a.cfg.Semantic,
		Query:         assemble.RetrievalQuery{Embedding: queryEmbedding},
		AgentID:       a.cfg.AgentID,
	})
	if err != nil {
		return "", err
	}
	thinkStart := a.thinking(0)
	resp, err := planner.Generate(ctx, model.GenerateRequest{
		Messages: final.Messages,
		// No tools — force a text-only finish. Stop sequences kill any model
		// that pattern-matches "I should call another tool" — vLLM stops
		// generation the instant the token sequence appears in the output.
		// Live trigger (aeon-ultimate): model emitted only <tool_call> markup
		// when forced into tools-off synthesis. Stop sequences make that a
		// short empty answer instead of a 200-char tool-call dump.
		StopSequences: []string{"<tool_call", "<function=", "<parameter=", "```tool_code"},
	})
	a.thought(ctx, 0, thinkStart, err)
	if err != nil {
		return "", err
	}
	if span := runtrace.SpanFromContext(ctx); span != nil {
		span.AddUsage(resp.Usage.PromptTokens, resp.Usage.CompletionTokens)
	}
	text := strings.TrimSpace(resp.Text)
	// Fallback: if the model produced nothing usable (stop sequence fired
	// immediately, or the response is still tool-call shaped despite the
	// strong prompt), build a summary from the tool TRACE so downstream
	// synthesis has SOMETHING to work with — better than empty. The agent
	// gathered real page text via web_read etc., we just couldn't get the
	// model to narrate it.
	if text == "" || looksLikeToolCallMarkup(text) {
		text = summarizeToolMemory(a.cfg.Working.Messages())
	}
	now := time.Now().UTC()
	a.cfg.Working.Append(working.Message{
		Role: "assistant", Content: text, Timestamp: now,
	})
	a.archiveEvent(ctx, archive.Event{
		Timestamp: now, AgentID: a.cfg.AgentID, SessionID: a.cfg.SessionID,
		Role: "assistant", Content: text,
	})
	return text, nil
}

// looksLikeToolCallMarkup returns true if the entire string is dominated by
// tool-call markup (the model emitted "<tool_call>..." instead of prose).
// Cheap heuristic: ≥30% of the chars are inside tool-call tags, OR the
// non-whitespace text starts with a tool-call marker.
func looksLikeToolCallMarkup(s string) bool {
	if s == "" {
		return false
	}
	t := strings.TrimLeft(s, " \n\t\r")
	for _, marker := range []string{"<tool_call", "<function=", "<parameter=", "```tool_code"} {
		if strings.HasPrefix(t, marker) {
			return true
		}
	}
	// Count chars inside any tool_call/function block. >30% → garbage.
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

// summarizeToolMemory builds a minimal prose summary from the agent's
// gathered tool results, used as a last-resort answer when the model
// refuses to write one. NOT a great report — but unblocks downstream
// synthesis (the orchestrator's synthesizeReport can write the real
// narrative from this data). Each tool message becomes one bullet.
func summarizeToolMemory(msgs []working.Message) string {
	var b strings.Builder
	b.WriteString("Tool results gathered:\n")
	count := 0
	for _, m := range msgs {
		if m.Role != "tool" || strings.TrimSpace(m.Content) == "" {
			continue
		}
		// Cap each result so a 20K web_read doesn't dominate the answer.
		body := strings.TrimSpace(m.Content)
		if len(body) > 800 {
			body = body[:800] + "…"
		}
		fmt.Fprintf(&b, "- %s\n", body)
		count++
		if count >= 8 { // soft cap — keep the dump bounded
			break
		}
	}
	if count == 0 {
		return "" // nothing gathered — caller falls through to empty path
	}
	return b.String()
}

// SkillReadTool is the tool that returns a skill's full body (TEN-688).
const SkillReadTool = "skill_read"

// skillInlineMax is the body length, in characters, from which a picked skill
// is listed in the prompt by name and description and read with SkillReadTool,
// instead of written out in full (TEN-688).
const skillInlineMax = 600

// turnSkills retrieves the turn's skills, emits their names and renders the
// prompt section ("" when none). A long body is indexed only when the model
// can read it: skill_read is enabled and allowed for the profile, and the
// profile does not keep skills inline. When one is, skill_read is appended to
// tools if the ranker left it out, at the end so the array only grows, and
// joins the sticky set so later turns keep it in place (TEN-505, TEN-688).
func (a *Agent) turnSkills(ctx context.Context, emb []float32, profile model.Profile, tools []model.ToolSpec) (string, []model.ToolSpec) {
	if a.cfg.Skills == nil {
		return "", tools
	}
	cards, err := a.cfg.Skills.RetrieveSkills(ctx, emb, 3)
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
		read.Parameters = model.MinifySchema(read.Parameters) // as the ranked tools were (TEN-227)
		tools = append(tools, read)
		a.stickTool(SkillReadTool)
	}
	return section, tools
}

// renderSkills formats retrieved T4 skills as a system-prompt block. With
// index set, a body of skillInlineMax characters or more is left out and a
// line names the skill_read call that returns it; indexed reports whether
// any was (TEN-688).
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

// thinking tells the live feed a model call is starting (TEN-342), so a slow
// model reads as thinking, not hung. It returns the call's start.
func (a *Agent) thinking(iter int) time.Time {
	a.emit(Event{Kind: EventThinking, Iter: iter})
	return time.Now()
}

// thought ends the call thinking started: the feed shows how long it took,
// and the turn's span adds it to the turn's thinking.
func (a *Agent) thought(ctx context.Context, iter int, start time.Time, err error) {
	d := time.Since(start)
	runtrace.SpanFromContext(ctx).AddThink(d)
	a.emit(Event{Kind: EventThought, Iter: iter, Duration: d.Round(time.Millisecond), IsErr: err != nil})
}

// plan runs one planner generation. Stream off → the buffered Generate
// path (unchanged). Stream on → consume GenerateStream, emitting each
// text delta as EventToken and checking the terminal StreamChunk.Error
// (the silent-failure guard), then assemble the same {Text, ToolCalls}
// the buffered path returns (the backend reassembles tool calls in
// both paths, incl. the Gemma text-block safety net).
// planMaxAttempts bounds how many times a single planner call is re-issued
// after a TRANSIENT stream failure. A hosted provider's load balancer recycles
// the pooled HTTP/2 connection with a GOAWAY as a matter of course; caught
// mid-stream that surfaces as a read error Go can't auto-retry, and with no
// retry here a single one killed whole /goal loops (TEN-215). The planner call
// is idempotent and nothing is committed to the working set until plan()
// returns, so re-issuing on a fresh connection is safe.
const planMaxAttempts = 3

// plan runs one planner call, retrying ONLY on transient connection drops
// (GOAWAY / mid-stream reset). Everything else — including a user interrupt —
// returns immediately. The streamed-token re-render on a retry is cosmetic;
// finalizeAssistant reconciles the bubble to the authoritative final text.
func (a *Agent) plan(ctx context.Context, planner model.LLM, format string, iter int, req model.GenerateRequest) (*model.GenerateResponse, error) {
	for attempt := 1; ; attempt++ {
		resp, err := a.planOnce(ctx, planner, format, iter, req)
		if err == nil {
			if resp != nil {
				a.ownCallIDs(ctx, resp.ToolCalls)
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
		// Brief, cancellable backoff so we don't hammer an endpoint that's
		// mid-recycle. The dropped connection is already marked dead by the
		// transport, so the next attempt dials fresh.
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Duration(attempt) * 300 * time.Millisecond):
		}
	}
}

// ownCallIDs gives a tool call an id of its own where the backend did not:
// the text-format adapters number the calls of each reply call_0, call_1, …,
// so one turn repeats them and recall(call_id) could not name one result, and
// a call may come with no id at all. Such an id becomes call_<tag>_<n>, the
// tag the last 8 characters of the turn's trace id and n this agent's count.
// Any other id (Anthropic toolu_…, OpenAI call_<letters>, vLLM
// chatcmpl-tool-…) goes back to its provider unchanged. It runs in plan,
// before the calls are stored, emitted or archived, so the assistant message
// and the tool results carry the same id (TEN-686).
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

// perReplyCallID reports an id that is empty or call_<digits>, the shape an
// adapter numbers per reply.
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

// innerToolEvents surfaces tools a backend ran in its own process (Claude
// Code's built-ins) as ordinary tool_call / tool_result events, named
// "claude:<Tool>" so they read apart from Tenant's own tools.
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

// planOnce performs exactly ONE planner call (streaming or buffered) and
// returns the fully-consumed response. A partial stream is never returned as
// success — a mid-stream error propagates so plan() can decide whether to
// re-issue.
func (a *Agent) planOnce(ctx context.Context, planner model.LLM, format string, iter int, req model.GenerateRequest) (*model.GenerateResponse, error) {
	ctx = model.WithInnerTools(ctx, a.innerToolEvents(iter))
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
			return nil, ch.Error // terminal error — never treat a partial stream as success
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
	// Clean this model family's display artifacts from the streamed text
	// (harmony channel tokens / <think> blocks). Tool calls were already
	// extracted by the backend's text safety net on the raw stream, so
	// cleaning here only affects display.
	resp.Text = toolfmt.AdapterFor(format).CleanText(sb.String())
	return resp, nil
}

// isRetryableStreamErr reports whether a planner error is a TRANSIENT
// connection drop worth re-issuing — a hosted provider's load balancer
// recycling the pooled HTTP/2 connection (GOAWAY) or a mid-stream reset/EOF.
// It deliberately excludes semantic failures (context overflow, invalid
// request, rate limit, billing) and cancellation, where a retry can't help or
// is outright wrong: a context overflow retries into the same overflow, and a
// cancellation is the user's interrupt. Detection is by error-kind first, then
// a narrow substring set on the wrapped transport text (the stream error is
// formatted as "model: internal error: stream read: <net err>").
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

// feedValidationError appends a tool-result message representing the
// validation failure so the model sees the error on the next iteration.
func (a *Agent) feedValidationError(ctx context.Context, call model.ToolCall, validationErr error) {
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
		Timestamp: now, AgentID: a.cfg.AgentID, SessionID: a.cfg.SessionID,
		Role:       "tool",
		ToolResult: &archive.ToolResult{CallID: call.ID, Content: errMsg, IsError: true},
	})
}

// It returns the result body the model is shown, without the truncation note
// (whose full-length count would make a growing hidden tail look like new
// information to the repeat guard). readOn says the model can page the rest of
// a cut result back with recall (canReadOn), so the note tells it how.
func (a *Agent) feedToolResult(ctx context.Context, r ToolCallResult, maxResultTokens int, readOn bool) (shown string) {
	content := r.Result
	if r.Err != nil {
		content = fmt.Sprintf("tool dispatch error: %s", r.Err.Error())
	}
	now := time.Now().UTC()
	// Cap the copy that re-enters the model's CONTEXT (working set) so a large
	// tool result — a 20K web_read, a wide SQL dump — doesn't dilute a small
	// model's attention or blow the working budget. The archive below always
	// keeps the FULL body, so nothing durable is lost (microcompaction and
	// recall read the archive, not this capped copy).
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
		Timestamp: now, AgentID: a.cfg.AgentID, SessionID: a.cfg.SessionID,
		Role: "tool", Metadata: imagesMeta(r.Images),
		ToolResult: &archive.ToolResult{
			CallID:  r.Call.ID,
			Content: content, // full, untruncated — durable history
			IsError: r.IsError || r.Err != nil,
			Labels:  append([]model.InfoFlowLabel(nil), r.Labels...),
		},
	})
	return body
}

func infoFlowMeta(labels []model.InfoFlowLabel) map[string]any {
	if len(labels) == 0 {
		return nil
	}
	return map[string]any{"infoflow_labels": append([]model.InfoFlowLabel(nil), labels...)}
}

// toolResultCharsPerToken is a coarse heuristic — a safety cap, not a
// tokenizer.
const toolResultCharsPerToken = 4

// canReadOn reports whether the model can read the rest of a cut tool result:
// the full body goes to an archive, and recall is enabled and allowed for this
// profile. Only then does the cut note point at recall (TEN-686).
func (a *Agent) canReadOn(profile model.Profile) bool {
	// archive.Writer.Append refuses an event without a session, and
	// feedToolResult archives under a.cfg.SessionID.
	if a.cfg.Archive == nil || a.cfg.SessionID == "" {
		return false
	}
	spec, ok := a.cfg.Tools.Get("recall")
	return ok && profile.AllowsTool(spec.Gate)
}

// contextView splits a tool result into the body that re-enters the model's
// context and the truncation note that follows it when anything was cut.
// maxTokens > 0 caps every result at roughly that many tokens; <= 0 disables
// the cap. The cut ends on a whole line when one ends near the limit, else on
// a UTF-8 character boundary (cutPoint); the body is an exact prefix and its
// length is the byte offset a later recall reads on from, and a cut on a line
// says through which line (TEN-686). With a recallID the note names that call;
// without one (no archive or no recall tool) it only says what was cut. The
// caller keeps the full result in the archive. A sensitive result is also held
// to infoFlowMaxResultBytes, the size the flow tracker records, so every byte
// of it the model sees is tracked (TEN-336).
func contextView(content string, maxTokens int, sensitive bool, recallID string) (body, note string) {
	limit, byTokens := resultLimit(maxTokens, sensitive)
	if limit == 0 || len(content) <= limit {
		return content, ""
	}
	cut := cutPoint(content, limit)
	body = content[:cut]
	shown := fmt.Sprintf("%d of %d bytes shown", cut, len(content))
	if strings.HasSuffix(body, "\n") {
		// A tool that pages by line (os_read_file) can carry on from here.
		shown += fmt.Sprintf(", through line %d of this result", strings.Count(body, "\n"))
	}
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

// resultLimit is the byte length past which contextView cuts a result, 0 for
// none, and whether that limit is the token cap (else the sensitive bound).
func resultLimit(maxTokens int, sensitive bool) (limit int, byTokens bool) {
	if maxTokens > 0 {
		limit, byTokens = maxTokens*toolResultCharsPerToken, true
	}
	if sensitive && (limit == 0 || infoFlowMaxResultBytes < limit) {
		limit, byTokens = infoFlowMaxResultBytes, false
	}
	return limit, byTokens
}

// cutPoint is where a result longer than limit bytes is cut: right after the
// last newline in the limit's last eighth, so the shown part ends on a whole
// line, else at the last character boundary at or below the limit (TEN-686).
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

// roundSignature joins one round's calls and the results the model was shown
// (name, raw arguments, capped result body; each quoted, so no result bytes can
// mimic a separator), order-independent. The repeat
// guard compares it across iterations: a poll whose visible output changes is
// progress, not a loop, while output that differs only past the context cap
// looks identical to the model and counts as a repeat. "" for no calls.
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
		Timestamp: now, AgentID: a.cfg.AgentID, SessionID: a.cfg.SessionID,
		Role: "assistant", Content: resp.Text,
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
	e.TraceID = runtrace.IDFromContext(ctx)
	if err := a.cfg.Archive.Append(e); err != nil {
		RecordNotSaved.Log(a.ev(ctx), "agent", a.cfg.AgentID, "record", "archive event", "err", err)
	}
}

// persistEpisode writes the completed turn-pair to the T2 episodic
// store. Embedder is allowed to be nil for the synthesis path (we
// pass through the precomputed queryEmbedding).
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
		SessionID:   a.cfg.SessionID,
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
	_ = embedder // reserved for future per-content embedding (response embedding)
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

// turnRouteState joins a fire-and-forget observation to an episode without
// waiting in Turn. If the observation wins the race, its tags go into Insert;
// if the episode wins, the hook appends them afterward on a background path.
type turnRouteState struct {
	mu        sync.Mutex
	tags      []string
	version   uint64
	episodeID int64
	store     *episodic.Store
	evlog     string // the agent's log (Agent.evlog), and its ID, for RecordNotSaved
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
		// A byte is a conservative upper bound for one tokenizer token. Add
		// every byte introduced since the last real assembler budget report.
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
		n += 4 * model.ImagesTokens(msg.Images) // as bytes: the caller divides by 4 (TEN-493)
		for _, call := range msg.ToolCalls {
			n += len(call.Name) + len(call.Arguments)
		}
	}
	return n
}

// estimateAssembledContextUpper is a conservative token upper bound for the
// exact prompt that just ran. Modern tokenizers cannot emit more tokens than
// the UTF-8 bytes they encode; the fixed per-item allowance covers chat/JSON
// framing that is not present in the field strings themselves. Retaining this
// measured bound lets a later big->small transition prove the smaller
// OperationalContextBudget fits instead of trusting chars/4.
func estimateAssembledContextUpper(messages []model.Message, tools []model.ToolSpec) int {
	const framingBytes = 64
	n := framingBytes
	for _, msg := range messages {
		n += framingBytes + len(msg.Role) + len(msg.Content) + len(msg.ToolCallID) + len(msg.Name)
		n += model.ImagesTokens(msg.Images) // an image's tokens don't come from its bytes (TEN-493)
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
				// The caller only logs this error, so it carries the stack.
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
		// EffortHint (TEN-292): applied only after the identity checks pass, so
		// the variant can never mask a changed binding. Best-effort — a variant
		// that fails to build keeps the validated base LLM, and the returned
		// wrapper falls back to that same base LLM (with its TEN-246 chain) at
		// generation time.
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
			// Named explicitly: the hook can finish after its turn has ended.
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

// newSessionID generates an unguessable-ish session ID. Not for
// security — collision avoidance only. Format: "sess_" + 16 hex chars.
func newSessionID() string {
	const hex = "0123456789abcdef"
	now := time.Now().UnixNano()
	buf := make([]byte, 16)
	for i := range buf {
		buf[i] = hex[now&0xf]
		now >>= 4
	}
	return "sess_" + string(buf)
}

// episodePrompt is what a turn's episode records as its prompt: the text,
// plus how many images came with it (episodes stay text; TEN-493).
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

// imagesMeta is how an archive line records the images a message carried:
// references only, never bytes (TEN-493).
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

// saveToolImages saves the images a tool attached and labels them like its
// text result (TEN-493). The egress gate matches recorded text against
// outbound arguments, and pixels give it none, so a labelled image's saved
// path and name are recorded as its fragments: an outbound call naming the
// file is then caught like one quoting a sensitive file. What the model
// transcribes from the pixels is not trackable, the same limit as a model
// paraphrasing text.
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

// imagePaths lists images' saved paths: content-addressed, so the same
// picture twice is the same path (the repeat guard compares them).
func imagePaths(imgs []model.Image) []string {
	out := make([]string, len(imgs))
	for i, img := range imgs {
		out[i] = img.Path
	}
	return out
}
