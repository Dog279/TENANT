package dashboard

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tenant/internal/agent"
	"tenant/internal/memory/archive"
	"tenant/internal/memory/working"
	"tenant/internal/model"
	"tenant/internal/model/testllm"
)

func newArchivedAgent(t *testing.T, fake *testllm.Fake, dir string, w *working.Set) *agent.Agent {
	t.Helper()
	reg, err := model.NewRegistry("")
	if err != nil {
		t.Fatal(err)
	}
	router := model.NewRouter(reg, slog.Default())
	router.RegisterBackend("vllm", func(context.Context, model.Profile, *slog.Logger) (any, error) { return fake, nil })
	ag, err := agent.New(agent.Config{AgentID: "a", Router: router, Working: w, Archive: archive.NewWriter(dir), Tools: agent.NewStaticRegistry(),
		Dispatcher: agent.DispatcherFunc(func(context.Context, model.ToolCall) (string, bool, error) { return "", false, nil })})
	if err != nil {
		t.Fatal(err)
	}
	return ag
}

func TestChatClear_GivesTwoSessionsInTwoFiles(t *testing.T) {
	started, release := make(chan struct{}, 2), make(chan struct{})
	fake := testllm.New()
	fake.GenerateFn = func(context.Context, model.GenerateRequest) (*model.GenerateResponse, error) {
		started <- struct{}{}
		<-release
		return &model.GenerateResponse{Text: "done", FinishReason: "stop"}, nil
	}
	dir := t.TempDir()
	ag := newArchivedAgent(t, fake, dir, working.New())
	s := New(Config{}, ag, &fakeTools{}, nil, nil, nil)
	press := func() string {
		return sendForm(s.Handler(), http.MethodPost, "/chat/clear", url.Values{"confirm": {"yes"}},
			func(r *http.Request) { r.Header.Set("Datastar-Request", "true") }).Body.String()
	}
	files := func() []string {
		t.Helper()
		paths, err := filepath.Glob(filepath.Join(archive.ArchiveDir(dir), "*", "*.jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		return paths
	}
	ask := func(query string) error {
		_, err := ag.Turn(context.Background(), agent.TurnRequest{UserQuery: query, RouteSurface: agent.RouteSurfaceDashboard})
		return err
	}

	first := ag.SessionID()
	ended := make(chan error, 1)
	go func() { ended <- ask("about apples") }()
	<-started
	if body := press(); !strings.Contains(body, "Not started") || ag.SessionID() != first || len(files()) != 1 {
		t.Errorf("a clear during a turn: session %q (was %q), files %v\n%s", ag.SessionID(), first, files(), body)
	}
	close(release)
	if err := <-ended; err != nil {
		t.Fatal(err)
	}
	if body := press(); !strings.Contains(body, "Started a new conversation.") || ag.SessionID() == first {
		t.Fatalf("after the turn: session %q (was %q)\n%s", ag.SessionID(), first, body)
	}
	if err := ask("about bridges"); err != nil {
		t.Fatal(err)
	}
	if got := files(); len(got) != 2 {
		t.Errorf("archive files = %v, want two", got)
	}
}

type archivedChats struct {
	ix *archive.SessionIndex
	ag *agent.Agent
}

func (c archivedChats) Sessions() ([]ChatSession, error) {
	c.ix.SetResultCap(c.ag.ResultBytes())
	list, err := c.ix.List(chatSessionsShown)
	size := c.ag.Continuation(context.Background())
	rows := make([]ChatSession, 0, len(list))
	for _, i := range list {
		rows = append(rows, ChatSession{ID: i.ID, Title: i.Title, Used: i.LastUsed, Messages: i.Messages, Tokens: size(i), Current: i.ID == c.ag.SessionID()})
	}
	return rows, err
}

func (c archivedChats) Rename(id, title string) error { return c.ix.Rename(id, title) }

func TestChatSessionOpen_WithTheRealAgent(t *testing.T) {
	var started, release chan struct{}
	fake := testllm.New()
	fake.GenerateFn = func(context.Context, model.GenerateRequest) (*model.GenerateResponse, error) {
		if started != nil {
			close(started)
			<-release
		}
		return &model.GenerateResponse{Text: "noted", FinishReason: "stop"}, nil
	}
	dir, w := t.TempDir(), working.New()
	ag := newArchivedAgent(t, fake, dir, w)
	s := withSession(New(Config{}, ag, &fakeTools{}, nil, nil, nil))
	s.SetTranscript(w.Messages)
	s.SetChatSessions(archivedChats{archive.NewSessionIndex(archive.NewWriter(dir), "a"), ag})
	ask := func(query string) string {
		t.Helper()
		if _, err := ag.Turn(context.Background(), agent.TurnRequest{UserQuery: query, RouteSurface: agent.RouteSurfaceDashboard}); err != nil {
			t.Fatal(err)
		}
		prompt, err := json.Marshal(fake.Generated[len(fake.Generated)-1])
		if err != nil {
			t.Fatal(err)
		}
		return string(prompt)
	}
	open := func(id string) string { return pressOpen(s, id, and(here, datastar)).Body.String() }

	ask("about apples")
	a := ag.SessionID()
	sendForm(s.Handler(), http.MethodPost, "/chat/clear", url.Values{"confirm": {"yes"}}, and(here, datastar))
	ask("about bridges")
	b := ag.SessionID()
	if a == b {
		t.Fatal("the clear started no session")
	}
	for _, step := range []struct{ id, own, other, next string }{
		{a, "about apples", "about bridges", "more on fruit"},
		{b, "about bridges", "about apples", "more on spans"},
	} {
		if body := open(step.id); !strings.Contains(body, chatSessionOpened) || !strings.Contains(body, step.own) || strings.Contains(body, step.other) || ag.SessionID() != step.id {
			t.Fatalf("opening the one %s, session %q:\n%s", step.own, ag.SessionID(), body)
		}
		if prompt := ask(step.next); !strings.Contains(prompt, step.own) || strings.Contains(prompt, step.other) || !strings.Contains(prompt, step.next) {
			t.Errorf("the prompt after opening the one %s:\n%s", step.own, prompt)
		}
	}

	started, release = make(chan struct{}), make(chan struct{})
	ended := make(chan error, 1)
	go func() {
		_, err := ag.Turn(context.Background(), agent.TurnRequest{UserQuery: "a long task", RouteSurface: agent.RouteSurfaceDashboard})
		ended <- err
	}()
	<-started
	if body := open(a); !strings.Contains(body, chatSessionBusyNow) || strings.Contains(body, "#chat-log") || ag.SessionID() != b {
		t.Errorf("a click during a task, session %q:\n%s", ag.SessionID(), body)
	}
	close(release)
	if err := <-ended; err != nil {
		t.Fatal(err)
	}

	for id, want := range map[string][2][]string{
		a: {{"about apples", "more on fruit"}, {"about bridges", "more on spans", "a long task"}},
		b: {{"about bridges", "more on spans", "a long task"}, {"about apples", "more on fruit"}},
	} {
		paths, err := filepath.Glob(filepath.Join(archive.ArchiveDir(dir), "*", id+".jsonl"))
		if err != nil || len(paths) != 1 {
			t.Fatalf("files of %s = %q, %v", id, paths, err)
		}
		lines, err := os.ReadFile(paths[0])
		if err != nil {
			t.Fatal(err)
		}
		for _, own := range want[0] {
			if !strings.Contains(string(lines), own) {
				t.Errorf("%s lacks its own %q", id, own)
			}
		}
		for _, other := range want[1] {
			if strings.Contains(string(lines), other) {
				t.Errorf("%s holds the other conversation's %q", id, other)
			}
		}
	}
}
