package model

import "testing"

func TestGateKnown(t *testing.T) {
	p := Profile{Capabilities: map[string]any{"newthing": false}}
	if !p.GateKnown("newthing") {
		t.Error("explicitly configured gate (even deny) must be known")
	}
	if !(Profile{}).GateKnown("recall") {
		t.Error("heuristic gate recall must be known")
	}
	for g, decide := range gateHeuristics {
		if !(Profile{}).GateKnown(g) {
			t.Errorf("heuristic gate %q not known", g)
		}
		if decide == nil {
			t.Errorf("heuristic gate %q has a nil decision func", g)
		}
	}
	roomy := Profile{ContextLength: 200000}
	if !roomy.AllowsTool("recall") {
		t.Error("roomy profile should allow recall via the heuristic")
	}
	if (Profile{ContextLength: 4096}).AllowsTool("recall") {
		t.Error("cramped profile should deny recall via the heuristic")
	}
	if (Profile{}).GateKnown("bogus") {
		t.Error("unrecognized gate must not be known")
	}
	if (Profile{}).AllowsTool("bogus") {
		t.Error("unrecognized gate must still be denied - fail-safe unchanged")
	}
}
