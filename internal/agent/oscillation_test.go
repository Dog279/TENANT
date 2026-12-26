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
		if req.ToolChoice.Mode == "none" {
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
				if req.ToolChoice.Mode == "none" {
					return &model.GenerateResponse{Text: "synthesized"}, nil
				}
				return &model.GenerateResponse{ToolCalls: []model.ToolCall{
					{ID: "c1", Name: "poll", Arguments: json.RawMessage(`{"pid":75721}`)},
				}}, nil
			}
			res, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "wait for the job", LoopCeiling: 12})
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
		tool       string
		lazy       bool
		calls      int
		identical  bool
		wantRun    int
		wantNoteOf string
	}{
		{"identical calls run once", "search", false, 300, true, 1, "repeats search"},
		{"distinct calls past the ceiling", "search", false, 40, false, 32, "more than 32 tool calls"},
		{"distinct calls under the ceiling", "search", false, 14, false, 14, ""},
		{"identical invalid calls", "nope", false, 50, true, 0, "repeats nope"},
		{"identical tool_search calls", "tool_search", true, 50, true, 0, "repeats tool_search"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			search := model.ToolSpec{Name: "search", Parameters: json.RawMessage(`{"type":"object"}`)}
			var ran int32
			disp := agent.DispatcherFunc(func(context.Context, model.ToolCall) (string, bool, error) {
				atomic.AddInt32(&ran, 1)
				return "found", false, nil
			})
			a, fake, ws, _ := buildAgentFull(t, model.Profile{}, []model.ToolSpec{search}, disp, nil, nil, func(c *agent.Config) {
				lazy := tc.lazy
				c.LazyTools = &lazy
			})
			var want []string
			fake.GenerateFn = func(_ context.Context, req model.GenerateRequest) (*model.GenerateResponse, error) {
				n := len(fake.Generated)
				if n > 2 || len(req.Tools) == 0 {
					return &model.GenerateResponse{Text: "done", FinishReason: "stop"}, nil
				}
				var reply []model.ToolCall
				for i := range tc.calls {
					args := fmt.Sprintf(`{"q":"foo %d"}`, i)
					if tc.identical {
						args = `{"q":"foo"}`
					}
					id := fmt.Sprintf("r%d-c%d", n, i)
					want = append(want, id)
					reply = append(reply, model.ToolCall{ID: id, Name: tc.tool, Arguments: json.RawMessage(args)})
				}
				return &model.GenerateResponse{ToolCalls: reply, FinishReason: "tool_calls"}, nil
			}
			if _, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "find foo"}); err != nil {
				t.Fatal(err)
			}
			replies := len(want) / tc.calls
			if got := int(atomic.LoadInt32(&ran)); got != tc.wantRun*replies {
				t.Fatalf("ran %d calls over %d replies, want %d each", got, replies, tc.wantRun)
			}
			var ids []string
			noted := 0
			for _, m := range ws.Messages() {
				if m.Role != "tool" {
					continue
				}
				ids = append(ids, m.ToolCallID)
				if strings.HasPrefix(m.Content, "not run:") {
					noted++
					if !strings.Contains(m.Content, tc.wantNoteOf) {
						t.Fatalf("note = %q, want it to say %q", m.Content, tc.wantNoteOf)
					}
				}
			}
			if strings.Join(ids, ",") != strings.Join(want, ",") {
				t.Fatalf("tool results answer %d calls in this order:\n%v\nwant each of %d calls once, in call order", len(ids), ids, len(want))
			}
			if noted != len(want)-replies*max(tc.wantRun, 1) {
				t.Fatalf("%d notes for %d calls", noted, len(want))
			}
		})
	}
}

func TestTurn_OneReplyRepeatSpellings(t *testing.T) {
	spec := model.ToolSpec{Name: "find", Parameters: json.RawMessage(`{"type":"object","properties":{"q":{"type":"object"}}}`)}
	var ran int32
	disp := agent.DispatcherFunc(func(context.Context, model.ToolCall) (string, bool, error) {
		atomic.AddInt32(&ran, 1)
		return "found", false, nil
	})
	a, fake, _, _ := buildAgent(t, model.Profile{}, []model.ToolSpec{spec}, disp)
	fake.GenerateFn = func(context.Context, model.GenerateRequest) (*model.GenerateResponse, error) {
		if len(fake.Generated) > 1 {
			return &model.GenerateResponse{Text: "done", FinishReason: "stop"}, nil
		}
		return &model.GenerateResponse{ToolCalls: []model.ToolCall{
			{ID: "a", Name: "find", Arguments: json.RawMessage(`{"q":{"a":1}}`)},
			{ID: "b", Name: "find", Arguments: json.RawMessage(`{"q": {"a": 1}}`)},
			{ID: "c", Name: "find", Arguments: json.RawMessage(`{"q":"{\"a\":1}"}`)},
		}, FinishReason: "tool_calls"}, nil
	}
	if _, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "find"}); err != nil {
		t.Fatal(err)
	}
	if got := atomic.LoadInt32(&ran); got != 1 {
		t.Fatalf("three spellings of one call ran %d times, want 1", got)
	}
}
