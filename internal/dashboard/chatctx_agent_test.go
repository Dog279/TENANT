package dashboard

import (
	"context"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"tenant/internal/agent"
	"tenant/internal/cmdreg"
	"tenant/internal/memory/working"
	"tenant/internal/model"
	"tenant/internal/model/backend/echo"
	"tenant/internal/model/testllm"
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

func figure(t *testing.T, page, before, after string) int {
	t.Helper()
	_, rest, ok := strings.Cut(page, before)
	digits, _, end := strings.Cut(rest, after)
	n, err := strconv.Atoi(strings.ReplaceAll(digits, ",", ""))
	if !ok || !end || err != nil {
		t.Fatalf("no figure between %q and %q (%v) in:\n%s", before, after, err, page)
	}
	return n
}

func TestChatContext_DropsRightAfterClearCompactAndNew(t *testing.T) {
	const row = "Conversation</dt><dd>"
	fake := testllm.New()
	fake.GenerateFn = func(context.Context, model.GenerateRequest) (*model.GenerateResponse, error) {
		return &model.GenerateResponse{Text: strings.Repeat("a long answer ", 400), Usage: model.Usage{PromptTokens: 40000}}, nil
	}
	summary := func(_ context.Context, msgs []working.Message) ([]working.Message, bool, error) {
		return []working.Message{{Role: "user", Content: "in short", Kind: "compaction-summary", Timestamp: time.Now()}}, true, nil
	}
	clearForm := func(t *testing.T, s *Server) {
		sendForm(s.served(), http.MethodPost, "/chat/clear", url.Values{"confirm": {"yes"}}, here)
	}
	for _, tc := range []struct {
		name  string
		slow  bool
		press func(*testing.T, *Server)
	}{
		{"the New conversation button", false, clearForm},
		{"typed /new", false, func(t *testing.T, s *Server) { typed(t, s, "/new", here) }},
		{"the Compact button", true, func(_ *testing.T, s *Server) { pressCompact(s) }},
		{"typed /compact", true, func(t *testing.T, s *Server) { typed(t, s, "/compact", here) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ag, _ := compactingAgent(t, fake, summary)
			s, events := listServer(t, ag, cmdreg.ChatHost{})
			s.SetChat(ChatControl{Context: ag.ContextReport, Commands: cmdreg.ChatHost{Compact: ag.CompactNow}})
			for _, q := range []string{"first", "second"} {
				if _, err := ag.Turn(context.Background(), agent.TurnRequest{UserQuery: q}); err != nil {
					t.Fatal(err)
				}
			}
			cs := newChatStream()
			full := rawTick(s, cs)
			was, used := figure(t, full, row, "</dd>"), figure(t, full, `<div class="ctx-total">`, " of ")
			if used != 40000 || was == 0 {
				t.Fatalf("before: %d used, conversation %d", used, was)
			}
			tc.press(t, s)
			if tc.slow {
				if got := commandResult(t, events); !strings.HasPrefix(got, "compacted the conversation: 4 → 1") {
					t.Fatalf("the result: %q", got)
				}
			}
			after := rawTick(s, cs)
			now := figure(t, after, row, "</dd>")
			if about := figure(t, after, `<div class="ctx-total">About `, " of "); about >= used || now >= was {
				t.Errorf("after: about %d of %d, conversation %d of %d", about, used, now, was)
			}
			if tc.slow {
				says(t, "after a compaction", after, "Last compacted")
			} else if now != 0 {
				t.Errorf("an emptied conversation holds %d tokens", now)
			}
		})
	}
}
