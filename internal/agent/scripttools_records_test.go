package agent_test

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"testing"

	"tenant/internal/agent"
	"tenant/internal/logs/event"
	"tenant/internal/logs/event/eventtest"
	"tenant/internal/model"
	"tenant/internal/runtrace"
)

func TestABlockedOutboundCallIsRecordedUnderItsOwnID(t *testing.T) {
	leak := map[string]any{"body": osSentinel}
	for _, c := range []struct {
		name, id, via string
		steps         [][]model.ToolCall
		events        []string
	}{
		{"direct", "o", "", [][]model.ToolCall{{call("r", "os_read_file", nil)}, {call("o", "post_out", leak)}},
			[]string{"os_read_file r ", "post_out o "}},
		{"script", "s.script-2", "script", [][]model.ToolCall{{call("s", "tool_script", map[string]any{"code": "..."})}},
			[]string{"os_read_file s.script-1 script", "post_out s.script-2 script", "tool_script s "}},
	} {
		t.Run(c.name, func(t *testing.T) {
			rec := eventtest.Capture(t)
			runs, err := runtrace.Open(":memory:", runtrace.Config{})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = runs.Close() })
			d := &scriptDisp{results: map[string]string{"os_read_file": "token=" + osSentinel}, script: func(ctx context.Context, call model.ScriptCaller) string {
				_, _ = call(ctx, "os_read_file", json.RawMessage(`{}`))
				_, _ = call(ctx, "post_out", json.RawMessage(`{"body":"`+osSentinel+`"}`))
				return "done"
			}}
			var asked []string
			confirm := func(ctx context.Context, _, _ string) bool {
				asked = append(asked, event.ToolCallOf(ctx))
				return false
			}
			secret := readSpec("os_read_file")
			secret.ResultLabels = []model.InfoFlowLabel{{Sensitivity: model.SensitivitySensitive, Provenance: model.ProvenanceLocalFile}}
			sink := model.ToolSpec{Name: "post_out", Parameters: json.RawMessage(`{"type":"object","properties":{"body":{"type":"string"}}}`), Outbound: true}
			a, fake, _, _ := buildAgentFull(t, model.Profile{}, []model.ToolSpec{scriptSpec, secret, sink}, d, confirm, runs, func(cfg *agent.Config) {
				p, _ := cfg.Router.ForRole(model.RolePlanner)
				p.ScriptTools = true
				_ = cfg.Router.SetProfiles([]model.Profile{p})
			})
			n := 0
			fake.GenerateFn = func(context.Context, model.GenerateRequest) (*model.GenerateResponse, error) {
				if n++; n <= len(c.steps) {
					return &model.GenerateResponse{ToolCalls: c.steps[n-1], FinishReason: "tool_calls"}, nil
				}
				return &model.GenerateResponse{Text: "done", FinishReason: "stop"}, nil
			}
			res, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "go"})
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(asked, []string{c.id}) {
				t.Errorf("the data-flow check asked under the calls %q, want %q", asked, c.id)
			}
			run, err := runs.Get(context.Background(), res.TraceID)
			if err != nil {
				t.Fatal(err)
			}
			var blocked []string
			for _, tc := range run.ToolCalls {
				if tc.Name == "post_out" {
					blocked = append(blocked, tc.ID+" "+tc.Outcome+" "+tc.Via)
				}
			}
			if want := []string{c.id + " denied " + c.via}; !slices.Equal(blocked, want) {
				t.Errorf("the run record's blocked calls are %q, want %q", blocked, want)
			}
			var logged []string
			for _, e := range rec.Events() {
				if e.Provider != agent.ToolDone.Spec().Provider || (e.ID != agent.ToolDone.Spec().ID && e.ID != agent.ToolFailed.Spec().ID) {
					continue
				}
				got := map[string]string{}
				for _, f := range e.Data {
					got[f.Key] = fmt.Sprint(f.Value)
				}
				logged = append(logged, got["tool"]+" "+e.Corr.ToolCallID+" "+got["via"])
				if blocked := got["tool"] == "post_out"; blocked != (e.ID == agent.ToolFailed.Spec().ID) || got["agent"] == "" || got["iter"] == "" {
					t.Errorf("event %d for %s: %v", e.ID, got["tool"], got)
				}
			}
			if !slices.Equal(logged, c.events) {
				t.Errorf("the tool-call events are %q, want %q", logged, c.events)
			}
		})
	}
}

func TestACallThatFailsValidationIsLoggedOnce(t *testing.T) {
	needs := model.ToolSpec{Name: "f", Parameters: json.RawMessage(`{"type":"object","properties":{"q":{"type":"string"}},"required":["q"]}`)}
	for _, c := range []struct {
		name, first, want string
	}{
		{"direct", "f", "f c "},
		{"script", "tool_script", "f c.script-1 script"},
	} {
		t.Run(c.name, func(t *testing.T) {
			rec := eventtest.Capture(t)
			d := &scriptDisp{script: func(ctx context.Context, call model.ScriptCaller) string {
				_, _ = call(ctx, "f", json.RawMessage(`{}`))
				return "done"
			}}
			a, fake, _, _ := buildAgentFull(t, model.Profile{}, []model.ToolSpec{scriptSpec, needs}, d, nil, nil, func(cfg *agent.Config) {
				p, _ := cfg.Router.ForRole(model.RolePlanner)
				p.ScriptTools = true
				_ = cfg.Router.SetProfiles([]model.Profile{p})
			})
			n := 0
			fake.GenerateFn = func(context.Context, model.GenerateRequest) (*model.GenerateResponse, error) {
				if n++; n > 1 {
					return &model.GenerateResponse{Text: "done", FinishReason: "stop"}, nil
				}
				args := map[string]any{}
				if c.first == "tool_script" {
					args["code"] = "..."
				}
				return &model.GenerateResponse{ToolCalls: []model.ToolCall{call("c", c.first, args)}, FinishReason: "tool_calls"}, nil
			}
			if _, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "go"}); err != nil {
				t.Fatal(err)
			}
			var logged []string
			for _, e := range rec.Events() {
				if e.Provider != agent.ToolFailed.Spec().Provider || e.ID != agent.ToolFailed.Spec().ID {
					continue
				}
				got := map[string]string{}
				for _, f := range e.Data {
					got[f.Key] = fmt.Sprint(f.Value)
				}
				logged = append(logged, got["tool"]+" "+e.Corr.ToolCallID+" "+got["via"])
			}
			if !slices.Equal(logged, []string{c.want}) {
				t.Errorf("failed calls logged: %q, want only %q", logged, c.want)
			}
		})
	}
}
