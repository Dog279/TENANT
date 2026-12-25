package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"runtime"
	"strings"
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

	accessPolls      = 330
	accessTakenPolls = 20
	accessScreenName = "Screen & System Audio Recording"
	accessInputName  = "Accessibility"

	accessHow = "macOS lets a program see the screen, and click and type, only on the word of a person at this Mac. Computer use needs both: %s, and %s.\n" +
		"The running child has macOS ask for what is off, one after the other. Each time macOS shows its request and System Settings opens at the list: switch Tenant on there.\n" +
		"If Tenant is not in the list, press + under it, then Command-Shift-G, and enter %s.\n"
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

func newAccessWatch(dir string, audit *fleet.AuditLog, mux *toolMux, trial bool) *accessWatch {
	drv := childScreen()
	if _, ok := drv.(desktop.Requester); !ok || trial {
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
	skip := a.stopped || !marked && (!wanted || a.cancel != nil)
	a.mu.Unlock()
	if skip {
		return
	}
	by := desktopByMaster
	if marked {
		by = desktopByMachine
		if a.settled(ctx) {
			return
		}
	}
	if err := a.audit.DesktopChanged(by, "", auditAccessAsked); err != nil {
		a.mu.Lock()
		a.asked, a.wanted = time.Now(), false
		a.mu.Unlock()
		a.record(ctx, desktop.State{}, fmt.Errorf("the audit log did not take the record: %w", err))
		return
	}
	a.begin(ctx, by)
}

func (a *accessWatch) settled(ctx context.Context) bool {
	got := a.check(ctx)
	a.mu.Lock()
	ended := a.stopped || ctx.Err() != nil
	both := got.Problem == "" && got.Screen && got.Input
	if both && !ended {
		a.asked, a.wanted = time.Now(), false
	}
	a.mu.Unlock()
	if both && !ended {
		a.rewrite()
	}
	return both || ended
}

func (a *accessWatch) begin(ctx context.Context, by string) {
	a.mu.Lock()
	if a.stopped {
		a.mu.Unlock()
		return
	}
	now := time.Now()
	a.asked, a.until, a.by, a.wanted = now, now.Add(accessWait()), by, false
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

func childInstalled(ctx context.Context, out io.Writer, dir string, spec serviceSpec, child fleet.Child, system bool) {
	fmt.Fprintln(out, updatesLine(child))
	_, where := spec.installed(ctx)
	when := "every time this account logs on"
	if system {
		when = "at every boot"
	}
	fmt.Fprintf(out, "Installed %s: it connects again %s. `tenant child status` shows where this machine stands.\n", where, when)
	childAsks(ctx, out, dir, child)
}

func childAsks(ctx context.Context, out io.Writer, dir string, child fleet.Child) {
	if _, ok := childScreen().(desktop.Requester); !ok {
		return
	}
	f, ok := out.(*os.File)
	fmt.Fprintln(out)
	_ = childAccess(ctx, out, dir, child, ok && fileIsTerminal(f))
}

func childAccess(ctx context.Context, out io.Writer, dir string, child fleet.Child, wait bool) error {
	if _, ok := childScreen().(desktop.Requester); !ok {
		if !desktop.Built {
			return exitError{2, "the screen tools are not built for " + runtime.GOOS + " yet, so there is nothing to ask its system for"}
		}
		fmt.Fprintln(out, "Nothing to ask for: this system has no switch of its own for seeing the screen or for clicking and typing.")
		return nil
	}
	since := time.Now()
	if err := fleet.AskAccess(dir); err != nil {
		return fmt.Errorf("the request could not be left for the running child: %w", err)
	}
	exe := "the tenant binary"
	if path := exePath(); path != "" {
		if resolved, err := resolveExe(path); err == nil {
			exe = resolved
		}
	}
	how := fmt.Sprintf(accessHow, accessScreenName, accessInputName, exe)
	if !wait {
		fmt.Fprint(out, how)
		fmt.Fprintln(out, "Not waiting for the answer, since this is not a terminal: `tenant child desktop access` shows where it stands and asks again.")
		return nil
	}
	fmt.Fprintln(out, "Checking what macOS allows Tenant on this Mac.")
	got, taken, err := awaitAnswer(ctx, out, dir, since, how+"Waiting for both. Ctrl-C stops the wait, not the requests.\n")
	switch {
	case err != nil:
		fmt.Fprintln(out, "Stopped waiting. The requests stay on this Mac's screen; `tenant child desktop access` shows where they stand.")
		return nil
	case !taken && !exists(fleet.AccessAskPath(dir)):
		fmt.Fprintln(out, "The running child took the request and has not said what came of it: `tenant child status` shows whether it still runs, and `tenant child desktop access` asks again.")
		return exitError{code: 3}
	case !taken:
		fmt.Fprintln(out, "The running child did not take the request: its service may not be running (`tenant child status`). A child that starts within two minutes still asks.")
		return exitError{code: 3}
	}
	return accessOutcome(out, dir, child, got.DesktopAccess)
}

func awaitAnswer(ctx context.Context, out io.Writer, dir string, since time.Time, how string) (got fleet.ChildAccess, taken bool, err error) {
	var screen, input bool
	for i := range accessPolls {
		if !sleepCtx(ctx, childPoll) {
			return got, taken, ctx.Err()
		}
		now, err := fleet.ReadAccess(dir)
		if err != nil || now.Asked.Before(since) {
			if !taken && i+1 >= accessTakenPolls && exists(fleet.AccessAskPath(dir)) {
				break
			}
			continue
		}
		got, taken = now, true
		if got.Asking && how != "" {
			fmt.Fprint(out, how)
			how = ""
		}
		if got.Screen && !screen {
			screen = true
			fmt.Fprintln(out, accessScreenName+": on.")
		}
		if got.Input && !input {
			input = true
			fmt.Fprintln(out, accessInputName+": on.")
		}
		if !got.Asking {
			break
		}
	}
	return got, taken, nil
}

func accessOutcome(out io.Writer, dir string, child fleet.Child, got fleet.DesktopAccess) error {
	switch {
	case got.Problem == fleet.AccessNobody:
		fmt.Fprintln(out, "Nobody is logged in at this Mac's screen, so macOS has nobody to ask. Log in there, then run `tenant child desktop access` again.")
		return exitError{code: 3}
	case got.Problem != "":
		fmt.Fprintln(out, "macOS could not be asked: the child's log says why. `tenant child desktop access` tries again.")
		return exitError{code: 3}
	case got.Screen && got.Input:
		said := "Both are on: macOS lets Tenant see this Mac's screen, and click and type on it."
		if !child.Desktop {
			said += " Computer use itself is still off here: `tenant child desktop enable` turns it on, and so can its master."
		}
		fmt.Fprintln(out, said)
		if child.Ceiling == fleet.CeilingFull {
			fmt.Fprintln(out, "macOS gave this to the Tenant program, not to its screen tools alone: with this machine's ceiling at full, a command its master runs here can use it whatever the computer-use switch says. A no-exec or read-only ceiling stops that.")
		}
		return nil
	}
	var off []string
	if !got.Screen {
		off = append(off, accessScreenName)
	}
	if !got.Input {
		off = append(off, accessInputName)
	}
	fmt.Fprintf(out, "Still off: %s. macOS is no longer being asked; `tenant child desktop access` asks again.\n"+
		"If Tenant already shows as on in that list (after an update it does, and macOS no longer honours it), select it, press -, and add it again with +.\n",
		strings.Join(off, " and "))
	if hint := childRestartHint(dir); hint != "" {
		fmt.Fprintf(out, "If it is on and this still says off, restart the child and ask again: %s\n", hint)
	}
	return exitError{code: 3}
}

func childRestartHint(dir string) string {
	system := isSystemChild(dir)
	spec, err := childSpecFor("darwin", "", dir, system)
	if err != nil {
		return ""
	}
	if system {
		return "sudo launchctl kickstart -k system/" + spec.Label
	}
	return "launchctl kickstart -k gui/$(id -u)/" + spec.Label
}

func accessLine(dir string) string {
	const line = "macOS access: "
	got, err := fleet.ReadAccess(dir)
	if err != nil {
		if _, ok := childScreen().(desktop.Requester); !ok {
			return ""
		}
		if errors.Is(err, fs.ErrNotExist) {
			return line + "not asked for yet. `tenant child desktop access` has macOS ask for " + accessScreenName + " and " + accessInputName + "."
		}
		return line + "not known: " + err.Error()
	}
	at := got.At.Local().Format("2006-01-02 15:04:05")
	switch got.Problem {
	case "":
	case fleet.AccessNobody:
		return line + "not known: nobody was logged in at this Mac's screen at " + at + "."
	default:
		return line + "not known: macOS could not be asked at " + at + " (the child's log says why)."
	}
	said := fmt.Sprintf("%sseeing the screen %s, clicking and typing %s, as the running child saw it at %s.", line, onOff(got.Screen), onOff(got.Input), at)
	switch {
	case got.Asking:
		said += " It is asking on this Mac's screen now."
	case !got.Screen || !got.Input:
		said += " `tenant child desktop access` has macOS ask for what is off."
	}
	return said
}
