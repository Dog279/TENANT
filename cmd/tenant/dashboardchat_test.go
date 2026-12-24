package main

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"testing"

	"tenant/internal/agent"
	"tenant/internal/memory/episodic"
	"tenant/internal/memory/working"
	"tenant/internal/model"
)

func TestDashChatWhoami(t *testing.T) {
	dir := t.TempDir()
	mc := &modelControl{cfgDir: dir}
	ask := func(c *commonFlags, want [3]string) {
		t.Helper()
		id, backend, name := whoami(c, mc)()
		if got := [3]string{id, backend, name}; got != want {
			t.Errorf("whoami = %q, want %q", got, want)
		}
	}
	ask(&commonFlags{agent: "main", backend: "echo", vllmModel: "ignored"}, [3]string{"main", "echo", "echo"})
	ask(&commonFlags{agent: "main", backend: "vllm"}, [3]string{"main", "vllm", "vllm"})
	c := &commonFlags{agent: "main", backend: "vllm", vllmModel: "launch-model"}
	ask(c, [3]string{"main", "vllm", "launch-model"})

	lc := &launchConfig{Provider: "one", Providers: map[string]*providerConfig{
		"one": {Kind: "vllm", Model: "first-model"}, "two": {Kind: "vllm", Model: "second-model"},
	}}
	for name, want := range map[string]string{"one": "first-model", "two": "second-model"} {
		lc.Provider = name
		if err := lc.Save(dir); err != nil {
			t.Fatal(err)
		}
		ask(c, [3]string{"main", "vllm", want})
	}
}

type idleCompactor struct{}

func (idleCompactor) Compact(_ context.Context, msgs []working.Message) ([]working.Message, bool, error) {
	return msgs, false, nil
}

func TestDashChat_WiresEachCommand(t *testing.T) {
	ctx := context.Background()
	es, err := episodic.Open(filepath.Join(t.TempDir(), "e.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer es.Close()
	if _, err := es.Insert(ctx, &episodic.Episode{AgentID: "main", Prompt: "p", Response: "r", EmbedderID: "x", Embedding: []float32{1, 0}}); err != nil {
		t.Fatal(err)
	}
	c := &commonFlags{backend: "echo", agent: "main", cfgDir: t.TempDir(), dataDir: t.TempDir()}
	mc := &modelControl{cfgDir: c.cfgDir, dataDir: c.dataDir, agentID: c.agent}
	chat := dashChat(c, &pluginFlags{}, newEchoAgentForAdd(t), mc, es)

	for _, mark := range []struct {
		press func() (string, error)
		want  string
	}{{chat.Commands.Ack, episodic.FeedbackAck}, {chat.Commands.Undo, episodic.FeedbackUndo}} {
		if _, err := mark.press(); err != nil {
			t.Fatal(err)
		}
		if eps, err := es.Recent(ctx, "main", 1); err != nil || len(eps) != 1 || eps[0].UserFeedback != mark.want {
			t.Errorf("the episode is %+v (%v), want feedback %q", eps, err, mark.want)
		}
	}
	if chat.Commands.Compact != nil {
		t.Error("Compact is offered without a compactor")
	}
	if text, err := chat.Commands.Expand(ctx); text != "" || err != nil {
		t.Errorf("Expand on a fresh agent: %q, %v", text, err)
	}
	if id, backend, _ := chat.Commands.Whoami(); id != "main" || backend != "echo" {
		t.Errorf("Whoami: %q %q", id, backend)
	}
	if chat.Context == nil || chat.Context() != (agent.ContextReport{}) {
		t.Error("Context is not the agent's, or is not empty before any request")
	}

	r, err := buildRouter(c, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	ag, err := agent.New(agent.Config{AgentID: "main", Router: r, Working: working.New(), Tools: agent.NewStaticRegistry(), Compactor: idleCompactor{},
		Dispatcher: agent.DispatcherFunc(func(context.Context, model.ToolCall) (string, bool, error) { return "", false, nil })})
	if err != nil {
		t.Fatal(err)
	}
	compact := dashChat(c, &pluginFlags{}, ag, mc, es).Commands.Compact
	if compact == nil {
		t.Fatal("Compact is not offered with a compactor")
	}
	if before, after, busy, err := compact(ctx); before != 0 || after != 0 || busy || err != nil {
		t.Errorf("Compact on a fresh agent: %d, %d, %v, %v", before, after, busy, err)
	}
}
