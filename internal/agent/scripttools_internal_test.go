package agent

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"tenant/internal/model"
)

func TestScriptStubsKeepTheirBudget(t *testing.T) {
	var props []string
	for i := range 60 {
		props = append(props, fmt.Sprintf(`"a_rather_long_argument_name_%02d":{"type":"string"}`, i))
	}
	params := json.RawMessage(`{"type":"object","properties":{` + strings.Join(props, ",") + `}}`)
	var all []model.ToolSpec
	for _, name := range ScriptCallable() {
		all = append(all, model.ToolSpec{Name: name, Parameters: params})
	}
	note := scriptCallNote(all, model.Profile{}, nil)
	if len(note) > scriptStubChars {
		t.Fatalf("the note takes %d characters, over the %d of its budget", len(note), scriptStubChars)
	}
	if !strings.Contains(note, "Also callable") || !strings.Contains(note, ScriptCallable()[len(ScriptCallable())-1]) && !strings.Contains(note, "more") {
		t.Fatalf("past the budget the tools are not named:\n%s", note)
	}
	if got := namesWithin([]string{"alpha", "beta", "gamma", "delta"}, 70); !strings.HasSuffix(got, "alpha, beta, and 2 more") {
		t.Fatalf("a capped names list: %q", got)
	}
}
