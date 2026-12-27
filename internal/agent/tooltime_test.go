package agent_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"tenant/internal/agent"
	"tenant/internal/model"
	"tenant/internal/runtrace"
)

func TestAgent_TheRunRecordSaysHowLongEachToolCallTook(t *testing.T) {
	runs, err := runtrace.Open(":memory:", runtrace.Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer runs.Close()
	tools := []model.ToolSpec{{Name: "search", Parameters: json.RawMessage(`{}`)}}
	slow := agent.DispatcherFunc(func(context.Context, model.ToolCall) (string, bool, error) {
		time.Sleep(30 * time.Millisecond)
		return "found", false, nil
	})
	a, fake, _, _ := buildAgentFull(t, model.Profile{MaxParallelTools: 1}, tools, slow, nil, runs)
	fake.GenerateFn = func(context.Context, model.GenerateRequest) (*model.GenerateResponse, error) {
		if len(fake.Generated) == 1 {
			return &model.GenerateResponse{ToolCalls: []model.ToolCall{{ID: "c1", Name: "search", Arguments: json.RawMessage(`{}`)}}, FinishReason: "tool_calls"}, nil
		}
		return &model.GenerateResponse{Text: "done", FinishReason: "stop"}, nil
	}
	res, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "look it up"})
	if err != nil {
		t.Fatal(err)
	}
	run, err := runs.Get(context.Background(), res.TraceID)
	if err != nil {
		t.Fatal(err)
	}
	if len(run.ToolCalls) != 1 || run.ToolCalls[0].TookMS < 25 || run.ToolCalls[0].TookMS > 5000 {
		t.Fatalf("the run record's tool calls: %+v, want one that took about 30 ms", run.ToolCalls)
	}
}
