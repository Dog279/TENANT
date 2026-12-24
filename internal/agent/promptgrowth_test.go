package agent_test

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"tenant/internal/agent"
	"tenant/internal/model"
)

func TestTurn_RequestsOnlyGrowAtTheEnd(t *testing.T) {
	for _, c := range []struct {
		name         string
		fold, recall bool
	}{
		{"tool steps", false, false},
		{"a folded message", true, false},
		{"recalled memory", false, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			tools := []model.ToolSpec{{Name: "echo", Parameters: json.RawMessage(`{}`)}}
			a, fake, _, _ := buildAgentFull(t, model.Profile{}, tools, dispatchOK("ok"), nil, nil)
			if c.recall {
				fake.GenerateFn = func(context.Context, model.GenerateRequest) (*model.GenerateResponse, error) {
					return &model.GenerateResponse{Text: "noted"}, nil
				}
				if _, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "q"}); err != nil {
					t.Fatal(err)
				}
			}
			var reqs []model.GenerateRequest
			fake.GenerateFn = func(_ context.Context, req model.GenerateRequest) (*model.GenerateResponse, error) {
				reqs = append(reqs, model.GenerateRequest{Messages: append([]model.Message(nil), req.Messages...), Tools: append([]model.ToolSpec(nil), req.Tools...)})
				if c.fold && len(reqs) == 2 {
					a.Interject("also say hi")
				}
				if len(reqs) <= 3 {
					return &model.GenerateResponse{ToolCalls: []model.ToolCall{{ID: "c", Name: "echo", Arguments: json.RawMessage(`{}`)}}}, nil
				}
				return &model.GenerateResponse{Text: "done"}, nil
			}
			if _, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "q"}); err != nil {
				t.Fatal(err)
			}
			if len(reqs) < 4 {
				t.Fatalf("%d requests", len(reqs))
			}
			recalled := 0
			for i := 1; i < len(reqs); i++ {
				head, memory := splitMemory(reqs[i-1].Messages)
				next := reqs[i].Messages
				if !reflect.DeepEqual(reqs[i].Tools, reqs[i-1].Tools) {
					t.Errorf("request %d: the tools changed", i+1)
				}
				if len(next) < len(head) || !reflect.DeepEqual(next[:len(head)], head) {
					t.Errorf("request %d does not start with request %d's messages (%d vs %d)", i+1, i, len(next), len(head))
				}
				if memory == nil {
					continue
				}
				recalled++
				if _, again := splitMemory(next); again == nil || !reflect.DeepEqual(*again, *memory) {
					t.Errorf("request %d: the recalled memory is not the last message, or its text changed", i+1)
				}
			}
			if c.recall && recalled == 0 {
				t.Fatal("no request carried recalled memory, so this case tested nothing")
			}
			if c.fold && !slices.ContainsFunc(reqs[len(reqs)-1].Messages, func(m model.Message) bool { return strings.Contains(m.Content, "also say hi") }) {
				t.Fatal("no request carried the folded message, so this case tested nothing")
			}
		})
	}
}

func splitMemory(msgs []model.Message) ([]model.Message, *model.Message) {
	if n := len(msgs); n > 0 && msgs[n-1].Role == "user" && strings.Contains(msgs[n-1].Content, "<memory-context>") {
		return msgs[:n-1], &msgs[n-1]
	}
	return msgs, nil
}
