package orchestra

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Budgets struct {
	MaxConcurrentSubagents int           `json:"max_concurrent_subagents,omitempty"`
	MaxAgentsPerRun        int           `json:"max_agents_per_run,omitempty"`
	MaxToolCallsPerTurn    int           `json:"max_tool_calls_per_turn,omitempty"`
	MaxToolCallsPerRun     int           `json:"max_tool_calls_per_run,omitempty"`
	MaxTokensPerRun        int           `json:"max_tokens_per_run,omitempty"`
	MaxCostUSD             float64       `json:"max_cost_usd,omitempty"`
	MaxWallTime            time.Duration `json:"max_wall_time,omitempty"`
	MaxBrowserInstances    int           `json:"max_browser_instances,omitempty"`
	BusHistoryCap          int           `json:"bus_history_cap,omitempty"`

	InputCostPerMillionUSD  float64 `json:"input_cost_per_million_usd,omitempty"`
	OutputCostPerMillionUSD float64 `json:"output_cost_per_million_usd,omitempty"`
}

func (b *Budgets) UnmarshalJSON(data []byte) error {
	type plain Budgets
	aux := struct {
		*plain
		MaxWallTime json.RawMessage `json:"max_wall_time,omitempty"`
	}{plain: (*plain)(b)}
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	raw := bytes.TrimSpace(aux.MaxWallTime)
	switch {
	case len(raw) == 0 || string(raw) == "null":
	case raw[0] == '"':
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return err
		}
		d, err := time.ParseDuration(s)
		if err != nil {
			return fmt.Errorf("budgets.max_wall_time: want a duration like \"30m\": %w", err)
		}
		b.MaxWallTime = d
	default:
		var ns int64
		if err := json.Unmarshal(raw, &ns); err != nil {
			return fmt.Errorf("budgets.max_wall_time: want a duration like \"30m\": %w", err)
		}
		b.MaxWallTime = time.Duration(ns)
	}
	return nil
}

func (b Budgets) MarshalJSON() ([]byte, error) {
	type plain Budgets
	aux := struct {
		plain
		MaxWallTime string `json:"max_wall_time,omitempty"`
	}{plain: plain(b)}
	if b.MaxWallTime != 0 {
		aux.MaxWallTime = b.MaxWallTime.String()
	}
	return json.Marshal(aux)
}

func DefaultBudgets() Budgets {
	return Budgets{
		MaxConcurrentSubagents: 4,
		MaxBrowserInstances:    4,
		BusHistoryCap:          1_000,
	}
}

func (b Budgets) WithDefaults() Budgets {
	d := DefaultBudgets()
	if b.MaxConcurrentSubagents <= 0 {
		b.MaxConcurrentSubagents = d.MaxConcurrentSubagents
	}
	if b.MaxBrowserInstances <= 0 {
		b.MaxBrowserInstances = d.MaxBrowserInstances
	}
	if b.BusHistoryCap <= 0 {
		b.BusHistoryCap = d.BusHistoryCap
	}
	b.MaxAgentsPerRun = max(b.MaxAgentsPerRun, 0)
	b.MaxToolCallsPerTurn = max(b.MaxToolCallsPerTurn, 0)
	b.MaxToolCallsPerRun = max(b.MaxToolCallsPerRun, 0)
	b.MaxTokensPerRun = max(b.MaxTokensPerRun, 0)
	b.MaxCostUSD = max(b.MaxCostUSD, 0)
	b.MaxWallTime = max(b.MaxWallTime, 0)
	b.InputCostPerMillionUSD = max(b.InputCostPerMillionUSD, 0)
	b.OutputCostPerMillionUSD = max(b.OutputCostPerMillionUSD, 0)
	return b
}

type LimitRow struct {
	Name  string
	Key   string
	Value string
	Note  string
	Input string
	Want  string
}

const (
	wallTimeKey  = "max_wall_time"
	maxLimitText = 32

	wantCount = "Type a whole number like 50, or 0 to turn the limit off."
	wantGuard = "Type a whole number like 8, or 0 to go back to the default."
	wantCost  = "Type a dollar amount like 2.50, or 0 to turn the limit off."
	wantRate  = "Type a dollar amount like 2.50, or 0 to leave it unset."
	wantTime  = "Type a time like 30m or 2h, or 0 to turn the limit off."
)

func countRow(name, key string, n int, note, want string) LimitRow {
	r := LimitRow{Name: name, Key: key, Value: "off", Note: note, Want: want}
	if n > 0 {
		r.Input = strconv.Itoa(n)
		r.Value = r.Input
	}
	return r
}

func dollarRow(name, key string, v float64, unset, per, note, want string) LimitRow {
	r := LimitRow{Name: name, Key: key, Value: unset, Note: note, Want: want}
	if v > 0 {
		b, _ := json.Marshal(v)
		r.Input = string(b)
		r.Value = "$" + r.Input + per
		if _, cents, _ := strings.Cut(r.Input, "."); len(cents) < 2 && !strings.Contains(r.Input, "e") {
			r.Value = fmt.Sprintf("$%.2f%s", v, per)
		}
	}
	return r
}

func typedDuration(d time.Duration) string {
	s := d.String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}

func (b Budgets) LimitRows() []LimitRow {
	b = b.WithDefaults()
	wall := LimitRow{Name: "Time per run", Key: wallTimeKey, Value: "off", Note: `Set a duration like "30m" to stop a run that takes longer.`, Want: wantTime}
	if b.MaxWallTime > 0 {
		wall.Input = typedDuration(b.MaxWallTime)
		wall.Value = wall.Input
	}
	costNote := "Set a dollar amount to stop a run that costs more."
	if b.MaxCostUSD > 0 && b.InputCostPerMillionUSD <= 0 && b.OutputCostPerMillionUSD <= 0 {
		costNote = "On, but it can't stop anything until the cost rates below are set."
	}
	runNote := "Set a positive number to stop a run that goes past it."
	perMillion := " per million tokens"
	return []LimitRow{
		countRow("Tokens per run", "max_tokens_per_run", b.MaxTokensPerRun, runNote, wantCount),
		dollarRow("Estimated cost per run", "max_cost_usd", b.MaxCostUSD, "off", "", costNote, wantCost),
		wall,
		countRow("Tool calls per run", "max_tool_calls_per_run", b.MaxToolCallsPerRun, runNote, wantCount),
		countRow("Tool calls per answer", "max_tool_calls_per_turn", b.MaxToolCallsPerTurn, "Set a positive number to refuse one answer's tool calls past it (the run goes on).", wantCount),
		countRow("Sub-agents per run", "max_agents_per_run", b.MaxAgentsPerRun, "Set a positive number to refuse more sub-agents in one run.", wantCount),
		dollarRow("Input cost rate", "input_cost_per_million_usd", b.InputCostPerMillionUSD, "not set", perMillion, "What your model charges for what it reads; needed for the cost estimate and limit.", wantRate),
		dollarRow("Output cost rate", "output_cost_per_million_usd", b.OutputCostPerMillionUSD, "not set", perMillion, "What your model charges for what it writes; needed for the cost estimate and limit.", wantRate),
		countRow("Sub-agents at once", "max_concurrent_subagents", b.MaxConcurrentSubagents, "Guards this machine; on by default.", wantGuard),
		countRow("Browsers at once", "max_browser_instances", b.MaxBrowserInstances, "Guards this machine; on by default.", wantGuard),
		countRow("Message history kept", "bus_history_cap", b.BusHistoryCap, "Guards memory; on by default.", wantGuard),
	}
}

func (b Budgets) LimitRow(key string) (LimitRow, bool) {
	rows := b.LimitRows()
	i := slices.IndexFunc(rows, func(r LimitRow) bool { return r.Key == key })
	if i < 0 {
		return LimitRow{}, false
	}
	return rows[i], true
}

func (b Budgets) With(key, value string) (Budgets, error) {
	row, ok := b.LimitRow(key)
	if !ok {
		return b, errors.New("That limit doesn't exist.")
	}
	value = strings.TrimSpace(value)
	if len(value) > maxLimitText || strings.HasPrefix(value, "-") {
		return b, errors.New(row.Want)
	}
	var v any = json.Number(value)
	if key == wallTimeKey {
		v = cmp.Or(value, "0")
	}
	next := b
	patch, err := json.Marshal(map[string]any{key: v})
	if err == nil {
		err = json.Unmarshal(patch, &next)
	}
	if err != nil {
		return b, errors.New(row.Want)
	}
	return next, nil
}

type BudgetStatus struct {
	Limits            Budgets        `json:"limits"`
	RunID             uint64         `json:"run_id"`
	Active            bool           `json:"active"`
	StartedAt         time.Time      `json:"started_at,omitempty"`
	Elapsed           time.Duration  `json:"elapsed"`
	ActiveSubagents   int            `json:"active_subagents"`
	AgentsStarted     int            `json:"agents_started"`
	ToolCalls         int            `json:"tool_calls"`
	ToolCallsByTurn   map[string]int `json:"tool_calls_by_turn,omitempty"`
	PromptTokens      int            `json:"prompt_tokens"`
	CompletionTokens  int            `json:"completion_tokens"`
	Tokens            int            `json:"tokens"`
	EstimatedCostUSD  float64        `json:"estimated_cost_usd"`
	BrowserInstances  int            `json:"browser_instances"`
	TerminationReason string         `json:"termination_reason,omitempty"`
}

func (s BudgetStatus) String() string {
	state := "active"
	if !s.Active {
		state = "idle"
	}
	if s.TerminationReason != "" {
		state = "terminated: " + s.TerminationReason
	}
	limit := func(n int) string {
		if n <= 0 {
			return "off"
		}
		return fmt.Sprint(n)
	}
	cost, costLimit := fmt.Sprintf("$%.4f", s.EstimatedCostUSD), "off"
	if s.Limits.InputCostPerMillionUSD <= 0 && s.Limits.OutputCostPerMillionUSD <= 0 {
		cost = "n/a"
	}
	if s.Limits.MaxCostUSD > 0 {
		costLimit = fmt.Sprintf("$%.2f", s.Limits.MaxCostUSD)
	}
	wall := "off"
	if s.Limits.MaxWallTime > 0 {
		wall = s.Limits.MaxWallTime.String()
	}
	return fmt.Sprintf("team budget run=%d %s; agents=%d/%s active=%d/%d tools=%d/%s tokens=%d/%s cost=%s/%s browsers=%d/%d wall=%s/%s",
		s.RunID, state, s.AgentsStarted, limit(s.Limits.MaxAgentsPerRun),
		s.ActiveSubagents, s.Limits.MaxConcurrentSubagents,
		s.ToolCalls, limit(s.Limits.MaxToolCallsPerRun), s.Tokens, limit(s.Limits.MaxTokensPerRun),
		cost, costLimit, s.BrowserInstances,
		s.Limits.MaxBrowserInstances, s.Elapsed.Round(time.Second), wall)
}

type LimitError struct {
	Resource string
	Used     string
	Limit    string
}

func (e *LimitError) Error() string {
	return fmt.Sprintf("orchestra: %s budget exhausted (usage %s, limit %s)", e.Resource, e.Used, e.Limit)
}

var errRunEnded = errors.New("orchestra: team run ended")

type Governor struct {
	beginMu    sync.Mutex
	mu         sync.Mutex
	limits     Budgets
	read       func() (Budgets, error)
	observe    func(BudgetStatus)
	runID      uint64
	open       bool
	terminated bool
	started    time.Time
	runCtx     context.Context
	cancel     context.CancelCauseFunc
	timer      *time.Timer
	stopParent func() bool

	activeAgents     int
	agentsStarted    int
	toolCalls        int
	toolCallsByTurn  map[string]int
	promptTokens     int
	completionTokens int
	estimatedCost    float64
	browsers         int
	reason           string
}

func NewGovernor(b Budgets, observe func(BudgetStatus)) *Governor {
	return &Governor{limits: b.WithDefaults(), observe: observe, toolCallsByTurn: map[string]int{}}
}

func (g *Governor) Follow(read func() (Budgets, error)) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.read = read
}

func (g *Governor) latest() (b Budgets, ok bool) {
	g.mu.Lock()
	read := g.read
	g.mu.Unlock()
	if read == nil {
		return Budgets{}, false
	}
	b, err := read()
	return b.WithDefaults(), err == nil
}

func (g *Governor) Limits() Budgets { g.mu.Lock(); defer g.mu.Unlock(); return g.limits }

func (g *Governor) Begin(parent context.Context) context.Context {
	g.beginMu.Lock()
	defer g.beginMu.Unlock()
	return g.begin(parent)
}

func (g *Governor) Ensure(parent context.Context) context.Context {
	g.beginMu.Lock()
	defer g.beginMu.Unlock()
	g.mu.Lock()
	if g.open {
		ctx := g.runCtx
		g.mu.Unlock()
		return ctx
	}
	g.mu.Unlock()
	return g.begin(parent)
}

func (g *Governor) EnsureAgent(parent context.Context) (context.Context, func(), error) {
	g.beginMu.Lock()
	limits, fresh := g.latest()
	g.mu.Lock()
	retire, opened := func() {}, !g.open || g.overLocked()
	var began BudgetStatus
	if opened {
		if fresh {
			g.limits = limits
		}
		retire = g.beginLocked(parent)
		began = g.snapshotLocked()
	}
	ctx, release, err := g.acquireLocked()
	st := g.snapshotLocked()
	g.mu.Unlock()
	g.beginMu.Unlock()
	retire()
	if opened {
		g.notify(began)
	}
	if err == nil {
		g.notify(st)
	}
	return ctx, release, err
}

func (g *Governor) begin(parent context.Context) context.Context {
	limits, fresh := g.latest()
	g.mu.Lock()
	if fresh {
		g.limits = limits
	}
	retire := g.beginLocked(parent)
	ctx, st := g.runCtx, g.snapshotLocked()
	g.mu.Unlock()
	retire()
	g.notify(st)
	return ctx
}

func (g *Governor) beginLocked(parent context.Context) (retire func()) {
	if parent == nil {
		parent = context.Background()
	}
	oldCancel, oldTimer, oldStop := g.cancel, g.timer, g.stopParent
	g.runID++
	g.open, g.terminated = true, false
	g.started = time.Now()
	g.activeAgents, g.agentsStarted, g.toolCalls = 0, 0, 0
	g.toolCallsByTurn = map[string]int{}
	g.promptTokens, g.completionTokens, g.estimatedCost = 0, 0, 0
	g.reason = ""
	g.runCtx, g.cancel = context.WithCancelCause(parent)
	runID := g.runID
	g.timer = nil
	if wall := g.limits.MaxWallTime; wall > 0 {
		g.timer = time.AfterFunc(wall, func() {
			g.terminateRun(runID, fmt.Sprintf("wall time limit exceeded (%s)", wall))
		})
	}
	g.stopParent = context.AfterFunc(parent, func() {
		if err := context.Cause(parent); err != nil {
			g.terminateRun(runID, "parent context canceled: "+err.Error())
		}
	})
	return func() {
		if oldTimer != nil {
			oldTimer.Stop()
		}
		if oldStop != nil {
			oldStop()
		}
		if oldCancel != nil {
			oldCancel(errRunEnded)
		}
	}
}

func (g *Governor) Active() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.open
}

func (g *Governor) End() {
	g.end("", false)
}

func (g *Governor) EndWithReason(reason string) {
	g.end(reason, false)
}

func (g *Governor) EndIfIdle() bool {
	return g.end("", true)
}

func (g *Governor) end(reason string, ifIdle bool) bool {
	g.mu.Lock()
	if !g.open || ifIdle && g.activeAgents > 0 {
		g.mu.Unlock()
		return false
	}
	g.open = false
	if reason != "" && g.reason == "" {
		g.terminated, g.reason = true, reason
	}
	cancel, timer, stop := g.cancel, g.timer, g.stopParent
	g.timer, g.stopParent = nil, nil
	st := g.snapshotLocked()
	g.mu.Unlock()
	if timer != nil {
		timer.Stop()
	}
	if stop != nil {
		stop()
	}
	if cancel != nil {
		cause := error(errRunEnded)
		if reason != "" {
			cause = errors.New(reason)
		}
		cancel(cause)
	}
	g.notify(st)
	return true
}

func (g *Governor) Status() BudgetStatus {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.snapshotLocked()
}

func (g *Governor) AcquireAgent() (context.Context, func(), error) {
	g.mu.Lock()
	ctx, release, err := g.acquireLocked()
	st := g.snapshotLocked()
	g.mu.Unlock()
	if err == nil {
		g.notify(st)
	}
	return ctx, release, err
}

func (g *Governor) acquireLocked() (context.Context, func(), error) {
	if !g.open {
		return nil, nil, fmt.Errorf("orchestra: no active team run")
	}
	if g.terminated {
		return nil, nil, fmt.Errorf("orchestra: team run terminated: %s", g.reason)
	}
	if g.activeAgents >= g.limits.MaxConcurrentSubagents {
		return nil, nil, &LimitError{Resource: "concurrent subagents", Used: fmt.Sprint(g.activeAgents), Limit: fmt.Sprint(g.limits.MaxConcurrentSubagents)}
	}
	if g.limits.MaxAgentsPerRun > 0 && g.agentsStarted >= g.limits.MaxAgentsPerRun {
		return nil, nil, &LimitError{Resource: "agents per run", Used: fmt.Sprint(g.agentsStarted), Limit: fmt.Sprint(g.limits.MaxAgentsPerRun)}
	}
	g.activeAgents++
	g.agentsStarted++
	runID := g.runID
	ctx, cancel := context.WithCancel(g.runCtx)
	var once sync.Once
	release := func() {
		once.Do(func() {
			cancel()
			g.mu.Lock()
			if g.runID == runID && g.activeAgents > 0 {
				g.activeAgents--
			}
			st := g.snapshotLocked()
			g.mu.Unlock()
			g.notify(st)
		})
	}
	return ctx, release, nil
}

func (g *Governor) AcquireToolCall(ctx context.Context, turn string) error {
	g.mu.Lock()
	if !g.open || g.overLocked() {
		g.mu.Unlock()
		return nil
	}
	if g.terminated {
		err := fmt.Errorf("orchestra: team run terminated: %s", g.reason)
		g.mu.Unlock()
		return err
	}
	if g.limits.MaxToolCallsPerRun > 0 && g.toolCalls >= g.limits.MaxToolCallsPerRun {
		err := &LimitError{Resource: "tool calls per run", Used: fmt.Sprint(g.toolCalls), Limit: fmt.Sprint(g.limits.MaxToolCallsPerRun)}
		g.markTerminatedLocked(err.Error())
		cancel, st := g.cancel, g.snapshotLocked()
		g.mu.Unlock()
		if cancel != nil {
			cancel(err)
		}
		g.notify(st)
		return err
	}
	perTurn, counted := g.toolCallsByTurn[turn]
	if g.limits.MaxToolCallsPerTurn > 0 && perTurn >= g.limits.MaxToolCallsPerTurn {
		g.mu.Unlock()
		return &LimitError{Resource: "tool calls per turn", Used: fmt.Sprint(perTurn), Limit: fmt.Sprint(g.limits.MaxToolCallsPerTurn)}
	}
	g.toolCalls++
	g.toolCallsByTurn[turn] = perTurn + 1
	runID, st := g.runID, g.snapshotLocked()
	g.mu.Unlock()
	if !counted {
		context.AfterFunc(ctx, func() { g.releaseTurn(runID, turn) })
	}
	g.notify(st)
	return nil
}

func (g *Governor) releaseTurn(runID uint64, turn string) {
	g.mu.Lock()
	if g.runID != runID {
		g.mu.Unlock()
		return
	}
	delete(g.toolCallsByTurn, turn)
	st := g.snapshotLocked()
	g.mu.Unlock()
	g.notify(st)
}

func (g *Governor) RecordUsage(prompt, completion int) error {
	if prompt < 0 {
		prompt = 0
	}
	if completion < 0 {
		completion = 0
	}
	g.mu.Lock()
	if !g.open || g.terminated {
		g.mu.Unlock()
		return nil
	}
	g.promptTokens += prompt
	g.completionTokens += completion
	g.estimatedCost += float64(prompt)*g.limits.InputCostPerMillionUSD/1_000_000 +
		float64(completion)*g.limits.OutputCostPerMillionUSD/1_000_000
	total := g.promptTokens + g.completionTokens
	var err error
	if g.limits.MaxTokensPerRun > 0 && total > g.limits.MaxTokensPerRun {
		err = &LimitError{Resource: "tokens per run", Used: fmt.Sprint(total), Limit: fmt.Sprint(g.limits.MaxTokensPerRun)}
	} else if g.limits.MaxCostUSD > 0 && g.estimatedCost > g.limits.MaxCostUSD {
		err = &LimitError{Resource: "estimated cost per run", Used: fmt.Sprintf("$%.4f", g.estimatedCost), Limit: fmt.Sprintf("$%.2f", g.limits.MaxCostUSD)}
	}
	if err != nil {
		g.markTerminatedLocked(err.Error())
	}
	cancel, st := g.cancel, g.snapshotLocked()
	g.mu.Unlock()
	if err != nil && cancel != nil {
		cancel(err)
	}
	g.notify(st)
	return err
}

func (g *Governor) AcquireBrowser() (func(), error) {
	limits, fresh := g.latest()
	g.mu.Lock()
	if fresh && (!g.open || g.overLocked()) {
		g.limits = limits
	}
	if g.terminated && !g.overLocked() {
		err := fmt.Errorf("orchestra: team run terminated: %s", g.reason)
		g.mu.Unlock()
		return nil, err
	}
	if g.browsers >= g.limits.MaxBrowserInstances {
		err := &LimitError{Resource: "browser instances", Used: fmt.Sprint(g.browsers), Limit: fmt.Sprint(g.limits.MaxBrowserInstances)}
		g.mu.Unlock()
		return nil, err
	}
	g.browsers++
	st := g.snapshotLocked()
	g.mu.Unlock()
	g.notify(st)
	var once sync.Once
	return func() {
		once.Do(func() {
			g.mu.Lock()
			if g.browsers > 0 {
				g.browsers--
			}
			st := g.snapshotLocked()
			g.mu.Unlock()
			g.notify(st)
		})
	}, nil
}

func (g *Governor) terminateRun(runID uint64, reason string) {
	g.mu.Lock()
	if g.runID != runID || !g.open || g.terminated {
		g.mu.Unlock()
		return
	}
	g.markTerminatedLocked(reason)
	cancel, st := g.cancel, g.snapshotLocked()
	g.mu.Unlock()
	if cancel != nil {
		cancel(errors.New(reason))
	}
	g.notify(st)
}

func (g *Governor) markTerminatedLocked(reason string) { g.terminated, g.reason = true, reason }

func (g *Governor) overLocked() bool { return g.terminated && g.activeAgents == 0 }

func (g *Governor) snapshotLocked() BudgetStatus {
	byTurn := make(map[string]int, len(g.toolCallsByTurn))
	for k, v := range g.toolCallsByTurn {
		byTurn[k] = v
	}
	elapsed := time.Duration(0)
	if !g.started.IsZero() {
		elapsed = time.Since(g.started)
	}
	return BudgetStatus{
		Limits: g.limits, RunID: g.runID, Active: g.open && !g.terminated,
		StartedAt: g.started, Elapsed: elapsed, ActiveSubagents: g.activeAgents,
		AgentsStarted: g.agentsStarted, ToolCalls: g.toolCalls, ToolCallsByTurn: byTurn,
		PromptTokens: g.promptTokens, CompletionTokens: g.completionTokens,
		Tokens: g.promptTokens + g.completionTokens, EstimatedCostUSD: g.estimatedCost,
		BrowserInstances: g.browsers, TerminationReason: g.reason,
	}
}

func (g *Governor) notify(st BudgetStatus) {
	if g.observe != nil {
		g.observe(st)
	}
}
