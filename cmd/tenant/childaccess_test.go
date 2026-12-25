package main

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"tenant/internal/fleet"
	"tenant/internal/plugins/desktop"
)

type noScreen struct{}

func (noScreen) State(context.Context) (desktop.State, error) {
	return desktop.State{}, desktop.ErrUnsupported
}
func (noScreen) Capture(context.Context, desktop.Rect) ([]byte, error) {
	return nil, desktop.ErrUnsupported
}
func (noScreen) Aim(context.Context, *desktop.Point) (desktop.Target, error) {
	return desktop.Target{}, desktop.ErrUnsupported
}
func (noScreen) Send(context.Context, desktop.Target, []desktop.Step) error {
	return desktop.ErrUnsupported
}

type fakeScreen struct {
	noScreen
	grants    bool
	onState   func()
	onRequest func()
	reqErr    error

	mu     sync.Mutex
	st     desktop.State
	err    error
	states int
	asked  []string
}

func (f *fakeScreen) State(context.Context) (desktop.State, error) {
	if f.onState != nil {
		f.onState()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.states++
	return f.st, f.err
}

func (f *fakeScreen) Request(_ context.Context, what string) error {
	if f.onRequest != nil {
		f.onRequest()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, what)
	if f.grants {
		f.st.Screen = f.st.Screen || what == desktop.AccessScreen
		f.st.Input = f.st.Input || what == desktop.AccessInput
	}
	return f.reqErr
}

func (f *fakeScreen) requests() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.asked)
}

func (f *fakeScreen) stateCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.states
}

func (f *fakeScreen) install(t *testing.T) *fakeScreen {
	t.Helper()
	was := childScreen
	childScreen = func() desktop.Driver { return f }
	t.Cleanup(func() { childScreen = was })
	return f
}

type accessRig struct {
	t     *testing.T
	dir   string
	audit *fleet.AuditLog
	w     *accessWatch
}

func newAccessRig(t *testing.T, f *fakeScreen) *accessRig {
	t.Helper()
	f.install(t)
	r := &accessRig{t: t, dir: t.TempDir()}
	var err error
	if r.audit, err = fleet.OpenAudit(r.dir, nil); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.audit.Close() })
	mux := newToolMux()
	t.Cleanup(mux.Close)
	if r.w = newAccessWatch(r.dir, r.audit, mux, false); r.w == nil {
		t.Fatal("a driver that can ask has no watch")
	}
	return r
}

func (r *accessRig) mark() {
	r.t.Helper()
	if err := fleet.AskAccess(r.dir); err != nil {
		r.t.Fatal(err)
	}
}

func (r *accessRig) markAndLook() {
	r.t.Helper()
	r.mark()
	r.w.look(context.Background())
}

func (r *accessRig) file() fleet.ChildAccess {
	r.t.Helper()
	got, err := fleet.ReadAccess(r.dir)
	if err != nil {
		r.t.Fatal(err)
	}
	return got
}

func (r *accessRig) awaitFile(what string, ok func(fleet.ChildAccess) bool) fleet.ChildAccess {
	r.t.Helper()
	var got fleet.ChildAccess
	awaitAccess(r.t, what, func() bool {
		var err error
		got, err = fleet.ReadAccess(r.dir)
		return err == nil && ok(got)
	})
	return got
}

func awaitAccess(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(childWait); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("never saw %s", what)
		}
	}
}

func desktopRecords(t *testing.T, dir string) (out []string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(fleet.AuditDir(dir), "audit.jsonl"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	for _, line := range bytes.Split(bytes.TrimSpace(raw), []byte("\n")) {
		var rec fleet.AuditRecord
		if json.Unmarshal(line, &rec) == nil && rec.Event == fleet.AuditDesktop {
			out = append(out, rec.By+": "+rec.From+" > "+rec.To)
		}
	}
	return out
}

func bothOn(a fleet.ChildAccess) bool { return a.Screen && a.Input && !a.Asking }

const (
	askedByMachine = desktopByMachine + ":  > " + auditAccessAsked
	askedByMaster  = desktopByMaster + ":  > " + auditAccessAsked
)

func TestAccessWatchAsksOncePerRequest(t *testing.T) {
	f := &fakeScreen{grants: true}
	events := captureChannelEvents(t)
	r := newAccessRig(t, f)
	r.w.look(context.Background())
	if f.stateCalls() != 0 || len(desktopRecords(t, r.dir)) != 0 {
		t.Fatal("a look with no request did something")
	}
	r.markAndLook()
	got := r.awaitFile("both permissions on", bothOn)
	if got.Asked.IsZero() || got.Problem != "" {
		t.Errorf("the state file: %+v", got)
	}
	want := []string{askedByMachine,
		"macOS: access: screen off, input off > access: screen on, input off",
		"macOS: access: screen on, input off > access: screen on, input on"}
	awaitAccess(t, "the three records", func() bool { return slices.Equal(desktopRecords(t, r.dir), want) })
	r.w.look(context.Background())
	if asked := f.requests(); !slices.Equal(asked, []string{"screen", "input"}) {
		t.Errorf("macOS was asked for %v, want each once", asked)
	}
	asked := events.matching(desktop.AccessAsked, "")
	if len(asked) != 2 || eventField(asked[0], "what").Value != "screen" || eventField(asked[0], "by").Value != desktopByMachine {
		t.Errorf("%d events for the two requests", len(asked))
	}
	awaitAccess(t, "an event for each of the two changes", func() bool { return len(events.matching(desktop.AccessChanged, "")) == 2 })
}

func TestARepeatedRequestOpensTheListAgain(t *testing.T) {
	f := &fakeScreen{}
	r := newAccessRig(t, f)
	r.markAndLook()
	awaitAccess(t, "the first request", func() bool { return len(f.requests()) == 1 })
	first := r.awaitFile("a state that says asking", func(a fleet.ChildAccess) bool { return a.Asking })

	r.markAndLook()
	awaitAccess(t, "the second request", func() bool { return len(f.requests()) == 2 })
	second := r.file()
	if !second.Asking || !second.Asked.After(first.Asked) {
		t.Errorf("after the repeat the file says %+v, before it %+v", second, first)
	}

	got := r.w.report(context.Background(), true, true)
	if got == nil || !got.Asking {
		t.Errorf("the master asking during the wait was answered %+v", got)
	}
	r.w.look(context.Background())
	passes := f.stateCalls()
	awaitAccess(t, "three more passes", func() bool { return f.stateCalls() >= passes+3 })
	if asked := f.requests(); !slices.Equal(asked, []string{"screen", "screen"}) {
		t.Errorf("macOS was asked for %v, want the screen twice", asked)
	}
	if recs := desktopRecords(t, r.dir); !slices.Equal(recs, []string{askedByMachine, askedByMachine}) {
		t.Errorf("the audit log holds %q", recs)
	}
}

func TestTheMasterIsToldItIsAskingWhileTheRequestIsRecorded(t *testing.T) {
	r := newAccessRig(t, &fakeScreen{})
	var during []*fleet.DesktopAccess
	if err := r.audit.Close(); err != nil {
		t.Fatal(err)
	}
	audit, err := fleet.OpenAudit(r.dir, func(string) {
		during = append(during, r.w.report(context.Background(), true, false))
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = audit.Close() })
	r.w.audit = audit
	if got := r.w.report(context.Background(), true, true); got == nil || !got.Asking {
		t.Fatalf("the master's ask was answered %+v", got)
	}
	r.w.look(context.Background())
	if len(during) != 1 || during[0] == nil || !during[0].Asking {
		t.Errorf("while the request was being recorded the master was answered %+v", during)
	}
	r.w.mu.Lock()
	defer r.w.mu.Unlock()
	if r.w.wanted || r.w.cancel == nil {
		t.Errorf("after the look: still wanted %v, running %v", r.w.wanted, r.w.cancel != nil)
	}
}

func TestARequestThatDidNotGoThroughIsLoggedAndWaitedOn(t *testing.T) {
	events := captureChannelEvents(t)
	f := &fakeScreen{reqErr: errors.New("System Settings did not open")}
	r := newAccessRig(t, f)
	r.markAndLook()
	got := r.awaitFile("a state that says asking", func(a fleet.ChildAccess) bool { return a.Asking })
	passes := f.stateCalls()
	awaitAccess(t, "two more passes", func() bool { return f.stateCalls() >= passes+2 })
	if got = r.file(); !got.Asking || got.Problem != "" {
		t.Errorf("after a failed request the file says %+v", got)
	}
	logged := events.matching(desktop.AccessNotAsked, "")
	if len(logged) != 1 || !strings.Contains(fmt.Sprint(eventField(logged[0], "why").Value), "System Settings did not open") {
		t.Errorf("%d events for the failed request: %+v", len(logged), logged)
	}
	if n := len(events.matching(desktop.AccessAsked, "")); n != 0 {
		t.Errorf("a failed request was logged as asked %d times", n)
	}
}

func TestAHelpersOwnTimeoutIsAFailure(t *testing.T) {
	r := newAccessRig(t, &fakeScreen{err: fmt.Errorf("osascript: %w", context.DeadlineExceeded)})
	r.markAndLook()
	got := r.awaitFile("the failure", func(a fleet.ChildAccess) bool { return a.Problem != "" })
	if got.Problem != fleet.AccessFailed || got.Asking {
		t.Errorf("after a helper timed out the file says %+v", got)
	}
}

func TestACheckTheMasterHungUpOnIsNotRecorded(t *testing.T) {
	events := captureChannelEvents(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f := &fakeScreen{onState: cancel, err: context.Canceled}
	r := newAccessRig(t, f)
	got := r.w.report(ctx, true, true)
	if f.stateCalls() != 1 || got == nil || got.Problem != "" || got.Asking {
		t.Errorf("a check cut short, after %d checks, was answered %+v", f.stateCalls(), got)
	}
	if exists(fleet.AccessPath(r.dir)) || len(events.matching(desktop.AccessNotAsked, "")) != 0 {
		t.Error("a check cut short was recorded")
	}
}

func TestAccessWatchStopsWaiting(t *testing.T) {
	f := &fakeScreen{}
	r := newAccessRig(t, f)
	r.markAndLook()
	r.awaitFile("a state that says asking", func(a fleet.ChildAccess) bool { return a.Asking })
	r.w.mu.Lock()
	r.w.until = time.Now()
	r.w.mu.Unlock()
	got := r.awaitFile("the wait over", func(a fleet.ChildAccess) bool { return !a.Asking })
	if got.Problem != "" || got.Screen || got.Input {
		t.Errorf("after the wait the file says %+v", got)
	}
	r.markAndLook()
	awaitAccess(t, "a new request after the wait", func() bool { return len(f.requests()) == 2 })
}

func TestAnOldAccessRequestIsDropped(t *testing.T) {
	f := &fakeScreen{}
	r := newAccessRig(t, f)
	r.mark()
	old := time.Now().Add(-accessKept() - time.Second)
	if err := os.Chtimes(fleet.AccessAskPath(r.dir), old, old); err != nil {
		t.Fatal(err)
	}
	r.w.look(context.Background())
	if exists(fleet.AccessAskPath(r.dir)) {
		t.Error("the old request was left")
	}
	r.w.mu.Lock()
	running := r.w.cancel != nil
	r.w.mu.Unlock()
	if running || len(f.requests()) != 0 || len(desktopRecords(t, r.dir)) != 0 {
		t.Errorf("an old request was taken up: running %v, asked %v", running, f.requests())
	}
}

func TestNothingIsAskedWithoutItsAuditRecord(t *testing.T) {
	f := &fakeScreen{}
	r := newAccessRig(t, f)
	if err := r.audit.Close(); err != nil {
		t.Fatal(err)
	}
	before := time.Now()
	r.markAndLook()
	got := r.file()
	if got.Problem != fleet.AccessFailed || got.Asked.Before(before) || got.Asking {
		t.Errorf("the state file: %+v", got)
	}
	r.w.mu.Lock()
	running := r.w.cancel != nil
	r.w.mu.Unlock()
	if running || len(f.requests()) != 0 {
		t.Errorf("macOS was asked with no audit record: running %v, asked %v", running, f.requests())
	}
}

func TestAStoppedAccessWatchWritesNothing(t *testing.T) {
	f := &fakeScreen{}
	r := newAccessRig(t, f)
	r.markAndLook()
	r.awaitFile("a state that says asking", func(a fleet.ChildAccess) bool { return a.Asking })
	r.w.stop()
	asked, records := len(f.requests()), len(desktopRecords(t, r.dir))
	if err := os.Remove(fleet.AccessPath(r.dir)); err != nil {
		t.Fatal(err)
	}
	r.markAndLook()
	time.Sleep(accessFresh() + 10*time.Millisecond)
	r.w.report(context.Background(), true, true)
	r.w.look(context.Background())
	time.Sleep(4 * accessEvery())
	if exists(fleet.AccessPath(r.dir)) {
		t.Error("a stopped watch wrote its state file")
	}
	if n := len(f.requests()); n != asked {
		t.Errorf("a stopped watch asked macOS %d more times", n-asked)
	}
	if n := len(desktopRecords(t, r.dir)); n != records {
		t.Errorf("a stopped watch wrote %d audit records", n-records)
	}
}

func TestAWatchStoppedDuringItsCheckWritesNothing(t *testing.T) {
	f := &fakeScreen{}
	r := newAccessRig(t, f)
	f.onState = r.w.stop
	r.markAndLook()
	if f.stateCalls() != 1 {
		t.Fatalf("%d checks, want 1", f.stateCalls())
	}
	if records := desktopRecords(t, r.dir); len(records) != 0 || len(f.requests()) != 0 || exists(fleet.AccessPath(r.dir)) {
		t.Errorf("a watch stopped during its check left records %q, requests %v, a state file %v", records, f.requests(), exists(fleet.AccessPath(r.dir)))
	}
}

func TestAStartedWatchClearsAStaleAsking(t *testing.T) {
	(&fakeScreen{}).install(t)
	dir := t.TempDir()
	asked := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	if err := fleet.WriteAccess(dir, fleet.ChildAccess{DesktopAccess: fleet.DesktopAccess{Screen: true, Asking: true}, At: asked, Asked: asked}); err != nil {
		t.Fatal(err)
	}
	mux := newToolMux()
	t.Cleanup(mux.Close)
	newAccessWatch(dir, nil, mux, false)
	got, err := fleet.ReadAccess(dir)
	if err != nil || got.Asking || !got.Screen || got.Input || !got.Asked.Equal(asked) {
		t.Errorf("after a start the file says %+v, %v", got, err)
	}
}

func TestAccessWatchSaysNobodyIsLoggedIn(t *testing.T) {
	f := &fakeScreen{err: desktop.ErrNobody}
	r := newAccessRig(t, f)
	got := r.w.report(context.Background(), true, true)
	if got == nil || got.Problem != fleet.AccessNobody || got.Asking {
		t.Errorf("the master was answered %+v", got)
	}
	r.w.look(context.Background())
	if recs := desktopRecords(t, r.dir); len(recs) != 0 || len(f.requests()) != 0 {
		t.Errorf("a master's ask with nobody there left records %q and requests %v", recs, f.requests())
	}
	before := time.Now()
	r.markAndLook()
	r.awaitFile("the answer to the request", func(a fleet.ChildAccess) bool {
		return a.Problem == fleet.AccessNobody && !a.Asked.Before(before) && !a.Asking
	})
	if asked := f.requests(); len(asked) != 0 {
		t.Errorf("macOS was asked for %v with nobody logged in", asked)
	}
	if recs := desktopRecords(t, r.dir); !slices.Equal(recs, []string{askedByMachine}) {
		t.Errorf("the audit log holds %q", recs)
	}
}

func TestAFailedCheckIsLoggedOnce(t *testing.T) {
	events := captureChannelEvents(t)
	f := &fakeScreen{err: errors.New("the helper broke")}
	r := newAccessRig(t, f)
	for range 2 {
		if got := r.w.report(context.Background(), true, false); got == nil || got.Problem != fleet.AccessFailed {
			t.Errorf("a failed check was answered %+v", got)
		}
		time.Sleep(accessFresh() + 10*time.Millisecond)
	}
	if n := f.stateCalls(); n != 2 {
		t.Fatalf("%d checks, want 2", n)
	}
	logged := events.matching(desktop.AccessNotAsked, "")
	if len(logged) != 1 || !strings.Contains(fmt.Sprint(eventField(logged[0], "why").Value), "the helper broke") {
		t.Errorf("%d events for one reason: %+v", len(logged), logged)
	}
}

func TestASwitchedOffMacStartsNoHelper(t *testing.T) {
	f := &fakeScreen{grants: true}
	r := newAccessRig(t, f)
	if got := r.w.report(context.Background(), false, false); got != nil || f.stateCalls() != 0 {
		t.Fatalf("switched off and never seen: %+v after %d checks", got, f.stateCalls())
	}
	r.markAndLook()
	r.awaitFile("both permissions on", bothOn)
	time.Sleep(accessFresh() + 10*time.Millisecond)
	before := f.stateCalls()
	got := r.w.report(context.Background(), false, false)
	if got == nil || !got.Screen || !got.Input || got.Asking {
		t.Errorf("switched off after the request: %+v", got)
	}
	if n := f.stateCalls(); n != before {
		t.Errorf("a machine with computer use off made %d checks for its master", n-before)
	}
}

func turnComputerUseOn(t *testing.T, dir string) {
	t.Helper()
	if err := fleet.UpdateChild(fleet.ChildPath(dir), func(c *fleet.Child) error { c.Desktop = true; return nil }); err != nil {
		t.Fatal(err)
	}
}

func TestTheMasterHasAMacShowItsRequest(t *testing.T) {
	m := newFleetMaster(t)
	dir, digits, _ := enrollChild(t, m, "box", childInstallOpts{})
	mach := m.confirm("box", digits)
	f := (&fakeScreen{grants: true}).install(t)
	startChild(t, dir)
	m.awaitOnline(mach.ID, true)
	ctx := context.Background()

	if _, err := m.mgr.DesktopAsk(ctx, mach.ID); err == nil || !strings.Contains(err.Error(), "switched off") {
		t.Errorf("asking a machine whose computer use is off: %v", err)
	}
	if f.stateCalls() != 0 || len(f.requests()) != 0 {
		t.Errorf("a machine with computer use off reached its screen: asked %v", f.requests())
	}
	turnComputerUseOn(t, dir)
	before := mustRead(t, fleet.ChildPath(dir))
	st, err := m.mgr.DesktopAsk(ctx, mach.ID)
	if err != nil || st.Access == nil || !st.Access.Asking {
		t.Fatalf("the ask was answered %+v (%+v), %v", st, st.Access, err)
	}
	awaitAccess(t, "both permissions on, told to the master", func() bool {
		st, err = m.mgr.DesktopAccess(ctx, mach.ID)
		return err == nil && st.Access != nil && st.Access.Screen && st.Access.Input && !st.Access.Asking
	})
	if asked := f.requests(); !slices.Equal(asked, []string{"screen", "input"}) {
		t.Errorf("macOS was asked for %v", asked)
	}
	if recs := desktopRecords(t, dir); !slices.Contains(recs, askedByMaster) || slices.Contains(recs, askedByMachine) {
		t.Errorf("the audit log holds %q, want the master's request", recs)
	}
	if after := mustRead(t, fleet.ChildPath(dir)); !bytes.Equal(before, after) {
		t.Errorf("the ask changed child.json:\n before %s\n after  %s", before, after)
	}
}

func accessMaster(t *testing.T, f *fakeScreen) (m *fleetMaster, dir string, mach fleet.Machine) {
	t.Helper()
	m = newFleetMaster(t)
	dir, digits, _ := enrollChild(t, m, "box", childInstallOpts{})
	mach = m.confirm("box", digits)
	f.install(t)
	startChild(t, dir)
	m.awaitOnline(mach.ID, true)
	return m, dir, mach
}

func timesRecorded(records []string, want string) (n int) {
	for _, r := range records {
		if r == want {
			n++
		}
	}
	return n
}

func TestTheMasterSwitchingAMacOnAsksForWhatIsMissing(t *testing.T) {
	if !desktop.Built {
		t.Skip("no screen tools on this system, so the switch cannot be turned on")
	}
	for _, tc := range []struct {
		name string
		st   desktop.State
		want []string
	}{
		{"nothing granted", desktop.State{}, []string{"screen", "input"}},
		{"the screen granted", desktop.State{Screen: true}, []string{"input"}},
		{"both granted", desktop.State{Screen: true, Input: true}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeScreen{grants: true, st: tc.st}
			m, dir, mach := accessMaster(t, f)
			on := true
			st, err := m.mgr.Desktop(context.Background(), mach.ID, &on)
			if err != nil || !st.On || st.Access == nil || st.Access.Asking != (tc.want != nil) || st.Access.Screen != tc.st.Screen || st.Access.Input != tc.st.Input {
				t.Fatalf("switching it on was answered %+v (%+v), %v", st, st.Access, err)
			}
			awaitAccess(t, "the record of the switch", func() bool {
				return slices.Contains(desktopRecords(t, dir), desktopByMaster+": off > on")
			})
			if tc.want != nil {
				awaitAccess(t, "every request", func() bool { return len(f.requests()) >= len(tc.want) })
			}
			time.Sleep(5 * childPoll)
			if asked := f.requests(); !slices.Equal(asked, tc.want) {
				t.Errorf("macOS was asked for %v, want %v", asked, tc.want)
			}
			records, want := desktopRecords(t, dir), 0
			if tc.want != nil {
				want = 1
			}
			if timesRecorded(records, askedByMaster) != want || slices.Contains(records, askedByMachine) {
				t.Errorf("the audit log holds %q, want %d requests of the master's", records, want)
			}
		})
	}
}

func TestFlippingTheSwitchDoesNotAskAgain(t *testing.T) {
	if !desktop.Built {
		t.Skip("no screen tools on this system, so the switch cannot be turned on")
	}
	f := &fakeScreen{}
	m, dir, mach := accessMaster(t, f)
	flip := func(on bool, record string, nth int) {
		t.Helper()
		if _, err := m.mgr.Desktop(context.Background(), mach.ID, &on); err != nil {
			t.Fatal(err)
		}
		awaitAccess(t, fmt.Sprintf("record %d of %s", nth, record), func() bool {
			return timesRecorded(desktopRecords(t, dir), desktopByMaster+": "+record) == nth
		})
	}
	flip(true, "off > on", 1)
	awaitAccess(t, "the first request", func() bool { return len(f.requests()) == 1 })
	for i := range 3 {
		flip(false, "on > off", i+1)
		flip(true, "off > on", i+2)
	}
	passes := f.stateCalls()
	awaitAccess(t, "three more passes", func() bool { return f.stateCalls() >= passes+3 })
	if asked := f.requests(); !slices.Equal(asked, []string{"screen"}) {
		t.Errorf("macOS was asked for %v, want the screen once", asked)
	}
	if records := desktopRecords(t, dir); timesRecorded(records, askedByMaster) != 1 {
		t.Errorf("the audit log holds %q, want one request", records)
	}
}

func TestAChildThatStartsSwitchedOnAsksNothing(t *testing.T) {
	f := &fakeScreen{}
	dir, _ := accessChild(t, f)
	turnComputerUseOn(t, dir)
	startChild(t, dir)
	awaitAccess(t, "the record of the start", func() bool {
		return slices.Contains(desktopRecords(t, dir), desktopByMachine+":  > on")
	})
	time.Sleep(5 * childPoll)
	if f.stateCalls() != 0 || len(f.requests()) != 0 {
		t.Errorf("a start with the switch on made %d checks and asked for %v", f.stateCalls(), f.requests())
	}
}

func TestAnOldStateIsNotGivenAsTheAnswer(t *testing.T) {
	var mu sync.Mutex
	var early []fleet.ChildAccess
	var marked time.Time
	f := &fakeScreen{}
	r := newAccessRig(t, f)
	f.onState = func() {
		got, err := fleet.ReadAccess(r.dir)
		mu.Lock()
		defer mu.Unlock()
		if err == nil && !got.Asked.Before(marked) && (got.Screen || got.Input) {
			early = append(early, got)
		}
	}
	r.w.mu.Lock()
	r.w.seen, r.w.known = fleet.ChildAccess{DesktopAccess: fleet.DesktopAccess{Screen: true, Input: true}, At: time.Now()}, true
	r.w.mu.Unlock()
	marked = time.Now()
	r.markAndLook()
	got := r.awaitFile("the answer to the request", func(a fleet.ChildAccess) bool { return a.Asking && !a.Asked.Before(marked) })
	if got.Screen || got.Input {
		t.Errorf("the first answer is the state from before: %+v", got)
	}
	awaitAccess(t, "two passes", func() bool { return f.stateCalls() >= 2 })
	mu.Lock()
	defer mu.Unlock()
	if len(early) != 0 {
		t.Errorf("before macOS was read the file answered with the old state: %+v", early)
	}
}

func TestAMachineWithNothingToAskSaysNothing(t *testing.T) {
	m, dir, mach := upChild(t, childInstallOpts{})
	turnComputerUseOn(t, dir)
	ctx := context.Background()
	if st, err := m.mgr.DesktopAccess(ctx, mach.ID); err != nil || st.Access != nil || !st.On {
		t.Errorf("a machine with nothing to ask for was read as %+v, %v", st, err)
	}
	if _, err := m.mgr.DesktopAsk(ctx, mach.ID); !errors.Is(err, fleet.ErrNoDesktopAccess) {
		t.Errorf("asking it: %v", err)
	}
	for _, p := range []string{fleet.AccessPath(dir), fleet.AccessAskPath(dir)} {
		if exists(p) {
			t.Errorf("it left %s", p)
		}
	}
}

func startWaitingChild(t *testing.T, dir string) {
	t.Helper()
	startChild(t, dir)
	awaitStatus(t, dir, "waiting for confirmation", 3)
}

func accessChild(t *testing.T, f *fakeScreen) (dir string, child fleet.Child) {
	t.Helper()
	m := newFleetMaster(t)
	dir, _, _ = enrollChild(t, m, "box", childInstallOpts{})
	child, err := fleet.LoadChild(fleet.ChildPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	f.install(t)
	return dir, child
}

func saysAll(t *testing.T, got string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(got, w) {
			t.Errorf("missing %q in:\n%s", w, got)
		}
	}
}

func TestAccessDoesNotTouchTheSwitch(t *testing.T) {
	f := &fakeScreen{grants: true}
	dir, _ := accessChild(t, f)
	turnComputerUseOn(t, dir)
	before := mustRead(t, fleet.ChildPath(dir))
	var out bytes.Buffer
	if err := childDesktop(context.Background(), &out, dir, "access"); exitCode(err) != 3 {
		t.Errorf("access with no child running: %v", err)
	}
	saysAll(t, out.String(), "did not take the request")
	if after := mustRead(t, fleet.ChildPath(dir)); !bytes.Equal(before, after) {
		t.Errorf("access changed child.json:\n before %s\n after  %s", before, after)
	}
}

func TestAChildAsksMacOSWhenToldOnTheMachine(t *testing.T) {
	f := &fakeScreen{grants: true, onRequest: func() { time.Sleep(10 * childPoll) }}
	dir, child := accessChild(t, f)
	startWaitingChild(t, dir)
	exe, err := resolveExe(exePath())
	if err != nil {
		t.Fatal(err)
	}
	const ceiling = "macOS gave this to the Tenant program"
	var out bytes.Buffer
	if err := childAccess(context.Background(), &out, dir, child, true); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	got := out.String()
	saysAll(t, got,
		"Checking what macOS allows Tenant on this Mac.\n",
		"only on the word of a person at this Mac",
		"The running child has macOS ask for what is off",
		"Command-Shift-G, and enter "+exe+".\n",
		"Waiting for both.",
		"\nScreen & System Audio Recording: on.\n",
		"\nAccessibility: on.\n",
		"Both are on: macOS lets Tenant see this Mac's screen, and click and type on it. Computer use itself is still off here",
		"\n"+ceiling)
	if asked := f.requests(); !slices.Equal(asked, []string{"screen", "input"}) {
		t.Errorf("macOS was asked for %v", asked)
	}
	if exists(fleet.AccessAskPath(dir)) {
		t.Error("the request was left behind")
	}

	child.Ceiling, child.Desktop = fleet.CeilingNoExec, true
	out.Reset()
	if err := childAccess(context.Background(), &out, dir, child, true); err != nil {
		t.Fatalf("asked again: %v\n%s", err, out.String())
	}
	saysAll(t, out.String(), "Both are on")
	for _, not := range []string{ceiling, "still off here", "only on the word of a person"} {
		if strings.Contains(out.String(), not) {
			t.Errorf("a no-exec machine with computer use and both permissions on was told %q:\n%s", not, out.String())
		}
	}
	if asked := f.requests(); len(asked) != 2 {
		t.Errorf("with both on macOS was asked again: %v", asked)
	}
}

func TestWithBothOnNothingIsAsked(t *testing.T) {
	f := &fakeScreen{st: desktop.State{Screen: true, Input: true}}
	dir, child := accessChild(t, f)
	startWaitingChild(t, dir)
	var out bytes.Buffer
	if err := childAccess(context.Background(), &out, dir, child, true); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	saysAll(t, out.String(), "Checking what macOS allows Tenant on this Mac.\n", "Both are on")
	for _, not := range []string{"only on the word of a person", "Waiting for both"} {
		if strings.Contains(out.String(), not) {
			t.Errorf("with both on it said %q:\n%s", not, out.String())
		}
	}
	time.Sleep(5 * childPoll)
	if asked := f.requests(); len(asked) != 0 {
		t.Errorf("macOS was asked for %v", asked)
	}
	if records := desktopRecords(t, dir); slices.Contains(records, askedByMachine) {
		t.Errorf("the audit log says macOS was asked: %q", records)
	}
}

func TestEnableOnAMacAsksForWhatIsMissing(t *testing.T) {
	if !desktop.Built {
		t.Skip("no screen tools on this system, so the switch cannot be turned on")
	}
	f := &fakeScreen{grants: true}
	dir, _ := accessChild(t, f)
	turn := func(word string, asks bool) {
		t.Helper()
		var out bytes.Buffer
		if err := childDesktop(context.Background(), &out, dir, word); err != nil {
			t.Fatal(err)
		}
		if said := strings.Contains(out.String(), "The running child has macOS ask for what is off"); said != asks {
			t.Errorf("%s gave the instructions: %v, want %v:\n%s", word, said, asks, out.String())
		}
		if left := exists(fleet.AccessAskPath(dir)); left != asks {
			t.Errorf("%s left a request: %v, want %v", word, left, asks)
		}
	}
	turn("enable", true)
	if err := os.Remove(fleet.AccessAskPath(dir)); err != nil {
		t.Fatal(err)
	}
	turn("enable", false)
	turn("disable", false)

	startWaitingChild(t, dir)
	if err := childDesktop(context.Background(), io.Discard, dir, "enable"); err != nil {
		t.Fatal(err)
	}
	awaitAccess(t, "both requests, made on the machine", func() bool {
		return slices.Equal(f.requests(), []string{"screen", "input"}) && slices.Contains(desktopRecords(t, dir), askedByMachine)
	})
}

func TestATrialRunLeavesTheAccessRequest(t *testing.T) {
	f := (&fakeScreen{grants: true}).install(t)
	m := newFleetMaster(t)
	dir, digits, _ := enrollChild(t, m, "box", childInstallOpts{})
	mach := m.confirm("box", digits)
	if err := fleet.AskAccess(dir); err != nil {
		t.Fatal(err)
	}

	ctx, end := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := childServe(ctx, dir, quietLog, func() *fleet.UpdateReport { return nil }, nil)
		done <- err
	}()
	t.Cleanup(end)
	m.awaitOnline(mach.ID, true)
	end()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(childWait):
		t.Fatal("the trial did not stop")
	}
	if !exists(fleet.AccessAskPath(dir)) || len(f.requests()) != 0 {
		t.Errorf("the trial took the request; macOS was asked for %v", f.requests())
	}
	m.awaitOnline(mach.ID, false)

	startChild(t, dir)
	awaitAccess(t, "the request taken after the trial", func() bool {
		return !exists(fleet.AccessAskPath(dir)) && slices.Equal(f.requests(), []string{"screen", "input"})
	})
}

func TestNobodyLoggedInIsSaidAndNothingIsAsked(t *testing.T) {
	f := &fakeScreen{err: desktop.ErrNobody}
	dir, child := accessChild(t, f)
	startWaitingChild(t, dir)
	var out bytes.Buffer
	if err := childAccess(context.Background(), &out, dir, child, true); exitCode(err) != 3 {
		t.Errorf("nobody logged in: %v, want exit 3", err)
	}
	saysAll(t, out.String(), "Nobody is logged in at this Mac's screen, so macOS has nobody to ask.")
	if asked := f.requests(); len(asked) != 0 {
		t.Errorf("macOS was asked for %v", asked)
	}
}

func TestARequestThatFailedSaysSo(t *testing.T) {
	dir, child := accessChild(t, &fakeScreen{err: errors.New("the helper broke")})
	startWaitingChild(t, dir)
	var out bytes.Buffer
	if err := childAccess(context.Background(), &out, dir, child, true); exitCode(err) != 3 {
		t.Errorf("a failed request: %v, want exit 3", err)
	}
	saysAll(t, out.String(), "macOS could not be asked: the child's log says why.")
}

func TestStillOffSaysHowToGoOn(t *testing.T) {
	dir, child := accessChild(t, &fakeScreen{})
	startWaitingChild(t, dir)
	var out bytes.Buffer
	if err := childAccess(context.Background(), &out, dir, child, true); exitCode(err) != 3 {
		t.Errorf("a wait that ended with both off: %v, want exit 3", err)
	}
	saysAll(t, out.String(),
		"Still off: Screen & System Audio Recording and Accessibility. macOS is no longer being asked",
		"select it, press -, and add it again with +.",
		"restart the child and ask again: launchctl kickstart -k gui/$(id -u)/com.tenant.child\n")
	if strings.Contains(out.String(), ": on.") {
		t.Errorf("it says something is on:\n%s", out.String())
	}
	if got := childRestartHint(childSystemDir()); got != "sudo launchctl kickstart -k system/com.tenant.child" {
		t.Errorf("the machine's own child is restarted with %q", got)
	}
}

func TestARequestNobodyTakesSaysSo(t *testing.T) {
	f := &fakeScreen{grants: true}
	dir, child := accessChild(t, f)
	old := time.Now().Add(-time.Hour)
	if err := fleet.WriteAccess(dir, fleet.ChildAccess{DesktopAccess: fleet.DesktopAccess{Screen: true, Input: true}, At: old, Asked: old}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := childAccess(context.Background(), &out, dir, child, true); exitCode(err) != 3 {
		t.Errorf("no child running: %v, want exit 3", err)
	}
	saysAll(t, out.String(), "The running child did not take the request")
	if strings.Contains(out.String(), ": on.") {
		t.Errorf("an old answer was read as this request's:\n%s", out.String())
	}
}

func TestASlowRequestIsNotReadAsNobodyThere(t *testing.T) {
	var once sync.Once
	f := &fakeScreen{grants: true, onRequest: func() {
		once.Do(func() { time.Sleep(2 * accessTakenPolls * childPoll) })
	}}
	dir, child := accessChild(t, f)
	startWaitingChild(t, dir)
	var out bytes.Buffer
	if err := childAccess(context.Background(), &out, dir, child, true); err != nil {
		t.Errorf("a request that took its time: %v", err)
	}
	saysAll(t, out.String(), "Both are on")
}

func TestARequestTakenAndNeverAnsweredSaysSo(t *testing.T) {
	dir, child := accessChild(t, &fakeScreen{})
	go func() {
		for end := time.Now().Add(childWait); time.Now().Before(end); time.Sleep(time.Millisecond) {
			if _, ok := fleet.TakeAccessAsk(dir); ok {
				return
			}
		}
	}()
	var out bytes.Buffer
	if err := childAccess(context.Background(), &out, dir, child, true); exitCode(err) != 3 {
		t.Errorf("a child that took the request and stopped: %v, want exit 3", err)
	}
	saysAll(t, out.String(), "took the request and has not said what came of it")
	if strings.Contains(out.String(), "did not take the request") {
		t.Errorf("a taken request was called not taken:\n%s", out.String())
	}
}

func TestStoppingTheWaitLeavesTheRequests(t *testing.T) {
	dir, child := accessChild(t, &fakeScreen{})
	startWaitingChild(t, dir)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		defer cancel()
		for ctx.Err() == nil {
			if got, err := fleet.ReadAccess(dir); err == nil && got.Asking {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
	var out bytes.Buffer
	if err := childAccess(ctx, &out, dir, child, true); err != nil {
		t.Errorf("a stopped wait: %v", err)
	}
	saysAll(t, out.String(), "Stopped waiting. The requests stay on this Mac's screen")
	if got, err := fleet.ReadAccess(dir); err != nil || !got.Asking {
		t.Errorf("after the command stopped waiting the child says %+v, %v", got, err)
	}
}

func TestInstallAsksMacOSAndDoesNotWaitOffATerminal(t *testing.T) {
	f := (&fakeScreen{grants: true}).install(t)
	dir, _, said := enrollChild(t, newFleetMaster(t), "box", childInstallOpts{})
	saysAll(t, said,
		"updates:  ",
		"`tenant child status` shows where this machine stands.\n\nmacOS lets a program see the screen",
		"The running child has macOS ask for what is off",
		"If Tenant is not in the list",
		"Not waiting for the answer, since this is not a terminal")
	if !exists(fleet.AccessAskPath(dir)) {
		t.Error("the install left no request for the child")
	}
	if len(f.requests()) != 0 {
		t.Error("the install asked macOS itself")
	}
	if c, err := fleet.LoadChild(fleet.ChildPath(dir)); err != nil || c.Desktop {
		t.Errorf("after an install computer use is on: %+v, %v", c, err)
	}
}

func TestInstallSaysNothingOfMacOSWhereThereIsNothingToAsk(t *testing.T) {
	dir, _, said := enrollChild(t, newFleetMaster(t), "box", childInstallOpts{})
	if strings.Contains(said, "macOS") || !strings.HasSuffix(said, "shows where this machine stands.\n") {
		t.Errorf("the install said:\n%s", said)
	}
	if exists(fleet.AccessAskPath(dir)) {
		t.Error("the install left a request nothing can take")
	}
}

func TestChildStatusSaysWhatMacOSAllows(t *testing.T) {
	at := time.Date(2026, 11, 18, 12, 0, 0, 0, time.Local)
	dir, _ := accessChild(t, &fakeScreen{})
	check := func(want string) {
		t.Helper()
		var out bytes.Buffer
		if err := childDesktop(context.Background(), &out, dir, ""); err != nil {
			t.Fatal(err)
		}
		st, _ := status(dir)
		for _, got := range []string{out.String(), st} {
			if want == "" && strings.Contains(got, "macOS access") || want != "" && !strings.Contains(got, "\n"+want+"\n") {
				t.Errorf("want the line %q in:\n%s", want, got)
			}
		}
	}
	check("macOS access: not asked for yet. `tenant child desktop access` has macOS ask for Screen & System Audio Recording and Accessibility.")
	for _, tc := range []struct {
		a    fleet.DesktopAccess
		want string
	}{
		{fleet.DesktopAccess{Screen: true, Input: true}, "macOS access: seeing the screen on, clicking and typing on, as the running child saw it at 2026-11-18 12:00:00."},
		{fleet.DesktopAccess{Screen: true}, "macOS access: seeing the screen on, clicking and typing off, as the running child saw it at 2026-11-18 12:00:00. `tenant child desktop access` has macOS ask for what is off."},
		{fleet.DesktopAccess{Input: true, Asking: true}, "macOS access: seeing the screen off, clicking and typing on, as the running child saw it at 2026-11-18 12:00:00. It is asking on this Mac's screen now."},
		{fleet.DesktopAccess{Problem: fleet.AccessNobody}, "macOS access: not known: nobody was logged in at this Mac's screen at 2026-11-18 12:00:00."},
		{fleet.DesktopAccess{Problem: fleet.AccessFailed}, "macOS access: not known: macOS could not be asked at 2026-11-18 12:00:00 (the child's log says why)."},
	} {
		if err := fleet.WriteAccess(dir, fleet.ChildAccess{DesktopAccess: tc.a, At: at}); err != nil {
			t.Fatal(err)
		}
		check(tc.want)
	}
	if err := os.WriteFile(fleet.AccessPath(dir), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := accessLine(dir); !strings.HasPrefix(got, "macOS access: not known: ") {
		t.Errorf("a file that does not parse: %q", got)
	}
	if err := os.Remove(fleet.AccessPath(dir)); err != nil {
		t.Fatal(err)
	}
	childScreen = func() desktop.Driver { return noScreen{} }
	check("")
}

func TestNothingToAskForOffAMac(t *testing.T) {
	dir, _, _ := enrollChild(t, newFleetMaster(t), "box", childInstallOpts{})
	var out bytes.Buffer
	err := childDesktop(context.Background(), &out, dir, "access")
	if desktop.Built {
		if err != nil {
			t.Errorf("access where there is nothing to ask: %v", err)
		}
		saysAll(t, out.String(), "Nothing to ask for")
	} else if exitCode(err) != 2 || !strings.Contains(err.Error(), "not built") {
		t.Errorf("access where nothing is built: %v, want a usage error", err)
	}
	if exists(fleet.AccessAskPath(dir)) {
		t.Error("a request was left where nothing can take it")
	}
}

func TestTheMacProfileTemplateIsWellFormed(t *testing.T) {
	b, err := os.ReadFile("../../scripts/macos/tenant-computer-use.mobileconfig")
	if err != nil {
		t.Fatal(err)
	}
	for dec := xml.NewDecoder(bytes.NewReader(b)); ; {
		_, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("the template does not parse: %v", err)
		}
	}
	said := string(b)
	saysAll(t, said, "<string>com.apple.TCC.configuration-profile-policy</string>", "<key>Accessibility</key>",
		"<string>REPLACE-WITH-A-UUID-1</string>", "<string>REPLACE-WITH-A-UUID-2</string>")
	if n := strings.Count(said, "<string>REPLACE-WITH-CODE-REQUIREMENT</string>"); n != 2 {
		t.Errorf("%d code requirements to fill in, want one for each service", n)
	}
	input, screen, ok := strings.Cut(said, "<key>ScreenCapture</key>")
	if !ok {
		t.Fatal("the template does not name ScreenCapture")
	}
	const allow = "<string>Allow</string>"
	if !strings.Contains(input, allow) {
		t.Error("Accessibility is not allowed")
	}
	if strings.Contains(screen, allow) || !strings.Contains(screen, "<string>AllowStandardUserToSetSystemService</string>") {
		t.Error("macOS refuses a profile that allows ScreenCapture: a standard user may only be let switch it on")
	}
}
