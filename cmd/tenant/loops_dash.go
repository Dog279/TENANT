package main

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"tenant/internal/dashboard"
	"tenant/internal/eval"
	"tenant/internal/memory/skills"
	"tenant/internal/memory/soul"
	"tenant/internal/model"
)

const (
	loopsShown  = 20
	noLoopsHere = dashboard.PlainError("Improvement loops aren't available on this Tenant.")
	loopIsBusy  = dashboard.PlainError("A loop is already running.")
)

type dashLoops struct {
	l    *improveLoop
	base context.Context

	deciding sync.Mutex
	mu       sync.Mutex
	running  bool
	failed   string
}

func newDashLoops(ctx context.Context, c *commonFlags, pf *pluginFlags, st *skills.Store, router *model.Router, live *soul.Live, log *slog.Logger) *dashLoops {
	if st == nil {
		return nil
	}
	l := newImproveLoop(ctx, c, pf, st, router, log)
	l.live, l.accept = live, keptGoesLive(c.cfgDir)
	l.stop = func() error {
		_, err := mayImprove(c.cfgDir)
		return err
	}
	return &dashLoops{l: l, base: ctx}
}

func (d dashEval) Loops() *dashboard.LoopsView { return d.loops.view() }
func (d dashEval) RunLoop() (string, error)    { return d.loops.start() }
func (d dashEval) ApplyLoop(when string) error {
	return d.loops.decide(when, (*improveLoop).applyWaiting)
}
func (d dashEval) DismissLoop(when string) error { return d.loops.dismiss(when) }
func (d dashEval) KeepLoop(when string) error    { return d.loops.keep(when) }
func (d dashEval) RevertLoop(when string) error {
	return d.loops.decide(when, (*improveLoop).revertWaiting)
}
func (d dashEval) WidenLoop(when string) error { return d.loops.decide(when, (*improveLoop).widen) }

func (m *dashLoops) view() *dashboard.LoopsView {
	if m == nil {
		return nil
	}
	loops, bad := readLoops(m.l.dir())
	seen := 0
	loops = slices.DeleteFunc(loops, func(r *loopRecord) bool {
		seen++
		return seen > loopsShown && !r.open()
	})
	live, _ := eval.LoadOwnTasks(checksDir(m.l.dataDir, checksOwn))
	v := &dashboard.LoopsView{NoChecks: len(live) == 0}
	m.mu.Lock()
	defer m.mu.Unlock()
	v.Failed = m.failed
	if v.Failed == "" && bad != nil {
		v.Failed = bad.Error()
	}
	v.Running = m.running || m.l.busy()
	marked := !v.Running
	for _, r := range loops {
		active := !marked && r.State != loopDone && r.Error == ""
		marked = marked || active
		v.Loops = append(v.Loops, r.dashView(active))
	}
	return v
}

func (m *dashLoops) start() (string, error) {
	if m == nil {
		return "", noLoopsHere
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.running || m.l.busy() {
		return "", loopIsBusy
	}
	m.running, m.failed = true, ""
	go m.run()
	return "Loop started.", nil
}

func (m *dashLoops) run() {
	rec, err := m.l.once(m.base)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.running = false
	switch {
	case rec != nil:
	case err != nil:
		m.failed = err.Error()
	default:
		m.failed = "There are no live checks."
	}
}

func (m *dashLoops) decide(when string, do func(*improveLoop, context.Context, string) error) error {
	if m == nil {
		return noLoopsHere
	}
	m.deciding.Lock()
	defer m.deciding.Unlock()
	return do(m.l, m.base, when)
}

func (m *dashLoops) dismiss(when string) error { return m.end(when, dismissLoop) }
func (m *dashLoops) keep(when string) error    { return m.end(when, keepLoop) }

func (m *dashLoops) end(when string, do func(dir, when string) (*loopRecord, error)) error {
	if m == nil {
		return noLoopsHere
	}
	m.deciding.Lock()
	defer m.deciding.Unlock()
	_, err := do(m.l.dir(), when)
	return err
}

func (r *loopRecord) dashView(active bool) dashboard.LoopView {
	v := dashboard.LoopView{
		ID: r.Time, When: r.Time, Checks: strings.Join(r.Checks, ", "), State: r.dashState(active), Waiting: r.Outcome == loopWaiting,
		Runs: loopRunCounts(r.Before, r.After), Job: r.jobLabel(), Revert: r.Outcome == jobRevertWaiting, Widen: r.canWiden(),
	}
	for _, run := range r.Read {
		v.Runs = append(v.Runs, run.facts())
	}
	for _, run := range r.Later {
		v.Runs = append(v.Runs, "with the change: "+run.facts())
	}
	if at, err := time.Parse(loopTimeFormat, r.Time); err == nil {
		v.When = at.Local().Format("2006-01-02 15:04")
	}
	v.Failed, _, _ = strings.Cut(r.Error, " in the reply: ")
	if r.measured() {
		v.Gains = r.dashGains()
	}
	for _, p := range r.Pairs {
		if !p.HeldBack {
			v.Pairs = append(v.Pairs, dashboard.LoopPairView{Check: p.Check, Run: p.Run, Result: p.result(), Reasons: p.said()})
		}
	}
	for _, n := range r.Notes {
		v.Notes = append(v.Notes, dashboard.LoopNoteView{Check: n.Check, Text: n.Text})
	}
	if r.Change == nil {
		return v
	}
	v.Why, v.Instructions = r.Change.Why, r.Change.Instructions
	for _, sk := range r.Change.Skills {
		v.Skills = append(v.Skills, dashboard.LoopSkillView{Name: sk.Name, Description: sk.Description, Recipe: sk.Recipe})
	}
	return v
}

func (r *loopRecord) dashGains() string {
	if r.Job != "" {
		return r.figures(" · ")
	}
	var parts []string
	switch {
	case !r.onPoints():
	case r.After[0].HeldBackOf > 0:
		parts = append(parts, fmt.Sprintf("%+.1f shown · %+.1f held back", r.Gain, r.GainHidden))
	default:
		parts = append(parts, fmt.Sprintf("%+.1f", r.Gain))
	}
	if r.Compared != nil {
		parts = append(parts, r.Compared.text(" · "))
	}
	return strings.Join(parts, " · ")
}

func (r *loopRecord) dashState(active bool) string {
	switch {
	case active:
		return "Running: " + r.State
	case r.State != loopDone:
		return "Stopped: " + r.State
	}
	if r.Outcome == "" {
		return r.Verdict
	}
	said := map[string]string{loopWaiting: "Waiting for your OK", loopApplied: "Live", loopDismissed: "Dismissed", jobWatched: "Being watched",
		jobRevertWaiting: "Revert waiting for your OK", jobReverted: "Reverted", jobKeptByOwner: "Kept by you", jobWidened: "Live for the agent too"}[r.Outcome]
	return r.Verdict + " · " + cmp.Or(said, r.Outcome)
}

func loopRunCounts(before, after []loopCount) []string {
	var shown, held []string
	for _, side := range []struct {
		name string
		runs []loopCount
	}{{"before", before}, {"after", after}} {
		var s, h []string
		for _, c := range side.runs {
			if c.ShownOf > 0 {
				s = append(s, fmt.Sprintf("%d/%d", c.Shown, c.ShownOf))
			}
			if c.HeldBackOf > 0 {
				h = append(h, fmt.Sprintf("%d/%d", c.HeldBack, c.HeldBackOf))
			}
		}
		if len(s) > 0 {
			shown = append(shown, side.name+": "+strings.Join(s, ", "))
		}
		if len(h) > 0 {
			held = append(held, side.name+": "+strings.Join(h, ", "))
		}
	}
	var out []string
	if len(shown) > 0 {
		out = append(out, strings.Join(shown, " · "))
	}
	if len(held) > 0 {
		out = append(out, "held back · "+strings.Join(held, " · "))
	}
	return out
}
