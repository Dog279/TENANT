package agent_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"tenant/internal/agent"
	"tenant/internal/model"
)

func TestTurn_OscillationBreaksEarly(t *testing.T) {
	search := model.ToolSpec{Name: "search", Parameters: json.RawMessage(`{"type":"object"}`)}
	disp := agent.DispatcherFunc(func(context.Context, model.ToolCall) (string, bool, error) {
		return "some result", false, nil
	})
	a, fake, _, _ := buildAgent(t, model.Profile{PlanLoopCeiling: 20}, []model.ToolSpec{search}, disp)

	var planCalls int32
	fake.GenerateFn = func(_ context.Context, req model.GenerateRequest) (*model.GenerateResponse, error) {
		if len(req.Tools) == 0 {
			return &model.GenerateResponse{Text: "synthesized from gathered results"}, nil
		}
		atomic.AddInt32(&planCalls, 1)
		return &model.GenerateResponse{ToolCalls: []model.ToolCall{
			{ID: "c1", Name: "search", Arguments: json.RawMessage(`{"q":"foo"}`)},
		}}, nil
	}

	res, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "find foo"})
	if err != nil {
		t.Fatalf("Turn returned error: %v", err)
	}
	if !errors.Is(res.Error, agent.ErrOscillationDetected) {
		t.Fatalf("expected ErrOscillationDetected, got %v", res.Error)
	}
	if res.Response == "" {
		t.Fatal("expected a synthesized response, got empty")
	}
	if got := atomic.LoadInt32(&planCalls); got != agent.DefaultRepeatGuard {
		t.Fatalf("expected a break after %d identical rounds, got %d plan calls (ceiling 20)", agent.DefaultRepeatGuard, got)
	}
}

func TestTurn_RepeatGuardOnlyTripsOnIdenticalResults(t *testing.T) {
	for _, tc := range []struct {
		name     string
		guard    int
		changing bool
		capped   bool
		stuck    bool
	}{
		{"changing results", 0, true, false, false},
		{"identical results", 0, false, false, true},
		{"identical results, guard off", -1, false, false, false},
		{"identical results, guard 3", 3, false, false, true},
		{"change hidden past the cap", 0, true, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			agent.SetRepeatGuard(tc.guard)
			t.Cleanup(func() { agent.SetRepeatGuard(0) })
			var polls int32
			poll := model.ToolSpec{Name: "poll", Parameters: json.RawMessage(`{"type":"object"}`)}
			disp := agent.DispatcherFunc(func(context.Context, model.ToolCall) (string, bool, error) {
				n := atomic.AddInt32(&polls, 1)
				if tc.capped {
					return "still running" + strings.Repeat(".", 200_000) + strings.Repeat("#", int(n)), false, nil
				}
				if tc.changing {
					return fmt.Sprintf("still running, CPU 0:%02d", n), false, nil
				}
				return "still running", false, nil
			})
			a, fake, _, _ := buildAgent(t, model.Profile{PlanLoopCeiling: 12}, []model.ToolSpec{poll}, disp)
			fake.GenerateFn = func(_ context.Context, req model.GenerateRequest) (*model.GenerateResponse, error) {
				if len(req.Tools) == 0 {
					return &model.GenerateResponse{Text: "synthesized"}, nil
				}
				return &model.GenerateResponse{ToolCalls: []model.ToolCall{
					{ID: "c1", Name: "poll", Arguments: json.RawMessage(`{"pid":75721}`)},
				}}, nil
			}
			res, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "wait for the job"})
			if err != nil {
				t.Fatalf("Turn: %v", err)
			}
			if got := errors.Is(res.Error, agent.ErrOscillationDetected); got != tc.stuck {
				t.Fatalf("stuck = %v, want %v (err=%v, polls=%d)", got, tc.stuck, res.Error, polls)
			}
			if !tc.stuck && !errors.Is(res.Error, agent.ErrLoopCeilingReached) {
				t.Fatalf("expected the loop ceiling to end the turn, got %v", res.Error)
			}
		})
	}
}

func TestTurn_NoOscillationOnNormalFlow(t *testing.T) {
	search := model.ToolSpec{Name: "search", Parameters: json.RawMessage(`{"type":"object"}`)}
	disp := agent.DispatcherFunc(func(context.Context, model.ToolCall) (string, bool, error) {
		return "result", false, nil
	})
	a, fake, _, _ := buildAgent(t, model.Profile{PlanLoopCeiling: 20}, []model.ToolSpec{search}, disp)

	var n int32
	fake.GenerateFn = func(_ context.Context, req model.GenerateRequest) (*model.GenerateResponse, error) {
		if atomic.AddInt32(&n, 1) == 1 {
			return &model.GenerateResponse{ToolCalls: []model.ToolCall{
				{ID: "c1", Name: "search", Arguments: json.RawMessage(`{"q":"foo"}`)},
			}}, nil
		}
		return &model.GenerateResponse{Text: "here is your answer"}, nil
	}

	res, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "find foo"})
	if err != nil {
		t.Fatalf("Turn returned error: %v", err)
	}
	if errors.Is(res.Error, agent.ErrOscillationDetected) {
		t.Fatal("oscillation guard fired on a normal turn")
	}
	if res.Response != "here is your answer" {
		t.Fatalf("expected normal final answer, got %q (err=%v)", res.Response, res.Error)
	}
}

func TestTurn_OneReplyFlood(t *testing.T) {
	for _, tc := range []struct {
		name       string
		calls      int
		identical  bool
		wantRun    int
		wantNoteOf string
	}{
		{"identical calls run once", 300, true, 1, "repeats search"},
		{"distinct calls past the ceiling", 40, false, 32, "more than 32 tool calls"},
		{"distinct calls under the ceiling", 14, false, 14, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			search := model.ToolSpec{Name: "search", Parameters: json.RawMessage(`{"type":"object"}`)}
			var ran int32
			disp := agent.DispatcherFunc(func(context.Context, model.ToolCall) (string, bool, error) {
				atomic.AddInt32(&ran, 1)
				return "found", false, nil
			})
			a, fake, ws, _ := buildAgent(t, model.Profile{PlanLoopCeiling: 5}, []model.ToolSpec{search}, disp)
			var reply []model.ToolCall
			for i := range tc.calls {
				args := fmt.Sprintf(`{"q":"foo %d"}`, i)
				if tc.identical {
					args = `{"q":"foo"}`
				}
				reply = append(reply, model.ToolCall{ID: fmt.Sprintf("c%d", i), Name: "search", Arguments: json.RawMessage(args)})
			}
			fake.GenerateFn = func(context.Context, model.GenerateRequest) (*model.GenerateResponse, error) {
				if len(fake.Generated) == 1 {
					return &model.GenerateResponse{ToolCalls: reply, FinishReason: "tool_calls"}, nil
				}
				return &model.GenerateResponse{Text: "done", FinishReason: "stop"}, nil
			}
			if _, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "find foo"}); err != nil {
				t.Fatal(err)
			}
			if got := int(atomic.LoadInt32(&ran)); got != tc.wantRun {
				t.Fatalf("ran %d calls, want %d", got, tc.wantRun)
			}
			answered, noted := map[string]bool{}, 0
			for _, m := range ws.Messages() {
				if m.Role != "tool" {
					continue
				}
				answered[m.ToolCallID] = true
				if strings.HasPrefix(m.Content, "not run:") {
					noted++
					if !strings.Contains(m.Content, tc.wantNoteOf) {
						t.Fatalf("note = %q, want it to say %q", m.Content, tc.wantNoteOf)
					}
				}
			}
			if len(answered) != tc.calls || noted != tc.calls-tc.wantRun {
				t.Fatalf("%d of %d calls answered, %d notes; want every call answered and %d notes", len(answered), tc.calls, noted, tc.calls-tc.wantRun)
			}
		})
	}
}
