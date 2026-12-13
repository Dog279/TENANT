package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"tenant/internal/model"
	"tenant/internal/plugins/osys"
)

// A fleet machine is a light agent (TEN-584): it runs commands with os_exec
// in its own shell and never offers os_python, which would need Python on
// every machine, nor skill_script (TEN-590), which runs scripts its master's
// skills bundle.
func TestFleetMachinesOfferNoPythonRunner(t *testing.T) {
	var sawExec bool
	for _, tool := range (childOS{}).Tools() {
		if tool.Name == "os_python" || tool.Name == "skill_script" {
			t.Fatalf("a fleet machine offers %s", tool.Name)
		}
		sawExec = sawExec || tool.Name == "os_exec"
	}
	if !sawExec {
		t.Fatal("a fleet machine lost os_exec")
	}
	raw, _ := json.Marshal(map[string]any{"skill": "x", "script": "scripts/a.sh"})
	if out, isErr, _ := (childOS{policy: func() osys.Policy { return osys.Policy{} }}).Dispatch(context.Background(), model.ToolCall{Name: "skill_script", Arguments: raw}); !isErr || !strings.Contains(out, "not available") {
		t.Fatalf("a fleet machine ran skill_script: %q", out)
	}
}
