package tui

import (
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"tenant/internal/agent"
	"tenant/internal/memory/compress"
	"tenant/internal/memory/working"
	modelpkg "tenant/internal/model"
)

type compactorFunc func(context.Context, []working.Message) ([]working.Message, bool, error)

func (f compactorFunc) Compact(ctx context.Context, msgs []working.Message) ([]working.Message, bool, error) {
	return f(ctx, msgs)
}

func toSummary(context.Context, []working.Message) ([]working.Message, bool, error) {
	return []working.Message{{Role: "user", Content: "the summary", Kind: compress.KindCompactionSummary,
		Meta: map[string]any{"source_msg_count": 3}}}, true, nil
}

func untilCancelled(ctx context.Context, msgs []working.Message) ([]working.Message, bool, error) {
	select {
	case <-ctx.Done():
		return msgs, false, ctx.Err()
	case <-time.After(10 * time.Second):
		return msgs, false, nil
	}
}

func chatModel(t *testing.T, c compactorFunc) (*model, *working.Set) {
	t.Helper()
	reg, err := modelpkg.NewRegistry("")
	if err != nil {
		t.Fatal(err)
	}
	w := working.New()
	for _, s := range []string{"one", "two", "three"} {
		w.Append(working.Message{Role: "user", Content: s})
	}
	ag, err := agent.New(agent.Config{AgentID: "a", Router: modelpkg.NewRouter(reg, slog.Default()), Working: w,
		Tools: agent.NewStaticRegistry(), Compactor: c,
		Dispatcher: agent.DispatcherFunc(func(context.Context, modelpkg.ToolCall) (string, bool, error) { return "", false, nil })})
	if err != nil {
		t.Fatal(err)
	}
	return newModel(context.Background(), Config{Agent: ag, AgentID: "a", Backend: "b", Model: "c"}), w
}

func lastSaid(m *model) string {
	if len(m.msgs) == 0 {
		return ""
	}
	return m.msgs[len(m.msgs)-1].content
}

func wantSaid(t *testing.T, m *model, what, want string) {
	t.Helper()
	if got := lastSaid(m); got != want {
		t.Errorf("%s: %q, want %q", what, got, want)
	}
}

func runSlow(t *testing.T, m *model, line, start, want string) {
	t.Helper()
	cmd := m.handleSlash(line)
	wantSaid(t, m, line+" starts", start)
	if cmd == nil {
		t.Fatalf("%s returned no command", line)
	}
	msg, ok := cmd().(slowDoneMsg)
	if !ok {
		t.Fatalf("%s did not end in a slowDoneMsg", line)
	}
	m.Update(msg)
	wantSaid(t, m, line+" ends", want)
	if m.slowCancel != nil {
		t.Errorf("%s ended and still counts as running", line)
	}
}

func TestSharedCommandsRunInTheTerminal(t *testing.T) {
	m, w := chatModel(t, toSummary)
	m.busy = true
	if cmd := m.handleSlash("/compress"); cmd != nil || m.slowCancel != nil || w.Len() != 3 {
		t.Errorf("/compress during a task started something: %d messages", w.Len())
	}
	wantSaid(t, m, "/compress during a task", "not compacted: a task is still running. Try again when it's done.")
	m.handleSlash("/clear")
	wantSaid(t, m, "/clear during a task", "can't start a new conversation mid-turn — let it finish or /cancel first")
	m.busy = false

	runSlow(t, m, "/expand", "reading what the last summary replaced…", "nothing has been compacted yet")
	runSlow(t, m, "/compress", "compacting the conversation…", "compacted the conversation: 3 → 1 messages")
	runSlow(t, m, "/expand", "reading what the last summary replaced…",
		"what the last summary replaced: 3 messages, the whole session (source: working)\n(no archived messages were found for this span)")

	m.handleSlash("/who")
	wantSaid(t, m, "/who", "agent:    a\nbackend:  b\nmodel:    c")
	m.handleSlash("/img")
	wantSaid(t, m, "/img", "usage: /image <path>   (or press Ctrl+V to paste an image; Alt+V on Windows)")
	m.handleSlash("/?")
	plain, styled := renderHelpIndex()
	wantSaid(t, m, "/?", termText(plain))
	if m.msgs[len(m.msgs)-1].rendered != styledText(styled) {
		t.Error("/? lost the styled help")
	}
	m.handleSlash("/help session")
	if !strings.Contains(lastSaid(m), "/clear, /new") {
		t.Errorf("/help session does not list /new: %q", lastSaid(m))
	}

	for _, name := range []string{"/clear", "/new"} {
		w.Replace([]working.Message{{Role: "user", Content: "hi"}})
		m.msgs = append(m.msgs, chatMsg{role: "user", content: "hi"})
		m.handleSlash(name)
		wantSaid(t, m, name, "started a new conversation; 1 message(s) left the context. Facts, episodes and the archive are kept, and your agent may still recall the earlier one.")
		if w.Len() != 0 || len(m.msgs) != 1 {
			t.Errorf("%s left %d messages and %d lines", name, w.Len(), len(m.msgs))
		}
	}
}

func TestEscStopsASlowCommand(t *testing.T) {
	esc := tea.KeyMsg{Type: tea.KeyEsc}
	start := func(m *model) chan tea.Msg {
		cmd := m.handleSlash("/compress")
		if cmd == nil {
			t.Fatalf("/compress did not start: %q", lastSaid(m))
		}
		done := make(chan tea.Msg, 1)
		go func() { done <- cmd() }()
		return done
	}

	m, w := chatModel(t, untilCancelled)
	done := start(m)
	if cmd := m.handleSlash("/expand"); cmd != nil {
		t.Error("a second slow command started")
	}
	wantSaid(t, m, "a second slow command", "not run: another command is still running. Esc stops it.")
	lines := len(m.msgs)
	m.Update(esc)
	if len(m.msgs) != lines || m.interrupted {
		t.Errorf("Esc printed %q, interrupted %v", lastSaid(m), m.interrupted)
	}
	if cmd := m.handleSlash("/compress"); cmd != nil {
		t.Error("a slow command started before the stopped one ended")
	}
	m.Update(<-done)
	wantSaid(t, m, "the stopped command", "stopped: nothing was changed")
	if m.slowCancel != nil || w.Len() != 3 {
		t.Errorf("after the stop: running %v, %d messages", m.slowCancel != nil, w.Len())
	}
	m.Update(esc)
	wantSaid(t, m, "Esc with nothing running", "type /exit to quit (Ctrl-C and Esc won't close the app)")
	m.handleSlash("/clear")
	if w.Len() != 0 {
		t.Errorf("/clear after the stop: %q", lastSaid(m))
	}

	w.Append(working.Message{Role: "user", Content: "again"})
	done = start(m)
	task, cancel := context.WithCancel(context.Background())
	m.busy, m.turnCancel = true, cancel
	m.Update(esc)
	if task.Err() == nil || !m.interrupted {
		t.Error("Esc during a task did not stop the task")
	}
	m.Update(<-done)
	wantSaid(t, m, "the command stopped with the task", "stopped: nothing was changed")
}
