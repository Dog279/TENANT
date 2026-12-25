package main

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"tenant/internal/agent"
	"tenant/internal/memory/working"
	"tenant/internal/model"
	"tenant/internal/model/testllm"
)

func TestRecall_ANewConversationRecallsEarlierResultsAgain(t *testing.T) {
	tool := buildRecallTool(t, stubEmbedder{vec: []float32{1, 0, 0, 0}})
	var got []string
	fake := testllm.New()
	recalled := false
	fake.GenerateFn = func(context.Context, model.GenerateRequest) (*model.GenerateResponse, error) {
		if recalled = !recalled; !recalled {
			return &model.GenerateResponse{Text: "done"}, nil
		}
		return &model.GenerateResponse{ToolCalls: []model.ToolCall{{ID: "r1", Name: "memory_recall",
			Arguments: json.RawMessage(`{"query":"golang","scope":"all"}`)}}}, nil
	}
	reg := agent.NewStaticRegistry()
	for _, spec := range tool.Tools() {
		reg.Register(spec)
	}
	ag, err := agent.New(agent.Config{AgentID: "main", SessionID: "one", Router: fleetTestRouter(t, fake), Working: working.New(),
		Tools: reg,
		Dispatcher: agent.DispatcherFunc(func(ctx context.Context, call model.ToolCall) (string, bool, error) {
			out, isErr, err := tool.Dispatch(ctx, call)
			got = append(got, out)
			return out, isErr, err
		})})
	if err != nil {
		t.Fatal(err)
	}
	ask := func() string {
		t.Helper()
		n := len(got)
		if _, err := ag.Turn(context.Background(), agent.TurnRequest{UserQuery: "what about golang?"}); err != nil {
			t.Fatal(err)
		}
		if len(got) != n+1 {
			t.Fatalf("memory_recall ran %d times in the task, want 1", len(got)-n)
		}
		return got[n]
	}
	holdsAll := func(out string) bool {
		return strings.Contains(out, "golang handle errors") && strings.Contains(out, "user writes golang daily") && strings.Contains(out, "channels")
	}
	if out := ask(); !holdsAll(out) {
		t.Fatalf("the first recall misses a match:\n%s", out)
	}
	if out := ask(); !strings.Contains(out, "no new memory found") {
		t.Errorf("the same conversation got a match twice:\n%s", out)
	}
	if _, cleared := ag.ClearContext(); !cleared {
		t.Fatal("not cleared")
	}
	if out := ask(); !holdsAll(out) {
		t.Errorf("a new conversation cannot recall what the earlier one looked up:\n%s", out)
	}
}

func TestRecall_SeenIsPerAgentAndCapped(t *testing.T) {
	tool := &recallTool{}
	main := agent.WithCaller(context.Background(), "main")
	relay := agent.WithCaller(context.Background(), "relay")
	if !tool.markNew(main, "ep:1") || tool.markNew(main, "ep:1") {
		t.Error("one agent's match is new once")
	}
	if !tool.markNew(relay, "ep:1") {
		t.Error("a match one agent saw is hidden from another")
	}
	for i := range 2 * maxRecallSeen {
		tool.markNew(main, "fact:"+strconv.Itoa(i))
	}
	if len(tool.seen) > maxRecallSeen {
		t.Errorf("%d matches are remembered, want at most %d", len(tool.seen), maxRecallSeen)
	}
}
