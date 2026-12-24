package approval

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"tenant/internal/agent"
	"tenant/internal/control"
	"tenant/internal/logs/catalog"
	"tenant/internal/logs/event"
	"tenant/internal/runtrace"
)

type Broker struct {
	mu       *sync.Mutex
	modes    map[string]Mode
	session  map[string]bool
	known    map[string]bool
	requests chan control.ApprovalRequest
	persist  func(modes map[string]string, known []string)
	log      *slog.Logger
	rules    *Rules

	categorize func(action string) string

	reg    *registry
	origin string

	ask func(ctx context.Context, req control.ApprovalRequest) control.ApprovalDecision

	locked func(action, cat string) bool

	readOnly func(command string) bool

	machine *Machine
	mustAsk bool
	once    bool
	limit   *askLimit
}

func (b *Broker) SetReadOnly(f func(command string) bool) {
	b.mu.Lock()
	b.readOnly = f
	b.mu.Unlock()
}

func execCommand(action, detail string) (string, bool) {
	switch action {
	case "os_exec":
		return detail, true
	case "os_exec_dangerous":
		if i := strings.LastIndex(detail, "  [DANGER: "); i >= 0 {
			return detail[:i], true
		}
		return detail, true
	case "os_exec_around_fleet":
		if i := strings.LastIndex(detail, "  [AROUND THE FLEET: "); i >= 0 {
			return detail[:i], true
		}
		return detail, true
	}
	return "", false
}

func NewBroker(log *slog.Logger, categorize func(action string) string) *Broker {
	b := &Broker{
		mu:         new(sync.Mutex),
		modes:      map[string]Mode{},
		session:    map[string]bool{},
		known:      knownSet(Categories),
		requests:   make(chan control.ApprovalRequest, 4),
		reg:        newRegistry(),
		origin:     "local",
		log:        log,
		rules:      DefaultRules,
		categorize: categorizeOrDestructive(categorize),
	}
	for _, c := range Categories {
		b.modes[c] = ModeAsk
	}
	return b
}

func NewOffsiteBroker(log *slog.Logger, host *Broker) *Broker {
	b := &Broker{
		mu:         new(sync.Mutex),
		modes:      map[string]Mode{},
		session:    map[string]bool{},
		known:      knownSet(Categories),
		requests:   host.requests,
		reg:        host.reg,
		origin:     "imessage",
		log:        log,
		rules:      DefaultRules,
		categorize: host.categorize,
	}
	for _, c := range Categories {
		b.modes[c] = ModeDeny
	}
	return b
}

func NewDiscordBroker(log *slog.Logger, categorize func(action string) string) *Broker {
	b := &Broker{
		mu:         new(sync.Mutex),
		modes:      map[string]Mode{},
		session:    map[string]bool{},
		known:      knownSet(Categories),
		reg:        newRegistry(),
		origin:     "discord",
		rules:      DefaultRules,
		log:        log,
		categorize: categorizeOrDestructive(categorize),
	}
	for _, c := range Categories {
		b.modes[c] = ModeAsk
	}
	b.modes[CatComputer] = ModeDeny
	return b
}

func categorizeOrDestructive(categorize func(string) string) func(string) string {
	if categorize == nil {
		return func(string) string { return CatDestructive }
	}
	return categorize
}

func (b *Broker) SetPersist(persist func(modes map[string]string, known []string)) {
	b.mu.Lock()
	b.persist = persist
	b.mu.Unlock()
}

func (b *Broker) SetEvents(emit func(agent.Event)) { b.reg.emit = emit }

func (b *Broker) SetAsk(ask func(ctx context.Context, req control.ApprovalRequest) control.ApprovalDecision) {
	b.mu.Lock()
	b.ask = ask
	b.mu.Unlock()
}

func (b *Broker) SetLock(locked func(action, cat string) bool) {
	b.mu.Lock()
	b.locked = locked
	b.mu.Unlock()
}

func (b *Broker) Locked(action string) bool {
	b.mu.Lock()
	locked := b.locked
	b.mu.Unlock()
	return locked != nil && locked(action, b.categorize(action))
}

func (b *Broker) SetRules(rules *Rules) { b.rules = rules }

func (b *Broker) SetOrigin(origin string) { b.origin = origin }

func (b *Broker) Requests() <-chan control.ApprovalRequest { return b.requests }

func (b *Broker) Pending() []control.PendingApproval { return b.reg.Pending() }
func (b *Broker) Resolve(id string, d control.ApprovalDecision) bool {
	return b.reg.Resolve(id, d, "tui")
}
func (b *Broker) DenyAll() { b.reg.DenyAll() }

func (b *Broker) Decide(id, decision string) error {
	d, err := parseDecision(decision)
	if err != nil {
		return err
	}
	if !b.reg.Resolve(id, d, "dashboard") {
		return fmt.Errorf("approval %q not found (already resolved or expired)", id)
	}
	return nil
}

func parseDecision(s string) (control.ApprovalDecision, error) {
	switch s {
	case "approve", "approve_once", "once":
		return control.ApproveOnce, nil
	case "approve_session", "session":
		return control.ApproveSession, nil
	case "approve_always", "always":
		return control.ApproveAlways, nil
	case "deny", "deny_once", "reject":
		return control.DenyOnce, nil
	default:
		return control.DenyOnce, fmt.Errorf("unknown decision %q (want approve|approve_session|approve_always|deny)", s)
	}
}

func (b *Broker) Allow(categories ...string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, cat := range categories {
		b.modes[cat] = ModeAllow
	}
}

func (b *Broker) LoadModes(saved map[string]string, known []string) {
	modes := SavedModes(saved)
	if len(known) == 0 {
		known = OriginalCategories
		if len(modes) == 0 {
			known = Categories
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for cat, m := range modes {
		b.modes[cat] = m
	}
	b.known = knownSet(known)
}

func knownSet(cats []string) map[string]bool {
	out := make(map[string]bool, len(cats))
	for _, c := range cats {
		out[c] = true
	}
	return out
}

func (b *Broker) knownList() []string {
	var out []string
	for _, c := range Categories {
		if b.known[c] {
			out = append(out, c)
		}
	}
	return out
}

func (b *Broker) Modes() map[string]string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.modesSnapshot()
}

func (b *Broker) modesSnapshot() map[string]string {
	out := make(map[string]string, len(b.modes))
	for c, m := range b.modes {
		out[c] = m.String()
	}
	return out
}

func (b *Broker) logInfo(ctx context.Context, msg string, kv ...any) {
	if b.log != nil {
		b.log.InfoContext(ctx, msg, kv...)
	}
}

func (b *Broker) Confirm(ctx context.Context, action, detail string) bool {
	cat := b.categorize(action)
	cmd, isExec := execCommand(action, detail)
	detail, ctx = b.shown(detail), withHost(ctx, b.machine)

	b.mu.Lock()
	locked := b.locked
	b.mu.Unlock()
	if locked != nil && locked(action, cat) {
		b.logInfo(ctx, "approval refused: locked on this surface", "origin", b.origin, "category", cat, "action", action)
		return verdict(ctx, cat, action, detail, b.origin, "lock", "denied_policy", control.DenyOnce)
	}

	explicit := requiresExplicit(action) || b.once
	if isExec && b.rules != nil {
		if cmode, cpat, ok := b.rules.LookupCommand(cmd); ok {
			if tmode, _, tok := b.rules.Lookup(action); tok && tmode == "deny" {
				cmode = "deny"
			}
			switch {
			case cmode == "deny":
				b.logInfo(ctx, "approval denied by command rule", "origin", b.origin, "category", cat, "action", action, "rule", cpat)
				return verdict(ctx, cat, action, detail, b.origin, "rule", "", control.DenyOnce)
			case cmode == "allow" && action == "os_exec":
				b.logInfo(ctx, "approval allowed by command rule", "origin", b.origin, "category", cat, "action", action, "rule", cpat)
				return b.allowed(ctx, cat, action, detail, "rule", "", control.ApproveAlways)
			case cmode == "ask" && !explicit:
				b.logInfo(ctx, "approval prompt forced by command rule", "origin", b.origin, "category", cat, "action", action, "rule", cpat)
				switch b.askDecision(ctx, "agent", cat, action, detail, false) {
				case control.ApproveAlways:
					if err := b.rules.Set(cpat, "allow"); err != nil && b.log != nil {
						b.log.Warn("approval: always-allow rule not set", "origin", b.origin, "rule", cpat, "err", err)
					}
					return true
				case control.ApproveSession, control.ApproveOnce:
					return true
				default:
					return false
				}
			}
		}
	}

	if b.rules != nil {
		if rmode, pat, ok := b.rules.Lookup(action); ok && (!explicit || pat == action || rmode == "deny") {
			switch rmode {
			case "allow":
				b.logInfo(ctx, "approval allowed by tool rule", "origin", b.origin, "category", cat, "action", action, "rule", pat)
				return b.allowed(ctx, cat, action, detail, "rule", "", control.ApproveAlways)
			case "deny":
				b.logInfo(ctx, "approval denied by tool rule", "origin", b.origin, "category", cat, "action", action, "rule", pat)
				return verdict(ctx, cat, action, detail, b.origin, "rule", "", control.DenyOnce)
			}
			b.logInfo(ctx, "approval prompt forced by tool rule", "origin", b.origin, "category", cat, "action", action, "rule", pat)
			switch b.askDecision(ctx, "agent", cat, action, detail, false) {
			case control.ApproveAlways:
				if explicit || saveScoped(ctx, action) {
					return true
				}
				if err := b.rules.Set(pat, "allow"); err != nil && b.log != nil {
					b.log.Warn("approval: always-allow rule not set", "origin", b.origin, "rule", pat, "err", err)
				}
				return true
			case control.ApproveSession, control.ApproveOnce:
				return true
			default:
				return false
			}
		}
	}

	b.mu.Lock()
	mode := b.modes[cat]
	sess := b.session[cat]
	readOnly := b.readOnly
	b.mu.Unlock()

	if action == "os_exec" && readOnly != nil && mode != ModeDeny && readOnly(cmd) {
		b.logInfo(ctx, "approval allowed: read-only command", "origin", b.origin, "category", cat, "action", action)
		return verdict(ctx, cat, action, detail, b.origin, "readonly", "", control.ApproveAlways)
	}

	if explicit {
		if mode == ModeDeny {
			b.logInfo(ctx, "approval auto-denied by category mode", "origin", b.origin, "category", cat, "action", action)
			return verdict(ctx, cat, action, detail, b.origin, "mode", "denied_policy", control.DenyOnce)
		}
		switch b.askDecision(ctx, "agent", cat, action, detail, false) {
		case control.ApproveAlways, control.ApproveSession, control.ApproveOnce:
			return true
		default:
			return false
		}
	}

	switch mode {
	case ModeAllow:
		b.logInfo(ctx, "approval auto-allowed by category mode", "origin", b.origin, "category", cat, "action", action)
		return b.allowed(ctx, cat, action, detail, "mode", "approved_always", control.ApproveAlways)
	case ModeDeny:
		b.logInfo(ctx, "approval auto-denied by category mode", "origin", b.origin, "category", cat, "action", action)
		return verdict(ctx, cat, action, detail, b.origin, "mode", "denied_policy", control.DenyOnce)
	}
	if sess {
		b.logInfo(ctx, "approval allowed by session grant", "origin", b.origin, "category", cat, "action", action)
		return b.allowed(ctx, cat, action, detail, "session", "approved_session", control.ApproveSession)
	}

	prefix := ""
	if action == "os_exec" && b.rules != nil {
		prefix = CommandPrefix(cmd)
	}
	sticky := b.machine == nil
	switch b.askDecision(ctx, "agent", cat, action, detail, sticky) {
	case control.ApproveAlways:
		if prefix != "" {
			if err := b.rules.Set(prefix, "allow"); err != nil && b.log != nil {
				b.log.Warn("approval: always-allow rule not set", "origin", b.origin, "rule", prefix, "err", err)
			}
			return true
		}
		if !saveScoped(ctx, action) {
			b.setMode(cat, ModeAllow)
		}
		return true
	case control.ApproveSession:
		if sticky {
			b.mu.Lock()
			b.session[cat] = true
			b.mu.Unlock()
		}
		return true
	case control.ApproveOnce:
		return true
	default:
		return false
	}
}

func (b *Broker) allowed(ctx context.Context, cat, action, detail, via, outcome string, d control.ApprovalDecision) bool {
	if b.mustAsk {
		return granted(b.askDecision(ctx, "agent", cat, action, detail, false))
	}
	return verdict(ctx, cat, action, detail, b.origin, via, outcome, d)
}

func (b *Broker) shown(detail string) string {
	if b.machine == nil {
		return detail
	}
	return b.machine.label() + detail
}

func (b *Broker) SurfaceMode(action string) Mode {
	cat := b.categorize(action)
	b.mu.Lock()
	locked, mode := b.locked, b.modes[cat]
	b.mu.Unlock()
	if locked != nil && locked(action, cat) {
		return ModeDeny
	}
	return mode
}

func (b *Broker) Rules() []control.ToolRuleInfo {
	if b.rules == nil {
		return nil
	}
	return b.rules.Rules()
}

func (b *Broker) SetRule(pattern, mode string) error {
	if b.rules == nil {
		return fmt.Errorf("tool rules are not available")
	}
	return b.rules.Set(pattern, mode)
}

func (b *Broker) RemoveRule(pattern string) (bool, error) {
	if b.rules == nil {
		return false, fmt.Errorf("tool rules are not available")
	}
	return b.rules.Remove(pattern), nil
}

func (b *Broker) AskPairing(ctx context.Context, detail string) bool {
	return b.askFrom(ctx, "peer", "pairing", "peer pairing", detail)
}

func (b *Broker) Ask(ctx context.Context, category, action, detail string) bool {
	return b.askFrom(ctx, "tenant", category, action, detail)
}

func (b *Broker) askFrom(ctx context.Context, by, category, action, detail string) bool {
	switch b.askDecision(ctx, by, category, action, detail, false) {
	case control.ApproveAlways, control.ApproveSession, control.ApproveOnce:
		return true
	default:
		return false
	}
}

func (b *Broker) askDecision(ctx context.Context, by, cat, action, detail string, sticky bool) control.ApprovalDecision {
	req := control.ApprovalRequest{Category: cat, Action: action, Detail: detail, Note: agent.AskNote(ctx), KeptNote: agent.KeptNote(ctx), Once: requiresExplicit(action) || b.once}
	if m := b.machine; m != nil {
		req.Host, req.HostName = m.ID, m.Name
	}
	start := time.Now()
	b.logInfo(ctx, "approval pending", "origin", b.origin, "category", cat, "action", action)
	logOutcome := func(outcome, via string) {
		b.logInfo(ctx, "approval resolved", "origin", b.origin, "category", cat, "action", action,
			"outcome", outcome, "via", via, "latency", time.Since(start).Round(time.Millisecond))
	}

	req.Detail = agent.ScriptDetail(ctx, req.Detail)
	b.mu.Lock()
	ask := b.ask
	b.mu.Unlock()
	if b.limit != nil && (ask != nil || b.requests != nil) && !b.limit.take(start) {
		logOutcome("denied", "too many prompts for this machine")
		verdict(ctx, cat, action, detail, b.origin, "rate_limit", "denied_policy", control.DenyOnce)
		return control.DenyOnce
	}
	asking.Add(1)
	defer asking.Add(-1)
	asked.Add(1)

	if ask != nil {
		return b.askBackend(ctx, ask, by, cat, action, detail, req, logOutcome)
	}

	if b.requests == nil {
		logOutcome("denied", "no operator surface")
		verdict(ctx, cat, action, detail, b.origin, "no_surface", "denied_no_surface", control.DenyOnce)
		return control.DenyOnce
	}

	id := "ap-" + nextID()
	rec := approvalRec{id, cat, action, detail, b.origin}
	if rec.asked(ctx, by) != nil {
		logOutcome("denied", "security log unwritable")
		return control.DenyOnce
	}
	p := b.reg.register(ctx, id, req, b.origin, sticky)
	req.ID = id
	req.Reply = p.reply

	select {
	case b.requests <- req:
	default:
	}

	select {
	case d := <-p.reply:
		actor, surface := "operator", p.by
		if surface == "" {
			surface = "tui"
		}
		if d == control.DenyShutdown {
			actor, surface = actorTenant, b.origin
		}
		d = rec.decided(ctx, d, actor, surface, "operator")
		logOutcome(outcomeOf(d), "host surface")
		return d
	case <-ctx.Done():
		b.reg.removeIfPending(id)
		rec.decided(ctx, control.Expired, actorTenant, b.origin, "")
		logOutcome("expired", "turn ended")
		return control.DenyOnce
	}
}

func (b *Broker) askBackend(ctx context.Context, ask func(context.Context, control.ApprovalRequest) control.ApprovalDecision, by, cat, action, detail string, req control.ApprovalRequest, logOutcome func(outcome, via string)) control.ApprovalDecision {
	origin := b.origin
	if origin == "" {
		origin = "discord"
	}
	id := policyID(cat, action)
	rec := approvalRec{id, cat, action, detail, origin}
	if rec.asked(ctx, by) != nil {
		logOutcome("denied", "security log unwritable")
		return control.DenyOnce
	}
	b.reg.emitBeside(ctx, agent.EventApprovalPending, req, origin, "")
	recordPolicyApproval(ctx, id, cat, action, detail, origin, "pending")
	who := &decider{actor: actorTenant}
	d := ask(context.WithValue(event.WithApproval(ctx, id), deciderKey{}, who), req)
	via := "operator"
	if who.actor == actorTenant {
		via = "no_surface"
	}
	d = rec.decided(ctx, d, who.actor, origin, via, who.kv...)
	b.reg.emitBeside(ctx, agent.EventApprovalResolved, req, origin, outcomeOf(d))
	recordPolicyApproval(ctx, id, cat, action, detail, origin, outcomeOf(d))
	logOutcome(outcomeOf(d), "custom backend")
	return d
}

func policyID(category, action string) string {
	return "policy:" + category + ":" + action + ":" + nextID()
}

func recordPolicyApproval(ctx context.Context, id, category, action, detail, origin, outcome string) {
	if span := runtrace.SpanFromContext(ctx); span != nil {
		span.AddApproval(runtrace.Approval{
			ID: id, Category: category,
			Action: action, Detail: detail, Note: agent.KeptNote(ctx), Origin: origin, Outcome: outcome, Via: callerOf(ctx),
		})
	}
}

func (b *Broker) setMode(cat string, m Mode) {
	b.mu.Lock()
	b.modes[cat] = m
	b.known[cat] = true
	snap, known := b.modesSnapshot(), b.knownList()
	persist := b.persist
	b.mu.Unlock()
	if persist != nil {
		persist(snap, known)
	}
}

func (b *Broker) Permissions() []control.PermissionInfo {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]control.PermissionInfo, 0, len(Categories))
	for _, c := range Categories {
		m := b.modes[c]
		out = append(out, control.PermissionInfo{
			Category: c, Mode: m.String(), Desc: CategoryDesc[c],
			Title: CategoryPlain[c].Title, Can: CategoryPlain[c].Can,
			New:     m == ModeAsk && !b.known[c],
			Session: m == ModeAsk && b.session[c],
		})
	}
	return out
}

func (b *Broker) DropSessionGrants() {
	b.mu.Lock()
	n := len(b.session)
	clear(b.session)
	b.mu.Unlock()
	if n > 0 {
		b.logInfo(context.Background(), "session grants dropped", "origin", b.origin, "categories", n)
	}
}

func (b *Broker) NewCategories() []string {
	var out []string
	for _, in := range b.Permissions() {
		if in.New {
			out = append(out, in.Category)
		}
	}
	return out
}

func (b *Broker) SetPermission(category, mode string) (bool, error) {
	return b.SetPermissionFrom("tui", category, mode)
}

func (b *Broker) SetPermissionFrom(surface, category, mode string) (bool, error) {
	m, ok := ParseMode(mode)
	if !ok {
		return false, fmt.Errorf("mode must be ask|allow|deny")
	}
	b.mu.Lock()
	was, known := b.modes[category]
	b.mu.Unlock()
	if !known {
		return false, nil
	}
	b.setMode(category, m)
	_ = catalog.ModeChanged.Audit(context.Background(), "broker", b.origin, "category", category, "mode", m.String(), "was", was.String(),
		"actor", "operator", "surface", surface)
	b.mu.Lock()
	delete(b.session, category)
	b.mu.Unlock()
	return true, nil
}
