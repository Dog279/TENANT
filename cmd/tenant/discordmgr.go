package main

// discordmgr.go is TEN-119 (T5): the lifecycle manager for the Discord relay,
// mirroring dashboardManager. It builds the DEDICATED Discord agent once (shared
// long-term memory, own working set, restricted+approver-wired tools), then
// Enable/Disable start/stop the gateway+relay under a child context. Implements
// tui.RelayControl so `/relay on|off|status|allow <id>` drives it at runtime.
//
// Safety: Enable FAILS LOUDLY if no operator id is set (never run a bot that
// answers no one), and if Discord isn't configured.

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"tenant/internal/agent"
	"tenant/internal/attach"
	"tenant/internal/lifecycle"
	"tenant/internal/memory/archive"
	"tenant/internal/memory/episodic"
	"tenant/internal/memory/semantic"
	"tenant/internal/memory/soul"
	"tenant/internal/memory/userprofile"
	"tenant/internal/memory/working"
	"tenant/internal/model"
	"tenant/internal/plugins/discord"
	"tenant/internal/runtrace"
	"tenant/internal/tui"
)

// discordAgentDeps are the shared ingredients for the dedicated Discord agent —
// everything except its own working set + restricted tools. Sourced from the
// serve path's main-agent construction.
type discordAgentDeps struct {
	lazyTools   *bool // config.json lazy_tools (TEN-687)
	router      *model.Router
	soulLive    *soul.Live
	archive     *archive.Writer
	episodic    *episodic.Store
	semantic    *semantic.Store
	runs        *runtrace.Store
	skills      agent.SkillRetriever
	compactor   agent.Compactor
	userProfile *userprofile.Profile
	// fullTools is the LIVE tool registry (the running mux), not a snapshot —
	// so MCP/Jira tools that come online after the relay starts are visible to
	// the Discord agent (TEN-229).
	fullTools   agent.ToolRegistry
	fullDisp    agent.ToolDispatcher
	sysPrompt   string
	log         *slog.Logger
	routeHook   agent.RouteHook
	routeActive agent.RouteActive
	routeSticky agent.RouteSticky
	// events, when set, mirrors relay-turn tool calls/results/finals to the
	// dashboard activity feed as agent "tenant-discord" - the third silent
	// surface after cron and eval: a Discord-driven turn showed only its
	// ingest line, never what it actually did.
	events func(agent.Event)
	// gateConfirm is the per-category permission broker's Confirm (TEN-231): the
	// discord_* tools route through it (allow → run, deny → block, ask → button)
	// exactly like every other gated tool, instead of always prompting a button.
	// nil ⇒ fall back to the raw button approver (tests / unwired).
	gateConfirm offsiteConfirm
	// stopping is agent.Config.Stopping (TEN-499): no salvage synthesis for
	// a turn a stop cuts. nil ⇒ never stopping (the TUI).
	stopping func() bool
}

// forChannel is d for another channel's agent: its own log, and no Discord
// broker (that channel's broker reaches its tools through the turn's stamp).
func (d discordAgentDeps) forChannel(log *slog.Logger) discordAgentDeps {
	d.log, d.gateConfirm = log, nil
	return d
}

const discordSysSuffix = " You are reachable over Discord while the operator is away from the machine. " +
	"You have the same tools as the local TUI. While the operator has Discord exec mode off, running " +
	"commands, writing files, irreversible actions and sends other than Discord posts are refused; they " +
	"turn it on with /relay exec on at the machine. Otherwise a dangerous action may need the operator's " +
	"approval (a button tap that can also time out and deny). Keep answers concise for a phone screen."

// buildDiscordAgent constructs the dedicated Discord agent + Discord service +
// nonce approver + reply sender. Shares the long-term memory stores (continuity)
// but gets its OWN working set and the restricted, approver-wired tool surface.
func buildDiscordAgent(token string, d discordAgentDeps) (relayParts, error) {
	svc, err := discord.Open(discord.Config{Token: token})
	if err != nil {
		return relayParts{}, err
	}
	sender := discordSender{svc: svc}
	approver := newDiscordApprover(sender, d.log)

	// discord_* tools route through the per-category broker (TEN-231): allow runs
	// silently, deny blocks, ask pops the Discord button. Every other tool
	// delegates to d.fullDisp (the live mux); a gated call there hits originConfirm
	// (wired at the mux), which routes its approval to the SAME broker via the
	// offsite-stamped ctx. Unwired (tests) ⇒ fall back to the raw button approver.
	gateConfirm := d.gateConfirm
	if gateConfirm == nil {
		gateConfirm = approver.Confirm
	}
	ddisc := discord.NewDispatcher(svc, discord.Policy{Confirm: gateConfirm})
	reg, restDisp := restrictForDiscord(d.fullTools, d.fullDisp)
	disp := &discordRoutingDispatcher{discord: ddisc, rest: restDisp}

	ag, err := newRelayAgent(&discordChannel, d, reg, disp, discordSysSuffix)
	if err != nil {
		return relayParts{}, err
	}
	return relayParts{runner: ag, drv: discordDriver{svc: svc, token: token}, approver: approver, sender: sender}, nil
}

// newRelayAgent builds a channel's dedicated agent: the shared long-term
// memory, its own working set, the live tool surface through disp, and the
// system prompt with the channel's suffix.
func newRelayAgent(ch *relayChannel, d discordAgentDeps, reg agent.ToolRegistry, disp agent.ToolDispatcher, suffix string) (relayRunner, error) {
	id := "tenant-" + ch.name
	ag, err := agent.New(agent.Config{
		LazyTools:  d.lazyTools, // config.json lazy_tools reaches every agent (TEN-687)
		AgentID:    id,
		Router:     d.router,
		SoulLive:   d.soulLive,
		Working:    working.New(),
		Archive:    d.archive,
		Episodic:   d.episodic,
		Semantic:   d.semantic,
		Runs:       d.runs,
		Tools:      reg,
		Dispatcher: disp,
		// A sensitive outbound flow asks the approver stamped on the turn
		// ctx (the channel's broker), like any gated tool; unstamped fails
		// closed. nil here denied every such flow outright (TEN-336).
		ConfirmSensitiveEgress: originConfirm(nil),
		Logger:                 d.log,
		Skills:                 d.skills,
		Compactor:              d.compactor,
		UserProfile:            d.userProfile,
		SystemPrompt:           d.sysPrompt + suffix,
		RenderAgents:           func() string { return fleetRelayRoster(ch.name) }, // once this relay is opened for the fleet
		Observer:               mirrorObserver(d.events, id, ch.name),
		RouteHook:              d.routeHook,
		RouteActive:            d.routeActive,
		RouteSticky:            d.routeSticky,
		Stopping:               d.stopping,
	})
	if err != nil {
		return nil, err // not a typed nil in the interface
	}
	return ag, nil
}

// relayManager owns one channel's relay lifecycle (Discord's, Telegram's).
// tui.RelayControl.
type relayManager struct {
	base     context.Context
	ch       *relayChannel // which channel; nil is Discord (relaychannel.go)
	runner   relayRunner
	drv      relayDriver // the channel's inbound and DM opener; set with runner
	approver *cardApprover
	sender   messageSender
	// broker is the per-category permission broker (TEN-231) that fronts every
	// gated tool the Discord agent reaches. Its "ask" backend is askOperator (the
	// button approver). Stable across Reconfigure (only the approver swaps), so
	// /relay permissions modes survive a token hot-swap. nil ⇒ pre-TEN-231 path.
	broker  *approvalBroker
	token   string
	dataDir string // enables attachment ingest into <dataDir>/relay-inbox when set
	// inboxKeep is the relay-inbox retention (TEN-309); nil = 30 days.
	inboxKeep func() time.Duration
	log       *slog.Logger
	notify    func(string)
	ingest    func(text string) // surface inbound DMs in the shared activity feed (TUI + dashboard), TEN-232
	degraded  func() bool       // when true, the model is on the echo fallback; relay refuses turns
	stopping  func() bool       // true while Tenant is stopping (TEN-499): a cut turn is recorded and the operator told; nil ⇒ never
	persist   func(enabled bool, operatorID string, allowExec bool) error

	// buildFn rebuilds the Discord agent + gateway internals with a fresh token.
	// Set at the serve wiring point so Reconfigure can hot-swap after a live
	// /skill configure discord without restarting the process.
	buildFn func(token string) (relayParts, error)

	// start is the test seam (real = realStart: wire+run gateway/relay).
	start func(ctx context.Context, operatorID string) error

	mu         sync.Mutex
	running    bool
	cancel     context.CancelFunc
	operatorID string
	allowExec  bool // exec mode (relay.allow_exec): the broker's lock reads it via execLocked

	// approvalTimeout / cardStyle are the operator's approval-card knobs
	// (relay.approval_timeout, relay.card_style), applied to the live approver
	// on every (re)start. Zero / "" ⇒ the approver's defaults (10m, v2).
	approvalTimeout time.Duration
	cardStyle       string
	persistTimeout  func(d time.Duration) error // writes relay.approval_timeout

	dmChannel string // the operator's DM channel, opened on first NotifyOperator
	trouble   string // why the relay stopped on its own (fatalFor); cleared by the next start
	gen       uint64 // counts starts, so a stale run's report changes nothing
}

// NotifyOperator DMs the operator directly — the out-of-band channel for
// conditions no in-flight turn will report, like a connector that needs the
// operator's browser to re-authorize. Best-effort beside the feed line: it
// fails (never blocks) when the relay isn't configured.
func (m *relayManager) NotifyOperator(text string) error {
	m.mu.Lock()
	drv, snd, op, dm := m.drv, m.sender, strings.TrimSpace(m.operatorID), m.dmChannel
	m.mu.Unlock()
	if drv == nil || snd == nil || op == "" {
		return fmt.Errorf("%s relay not configured (no bot or no operator)", m.kind().name)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if dm == "" {
		id, err := drv.openDM(ctx, op)
		if err != nil {
			return fmt.Errorf("open operator DM: %w", err)
		}
		m.mu.Lock()
		m.dmChannel = id
		m.mu.Unlock()
		dm = id
	}
	return snd.Send(ctx, dm, text)
}

// kind is the channel the manager runs.
func (m *relayManager) kind() *relayChannel { return orDiscord(m.ch) }

// sendTo posts text to a channel through the relay's sender: the boot-time
// notice for a turn a stop cut (TEN-499). An error while the relay is off or
// unconfigured, so the caller keeps the notice for the next start.
func (m *relayManager) sendTo(ctx context.Context, channelID, text string) error {
	m.mu.Lock()
	snd, running := m.sender, m.running
	m.mu.Unlock()
	if snd == nil || !running {
		return fmt.Errorf("%s relay not running", m.kind().name)
	}
	return snd.Send(ctx, channelID, text)
}

// realStart wires a fresh relay (bound to operatorID) and runs the channel's
// inbound under ctx. Returns once started (it connects asynchronously).
func (m *relayManager) realStart(ctx context.Context, operatorID string) error {
	if m.drv == nil {
		return fmt.Errorf("%s relay: no bot built", m.kind().name)
	}
	rl := newRelay(m.runner, m.sender, operatorID)
	rl.ch = m.ch
	rl.approver = m.approver
	if m.approver != nil {
		// A prompt that degrades to text surfaces on the operator feed, and the
		// card knobs follow the config across restarts and token swaps.
		m.approver.configure(m.approvalTimeout, m.cardStyle, m.notify)
	}
	if c, ok := m.drv.(interface{ cursorName() string }); ok {
		rl.cursorFile = c.cursorName() // a cursor per bot, where message ids are the bot's own
	}
	if m.broker != nil {
		rl.confirm = m.broker.Confirm // gated tools route through the per-category broker (TEN-231)
		rl.locked = m.broker.Locked
	}
	rl.ingest = m.ingest // surface inbound DMs in the shared activity feed (TEN-232)
	rl.degraded = m.degraded
	rl.stopping = m.stopping
	if m.dataDir != "" {
		// Operator file ingest: DMed attachments land in <dataDir>/relay-inbox
		// and the turn text carries the saved-path manifest.
		rl.files = newAttachmentIngestor(m.dataDir)
		rl.images = attach.NewStore(m.dataDir)
		rl.files.keep = m.inboxKeep
		rl.files.max = m.kind().fileCap
		rl.files.failEv = m.kind().ev.AttachmentFailed
		// External-automation approvals: ext-approve button verdicts land under
		// <dataDir>/approvals/<ns> (extapprove.go).
		rl.dataDir = m.dataDir
	}
	rl.Start(ctx)
	m.gen++
	m.trouble = ""
	m.drv.serve(ctx, rl, m.fatalFor(m.gen))
	if m.notify == nil {
		return nil
	}
	if operatorID == "" {
		m.notify(m.kind().name + " relay: listening for /start — message the bot from your account, then " + m.kind().cmd + " allow <the id it answers with>")
	} else {
		m.notify(m.kind().name + " relay: connecting (operator " + operatorID + ")")
	}
	return nil
}

// fatalFor is run gen's report of a stop it cannot recover from (a revoked
// token, Telegram's token polled elsewhere): the relay is marked stopped, so
// the status says so and "on" starts it again, and the reason is kept for
// the status line. A report from an older run, which a restart already
// replaced, changes nothing.
func (m *relayManager) fatalFor(gen uint64) func(error) {
	return func(e error) {
		m.mu.Lock()
		if m.gen != gen {
			m.mu.Unlock()
			return
		}
		if m.running {
			m.cancel()
			m.running, m.cancel = false, nil
		}
		m.trouble = e.Error()
		m.mu.Unlock()
		m.track(lifecycle.Failed, e)
		if m.notify != nil {
			m.notify(m.kind().name + " relay stopped: " + e.Error())
		}
	}
}

// Trouble is why the relay stopped on its own, "" when it did not.
func (m *relayManager) Trouble() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.trouble
}

// Enable starts the relay. FAILS LOUDLY with no operator id (never a silent bot
// that answers no one) or with Discord unconfigured.
func (m *relayManager) Enable() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.running {
		return nil
	}
	if strings.TrimSpace(m.operatorID) == "" && !m.kind().discover {
		return fmt.Errorf("no operator set — run `%s allow <your-%s-user-id>` first", m.kind().cmd, m.kind().name)
	}
	if m.runner == nil {
		return fmt.Errorf("%s not configured — run `/skill configure %s <bot-token>`", m.kind().name, m.kind().name)
	}
	start := m.start
	if start == nil {
		start = m.realStart
	}
	dctx, cancel := context.WithCancel(m.base)
	if err := start(dctx, m.operatorID); err != nil {
		cancel()
		return err
	}
	m.running = true
	m.cancel = cancel
	m.track(lifecycle.Running, nil)
	if m.persist != nil {
		if err := m.persist(true, m.operatorID, m.allowExec); err != nil {
			return errNotSaved("relay: turning the relay on", err)
		}
	}
	return nil
}

// Disable stops a running relay (cancel its context) and persists "off".
func (m *relayManager) Disable() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.running {
		m.cancel()
		m.running = false
		m.track(lifecycle.Stopped, nil)
	}
	m.trouble = "" // a stop the operator chose ends the one the relay reported
	if m.persist != nil {
		return m.persist(false, m.operatorID, m.allowExec)
	}
	return nil
}

// Shutdown stops a running relay for PROCESS teardown (serve SIGTERM/Ctrl-C,
// exit) WITHOUT persisting an "off" choice. A restart is not the operator
// disabling the relay, so the saved enabled=true must survive — otherwise
// every graceful serve stop silently wrote relay.enabled=false and the bot
// came back offline. Mirrors dashboardManager.Shutdown (same bug, same fix).
func (m *relayManager) Shutdown() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.running {
		m.cancel()
		m.running = false
		m.track(lifecycle.Stopped, nil)
	}
	m.trouble = "" // a stop the operator chose ends the one the relay reported
}

// track files the relay's state in the Components view (lifecycle).
func (m *relayManager) track(st lifecycle.State, err error) {
	lifecycle.Track(m.base, m.kind().name+" relay", lifecycle.Connector, m.kind().name, st, err)
}

// ExecOn reports whether offsite exec mode is on.
func (m *relayManager) ExecOn() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.allowExec
}

// execLocked is the Discord broker's lock (approvalBroker.locked): with exec
// mode off it refuses what relayExecLocks names, before any tool rule or
// relay.permissions mode is consulted. The decision is switchAllows, proven
// in origin_core.go.
func (m *relayManager) execLocked(action, cat string) bool {
	return !switchAllows(m.kind().execLocks(action, cat), m.ExecOn())
}

// Status reports whether the relay is running, whether an operator id is set,
// and whether offsite exec mode is on.
func (m *relayManager) Status() (running bool, operatorSet bool, execOn bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.running, strings.TrimSpace(m.operatorID) != "", m.allowExec
}

// SetExec switches offsite exec mode and persists it. It takes effect on the
// next gated call, including one in a turn already running: the Discord
// broker's lock (execLocked) reads the mode on every call. The tools stay
// visible either way (TEN-229); the broker refuses what exec mode keeps closed.
func (m *relayManager) SetExec(on bool) error { return m.setExecFrom(on, "tui") }

// setExecFrom is SetExec from surface (tui or dashboard), which the change's
// Security record names.
func (m *relayManager) setExecFrom(on bool, surface string) error {
	if m.runner == nil {
		return fmt.Errorf("%s not configured — run `/skill configure %s <bot-token>` first", m.kind().name, m.kind().name)
	}
	m.mu.Lock()
	m.allowExec = on
	running, opID := m.running, m.operatorID
	m.mu.Unlock()
	auditRelayExec(m.kind().execAudit, on, surface)
	if m.persist != nil {
		return m.persist(running, opID, on)
	}
	return nil
}

// ReconfigureAndStart rebuilds with a new token, sets the operator, and starts
// the relay. Called after /configure discord completes (token + operator_id
// both provided). If operatorID is empty, falls back to Reconfigure-only
// (preserves the old behavior for token-only updates).
func (m *relayManager) ReconfigureAndStart(token, operatorID string) error {
	token = strings.TrimSpace(token)
	if token == "" {
		return fmt.Errorf("%s: token required", m.kind().name)
	}
	if strings.TrimSpace(operatorID) != "" {
		if err := m.SetOperator(operatorID); err != nil {
			return fmt.Errorf("%s: set operator: %w", m.kind().name, err)
		}
	}
	if err := m.Reconfigure(token); err != nil {
		return fmt.Errorf("%s: rebuild: %w", m.kind().name, err)
	}
	// Auto-enable if operator is set and relay isn't already running; a
	// channel that discovers its operator (Telegram's /start) starts without.
	running, _, _ := m.Status()
	if !running && (strings.TrimSpace(m.operatorID) != "" || m.kind().discover) {
		if err := m.Enable(); err != nil {
			return fmt.Errorf("%s: auto-enable: %w", m.kind().name, err)
		}
	}
	return nil
}

// Reconfigure rebuilds the Discord agent + gateway with a new token, hot-
// swapping the old one if the relay was running. Called after a successful
// /skill configure discord. If the relay was off, it just swaps the internals
// (so the next /relay on uses the new token). If it was on, it stops the old
// gateway, rebuilds, and restarts.
func (m *relayManager) Reconfigure(token string) error {
	token = strings.TrimSpace(token)
	if token == "" {
		return fmt.Errorf("%s: token required", m.kind().name)
	}
	if m.buildFn == nil {
		return fmt.Errorf("%s: reconfigure not wired (no buildFn)", m.kind().name)
	}

	// Stop the old gateway if running (cancel its context).
	m.mu.Lock()
	wasRunning := m.running
	if wasRunning && m.cancel != nil {
		m.cancel()
	}
	m.running = false
	m.cancel = nil
	m.trouble = "" // the old token's
	m.mu.Unlock()

	// Rebuild outside the lock — buildFn calls discord.Open (network).
	parts, err := m.buildFn(token)
	if err != nil {
		if m.notify != nil {
			m.notify(m.kind().name + " relay: reconfigure FAILED — " + err.Error())
		}
		return fmt.Errorf("%s: rebuild agent: %w", m.kind().name, err)
	}

	m.mu.Lock()
	m.runner = parts.runner
	m.drv = parts.drv
	m.approver = parts.approver
	m.sender = parts.sender
	m.dmChannel = "" // a new bot opens its own DM
	m.token = token
	m.mu.Unlock()

	if wasRunning {
		// Restart with the new token.
		start := m.start
		if start == nil {
			start = m.realStart
		}
		m.mu.Lock()
		dctx, cancel := context.WithCancel(m.base)
		if err := start(dctx, m.operatorID); err != nil {
			cancel()
			m.mu.Unlock()
			return fmt.Errorf("%s: restart relay: %w", m.kind().name, err)
		}
		m.running = true
		m.cancel = cancel
		m.mu.Unlock()
		m.track(lifecycle.Running, nil)
		if m.notify != nil {
			m.notify(m.kind().name + " relay: reconnected with new token")
		}
	}
	return nil
}

// Perms exposes the per-category permission broker (TEN-231) so /relay
// permissions drives it with the SAME ask|allow|deny syntax as /permissions.
// nil when Discord is unconfigured (no broker wired).
func (m *relayManager) Perms() tui.PermissionControl {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.broker == nil {
		return nil
	}
	return m.broker
}

// askOperator is the broker's "ask"-mode backend: it raises a per-action button
// approval to the operator in Discord via the LIVE approver (re-read under the
// lock so a Reconfigure token swap is picked up). It denies when the relay
// isn't built or the operator can't be reached — fail closed — and says
// Expired when the card timed out, so the record isn't an operator's deny.
func (m *relayManager) askOperator(ctx context.Context, action, detail string) tui.ApprovalDecision {
	m.mu.Lock()
	appr := m.approver
	m.mu.Unlock()
	if appr == nil {
		return tui.DenyOnce
	}
	return appr.decide(ctx, action, detail)
}

// Configured reports whether a relay agent is built (a bot token is set) — the
// relay can actually run. Used by the dashboard Access page (TEN-208) to gate
// the relay controls (vs. the broker, which exists even without a token).
func (m *relayManager) Configured() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.runner != nil
}

// OperatorID returns the configured operator id under the lock (for display on
// the dashboard Access page, TEN-208).
func (m *relayManager) OperatorID() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.operatorID
}

// SetApprovalTimeout changes how long an approval card waits before
// auto-denying, applies it to the live approver, and persists it. Bounded so a
// typo can't make dangerous actions hang for a day or auto-deny before a human
// could possibly tap.
func (m *relayManager) SetApprovalTimeout(d time.Duration) error {
	if d < 30*time.Second || d > 24*time.Hour {
		return fmt.Errorf("approval timeout must be between 30s and 24h (got %s)", d)
	}
	m.mu.Lock()
	m.approvalTimeout = d
	if m.approver != nil {
		m.approver.configure(d, "", nil)
	}
	persist := m.persistTimeout
	m.mu.Unlock()
	if persist != nil {
		return persist(d)
	}
	return nil
}

// ApprovalTimeout reports the effective card timeout (the default when unset).
func (m *relayManager) ApprovalTimeout() time.Duration {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.approvalTimeout > 0 {
		return m.approvalTimeout
	}
	return approvalTimeout
}

// relayApprovalTimeout reads relay.approval_timeout (a Go duration such as
// "10m"). Unset or unparseable ⇒ 0 ⇒ the approver's default.
func relayApprovalTimeout(lc *launchConfig) time.Duration {
	if lc == nil {
		return 0
	}
	return channelTimeout(lc.Relay.ApprovalTimeout)
}

// channelTimeout reads a channel's approval_timeout (a Go duration such as
// "10m"). Unset or unparseable ⇒ 0 ⇒ the approver's default.
func channelTimeout(s string) time.Duration {
	d, err := time.ParseDuration(strings.TrimSpace(s))
	if err != nil || d <= 0 {
		return 0
	}
	return d
}

// relayCardStyle reads relay.card_style; only "legacy" is an override (anything
// else ⇒ "" ⇒ the v2 default with automatic legacy fallback).
func relayCardStyle(lc *launchConfig) string {
	if lc == nil {
		return ""
	}
	if s := strings.ToLower(strings.TrimSpace(lc.Relay.CardStyle)); s == cardStyleLegacy {
		return s
	}
	return ""
}

// SetOperator records the single operator's Discord user id (and persists it).
func (m *relayManager) SetOperator(id string) error {
	id = strings.TrimSpace(id)
	ch := m.kind()
	switch {
	case ch.discover && strings.EqualFold(id, "none"):
		id = "" // back to answering /start, driving nobody
	case id == "":
		return fmt.Errorf("operator id required (your numeric %s user id)", ch.label)
	case ch.validID != nil:
		if err := ch.validID(id); err != nil {
			return err
		}
	}
	m.mu.Lock()
	changed := m.operatorID != id
	m.operatorID = id
	if changed {
		m.dmChannel = "" // the old operator's chat
	}
	running := m.running
	allowExec := m.allowExec
	m.mu.Unlock()
	if m.persist != nil {
		if err := m.persist(running, id, allowExec); err != nil {
			return err
		}
	}
	if running && changed {
		return m.restart()
	}
	return nil
}

// restart starts a running relay again bound to the current operator, so a
// new operator takes effect at once and a relay that was listening for
// /start stops answering anyone else.
func (m *relayManager) restart() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.running {
		return nil
	}
	m.cancel()
	m.running, m.cancel, m.trouble = false, nil, ""
	start := m.start
	if start == nil {
		start = m.realStart
	}
	dctx, cancel := context.WithCancel(m.base)
	if err := start(dctx, m.operatorID); err != nil {
		cancel()
		m.track(lifecycle.Failed, err)
		return fmt.Errorf("%s: restart relay: %w", m.kind().name, err)
	}
	m.running, m.cancel = true, cancel
	m.track(lifecycle.Running, nil)
	return nil
}
