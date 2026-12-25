package dashboard

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"tenant/internal/agent"
	"tenant/internal/memory/archive"
	"tenant/internal/memory/episodic"
	"tenant/internal/memory/working"
	"tenant/internal/model"
	"tenant/internal/model/testllm"
	"tenant/internal/uicomp"
)

const (
	chatEmptied = "data: mode inner\ndata: selector #chat-log:not(:has(#conv-"
	chatBoxKept = "datastar-patch-signals"
)

func typed(t *testing.T, s *Server, text string, set func(*http.Request)) string {
	t.Helper()
	body, err := json.Marshal(map[string]string{"text": text})
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", "/chat/send", strings.NewReader(string(body)))
	r.Header.Set("Content-Type", "application/json")
	if set != nil {
		set(r)
	}
	rec := httptest.NewRecorder()
	s.served().ServeHTTP(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("%q: HTTP %d: %s", text, rec.Code, rec.Body.String())
	}
	return rec.Body.String()
}

func commandServer(c *clearRunner) *Server {
	c.turns = make(chan string, 4)
	return withSession(New(Config{Addr: "127.0.0.1:9770", Auth: "s3cret"}, c, &fakeTools{}, nil, nil, nil))
}

func noTurn(t *testing.T, c *clearRunner, what string) {
	t.Helper()
	select {
	case q := <-c.turns:
		t.Errorf("%s: the model was sent %q", what, q)
	case <-time.After(150 * time.Millisecond):
	}
}

func sent(t *testing.T, c *clearRunner, want string) {
	t.Helper()
	select {
	case q := <-c.turns:
		if q != want {
			t.Errorf("the agent was sent %q, want %q", q, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("the agent was never sent %q", want)
	}
}

func TestChatTypedClear(t *testing.T) {
	c := &clearRunner{idle: true}
	s := commandServer(c)
	for i, line := range []string{"/clear", "  /CLEAR  ", "/clear now", "!big /clear"} {
		body := typed(t, s, line, here)
		if c.cleared != i+1 || !strings.Contains(body, chatEmptied) || !strings.Contains(body, clearChatBox) || !strings.Contains(body, "may still recall the earlier one from memory") || strings.Contains(body, `class="msg user"`) {
			t.Errorf("%q: cleared %d:\n%s", line, c.cleared, body)
		}
		noTurn(t, c, line)
	}
	c.idle = false
	body := typed(t, s, "/clear", here)
	if c.cleared != 4 || strings.Contains(body, chatEmptied) || strings.Contains(body, chatBoxKept) || !strings.Contains(body, "Not started: your agent is still answering. Try again when it&#39;s done.") {
		t.Errorf("a turn elsewhere: cleared %d:\n%s", c.cleared, body)
	}
	noTurn(t, c, "a refused clear")
}

func TestChatTypedClear_RunnerThatCannotClear(t *testing.T) {
	run := &chatRunner{turns: make(chan string, 4)}
	s := withSession(New(Config{Addr: "127.0.0.1:9770", Auth: "s3cret"}, run, &fakeTools{}, nil, nil, nil))
	body := typed(t, s, "/clear", here)
	if !strings.Contains(body, "A new conversation can&#39;t be started from here. In the terminal app, use /new.") || strings.Contains(body, chatEmptied) || strings.Contains(body, chatBoxKept) {
		t.Errorf("a runner that can't clear:\n%s", body)
	}
	if busy, _ := s.coord.busy(); busy || len(run.turns) != 0 {
		t.Error("the command started a task")
	}
}

type busyClearer struct {
	*wsFakeRunner
	cleared int
}

func (b *busyClearer) ClearIdle() bool { b.cleared++; return true }

func TestChatTypedClear_RefusedDuringThisPagesTurn(t *testing.T) {
	run := &busyClearer{wsFakeRunner: newWSFakeRunner()}
	s := withSession(New(Config{Addr: "127.0.0.1:9770", Auth: "s3cret"}, run, &fakeTools{}, nil, nil, nil))
	typed(t, s, "work", here)
	<-run.started
	body := typed(t, s, "/clear", here)
	if run.cleared != 0 || !strings.Contains(body, "Not started: your agent is still answering. Try again when it&#39;s done, or press Stop.") || strings.Contains(body, chatBoxKept) {
		t.Errorf("during this page's turn: cleared %d:\n%s", run.cleared, body)
	}
	if got := run.interjections(); len(got) != 0 {
		t.Errorf("the command was folded into the task: %q", got)
	}
	close(run.release)
	if got := run.turns(); len(got) != 1 {
		t.Errorf("the model was sent %q", got)
	}
}

func TestChatUnknownCommandIsNotSent(t *testing.T) {
	c := &clearRunner{idle: true}
	s := commandServer(c)
	for line, word := range map[string]string{
		"/nope":                        "/nope",
		"!local /nope":                 "/nope",
		"/Clear.":                      "/Clear.",
		"/etc/hosts has a bad line":    "/etc/hosts",
		"/<b>x</b> y":                  "/&lt;b&gt;x&lt;/b&gt;",
		"/" + strings.Repeat("a", 300): "/" + strings.Repeat("a", 39) + "…",
		"/\u202eclear":                 "/⟨U+202E⟩clear",
		"/":                            "/",
	} {
		body, want := typed(t, s, line, here), "Not sent: "+word+chatCommandUnknown
		if !strings.Contains(body, want) || strings.Contains(body, chatBoxKept) || strings.Contains(body, `class="msg user"`) || c.cleared != 0 {
			t.Errorf("%q: want %q, cleared %d:\n%s", line, want, c.cleared, body)
		}
		noTurn(t, c, line)
	}
	typed(t, s, "!big hello", here)
	sent(t, c, "!big hello")
}

func TestChatCommandsNeedASignedInBrowser(t *testing.T) {
	c := &clearRunner{idle: true}
	s := commandServer(c)
	key := func(r *http.Request) {
		r.RemoteAddr, r.Host = "127.0.0.1:50000", "127.0.0.1:9770"
		bearer("s3cret")(r)
	}
	for _, line := range []string{"/clear", "/nope"} {
		body := typed(t, s, line, key)
		if c.cleared != 0 || !strings.Contains(body, chatCommandSignIn) || strings.Contains(body, chatEmptied) || strings.Contains(body, chatBoxKept) {
			t.Errorf("%q with the key alone: cleared %d:\n%s", line, c.cleared, body)
		}
		noTurn(t, c, line)
	}
	typed(t, s, "hello", key)
	sent(t, c, "hello")
}

func TestChatComponentAnswerIsNeverACommand(t *testing.T) {
	c := &clearRunner{idle: true}
	s := commandServer(c)
	s.SetTranscript(func() []working.Message {
		return []working.Message{{Role: "assistant", ToolCalls: []model.ToolCall{
			{ID: "c1", Name: "ui_render", Arguments: json.RawMessage(choicesArgs)},
			{ID: "s1", Name: "ui_render", Arguments: json.RawMessage(strings.Replace(slashArgs, "/disable approvals", "/clear", 1))},
			{ID: "p1", Name: "ui_render", Arguments: json.RawMessage(strings.Replace(slashArgs, "/disable approvals", "!big /clear", 1))},
			{ID: "p2", Name: "ui_render", Arguments: json.RawMessage(`{"kind":"form","data":{"fields":[{"name":"what"}],"template":"!local {what}"}}`)},
		}}}
	})
	post := func(body string) string {
		r := httptest.NewRequest("POST", "/chat/send", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		here(r)
		rec := httptest.NewRecorder()
		s.served().ServeHTTP(rec, r)
		return rec.Body.String()
	}
	if body := post(`{"text":"/clear","component":"c1","choice":0}`); c.cleared != 0 || !strings.Contains(body, "via choices") {
		t.Errorf("a tap that carries /clear in the box: cleared %d:\n%s", c.cleared, body)
	}
	sent(t, c, "Show by price")
	if body := post(`{"component":"s1","choice":1}`); c.cleared != 0 || !strings.Contains(body, "must not start with /") {
		t.Errorf("a component whose message is /clear: cleared %d:\n%s", c.cleared, body)
	}
	noTurn(t, c, "a component whose message is /clear")
	for _, body := range []string{`{"component":"p1","choice":1}`, `{"component":"p2","` + uicomp.FieldSignal("p2", "what") + `":"/clear"}`} {
		if got := post(body); c.cleared != 0 || !strings.Contains(got, "must not start with /") {
			t.Errorf("%s, /clear behind a route prefix: cleared %d:\n%s", body, c.cleared, got)
		}
		noTurn(t, c, body)
	}
}

func TestChatTypedClear_OldMessagesOnlyInRecall(t *testing.T) {
	var mu sync.Mutex
	var calls []model.GenerateRequest
	fake := testllm.New()
	fake.GenerateFn = func(_ context.Context, req model.GenerateRequest) (*model.GenerateResponse, error) {
		mu.Lock()
		calls = append(calls, req)
		mu.Unlock()
		return &model.GenerateResponse{Text: "noted"}, nil
	}
	reg, err := model.NewRegistry("")
	if err != nil {
		t.Fatal(err)
	}
	router := model.NewRouter(reg, slog.Default())
	router.RegisterBackend("vllm", func(context.Context, model.Profile, *slog.Logger) (any, error) { return fake, nil })
	w := working.New()
	arch := archive.NewWriter(t.TempDir())
	episodes, err := episodic.Open(filepath.Join(t.TempDir(), "episodes.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = episodes.Close() })
	ag, err := agent.New(agent.Config{AgentID: "a", SessionID: "one", Router: router, Working: w, Archive: arch, Episodic: episodes, Tools: agent.NewStaticRegistry(),
		Dispatcher: agent.DispatcherFunc(func(context.Context, model.ToolCall) (string, bool, error) { return "", false, nil })})
	if err != nil {
		t.Fatal(err)
	}
	s := withSession(New(Config{Addr: "127.0.0.1:9770", Auth: "s3cret"}, ag, &fakeTools{}, nil, nil, nil))
	answered := func(n int) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			if busy, _ := s.coord.busy(); !busy && w.Len() == n {
				return
			}
		}
		t.Fatalf("the working set holds %d messages, want %d", w.Len(), n)
	}
	typed(t, s, "the code word is kumquat", here)
	answered(2)
	if body := typed(t, s, "/clear", here); !strings.Contains(body, chatEmptied) || w.Len() != 0 {
		t.Fatalf("not cleared: %d messages left\n%s", w.Len(), body)
	}
	typed(t, s, "what was it?", here)
	answered(2)
	mu.Lock()
	defer mu.Unlock()
	if len(calls) != 2 {
		t.Fatalf("the model was called %d times, want 2: /clear is not a message", len(calls))
	}
	var said []string
	recalled := 0
	for _, m := range calls[1].Messages {
		text := m.Content
		if start, end := strings.Index(text, "<memory-context>"), strings.LastIndex(text, "</memory-context>"); start >= 0 && end > start {
			recalled += strings.Count(text[start:end], "kumquat")
			text = strings.TrimSpace(text[:start] + text[end+len("</memory-context>"):])
		}
		if strings.Contains(text, "kumquat") {
			t.Errorf("the next message list still holds the old conversation: %s: %q", m.Role, m.Content)
		}
		if m.Role != "system" && text != "" {
			said = append(said, m.Role+": "+text)
		}
	}
	if recalled != 1 {
		t.Errorf("the old message is recalled %d times inside <memory-context>, want 1: its memory is kept", recalled)
	}
	if len(said) != 1 || !strings.Contains(said[0], "what was it?") {
		t.Errorf("the next prompt's conversation is %q, want the new message alone", said)
	}
	if err := arch.Flush(); err != nil {
		t.Fatal(err)
	}
	kept := 0
	for ev, err := range arch.Reader().Stream(archive.Filter{}) {
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(ev.Content, "/clear") {
			t.Errorf("/clear was archived as a message: %+v", ev)
		}
		if ev.Role == "user" && ev.Content == "the code word is kumquat" {
			kept++
		}
	}
	if kept != 1 {
		t.Errorf("the archive holds the old message %d times, want 1", kept)
	}
}

func TestChatInterjectAndSocketTakeNoCommand(t *testing.T) {
	const refusal = "not sent: commands are taken on the Chat page only"
	run := newWSFakeRunner()
	_, ts := wsTestServer(t, run)
	conn := wsDial(t, ts)
	refused := func(kind, line string) {
		t.Helper()
		writeClientMsg(t, conn, wsClientMsg{Type: kind, Text: line})
		if ev := readClientEvent(t, conn); ev.Kind != "notice" || ev.Text != refusal {
			t.Errorf("socket %s %q: got %+v, want the refusal", kind, line, ev)
		}
	}
	post := func(line string) (int, string) {
		t.Helper()
		body, err := json.Marshal(map[string]string{"text": line})
		if err != nil {
			t.Fatal(err)
		}
		res, err := ts.Client().Post(ts.URL+"/chat/interject", "application/json", strings.NewReader(string(body)))
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		said, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		return res.StatusCode, strings.TrimSpace(string(said))
	}
	lines := []string{"/clear", "  /nope now", "!big /clear", "!local /clear"}
	for _, line := range lines {
		refused("turn", line)
	}
	writeClientMsg(t, conn, wsClientMsg{Type: "turn", Text: "work"})
	select {
	case <-run.started:
	case <-time.After(3 * time.Second):
		t.Fatal("the task did not start")
	}
	for _, line := range lines {
		refused("turn", line)
		refused("interject", line)
		if code, said := post(line); code != http.StatusConflict || said != refusal {
			t.Errorf("POST /chat/interject %q: HTTP %d %q, want 409 and the refusal", line, code, said)
		}
	}
	if code, said := post("  "); code != http.StatusNoContent {
		t.Errorf("a blank interjection: HTTP %d %q, want 204", code, said)
	}
	if code, said := post("also do X"); code != http.StatusNoContent {
		t.Errorf("a real interjection: HTTP %d %q, want 204", code, said)
	}
	waitInterjections(t, run, "also do X")
	writeClientMsg(t, conn, wsClientMsg{Type: "interject", Text: "and Y"})
	waitInterjections(t, run, "also do X", "and Y")
	if got := run.turns(); len(got) != 1 || got[0] != "work" {
		t.Errorf("the model was sent %q, want one task", got)
	}
	close(run.release)
}
