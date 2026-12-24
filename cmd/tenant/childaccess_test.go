package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	grants bool

	mu     sync.Mutex
	st     desktop.State
	err    error
	states int
	asked  []string
}

func (f *fakeScreen) State(context.Context) (desktop.State, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.states++
	return f.st, f.err
}

func (f *fakeScreen) Request(_ context.Context, what string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, what)
	if f.grants {
		f.st.Screen = f.st.Screen || what == desktop.AccessScreen
		f.st.Input = f.st.Input || what == desktop.AccessInput
	}
	return nil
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
	if r.w = newAccessWatch(r.dir, r.audit, mux); r.w == nil {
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
	if running || f.stateCalls() != 0 || len(f.requests()) != 0 {
		t.Errorf("macOS was reached with no audit record: running %v, asked %v", running, f.requests())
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

func TestAStartedWatchClearsAStaleAsking(t *testing.T) {
	(&fakeScreen{}).install(t)
	dir := t.TempDir()
	asked := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	if err := fleet.WriteAccess(dir, fleet.ChildAccess{DesktopAccess: fleet.DesktopAccess{Screen: true, Asking: true}, At: asked, Asked: asked}); err != nil {
		t.Fatal(err)
	}
	mux := newToolMux()
	t.Cleanup(mux.Close)
	newAccessWatch(dir, nil, mux)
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
