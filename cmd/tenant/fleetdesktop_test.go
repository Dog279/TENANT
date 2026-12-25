package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"tenant/internal/dashboard"
	"tenant/internal/fleet"
	"tenant/internal/logs/event"
	"tenant/internal/plugins/desktop"
)

func TestAskingAMacIsLoggedOnTheMaster(t *testing.T) {
	m := newFleetMaster(t)
	dir, digits, _ := enrollChild(t, m, "box", childInstallOpts{})
	mach := m.confirm("box", digits)
	f := (&fakeScreen{grants: true}).install(t)
	startChild(t, dir)
	m.awaitOnline(mach.ID, true)
	turnComputerUseOn(t, dir)

	prev := theFleet.Swap(nil)
	t.Cleanup(func() { theFleet.Store(prev) })
	events := captureChannelEvents(t)
	asked := func() []*event.Event {
		return events.matching(fleet.DesktopAsked, "")
	}
	if _, err := fleetDesktopAccess(mach, true, "the dashboard"); err == nil || !strings.Contains(err.Error(), "no process holds the fleet") {
		t.Errorf("asking with no fleet held: %v", err)
	}
	if n := len(f.requests()) + len(asked()); n != 0 {
		t.Errorf("asking with no fleet held left %d requests and events", n)
	}
	theFleet.Store(&fleetHub{mgr: m.mgr})

	st, err := fleetDesktopAccess(mach, false, "")
	if err != nil || st.Access == nil || st.Access.Asking || len(asked()) != 0 {
		t.Fatalf("a read was answered %+v (%+v), %v, with %d events", st, st.Access, err, len(asked()))
	}
	st, err = fleetDesktopAccess(mach, true, "the dashboard")
	if err != nil || st.Access == nil || !st.Access.Asking {
		t.Fatalf("the ask was answered %+v (%+v), %v", st, st.Access, err)
	}
	got := asked()
	if len(got) != 1 {
		t.Fatalf("one ask left %d events", len(got))
	}
	for key, want := range map[string]string{"name": mach.Name, "machine": mach.ID, "by": "from the dashboard"} {
		if v := eventField(got[0], key).Value; v != want {
			t.Errorf("the event's %s is %q, want %q", key, v, want)
		}
	}
	awaitAccess(t, "both permissions on, told to the master", func() bool {
		st, err = fleetDesktopAccess(mach, false, "")
		return err == nil && st.Access != nil && st.Access.Screen && st.Access.Input && !st.Access.Asking
	})
	st, err = fleetDesktopAccess(mach, true, "the dashboard")
	if err != nil || st.Access == nil || st.Access.Asking || len(asked()) != 1 {
		t.Errorf("asking a Mac that allows both was answered %+v (%+v), %v, with %d events", st, st.Access, err, len(asked()))
	}
}

func TestSwitchingAMacOnIsLoggedAsAsked(t *testing.T) {
	if !desktop.Built {
		t.Skip("no screen tools on this system, so the switch cannot be turned on")
	}
	for name, tc := range map[string]struct {
		st   desktop.State
		asks int
	}{
		"nothing granted": {asks: 1},
		"both granted":    {st: desktop.State{Screen: true, Input: true}},
	} {
		t.Run(name, func(t *testing.T) {
			m, _, mach := accessMaster(t, &fakeScreen{st: tc.st})
			prev := theFleet.Swap(&fleetHub{mgr: m.mgr})
			t.Cleanup(func() { theFleet.Store(prev) })
			events := captureChannelEvents(t)
			said, err := fleetTUIControl{ops: fleetOps{store: m.store}}.Desktop(mach.Name, "enable")
			if err != nil || !strings.Contains(said, ": ON.") || strings.Contains(said, "That Mac is asking on its screen now") != (tc.asks != 0) {
				t.Fatalf("switching it on said %q, %v", said, err)
			}
			if n := len(events.matching(fleet.DesktopSwitched, "")); n != 1 {
				t.Errorf("%d events for the switch, want 1", n)
			}
			asked := events.matching(fleet.DesktopAsked, "")
			if len(asked) != tc.asks {
				t.Fatalf("%d events for the request, want %d", len(asked), tc.asks)
			}
			if tc.asks != 0 && eventField(asked[0], "by").Value != "from the terminal app" {
				t.Errorf("the request is logged by %v", eventField(asked[0], "by").Value)
			}
		})
	}
}

func TestWhatTheTerminalAppSaysOfAMacsAccess(t *testing.T) {
	for name, tc := range map[string]struct {
		access *fleet.DesktopAccess
		want   string
	}{
		"no answer":          {},
		"both on":            {access: &fleet.DesktopAccess{Screen: true, Input: true}},
		"asking":             {access: &fleet.DesktopAccess{Screen: true, Asking: true}, want: " macOS does not allow all of it there yet: seeing the screen on, clicking and typing off. That Mac is asking on its screen now, and someone there has to switch Tenant on."},
		"nobody":             {access: &fleet.DesktopAccess{Problem: fleet.AccessNobody}, want: accessSaidNobody},
		"failed":             {access: &fleet.DesktopAccess{Problem: fleet.AccessFailed}, want: accessSaidUnknown},
		"off and not asking": {access: &fleet.DesktopAccess{Input: true}, want: accessSaidUnknown},
	} {
		if got := fleetAccessSaid(tc.access); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}

func TestWhatAskingAMacSays(t *testing.T) {
	const unsaid = "Nothing was asked: this Mac did not say what macOS allows."
	const unanswered = "This Mac did not answer. Reload to see whether it is asking."
	for name, c := range map[string]struct {
		access *fleet.DesktopAccess
		err    error
		want   string
	}{
		"asking":                     {access: &fleet.DesktopAccess{Asking: true}},
		"offline":                    {err: fleet.ErrOffline, want: "Nothing was asked: the machine is offline."},
		"no holder":                  {err: noHolderError("no process holds the fleet"), want: "Nothing was asked: no process holds the fleet."},
		"nothing to ask for":         {err: fleet.ErrNoDesktopAccess, want: "Nothing was asked: " + strings.TrimPrefix(fleet.ErrNoDesktopAccess.Error(), "fleet: ") + "."},
		"no switch":                  {err: fleet.ErrNoDesktopSwitch, want: "Nothing was asked: " + strings.TrimPrefix(fleet.ErrNoDesktopSwitch.Error(), "fleet: ") + "."},
		"a dropped link":             {err: fmt.Errorf("%w (closed)", fleet.ErrOutcomeUnknown), want: unanswered},
		"a timeout":                  {err: context.DeadlineExceeded, want: unanswered},
		"nobody":                     {access: &fleet.DesktopAccess{Problem: fleet.AccessNobody}, want: "Nothing was asked: nobody is logged in at this Mac's screen."},
		"failed":                     {access: &fleet.DesktopAccess{Problem: fleet.AccessFailed}, want: unsaid},
		"both on":                    {access: &fleet.DesktopAccess{Screen: true, Input: true}, want: "Nothing was asked: macOS already lets Tenant see this Mac's screen, and click and type on it."},
		"one off and yet not asking": {access: &fleet.DesktopAccess{Screen: true}, want: unsaid},
		"no answer":                  {want: unsaid},
	} {
		err := fleetAskSaid(fleet.DesktopState{Access: c.access}, c.err)
		if c.want == "" {
			if err != nil {
				t.Errorf("%s: %v", name, err)
			}
			continue
		}
		var plain dashboard.PlainError
		if !errors.As(err, &plain) || string(plain) != c.want {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
}

func TestAMachinesOwnRefusalIsNotShown(t *testing.T) {
	refused := errors.New("fleet: the machine refused fleet/desktop: its own words (-32005)")
	err := fleetAskSaid(fleet.DesktopState{}, refused)
	var plain dashboard.PlainError
	if !errors.Is(err, refused) || errors.As(err, &plain) {
		t.Errorf("a refusal became %#v, want the error itself, which the page logs and does not show", err)
	}
}

func TestAMacsAccessInWords(t *testing.T) {
	if got := fleetAccessShown(nil); got != nil {
		t.Errorf("a machine that reported nothing is shown as %+v", got)
	}
	for in, want := range map[fleet.DesktopAccess]dashboard.FleetAccess{
		{Screen: true, Asking: true}:  {Screen: true, Asking: true},
		{Input: true}:                 {Input: true},
		{Problem: fleet.AccessNobody}: {Problem: "Nobody is logged in at this Mac's screen."},
		{Problem: fleet.AccessFailed}: {Problem: "This Mac did not say what macOS allows."},
	} {
		if got := fleetAccessShown(&in); got == nil || *got != want {
			t.Errorf("%+v is shown as %+v, want %+v", in, got, want)
		}
	}
}
