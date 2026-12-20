package agent

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"tenant/internal/model"
)

func TestScriptNoteListsOnlyShapedToolsWithinItsBudget(t *testing.T) {
	var props []string
	for i := range 60 {
		props = append(props, fmt.Sprintf(`"a_rather_long_argument_name_%02d":{"type":"string"}`, i))
	}
	params := json.RawMessage(`{"type":"object","properties":{` + strings.Join(props, ",") + `}}`)
	all := []model.ToolSpec{{Name: "plain", Parameters: params}, {Name: "tool_search", Parameters: params, Returns: json.RawMessage(`{"type":"object"}`)}}
	for i := range 40 {
		all = append(all, model.ToolSpec{Name: fmt.Sprintf("shaped_%02d", i), Parameters: params, Returns: json.RawMessage(`{"type":"object"}`)})
	}
	note := scriptCallNote(all, model.Profile{})
	if len(note) > scriptStubChars+len("Except these, which return dicts and lists:") || !strings.Contains(note, "shaped_00(") {
		t.Fatalf("%d characters:\n%.300s", len(note), note)
	}
	if strings.Contains(note, "plain(") || strings.Contains(note, "tool_search(") {
		t.Fatalf("the note lists a tool with no shape or one a script cannot call:\n%.300s", note)
	}
	if scriptCallNote(all[:1], model.Profile{}) != "" {
		t.Fatal("with no shaped tool there is no note")
	}
}

func TestEveryStubEndsInItsResult(t *testing.T) {
	plain := model.ToolSpec{Name: "a", Parameters: json.RawMessage(`{"type":"object","properties":{"p":{"type":"string"}},"required":["p"]}`)}
	shaped := model.ToolSpec{Name: "b", Parameters: json.RawMessage(`{}`), Returns: json.RawMessage(`{"type":"object","properties":{"n":{"type":"integer"}}}`)}
	if got := scriptStub(plain); got != "a(p: str) -> text" {
		t.Fatalf("%q", got)
	}
	if got := scriptStub(shaped); got != `b() -> {"n": int}` {
		t.Fatalf("%q", got)
	}
}
