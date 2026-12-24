package dashboard

import (
	"context"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"

	"tenant/internal/agent"
	"tenant/internal/memory/working"
	"tenant/internal/model"
	"tenant/internal/model/backend/echo"
)

type countedEcho struct {
	*echo.Backend
	prompt atomic.Int64
}

func (c *countedEcho) Generate(ctx context.Context, req model.GenerateRequest) (*model.GenerateResponse, error) {
	resp, err := c.Backend.Generate(ctx, req)
	if err == nil {
		c.prompt.Store(int64(resp.Usage.PromptTokens))
	}
	return resp, err
}

func (c *countedEcho) GenerateStream(ctx context.Context, req model.GenerateRequest) (<-chan model.StreamChunk, error) {
	if _, err := c.Generate(ctx, req); err != nil {
		return nil, err
	}
	return c.Backend.GenerateStream(ctx, req)
}

func TestChatContext_EchoBackendTotalIsItsPromptCount(t *testing.T) {
	counted := &countedEcho{Backend: &echo.Backend{}}
	reg, err := model.NewRegistry("")
	if err != nil {
		t.Fatal(err)
	}
	router := model.NewRouter(reg, slog.Default())
	router.RegisterBackend("vllm", func(context.Context, model.Profile, *slog.Logger) (any, error) { return counted, nil })
	ag, err := agent.New(agent.Config{AgentID: "a", Router: router, Working: working.New(), Tools: agent.NewStaticRegistry(),
		Dispatcher: agent.DispatcherFunc(func(context.Context, model.ToolCall) (string, bool, error) { return "", false, nil })})
	if err != nil {
		t.Fatal(err)
	}
	s := New(Config{}, ag, &fakeTools{}, nil, nil, nil)
	s.SetChat(ChatControl{Context: ag.ContextReport})
	says(t, "before any message", get(t, s, "/chat").Body.String(), noneSent)
	if _, err := ag.Turn(context.Background(), agent.TurnRequest{UserQuery: strings.Repeat("how full is it now? ", 300)}); err != nil {
		t.Fatal(err)
	}
	if counted.prompt.Load() == 0 {
		t.Fatal("the backend was never asked")
	}
	says(t, "after one message", get(t, s, "/chat").Body.String(), `<div class="ctx-total">`+thousands(counted.prompt.Load())+" of ")
}
