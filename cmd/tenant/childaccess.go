package main

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"tenant/internal/fleet"
	"tenant/internal/plugins/desktop"
)

var childScreen = desktop.Native

func accessEvery() time.Duration { return 2 * childPoll }
func accessFresh() time.Duration { return 2 * childPoll }
func accessCheck() time.Duration { return 3 * childPoll }
func accessWait() time.Duration  { return 300 * childPoll }
func accessKept() time.Duration  { return 120 * childPoll }

const (
	auditAccessAsked = "macOS asked for access"
	accessByMacOS    = "macOS"
)

type accessWatch struct {
	dir   string
	drv   desktop.Driver
	audit *fleet.AuditLog

	checking sync.Mutex
	mu       sync.Mutex
	seen     fleet.ChildAccess
	known    bool
	checked  time.Time
	why      string
	asked    time.Time
	until    time.Time
	by       string
	wanted   bool
	again    bool
	stopped  bool
	cancel   context.CancelFunc
	done     chan struct{}
}

func newAccessWatch(dir string, audit *fleet.AuditLog, mux *toolMux) *accessWatch {
	drv := childScreen()
	if _, ok := drv.(desktop.Requester); !ok {
		return nil
	}
	a := &accessWatch{dir: dir, drv: drv, audit: audit}
	if seen, err := fleet.ReadAccess(dir); err == nil {
		a.seen, a.known, a.asked = seen, true, seen.Asked
		if seen.Asking {
			a.rewrite()
		}
	}
	mux.AddCleanup(a.stop)
	return a
}

func (a *accessWatch) look(ctx context.Context) {
	if a == nil {
		return
	}
	at, marked := fleet.TakeAccessAsk(a.dir)
	marked = marked && time.Since(at) <= accessKept()
	a.mu.Lock()
	wanted := a.wanted
	a.wanted = false
	skip := a.stopped || !marked && (!wanted || a.cancel != nil)
	a.mu.Unlock()
	if skip {
		return
	}
	by := desktopByMaster
	if marked {
		by = desktopByMachine
	}
	if err := a.audit.DesktopChanged(by, "", auditAccessAsked); err != nil {
		a.mu.Lock()
		a.asked = time.Now()
		a.mu.Unlock()
		a.record(ctx, desktop.State{}, fmt.Errorf("the audit log did not take the record: %w", err))
		return
	}
	a.begin(ctx, by)
}

func (a *accessWatch) begin(ctx context.Context, by string) {
	a.mu.Lock()
	if a.stopped {
		a.mu.Unlock()
		return
	}
	now := time.Now()
	a.asked, a.until, a.by = now, now.Add(accessWait()), by
	start := func() {}
	if a.cancel != nil {
		a.again = true
	} else {
		if a.seen.Problem != "" {
			a.known = false
		}
		runCtx, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		a.again, a.cancel, a.done = false, cancel, done
		start = func() { go a.run(runCtx, done) }
	}
	a.mu.Unlock()
	a.rewrite()
	start()
}

func (a *accessWatch) run(ctx context.Context, done chan struct{}) {
	defer close(done)
	st, err := desktop.AwaitAccess(ctx, a.drv, accessEvery(), func(st desktop.State, asked string, err error) bool {
		return a.passed(ctx, st, asked, err)
	})
	ended := ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, desktop.ErrFailed)
	a.mu.Lock()
	cancel := a.cancel
	a.cancel, a.done = nil, nil
	a.mu.Unlock()
	if cancel != nil {
		defer cancel()
	}
	switch {
	case err == nil:
		a.record(ctx, st, nil)
	case ended:
		a.rewrite()
	default:
		a.record(ctx, desktop.State{}, err)
	}
}

func (a *accessWatch) passed(ctx context.Context, st desktop.State, asked string, err error) (again bool) {
	a.record(ctx, st, nil)
	a.mu.Lock()
	by := a.by
	a.mu.Unlock()
	switch {
	case err != nil:
		desktop.AccessNotAsked.Log(ctx, "why", clipLog(err.Error()))
	case asked != "":
		desktop.AccessAsked.Log(ctx, "what", asked, "by", by)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cancel != nil && time.Now().After(a.until) {
		a.cancel()
	}
	again, a.again = a.again, false
	return again
}

func (a *accessWatch) report(ctx context.Context, on, ask bool) *fleet.DesktopAccess {
	if a == nil {
		return nil
	}
	if !on {
		a.mu.Lock()
		defer a.mu.Unlock()
		if !a.known {
			return nil
		}
		got := a.seen.DesktopAccess
		got.Asking = a.asking(got)
		return &got
	}
	got := a.check(ctx).DesktopAccess
	missing := got.Problem == "" && !(got.Screen && got.Input)
	a.mu.Lock()
	defer a.mu.Unlock()
	if ask && missing && ctx.Err() == nil && a.cancel == nil && !a.stopped {
		a.wanted = true
	}
	got.Asking = missing && (a.wanted || a.cancel != nil)
	return &got
}

func (a *accessWatch) check(ctx context.Context) fleet.ChildAccess {
	a.checking.Lock()
	defer a.checking.Unlock()
	a.mu.Lock()
	seen, current := a.seen, a.cancel != nil && a.known || !a.checked.IsZero() && time.Since(a.checked) < accessFresh()
	a.mu.Unlock()
	if current {
		return seen
	}
	short, cancel := context.WithTimeout(ctx, accessCheck())
	defer cancel()
	st, err := a.drv.State(short)
	if err != nil && ctx.Err() != nil {
		return seen
	}
	return a.record(ctx, st, err)
}

func (a *accessWatch) record(ctx context.Context, st desktop.State, err error) fleet.ChildAccess {
	now := fleet.ChildAccess{At: time.Now()}
	why := ""
	switch {
	case err == nil:
		now.Screen, now.Input = st.Screen, st.Input
	case errors.Is(err, desktop.ErrNobody):
		now.Problem, why = fleet.AccessNobody, clipLog(err.Error())
	default:
		now.Problem, why = fleet.AccessFailed, clipLog(err.Error())
	}
	a.mu.Lock()
	now.Asked, now.Asking = a.asked, a.asking(now.DesktopAccess)
	old, known, stopped := a.seen, a.known, a.stopped
	a.seen, a.known, a.checked = now, true, now.At
	if !stopped && (!known || old.DesktopAccess != now.DesktopAccess || !old.Asked.Equal(now.Asked)) {
		_ = fleet.WriteAccess(a.dir, now)
	}
	newWhy := why != a.why
	a.why = why
	a.mu.Unlock()
	if stopped {
		return now
	}
	if known && old.Problem == "" && now.Problem == "" && (old.Screen != now.Screen || old.Input != now.Input) {
		_ = a.audit.DesktopChanged(accessByMacOS, accessWords(old.DesktopAccess), accessWords(now.DesktopAccess))
		desktop.AccessChanged.Log(ctx, "screen", onOff(now.Screen), "input", onOff(now.Input))
	}
	if why != "" && newWhy {
		desktop.AccessNotAsked.Log(ctx, "why", why)
	}
	return now
}

func (a *accessWatch) asking(got fleet.DesktopAccess) bool {
	return a.cancel != nil && got.Problem == ""
}

func (a *accessWatch) rewrite() {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.stopped || !a.known {
		return
	}
	a.seen.Asked, a.seen.Asking = a.asked, a.asking(a.seen.DesktopAccess)
	_ = fleet.WriteAccess(a.dir, a.seen)
}

func (a *accessWatch) stop() {
	if a == nil {
		return
	}
	a.mu.Lock()
	a.stopped = true
	cancel, done := a.cancel, a.done
	a.cancel, a.done = nil, nil
	a.mu.Unlock()
	if cancel == nil {
		return
	}
	cancel()
	late := time.NewTimer(accessCheck())
	defer late.Stop()
	select {
	case <-done:
	case <-late.C:
	}
}

func accessWords(a fleet.DesktopAccess) string {
	return "access: screen " + onOff(a.Screen) + ", input " + onOff(a.Input)
}

func childHowAccess() string {
	if _, ok := childScreen().(desktop.Requester); !ok {
		return ""
	}
	return "No command switches this on, and none should be tried (not tccutil, not the privacy database, not System Settings by script): " +
		"macOS takes it only from a person at that Mac. Tell the operator instead. " +
		"Ask on its screen, on the machine's page of the master's dashboard (Fleet, the machine, Computer use), " +
		"has macOS show its request on the Mac and opens System Settings at the right list; " +
		"`tenant child desktop access` on the Mac, in an elevated terminal, does the same."
}
