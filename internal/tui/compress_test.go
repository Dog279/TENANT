package tui

import (
	"context"
	"log/slog"
	"strings"
	"testing"

	"tenant/internal/agent"
	"tenant/internal/memory/working"
	modelpkg "tenant/internal/model"
)

type blockedCompactor struct{ started, release chan struct{} }

func (c blockedCompactor) Compact(_ context.Context, msgs []working.Message) ([]working.Message, bool, error) {
	close(c.started)
	<-c.release
	return msgs, false, nil
}

func TestCompress_SaysTheAgentIsBusy(t *testing.T) {
	reg, err := modelpkg.NewRegistry("")
	if err != nil {
		t.Fatal(err)
	}
	c := blockedCompactor{make(chan struct{}), make(chan struct{})}
	ag, err := agent.New(agent.Config{AgentID: "a", Router: modelpkg.NewRouter(reg, slog.Default()), Working: working.New(),
		Tools: agent.NewStaticRegistry(), Compactor: c,
		Dispatcher: agent.DispatcherFunc(func(context.Context, modelpkg.ToolCall) (string, bool, error) { return "", false, nil })})
	if err != nil {
		t.Fatal(err)
	}
	m := newBareModel()
	m.ctx = context.Background()
	m.cfg.Agent = ag
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		_, _, _, _ = ag.CompactNow(context.Background())
	}()
	<-c.started
	m.Update(slashCompress(m, "/compress")())
	if last := m.msgs[len(m.msgs)-1].content; !strings.Contains(last, "compaction failed: a task is still running") {
		t.Errorf("/compress while the agent is busy: %q", last)
	}
	close(c.release)
	<-ended
}
