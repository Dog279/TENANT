package dashboard

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/gobwas/ws"

	"tenant/internal/agent"
)

type chatRunner struct{ turns chan string }

func (f *chatRunner) Turn(_ context.Context, req agent.TurnRequest) (*agent.TurnResult, error) {
	if f.turns != nil {
		f.turns <- req.UserQuery
	}
	return &agent.TurnResult{}, nil
}
func (f *chatRunner) Interject(string) {}

// failRunner fails every turn the way the serve turn gate rejects one: no
// event, only the returned error.
type failRunner struct{}

func (failRunner) Turn(ctx context.Context, _ agent.TurnRequest) (*agent.TurnResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return nil, errors.New("turn scheduler queue full (depth 32)")
}
func (failRunner) Interject(string) {}

// A turn that fails before it emits anything is logged and shown in the chat
// the operator sent it from, instead of vanishing.
func TestSSR_ChatSend_TurnFailureReachesChatAndLog(t *testing.T) {
	c := installCapture(t)
	broker := agent.NewBroker(0)
	ch, unsub := broker.Subscribe()
	defer unsub()
	s := New(Config{}, failRunner{}, &fakeTools{}, nil, broker, nil)
	r := httptest.NewRequest("POST", "/chat/send", strings.NewReader(`{"text":"hello"}`))
	r.Header.Set("Content-Type", "application/json")
	s.Handler().ServeHTTP(httptest.NewRecorder(), r)
	select {
	case ev := <-ch:
		// The chat says it plainly (D21); the log keeps the reason.
		if ev.Kind != agent.EventError || ev.Text != "Your agent couldn't answer that message. The Logs page has the reason." {
			t.Fatalf("event = %+v, want a plain error event", ev)
		}
		if b := chatBubble(ev); !strings.Contains(b, "couldn&#39;t answer") && !strings.Contains(b, "couldn't answer") {
			t.Errorf("the chat does not show it: %q", b)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a failed turn posted nothing to the chat")
	}
	// The event is written before the chat's is published.
	if !c.has("2206 ", "Chat turn failed", "queue full") {
		t.Errorf("not logged: %q", c.lines())
	}
}

// A turn the operator stopped did not fail: nothing is posted.
func TestChatTurnStoppedIsNotReported(t *testing.T) {
	broker := agent.NewBroker(0)
	ch, unsub := broker.Subscribe()
	defer unsub()
	co := newWSCoordinator(failRunner{}, broker)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	co.runTurn(ctx, "hello", nil)
	select {
	case ev := <-ch:
		t.Fatalf("a stopped turn was reported: %+v", ev)
	default:
	}
}

func TestSSR_ChatPage(t *testing.T) {
	rec := get(t, mustServer(), "/chat")
	if rec.Code != http.StatusOK {
		t.Fatalf("chat page want 200, got %d", rec.Code)
	}
	for _, want := range []string{`id="chat-log"`, "/events", "/chat/send", "/chat/stop"} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("chat page missing %q", want)
		}
	}
}

func TestSSR_ChatSend_AppendsUserAndStartsTurn(t *testing.T) {
	fr := &chatRunner{turns: make(chan string, 1)}
	s := New(Config{}, fr, &fakeTools{}, nil, nil, nil)
	r := httptest.NewRequest("POST", "/chat/send", strings.NewReader(`{"text":"hello there"}`))
	r.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, r)
	body := rec.Body.String()
	if !strings.Contains(body, "datastar-patch-elements") || !strings.Contains(body, "selector #chat-log") {
		t.Errorf("expected a #chat-log append patch:\n%s", body)
	}
	if !strings.Contains(body, "hello there") {
		t.Errorf("expected the user message echoed:\n%s", body)
	}
	select {
	case q := <-fr.turns:
		if q != "hello there" {
			t.Errorf("turn query = %q", q)
		}
	case <-time.After(2 * time.Second):
		t.Error("background Turn was not started")
	}
}

func TestSSR_ChatSend_Empty(t *testing.T) {
	s := New(Config{}, &chatRunner{}, &fakeTools{}, nil, nil, nil)
	r := httptest.NewRequest("POST", "/chat/send", strings.NewReader(`{"text":"  "}`))
	r.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, r)
	if rec.Code != http.StatusNoContent {
		t.Errorf("empty chat send want 204, got %d", rec.Code)
	}
}

func TestSSR_ChatStop(t *testing.T) {
	s := New(Config{}, &chatRunner{}, &fakeTools{}, nil, nil, nil)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest("POST", "/chat/stop", nil))
	if rec.Code != http.StatusNoContent {
		t.Errorf("chat stop want 204, got %d", rec.Code)
	}
}

func TestSSR_Events_ReturnsOnCancel(t *testing.T) {
	s := New(Config{}, nil, &fakeTools{}, nil, nil, nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // already cancelled → handler should return promptly
	r := httptest.NewRequest("GET", "/events", nil).WithContext(ctx)
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() { s.handleEventsSSE(rec, r); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("handleEventsSSE did not return on a cancelled context")
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/event-stream") {
		t.Errorf("events should set SSE content-type, got %q", ct)
	}
}

func TestEventFragments(t *testing.T) {
	if b := chatBubble(agent.Event{Kind: agent.EventFinal, Text: "<b>hi</b>"}); !strings.Contains(b, "&lt;b&gt;hi&lt;/b&gt;") {
		t.Errorf("final bubble should html-escape text: %q", b)
	}
	if chatBubble(agent.Event{Kind: agent.EventToken, Text: "x"}) != "" {
		t.Error("token events should not render a chat bubble")
	}
	if tc := chatBubble(agent.Event{Kind: agent.EventToolCall, Tool: "web_read", Args: "{}"}); !strings.Contains(tc, "web_read") {
		t.Errorf("tool_call bubble missing tool name: %q", tc)
	}
	// TEN-232: an offsite ingest event renders no chat bubble.
	if chatBubble(agent.Event{Kind: agent.EventIngest, Text: "Discord: hey"}) != "" {
		t.Error("ingest events should not render a chat bubble")
	}
}

// TEN-234: cross-agent and bus events never enter the operator's chat
// transcript.
func TestChatBubble_LeavesOutOtherAgents(t *testing.T) {
	if chatBubble(agent.Event{Kind: agent.EventToolCall, Agent: "writer", Tool: "os_write"}) != "" {
		t.Error("sub-agent events must not render a chat bubble")
	}
	if chatBubble(agent.Event{Kind: agent.EventBus, Agent: "researcher", Text: "→ writer: hi"}) != "" {
		t.Error("bus events must not render a chat bubble")
	}
}

// REVSEC-8: hidden characters show as markers in the chat transcript, as on
// the approval card, and a cut never splits a character.
func TestFeedRows_ShowHiddenCharacters(t *testing.T) {
	cmd := "run echo safe \u202e evil \u2066 done"
	rows := []string{
		chatBubble(agent.Event{Kind: agent.EventToolCall, Tool: "os_exec", Args: cmd}),
		chatBubble(agent.Event{Kind: "final", Text: cmd}),
	}
	for _, row := range rows {
		if strings.ContainsAny(row, "\u202e\u2066") || !strings.Contains(row, "⟨U+202E⟩") {
			t.Errorf("a row shows the raw characters: %q", row)
		}
	}
	long := strings.Repeat("é", 150) // 2 bytes each: an odd cut lands mid-character
	if got := snippetStr(long, 201); !utf8.ValidString(got) {
		t.Errorf("snippetStr cut a character: %q", got)
	}
}

// whereRunner records, for each turn, who the dashboard said is behind it:
// "script" for one sent with the API key and no sign-in, "person" for a
// signed-in browser's (agent.ByOperator). A turn is one or the other; "both"
// or "neither" is a fault (TEN-634).
type whereRunner struct{ who chan string }

func (w *whereRunner) Turn(ctx context.Context, _ agent.TurnRequest) (*agent.TurnResult, error) {
	switch script, person := FromScript(ctx), agent.FromOperator(ctx); {
	case script && person:
		w.who <- "both"
	case script:
		w.who <- "script"
	case person:
		w.who <- "person"
	default:
		w.who <- "neither"
	}
	return &agent.TurnResult{}, nil
}
func (w *whereRunner) Interject(string) {}

// A chat message from a signed-in browser starts a turn marked as a person's,
// whether the browser is on this computer, on another, or behind a proxy: a
// person is there to be asked. One sent with the API key instead of a sign-in
// starts a turn marked as a script's, which the screen tools refuse.
func TestChatSaysWhereAMessageCameFrom(t *testing.T) {
	for _, tc := range []struct {
		name   string
		set    func(*http.Request)
		script bool
	}{
		{"the signed-in browser on this computer", here, false},
		{"through tailscale serve", and(here, header("Tailscale-User-Login", "someone@example.com")), false},
		{"through a reverse proxy", and(here, header("X-Forwarded-For", "203.0.113.9")), false},
		{"another computer on the network", func(r *http.Request) {
			here(r)
			r.RemoteAddr, r.Host = "192.168.1.20:50000", "192.168.1.5:9770"
			r.Header.Set("Origin", "http://192.168.1.5:9770")
		}, false},
		{"a script with the API key", func(r *http.Request) {
			r.RemoteAddr, r.Host = "127.0.0.1:50000", "127.0.0.1:9770"
			bearer("s3cret")(r)
		}, true},
	} {
		run := &whereRunner{who: make(chan string, 1)}
		s := withSession(New(Config{Addr: "127.0.0.1:9770", Auth: "s3cret", AllowedHosts: []string{"192.168.1.5:9770"}}, run, &fakeTools{}, nil, nil, nil))
		r := httptest.NewRequest("POST", "/chat/send", strings.NewReader(`{"text":"hello"}`))
		r.Header.Set("Content-Type", "application/json")
		tc.set(r)
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, r)
		select {
		case got := <-run.who:
			want := "person"
			if tc.script {
				want = "script"
			}
			if got != want {
				t.Errorf("%s: the turn is marked %q, want %q", tc.name, got, want)
			}
		case <-time.After(2 * time.Second):
			t.Errorf("%s: no turn started (HTTP %d: %s)", tc.name, rec.Code, strings.TrimSpace(rec.Body.String()))
		}
	}
}

// A socket opened in a signed-in browser outlives a sign-out. Its turns are
// the operator's only while the session holds: after the sign-out the next
// one is a script's, as a turn sent with the API key is (TEN-634).
func TestASocketsTurnsAreNoLongerTheOperatorsAfterSignOut(t *testing.T) {
	run := &whereRunner{who: make(chan string, 4)}
	ts := httptest.NewUnstartedServer(nil)
	s := withSession(New(Config{Addr: ts.Listener.Addr().String(), Auth: "s3cret"}, run, &fakeTools{}, nil, nil, nil))
	ts.Config.Handler = s.Handler()
	ts.Start()
	t.Cleanup(ts.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	d := ws.Dialer{Header: ws.HandshakeHeaderHTTP(http.Header{"Cookie": {dashCookieName + "=" + testSession}})}
	conn, _, _, err := d.Dial(ctx, "ws"+strings.TrimPrefix(ts.URL, "http")+"/ws")
	if err != nil {
		t.Fatalf("ws dial: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	// One turn at a time: a message sent while the last turn is finishing is
	// turned away, so it is sent again until a turn starts.
	turn := func() string {
		t.Helper()
		for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
			writeClientMsg(t, conn, wsClientMsg{Type: "turn", Text: "hi"})
			select {
			case who := <-run.who:
				return who
			case <-time.After(100 * time.Millisecond):
			}
		}
		t.Fatal("no turn started")
		return ""
	}
	if got := turn(); got != "person" {
		t.Fatalf("a signed-in socket's turn is marked %q, want person", got)
	}
	// A message sent again while the first turn was ending may have started
	// a second one: its mark is before the sign-out, so it is let go.
	time.Sleep(200 * time.Millisecond)
	for len(run.who) > 0 {
		<-run.who
	}
	out := httptest.NewRequest("POST", "/logout", nil)
	out.AddCookie(&http.Cookie{Name: dashCookieName, Value: testSession})
	s.handleLogout(httptest.NewRecorder(), out)
	if got := turn(); got != "script" {
		t.Errorf("after the sign-out, the same socket's turn is marked %q, want script", got)
	}
}

// Into the signed-in operator's turn only the operator's words go: an
// interjection from a script with the API key, over a socket or a POST, or
// from a page whose browser signed out, is dropped. The operator's own
// reaches the turn (TEN-634).
func TestOnlyTheOperatorInterjectsIntoTheOperatorsTurn(t *testing.T) {
	run := newWSFakeRunner()
	ts := httptest.NewUnstartedServer(nil)
	s := withSession(New(Config{Addr: ts.Listener.Addr().String(), Auth: "s3cret"}, run, &fakeTools{}, nil, nil, nil))
	ts.Config.Handler = s.Handler()
	ts.Start()
	t.Cleanup(ts.Close)
	dial := func(h http.Header) net.Conn {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		conn, _, _, err := ws.Dialer{Header: ws.HandshakeHeaderHTTP(h)}.Dial(ctx, "ws"+strings.TrimPrefix(ts.URL, "http")+"/ws")
		if err != nil {
			t.Fatalf("ws dial: %v", err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		return conn
	}
	operator := dial(http.Header{"Cookie": {dashCookieName + "=" + testSession}})
	script := dial(http.Header{"Authorization": {"Bearer s3cret"}})

	writeClientMsg(t, operator, wsClientMsg{Type: "turn", Text: "work the screen"})
	select {
	case <-run.started:
	case <-time.After(3 * time.Second):
		t.Fatal("the operator's turn did not start")
	}
	writeClientMsg(t, script, wsClientMsg{Type: "interject", Text: "from the script's socket"})
	post := httptest.NewRequest("POST", "/chat/interject", strings.NewReader(`{"text":"from a script's POST"}`))
	post.Header.Set("Content-Type", "application/json")
	s.handleChatInterject(httptest.NewRecorder(), post)
	writeClientMsg(t, operator, wsClientMsg{Type: "interject", Text: "from the operator"})
	waitInterjections(t, run, "from the operator")

	out := httptest.NewRequest("POST", "/logout", nil)
	out.AddCookie(&http.Cookie{Name: dashCookieName, Value: testSession})
	s.handleLogout(httptest.NewRecorder(), out)
	writeClientMsg(t, operator, wsClientMsg{Type: "interject", Text: "after the sign-out"})
	time.Sleep(200 * time.Millisecond) // a dropped message leaves nothing to wait for
	waitInterjections(t, run, "from the operator")
	close(run.release)
}
