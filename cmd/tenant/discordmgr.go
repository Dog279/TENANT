package main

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

type discordAgentDeps struct {
	lazyTools   *bool
	router      *model.Router
	soulLive    *soul.Live
	archive     *archive.Writer
	episodic    *episodic.Store
	semantic    *semantic.Store
	runs        *runtrace.Store
	skills      agent.SkillRetriever
	compactor   agent.Compactor
	userProfile *userprofile.Profile
	fullTools   agent.ToolRegistry
	fullDisp    agent.ToolDispatcher
	sysPrompt   string
	log         *slog.Logger
	routeHook   agent.RouteHook
	routeActive agent.RouteActive
	routeSticky agent.RouteSticky
	events      func(agent.Event)
	gateConfirm offsiteConfirm
	stopping    func() bool
}

func (d discordAgentDeps) forChannel(log *slog.Logger) discordAgentDeps {
	d.log, d.gateConfirm = log, nil
	return d
}

const discordSysSuffix = " You are reachable over Discord while the operator is away from the machine. " +
	"You have the same tools as the local TUI. While the operator has Discord exec mode off, running " +
	"commands, writing files, irreversible actions and sends other than Discord posts are refused; they " +
	"turn it on with /relay exec on at the machine. Otherwise a dangerous action may need the operator's " +
	"approval (a button tap that can also time out and deny). Keep answers concise for a phone screen."

func buildDiscordAgent(token string, d discordAgentDeps) (relayParts, error) {
	svc, err := discord.Open(discord.Config{Token: token})
	if err != nil {
		return relayParts{}, err
	}
	sender := discordSender{svc: svc}
	approver := newDiscordApprover(sender, d.log)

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

func newRelayAgent(ch *relayChannel, d discordAgentDeps, reg agent.ToolRegistry, disp agent.ToolDispatcher, suffix string) (relayRunner, error) {
	id := "tenant-" + ch.name
	ag, err := agent.New(agent.Config{
		LazyTools:              d.lazyTools,
		AgentID:                id,
		Router:                 d.router,
		SoulLive:               d.soulLive,
		Working:                working.New(),
		Archive:                d.archive,
		Origin:                 archive.OriginRelay,
		Episodic:               d.episodic,
		Semantic:               d.semantic,
		Runs:                   d.runs,
		Tools:                  reg,
		Dispatcher:             disp,
		ConfirmSensitiveEgress: originConfirm(nil),
		Logger:                 d.log,
		Skills:                 d.skills,
		Compactor:              d.compactor,
		UserProfile:            d.userProfile,
		SystemPrompt:           d.sysPrompt + suffix,
		RenderAgents:           func() string { return fleetRelayRoster(ch.name) },
		Observer:               mirrorObserver(d.events, id, ch.name),
		RouteHook:              d.routeHook,
		RouteActive:            d.routeActive,
		RouteSticky:            d.routeSticky,
		Stopping:               d.stopping,
	})
	if err != nil {
		return nil, err
	}
	return ag, nil
}

type relayManager struct {
	base      context.Context
	ch        *relayChannel
	runner    relayRunner
	drv       relayDriver
	approver  *cardApprover
	sender    messageSender
	broker    *approvalBroker
	token     string
	dataDir   string
	inboxKeep func() time.Duration
	log       *slog.Logger
	notify    func(string)
	ingest    func(text string)
	degraded  func() bool
	stopping  func() bool
	persist   func(enabled bool, operatorID string, allowExec bool) error

	buildFn func(token string) (relayParts, error)

	start func(ctx context.Context, operatorID string) error

	mu         sync.Mutex
	running    bool
	cancel     context.CancelFunc
	operatorID string
	allowExec  bool

	approvalTimeout time.Duration
	cardStyle       string
	persistTimeout  func(d time.Duration) error

	dmChannel string
	trouble   string
	gen       uint64
}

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

func (m *relayManager) kind() *relayChannel { return orDiscord(m.ch) }

func (m *relayManager) sendTo(ctx context.Context, channelID, text string) error {
	m.mu.Lock()
	snd, running := m.sender, m.running
	m.mu.Unlock()
	if snd == nil || !running {
		return fmt.Errorf("%s relay not running", m.kind().name)
	}
	return snd.Send(ctx, channelID, text)
}

func (m *relayManager) realStart(ctx context.Context, operatorID string) error {
	if m.drv == nil {
		return fmt.Errorf("%s relay: no bot built", m.kind().name)
	}
	rl := newRelay(m.runner, m.sender, operatorID)
	rl.ch = m.ch
	rl.approver = m.approver
	if m.approver != nil {
		m.approver.configure(m.approvalTimeout, m.cardStyle, m.notify)
	}
	if c, ok := m.drv.(interface{ cursorName() string }); ok {
		rl.cursorFile = c.cursorName()
	}
	if m.broker != nil {
		rl.confirm = m.broker.Confirm
		rl.locked = m.broker.Locked
	}
	rl.ingest = m.ingest
	rl.degraded = m.degraded
	rl.stopping = m.stopping
	if m.dataDir != "" {
		rl.files = newAttachmentIngestor(m.dataDir)
		rl.images = attach.NewStore(m.dataDir)
		rl.files.keep = m.inboxKeep
		rl.files.max = m.kind().fileCap
		rl.files.failEv = m.kind().ev.AttachmentFailed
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

func (m *relayManager) Trouble() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.trouble
}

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

func (m *relayManager) Disable() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.running {
		m.cancel()
		m.running = false
		m.track(lifecycle.Stopped, nil)
	}
	m.trouble = ""
	if m.persist != nil {
		return m.persist(false, m.operatorID, m.allowExec)
	}
	return nil
}

func (m *relayManager) Shutdown() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.running {
		m.cancel()
		m.running = false
		m.track(lifecycle.Stopped, nil)
	}
	m.trouble = ""
}

func (m *relayManager) track(st lifecycle.State, err error) {
	lifecycle.Track(m.base, m.kind().name+" relay", lifecycle.Connector, m.kind().name, st, err)
}

func (m *relayManager) ExecOn() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.allowExec
}

func (m *relayManager) execLocked(action, cat string) bool {
	return !switchAllows(m.kind().execLocks(action, cat), m.ExecOn())
}

func (m *relayManager) Status() (running bool, operatorSet bool, execOn bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.running, strings.TrimSpace(m.operatorID) != "", m.allowExec
}

func (m *relayManager) SetExec(on bool) error { return m.setExecFrom(on, "tui") }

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
	running, _, _ := m.Status()
	if !running && (strings.TrimSpace(m.operatorID) != "" || m.kind().discover) {
		if err := m.Enable(); err != nil {
			return fmt.Errorf("%s: auto-enable: %w", m.kind().name, err)
		}
	}
	return nil
}

func (m *relayManager) Reconfigure(token string) error {
	token = strings.TrimSpace(token)
	if token == "" {
		return fmt.Errorf("%s: token required", m.kind().name)
	}
	if m.buildFn == nil {
		return fmt.Errorf("%s: reconfigure not wired (no buildFn)", m.kind().name)
	}

	m.mu.Lock()
	wasRunning := m.running
	if wasRunning && m.cancel != nil {
		m.cancel()
	}
	m.running = false
	m.cancel = nil
	m.trouble = ""
	m.mu.Unlock()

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
	m.dmChannel = ""
	m.token = token
	m.mu.Unlock()

	if wasRunning {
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

func (m *relayManager) Perms() tui.PermissionControl {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.broker == nil {
		return nil
	}
	return m.broker
}

func (m *relayManager) askOperator(ctx context.Context, action, detail string) tui.ApprovalDecision {
	m.mu.Lock()
	appr := m.approver
	m.mu.Unlock()
	if appr == nil {
		return tui.DenyOnce
	}
	return appr.decide(ctx, action, detail)
}

func (m *relayManager) Configured() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.runner != nil
}

func (m *relayManager) OperatorID() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.operatorID
}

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

func (m *relayManager) ApprovalTimeout() time.Duration {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.approvalTimeout > 0 {
		return m.approvalTimeout
	}
	return approvalTimeout
}

func relayApprovalTimeout(lc *launchConfig) time.Duration {
	if lc == nil {
		return 0
	}
	return channelTimeout(lc.Relay.ApprovalTimeout)
}

func channelTimeout(s string) time.Duration {
	d, err := time.ParseDuration(strings.TrimSpace(s))
	if err != nil || d <= 0 {
		return 0
	}
	return d
}

func relayCardStyle(lc *launchConfig) string {
	if lc == nil {
		return ""
	}
	if s := strings.ToLower(strings.TrimSpace(lc.Relay.CardStyle)); s == cardStyleLegacy {
		return s
	}
	return ""
}

func (m *relayManager) SetOperator(id string) error {
	id = strings.TrimSpace(id)
	ch := m.kind()
	switch {
	case ch.discover && strings.EqualFold(id, "none"):
		id = ""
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
		m.dmChannel = ""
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
