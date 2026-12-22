package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"tenant/internal/model"
)

type oneSpecRegistry struct{ spec model.ToolSpec }

func (r oneSpecRegistry) Get(name string) (model.ToolSpec, bool) {
	if name == r.spec.Name {
		return r.spec, true
	}
	return model.ToolSpec{}, false
}
func (r oneSpecRegistry) Search(context.Context, []float32, int) ([]model.ToolSpec, error) {
	return []model.ToolSpec{r.spec}, nil
}
func (r oneSpecRegistry) All() []model.ToolSpec { return []model.ToolSpec{r.spec} }

func TestValidateToolCall_TypeChecking(t *testing.T) {
	reg := oneSpecRegistry{spec: model.ToolSpec{
		Name: "f",
		Parameters: json.RawMessage(`{"type":"object","properties":{
			"path":{"type":"string"},"k":{"type":"integer"},"flag":{"type":"boolean"}},
			"required":["path"]}`),
	}}
	call := func(args string) model.ToolCall {
		return model.ToolCall{Name: "f", Arguments: json.RawMessage(args)}
	}

	if err := validateToolCall(call(`{"path":"/x","k":5,"flag":true}`), reg); err != nil {
		t.Fatalf("valid call rejected: %v", err)
	}
	if err := validateToolCall(call(`{"path":"/x","k":5.0,"extra":"ok"}`), reg); err != nil {
		t.Fatalf("whole-float integer / extra arg rejected: %v", err)
	}
	if err := validateToolCall(call(`{"path":42}`), reg); err == nil || !strings.Contains(err.Error(), "path") || !strings.Contains(err.Error(), "string") {
		t.Fatalf("string-arg-got-number should be a clear type error, got: %v", err)
	}
	if err := validateToolCall(call(`{"path":"/x","k":2.5}`), reg); err == nil || !strings.Contains(err.Error(), "k") {
		t.Fatalf("fractional integer should be rejected: %v", err)
	}
	if err := validateToolCall(call(`{"k":5}`), reg); err == nil || !strings.Contains(err.Error(), "required") {
		t.Fatalf("missing required not caught: %v", err)
	}
	if err := validateToolCall(model.ToolCall{Name: "ghost"}, reg); err == nil {
		t.Fatal("unknown tool should fail")
	}
}

func TestValidateToolCall_LenientOnSparseSchema(t *testing.T) {
	reg := oneSpecRegistry{spec: model.ToolSpec{Name: "g", Parameters: json.RawMessage(`{}`)}}
	if err := validateToolCall(model.ToolCall{Name: "g", Arguments: json.RawMessage(`{"anything":123}`)}, reg); err != nil {
		t.Fatalf("sparse schema should accept anything: %v", err)
	}
}

func TestUnstringifyArgs(t *testing.T) {
	reg := NewStaticRegistry()
	reg.Register(model.ToolSpec{Name: "edit", Parameters: json.RawMessage(`{"type":"object","properties":{"fields":{"type":"object"},"labels":{"type":"array"},"note":{"type":"string"}}}`)})
	in := model.ToolCall{Name: "edit", Arguments: json.RawMessage(`{"fields":"{\"labels\":[\"a\"]}","labels":"[\"x\"]","note":"{\"keep\":1}"}`)}
	out := unstringifyArgs(in, reg)
	if err := validateToolCall(out, reg); err != nil {
		t.Fatalf("decoded call should validate: %v (%s)", err, out.Arguments)
	}
	var got map[string]any
	_ = json.Unmarshal(out.Arguments, &got)
	if _, ok := got["fields"].(map[string]any); !ok || got["note"] != `{"keep":1}` {
		t.Fatalf("fields must be an object, note left a string: %s", out.Arguments)
	}
	bad := model.ToolCall{Name: "edit", Arguments: json.RawMessage(`{"fields":"[1]"}`)}
	if err := validateToolCall(unstringifyArgs(bad, reg), reg); err == nil {
		t.Fatal("an array where an object is declared must still fail")
	}
}

func TestAnEnvelopeBesideTheNameIsDroppedOnlyWhereTheToolWouldRefuseIt(t *testing.T) {
	const flat = `{"id":"c1","q":"x","type":"function"}`
	for name, c := range map[string]struct {
		schema, args, want string
		beside             bool
	}{
		"strict":              {`{"properties":{"q":{}},"additionalProperties":false}`, flat, `{"q":"x"}`, true},
		"strict, no property": {`{"type":"object","additionalProperties":false}`, `{"id":"c1","type":"function"}`, `{}`, true},
		"id declared":         {`{"properties":{"q":{},"id":{}},"additionalProperties":false}`, flat, `{"id":"c1","q":"x"}`, true},
		"type declared":       {`{"properties":{"q":{},"type":{}},"additionalProperties":false}`, flat, flat, true},
		"open":                {`{"properties":{"q":{}}}`, flat, flat, true},
		"patterns":            {`{"patternProperties":{"^i":{}},"additionalProperties":false}`, flat, flat, true},
		"arguments object":    {`{"properties":{"q":{}},"additionalProperties":false}`, flat, flat, false},
		"another type":        {`{"properties":{"q":{}},"additionalProperties":false}`, `{"id":"c1","type":"open"}`, `{"id":"c1","type":"open"}`, true},
		"no type":             {`{"properties":{"q":{}},"additionalProperties":false}`, `{"id":"c1"}`, `{"id":"c1"}`, true},
		"a misspelt key":      {`{"properties":{"q":{}},"additionalProperties":false}`, `{"qq":"x","type":"function"}`, `{"qq":"x"}`, true},
	} {
		reg := oneSpecRegistry{spec: model.ToolSpec{Name: "f", Parameters: json.RawMessage(c.schema)}}
		got := unstringifyArgs(model.ToolCall{Name: "f", Arguments: json.RawMessage(c.args), ArgsBesideName: c.beside}, reg)
		if string(got.Arguments) != c.want {
			t.Errorf("%s: %s, want %s", name, got.Arguments, c.want)
		}
	}
}
