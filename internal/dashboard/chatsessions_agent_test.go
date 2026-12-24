package dashboard

import (
	"context"
	"log/slog"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"tenant/internal/agent"
	"tenant/internal/memory/archive"
	"tenant/internal/memory/working"
	"tenant/internal/model"
	"tenant/internal/model/testllm"
)

func newArchivedAgent(t *testing.T, fake *testllm.Fake, dir string) *agent.Agent {
	t.Helper()
	reg, err := model.NewRegistry("")
	if err != nil {
		t.Fatal(err)
	}
	router := model.NewRouter(reg, slog.Default())
	router.RegisterBackend("vllm", func(context.Context, model.Profile, *slog.Logger) (any, error) { return fake, nil })
	ag, err := agent.New(agent.Config{AgentID: "a", Router: router, Working: working.New(), Archive: archive.NewWriter(dir), Tools: agent.NewStaticRegistry(),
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
	ag := newArchivedAgent(t, fake, dir)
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
	if body := press(); !strings.Contains(body, "Not cleared") || ag.SessionID() != first || len(files()) != 1 {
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
