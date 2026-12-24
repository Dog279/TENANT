package agent_test

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"testing"

	"tenant/internal/agent"
	"tenant/internal/logs/event/eventtest"
	"tenant/internal/model"
)

func stepCacheLines(t *testing.T, rec *eventtest.Recorder) []string {
	t.Helper()
	var lines []string
	for _, e := range rec.Events() {
		if e.Provider != "turns" || e.ID != 1007 {
			continue
		}
		lines = append(lines, e.Msg)
		named := false
		for _, f := range e.Data {
			named = named || f.Key == "agent" && fmt.Sprint(f.Value) == "test-agent"
		}
		if !named {
			t.Errorf("%q does not name its agent: %+v", e.Msg, e.Data)
		}
	}
	return lines
}

func TestTurn_LogsCachedPromptTokensPerStep(t *testing.T) {
	tools := []model.ToolSpec{{Name: "echo", Parameters: json.RawMessage(`{}`)}}
	for name, tc := range map[string]struct {
		reported bool
		want     []string
	}{
		"reported": {true, []string{
			"Step 1: 0 of 1000 prompt tokens came from the model server's cache",
			"Step 2: 992 of 1100 prompt tokens came from the model server's cache",
		}},
		"not reported": {false, nil},
	} {
		t.Run(name, func(t *testing.T) {
			rec := eventtest.Capture(t)
			a, fake, _, _ := buildAgentFull(t, model.Profile{}, tools, dispatchOK("ok"), nil, nil)
			fake.GenerateFn = func(context.Context, model.GenerateRequest) (*model.GenerateResponse, error) {
				if len(fake.Generated) == 1 {
					return &model.GenerateResponse{
						ToolCalls: []model.ToolCall{{ID: "c1", Name: "echo", Arguments: json.RawMessage(`{}`)}},
						Usage:     model.Usage{PromptTokens: 1000, CompletionTokens: 10, CacheReported: tc.reported},
					}, nil
				}
				u := model.Usage{PromptTokens: 1100, CompletionTokens: 10}
				if tc.reported {
					u.CachedTokens, u.CacheReported = 992, true
				}
				return &model.GenerateResponse{Text: "done", FinishReason: "stop", Usage: u}, nil
			}
			res, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "q"})
			if err != nil || res.Response != "done" {
				t.Fatalf("Turn = %+v, %v", res, err)
			}
			if got := stepCacheLines(t, rec); !slices.Equal(got, tc.want) {
				t.Errorf("turns/1007 lines = %q, want %q", got, tc.want)
			}
		})
	}

	t.Run("streamed", func(t *testing.T) {
		rec := eventtest.Capture(t)
		a, fake, _, _ := buildAgentFull(t, model.Profile{}, nil, dispatchOK("ok"), nil, nil, func(c *agent.Config) { c.Stream = true })
		fake.GenerateStreamFn = func(context.Context, model.GenerateRequest) (<-chan model.StreamChunk, error) {
			ch := make(chan model.StreamChunk, 2)
			ch <- model.StreamChunk{Delta: "done"}
			ch <- model.StreamChunk{FinishReason: "stop", Usage: &model.Usage{PromptTokens: 500, CachedTokens: 480, CacheReported: true}}
			close(ch)
			return ch, nil
		}
		if _, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "q"}); err != nil {
			t.Fatal(err)
		}
		want := []string{"Step 1: 480 of 500 prompt tokens came from the model server's cache"}
		if got := stepCacheLines(t, rec); !slices.Equal(got, want) {
			t.Errorf("turns/1007 lines = %q, want %q", got, want)
		}
	})
}
