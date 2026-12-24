package main

import (
	"context"
	"slices"
	"strings"
	"testing"

	"tenant/internal/agent"
	"tenant/internal/approval"
	"tenant/internal/control"
	"tenant/internal/fleet"
	"tenant/internal/runtrace"
)

func helperCtx(starter context.Context, id string) context.Context {
	base := agent.WithConversation(inheritExecSurface(context.Background(), starter), id)
	return runtrace.WithSpan(base, runtrace.NewSpan(runtrace.NewID()))
}

func TestAHelperKeepsItsStartersFleetOrigin(t *testing.T) {
	l := wiredLab(t)
	ch := l.machine("web1", false)
	fleetRelayBroker(surfaceDiscord, newDiscordApprovalBroker(fleetQuiet))
	base := context.Background()
	for _, c := range []struct {
		name    string
		starter context.Context
		open    bool
		ids     []string
	}{
		{"local", base, true, nil},
		{"discord", withExecSurface(base, surfaceDiscord), false, nil},
		{"a job with machines", withFleetMachines(withExecSurface(base, surfaceCronExec), []string{ch.id}), true, []string{ch.id}},
		{"a turn closed to the fleet", withFleetMachines(base, nil), false, []string{}},
	} {
		want, got := fleetOrigin(c.starter), fleetOrigin(helperCtx(c.starter, "helper"))
		if want.Open != c.open || !slices.Equal(want.Machines, c.ids) {
			t.Fatalf("%s: the starter's own origin is %+v", c.name, want)
		}
		if got.Name != want.Name || got.Open != want.Open || got.Asker != want.Asker ||
			!slices.Equal(got.Machines, want.Machines) || (got.Machines == nil) != (want.Machines == nil) {
			t.Errorf("%s: starter %+v, helper %+v", c.name, want, got)
		}
	}
}

func fleetSessionCount() int {
	n := 0
	fleetSessions.Range(func(any, any) bool { n++; return true })
	return n
}

func TestAHelperSharesItsStartersFleetTurn(t *testing.T) {
	newFleetToolRig(t)
	starter := fleetTurnCtx()
	one, two := helperCtx(starter, "team-helper-1"), helperCtx(starter, "team-helper-2")
	nested := helperCtx(one, "team-helper-3")
	for _, helper := range []context.Context{one, two, nested} {
		if fleetTurnOf(helper) != fleetTurnOf(starter) {
			t.Fatal("a helper has a fleet turn of its own")
		}
	}
	fleetTurnOf(starter).touch(fleet.Machine{ID: "m1", Name: "alpha"})
	fleetTurnOf(one).touch(fleet.Machine{ID: "m2", Name: "beta"})
	for _, ctx := range []context.Context{starter, one, two} {
		if got := fleetTurnOf(ctx).others(""); !slices.Equal(got, []string{"alpha", "beta"}) {
			t.Errorf("the turn has touched %v", got)
		}
	}
	if fleetTurnOf(helperCtx(fleetTurnCtx(), "team-helper-4")) == fleetTurnOf(starter) {
		t.Error("the helper of another turn shares this turn's state")
	}

	before := fleetSessionCount()
	s := fleetSessionOf(one)
	if s == nil || s != fleetSessionOf(one) || s == fleetSessionOf(two) || s == fleetSessionOf(nested) {
		t.Error("a helper does not have one session state of its own")
	}
	if after := fleetSessionCount(); after != before {
		t.Errorf("helpers left %d entries in the session map", after-before)
	}

	fleetDeps = nil
	if v := fleetInherit(context.Background(), starter).Value(fleetTeamKey{}); v != nil {
		t.Errorf("with no fleet wired a helper carries %v", v)
	}
}

func TestAHelpersWriteAsksAfterItsStarterReadAnotherMachine(t *testing.T) {
	for _, c := range []struct {
		name         string
		starterReads bool
	}{{"the starter reads", true}, {"the helper reads", false}} {
		t.Run(c.name, func(t *testing.T) {
			r := newFleetToolRig(t)
			r.child("alpha", &kidTools{})
			beta := r.child("beta", &kidTools{})
			if err := r.schemes.Put(beta.id, approval.Scheme{Permissions: map[string]string{"exec": "allow"}}); err != nil {
				t.Fatal(err)
			}
			r.answers(control.ApproveOnce)
			reader := fleetTurnCtx()
			writer := helperCtx(reader, "helper")
			if !c.starterReads {
				reader, writer = writer, reader
			}
			write := func() {
				t.Helper()
				if out, isErr := r.call(writer, "fleet_exec", map[string]any{"host": "beta", "command": "id"}); isErr {
					t.Fatal(out)
				}
			}
			write()
			if n, _ := r.prompts(); n != 0 {
				t.Fatalf("%d prompts before anything was read", n)
			}
			if out, isErr := r.call(reader, "fleet_read", map[string]any{"host": "alpha", "path": "/etc/hostname"}); isErr {
				t.Fatal(out)
			}
			write()
			if n, card := r.prompts(); n != 1 || !strings.Contains(card.Detail, "this turn has read from alpha") {
				t.Fatalf("%d prompts, %q", n, card.Detail)
			}
		})
	}
}
