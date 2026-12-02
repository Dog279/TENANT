package main

// The fleet log shows the fleet's work, not only that there was some: what a
// call acted on and why a tool failed, a call turned away before it reached
// a machine, and a rollout from its start to how each machine ended. The
// R340's log of 2026-11-24 to 12-01 had 57 calls as "Call os_exec on Desktop:
// ok", no refusal and no rollout.

import (
	"path/filepath"
	"strings"
	"testing"

	"tenant/internal/control"
	"tenant/internal/fleet"
	"tenant/internal/logs/event"
	"tenant/internal/plugins/osys"
)

func TestFleetLogSaysWhatACallDidAndWhatWasTurnedAway(t *testing.T) {
	ev := captureChannelEvents(t)
	r := newFleetToolRig(t)
	root := t.TempDir()
	remote := newToolMux()
	remote.Add("os", osys.NewDispatcher(mustOpenOS(t), osys.Policy{Confirm: fleet.Confirm}))
	r.child("box", remote)
	r.answers(control.ApproveOnce)
	file, missing := filepath.Join(root, "a.txt"), filepath.Join(root, "missing.txt")
	const content = "the file's own text, which is the turn's to keep"

	if out, isErr := r.call(fleetTurnCtx(), "fleet_write", map[string]any{"host": "box", "path": file, "content": content}); isErr {
		t.Fatal(out)
	}
	if out, isErr := r.call(fleetTurnCtx(), "fleet_read", map[string]any{"host": "box", "path": missing}); !isErr {
		t.Fatalf("a file that is not there was read: %s", out)
	}
	if out, isErr := r.call(fleetTurnCtx(), "fleet_exec", map[string]any{"host": "box", "command": "uname -a"}); isErr {
		t.Fatal(out)
	}
	if out, isErr := r.call(fleetTurnCtx(), "fleet_read", map[string]any{"host": "ghost\x1b[31m", "path": "/etc/hostname"}); !isErr {
		t.Fatalf("a machine nobody enrolled answered: %s", out)
	}

	field := func(e *event.Event, key string) string { return eventField(e, key).Text() }
	calls := map[string]*event.Event{}
	for _, e := range ev.matching(fleet.Called, "") {
		calls[field(e, "tool")] = e
		for _, f := range e.Data {
			if strings.Contains(f.Text(), "the file's own text") {
				t.Errorf("a call's line holds the file's content in %s: %q", f.Key, f.Text())
			}
		}
	}
	if e := calls["os_write_file"]; e == nil || field(e, "what") != file || field(e, "outcome") != "ok" {
		t.Errorf("the write's line: %+v", e)
	}
	if e := calls["os_exec"]; e == nil || field(e, "what") != "uname -a" {
		t.Errorf("the command's line: %+v", e)
	}
	// Why the tool failed, in the machine's words, and so in quotes.
	if e := calls["os_read_file"]; e == nil || field(e, "what") != missing || !strings.HasPrefix(field(e, "outcome"), `the tool failed: "`) || len(field(e, "outcome")) < len(`the tool failed: ""`)+5 {
		t.Errorf("the failed read's line: %+v", e)
	}

	turned := ev.matching(fleet.CallNotMade, "")
	if len(turned) != 1 {
		t.Fatalf("%d calls were filed as turned away, want the one to a machine nobody enrolled", len(turned))
	}
	e := turned[0]
	if field(e, "tool") != "fleet_read" || !strings.Contains(field(e, "reason"), "no machine named") || strings.HasPrefix(field(e, "reason"), "fleet: ") {
		t.Errorf("the refusal's line: %+v", e.Data)
	}
	if name := field(e, "name"); !strings.HasPrefix(name, `"ghost`) || strings.Contains(name, "\x1b") {
		t.Errorf("the name the agent gave is filed as it came: %q", name)
	}
}

// A rollout in the fleet log: its start, each machine's end with the reason,
// and its own end: a stop when it ran through, a failure when a machine
// stopped it.
func TestRolloutWritesTheFleetLog(t *testing.T) {
	ev := captureChannelEvents(t)
	field := func(e *event.Event, key string) string { return eventField(e, key).Text() }
	ended := func() map[string]string {
		out := map[string]string{}
		for _, e := range ev.matching(fleet.RolloutMachine, "") {
			out[field(e, "machine")] = field(e, "status") + ": " + field(e, "reason")
		}
		return out
	}

	r, _ := rolloutRig(t, 1, map[string]fakeRun{"a": {refuse: "a is offline"}, "b": {end: fleetUpdDone}})
	if err := r.Start(nil, rolloutMachines("a", "b"), fleetUpdateOpts{version: "v2.0.0"}, 1); err != nil {
		t.Fatal(err)
	}
	waitRollout(t, r)
	start, stop := ev.wait(fleet.Rollout, event.OpStart), ev.wait(fleet.Rollout, event.OpStop)
	if start == nil || field(start, "version") != "v2.0.0" || field(start, "machines") != "2" || field(start, "limit") != "1" || field(start, "names") != "name-a, name-b" {
		t.Fatalf("the rollout's start: %+v", start)
	}
	if stop == nil || field(stop, "done") != "1" || field(stop, "skipped") != "1" || field(stop, "failed") != "0" || field(stop, "stopped") != "" {
		t.Fatalf("the rollout's end: %+v", stop)
	}
	if got := ended(); got["a"] != "skipped: a is offline" || got["b"] != "done: b ended done" {
		t.Errorf("how its machines ended: %v", got)
	}
	if n := len(ev.matching(fleet.Rollout, event.OpFail)); n != 0 {
		t.Errorf("a rollout that skipped a machine and ran through was filed as %d failures", n)
	}

	// A machine that rolls back stops the rollout there: a failure, which
	// names the machine and counts the one that never started.
	r, _ = rolloutRig(t, 1, map[string]fakeRun{"c": {end: fleetUpdRolledBack}, "d": {end: fleetUpdDone}})
	if err := r.Start(nil, rolloutMachines("c", "d"), fleetUpdateOpts{}, 1); err != nil {
		t.Fatal(err)
	}
	waitRollout(t, r)
	fail := ev.wait(fleet.Rollout, event.OpFail)
	if fail == nil || field(fail, "stopped") != "stopped at name-c" || field(fail, "failed") != "1" || field(fail, "not_started") != "1" || field(fail, "version") != "the latest release" {
		t.Fatalf("a rollout a machine stopped: %+v", fail)
	}
	if got := ended(); got["c"] != "rolled_back: c ended rolled_back" || got["d"] != "not_started: not started: the rollout was stopped at name-c" {
		t.Errorf("how its machines ended: %v", got)
	}
}
