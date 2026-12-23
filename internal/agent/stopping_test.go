package agent_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"tenant/internal/agent"
	"tenant/internal/memory/archive"
	"tenant/internal/model"
)

func TestStoppingSkipsSalvage(t *testing.T) {
	for _, stopping := range []bool{true, false} {
		dir := t.TempDir()
		ctx, cancel := context.WithCancel(context.Background())
		cut := agent.DispatcherFunc(func(context.Context, model.ToolCall) (string, bool, error) {
			cancel()
			return "ok", false, nil
		})
		a, fake, _, _ := buildAgentFull(t, model.Profile{}, []model.ToolSpec{{Name: "search"}}, cut, nil, nil, func(c *agent.Config) {
			c.Archive = archive.NewWriter(dir)
			if stopping {
				c.Stopping = func() bool { return true }
			}
		})
		fake.GenerateFn = func(_ context.Context, _ model.GenerateRequest) (*model.GenerateResponse, error) {
			return &model.GenerateResponse{
				ToolCalls:    []model.ToolCall{{ID: "x", Name: "search", Arguments: json.RawMessage(`{}`)}},
				FinishReason: "tool_calls",
			}, nil
		}
		res, err := a.Turn(ctx, agent.TurnRequest{UserQuery: "x"})
		if err != nil {
			t.Fatalf("stopping=%v: Turn: %v", stopping, err)
		}
		if stopping {
			if !errors.Is(res.Error, context.Canceled) || res.Truncated || len(fake.Generated) != 1 {
				t.Errorf("stopping: Error = %v, Truncated = %v, planner calls = %d; want the cancel, no salvage", res.Error, res.Truncated, len(fake.Generated))
			}
		} else if res.Error != nil || !res.Truncated || len(fake.Generated) != 3 {
			t.Errorf("not stopping: Error = %v, Truncated = %v, planner calls = %d; want the salvage answer, asked for with the tools and once more without", res.Error, res.Truncated, len(fake.Generated))
		}
		interrupted := false
		for e, err := range archive.NewReader(dir).Stream(archive.Filter{}) {
			if err != nil {
				t.Fatal(err)
			}
			if e.Metadata["kind"] == "turn_interrupted" {
				interrupted = e.Role == "system" && e.Metadata["reason"] == "stop" && e.Metadata["tools_run"] == float64(1)
			}
		}
		if interrupted != stopping {
			t.Errorf("stopping=%v: archive has a turn_interrupted event: %v", stopping, interrupted)
		}
	}
}
