package tui

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"tenant/internal/agent"
	"tenant/internal/memory/working"
	modelpkg "tenant/internal/model"
	"tenant/internal/model/testllm"
)

func TestClear_SaysATurnFromElsewhereIsRunning(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	fake := testllm.New()
	fake.GenerateFn = func(context.Context, modelpkg.GenerateRequest) (*modelpkg.GenerateResponse, error) {
		close(started)
		<-release
		return &modelpkg.GenerateResponse{Text: "done"}, nil
	}
	reg, err := modelpkg.NewRegistry("")
	if err != nil {
		t.Fatal(err)
	}
	router := modelpkg.NewRouter(reg, slog.Default())
	router.RegisterBackend("vllm", func(context.Context, modelpkg.Profile, *slog.Logger) (any, error) { return fake, nil })
	w := working.New()
	ag, err := agent.New(agent.Config{AgentID: "a", Router: router, Working: w, Tools: agent.NewStaticRegistry(),
		Dispatcher: agent.DispatcherFunc(func(context.Context, modelpkg.ToolCall) (string, bool, error) { return "", false, nil })})
	if err != nil {
		t.Fatal(err)
	}
	m := newBareModel()
	m.cfg.Agent = ag
	m.msgs = append(m.msgs, chatMsg{role: "user", content: "earlier"})
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		_, _ = ag.Turn(context.Background(), agent.TurnRequest{UserQuery: "from the dashboard", RouteSurface: agent.RouteSurfaceDashboard})
	}()
	<-started
	m.handleSlash("/clear")
	if last := m.msgs[len(m.msgs)-1].content; !strings.Contains(last, "not started: a turn is running") || !slices.ContainsFunc(m.msgs, func(c chatMsg) bool { return c.content == "earlier" }) || w.Len() != 1 {
		t.Errorf("during a turn: %q, %d messages, screen %+v", last, w.Len(), m.msgs)
	}
	close(release)
	<-ended
	m.handleSlash("/clear")
	if last := m.msgs[len(m.msgs)-1].content; !strings.Contains(last, "started a new conversation; 2 message(s) left the context") || w.Len() != 0 {
		t.Errorf("after the turn: %q, %d messages left", last, w.Len())
	}
}
