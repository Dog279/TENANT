package dashboard

import (
	"context"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"tenant/internal/agent"
	"tenant/internal/memory/working"
	"tenant/internal/model"
	"tenant/internal/model/testllm"
)

func TestChatClear_TerminalAppsDashboard(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	fake := testllm.New()
	fake.GenerateFn = func(context.Context, model.GenerateRequest) (*model.GenerateResponse, error) {
		close(started)
		<-release
		return &model.GenerateResponse{Text: "done"}, nil
	}
	reg, err := model.NewRegistry("")
	if err != nil {
		t.Fatal(err)
	}
	router := model.NewRouter(reg, slog.Default())
	router.RegisterBackend("vllm", func(context.Context, model.Profile, *slog.Logger) (any, error) { return fake, nil })
	w := working.New()
	ag, err := agent.New(agent.Config{AgentID: "a", Router: router, Working: w, Tools: agent.NewStaticRegistry(),
		Dispatcher: agent.DispatcherFunc(func(context.Context, model.ToolCall) (string, bool, error) { return "", false, nil })})
	if err != nil {
		t.Fatal(err)
	}
	s := New(Config{}, ag, &fakeTools{}, nil, nil, nil)
	if page := get(t, s, "/chat").Body.String(); !strings.Contains(page, `action="/chat/clear"`) || !strings.Contains(page, "New conversation") {
		t.Error("New conversation is not offered in the terminal app's dashboard")
	}
	press := func() string {
		return sendForm(s.Handler(), http.MethodPost, "/chat/clear", url.Values{"confirm": {"yes"}},
			func(r *http.Request) { r.Header.Set("Datastar-Request", "true") }).Body.String()
	}
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		_, _ = ag.Turn(context.Background(), agent.TurnRequest{UserQuery: "typed in the terminal", RouteSurface: agent.RouteSurfaceTUI})
	}()
	<-started
	if body := press(); !strings.Contains(body, "Not cleared: your agent is still answering.") || strings.Contains(body, "mode inner\ndata: selector #chat-log") || w.Len() != 1 {
		t.Errorf("during a turn: %d messages left\n%s", w.Len(), body)
	}
	close(release)
	<-ended
	if body := press(); !strings.Contains(body, "Started a new conversation.") || w.Len() != 0 {
		t.Errorf("after the turn: %d messages left\n%s", w.Len(), body)
	}
}
