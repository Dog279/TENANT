package dashboard

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"tenant/internal/agent"
	"tenant/internal/logs/catalog"
	"tenant/internal/memory/working"
	"tenant/internal/model"
	"tenant/internal/model/testllm"
)

type midTask struct{ query, who string }

type midTaskRunner struct {
	started chan midTask
	release chan struct{}
}

func (m *midTaskRunner) Turn(ctx context.Context, req agent.TurnRequest) (*agent.TurnResult, error) {
	who := "neither"
	switch script, person := FromScript(ctx), agent.FromOperator(ctx); {
	case script && person:
		who = "both"
	case script:
		who = "script"
	case person:
		who = "person"
	}
	m.started <- midTask{req.UserQuery, who}
	select {
	case <-m.release:
		return &agent.TurnResult{}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (m *midTaskRunner) next(t *testing.T, query, who string) {
	t.Helper()
	select {
	case got := <-m.started:
		if got != (midTask{query, who}) {
			t.Fatalf("the agent was given %+v, want %q as %s", got, query, who)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("no task started for %q", query)
	}
}

func withKey(r *http.Request) {
	r.RemoteAddr, r.Host = "127.0.0.1:50000", "127.0.0.1:9770"
	bearer("s3cret")(r)
}

func carriedOver(s *Server) bool {
	id, _ := s.coord.carriedTask()
	return id != 0
}

func midTaskServer(t *testing.T) (*Server, *midTaskRunner, <-chan agent.Event) {
	t.Helper()
	run := &midTaskRunner{started: make(chan midTask, 8), release: make(chan struct{})}
	broker := agent.NewBroker(0)
	events, unsub := broker.Subscribe()
	t.Cleanup(unsub)
	s := withSession(New(Config{Addr: "127.0.0.1:9770", Auth: "s3cret"}, run, &fakeTools{}, nil, broker, nil))
	t.Cleanup(func() { s.coord.stopActive() })
	return s, run, events
}

func interjectPost(t *testing.T, s *Server, text string, set func(*http.Request)) (int, string) {
	t.Helper()
	body, err := json.Marshal(map[string]string{"text": text})
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", "/chat/interject", strings.NewReader(string(body)))
	r.Header.Set("Content-Type", "application/json")
	set(r)
	rec := httptest.NewRecorder()
	s.served().ServeHTTP(rec, r)
	return rec.Code, strings.TrimSpace(rec.Body.String())
}

func addMidTask(t *testing.T, s *Server, text string, set func(*http.Request)) {
	t.Helper()
	if code, said := interjectPost(t, s, text, set); code != http.StatusNoContent {
		t.Fatalf("adding %q: HTTP %d %q, want 204", text, code, said)
	}
}

func sendMidTask(t *testing.T, s *Server, text string, set func(*http.Request)) {
	t.Helper()
	if body := typed(t, s, text, set); !strings.Contains(body, `<div id="chat-wait"`) || !strings.Contains(body, clearChatBox) {
		t.Fatalf("%q was not added:\n%s", text, body)
	}
}

var midTaskRoutes = map[string]func(*testing.T, *Server, string, func(*http.Request)){
	"/chat/interject": addMidTask, "/chat/send": sendMidTask,
}

func signOut(s *Server, session string) {
	r := httptest.NewRequest("POST", "/logout", nil)
	r.AddCookie(&http.Cookie{Name: dashCookieName, Value: session})
	s.handleLogout(httptest.NewRecorder(), r)
}

func onlyEvent(t *testing.T, s *Server, run *midTaskRunner, events <-chan agent.Event, want string) {
	t.Helper()
	select {
	case ev := <-events:
		if ev.Kind != agent.EventError || ev.Text != want {
			t.Fatalf("the chat was told %+v, want the error %q", ev, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("the chat was never told %q", want)
	}
	select {
	case ev := <-events:
		t.Errorf("one event more: %+v", ev)
	case got := <-run.started:
		t.Errorf("a task started: %+v", got)
	case <-time.After(150 * time.Millisecond):
	}
	if busy, _ := s.coord.busy(); busy || len(s.coord.waiting()) != 0 {
		t.Errorf("busy %v, waiting %q, want neither", busy, s.coord.waiting())
	}
}

func TestChatSend_AMessageTheTaskMissedStartsTheNext(t *testing.T) {
	for route, add := range midTaskRoutes {
		t.Run(route, func(t *testing.T) { missedStartsTheNext(t, add) })
	}
}

func missedStartsTheNext(t *testing.T, add func(*testing.T, *Server, string, func(*http.Request))) {
	for who, set := range map[string]func(*http.Request){"person": here, "script": withKey} {
		s, run, _ := midTaskServer(t)
		typed(t, s, "work", set)
		run.next(t, "work", who)
		if carriedOver(s) {
			t.Errorf("%s: a typed task counts as carried over", who)
		}
		add(t, s, "also do X", set)
		add(t, s, "and Y", set)
		if got := s.coord.waiting(); !slices.Equal(got, []string{"also do X", "and Y"}) {
			t.Errorf("%s: waiting %q", who, got)
		}
		run.release <- struct{}{}
		run.next(t, "also do X\n\nand Y", who)
		if !carriedOver(s) || len(s.coord.waiting()) != 0 {
			t.Errorf("%s: carried %v, waiting %q", who, carriedOver(s), s.coord.waiting())
		}
		run.release <- struct{}{}
		for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
			if busy, _ := s.coord.busy(); !busy {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s: the task never ended", who)
			}
		}
		if carriedOver(s) || len(run.started) != 0 {
			t.Errorf("%s: something was carried over twice", who)
		}
	}
}

func TestChatSend_StopWithholdsWhatWasWaiting(t *testing.T) {
	for route, add := range midTaskRoutes {
		t.Run(route, func(t *testing.T) { stopWithholds(t, add) })
	}
}

func stopWithholds(t *testing.T, add func(*testing.T, *Server, string, func(*http.Request))) {
	s, run, events := midTaskServer(t)
	typed(t, s, "work", here)
	run.next(t, "work", "person")
	add(t, s, "also do X", here)
	r := httptest.NewRequest("POST", "/chat/stop", nil)
	here(r)
	rec := httptest.NewRecorder()
	s.served().ServeHTTP(rec, r)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("stop: HTTP %d %q", rec.Code, rec.Body)
	}
	onlyEvent(t, s, run, events, "Not sent: the task was stopped before your agent read this message: also do X")
}

type slowToStop struct{ started, release chan struct{} }

func (r *slowToStop) Turn(ctx context.Context, _ agent.TurnRequest) (*agent.TurnResult, error) {
	close(r.started)
	<-r.release
	return nil, ctx.Err()
}

func TestChatSend_NothingIsAddedWhileTheTaskIsStopping(t *testing.T) {
	run := &slowToStop{started: make(chan struct{}), release: make(chan struct{})}
	s := withSession(New(Config{Addr: "127.0.0.1:9770", Auth: "s3cret"}, run, &fakeTools{}, nil, agent.NewBroker(0), nil))
	defer func() { close(run.release); awaitIdle(t, s) }()
	typed(t, s, "work", here)
	arrived(t, run.started, "the task")
	s.coord.stopActive()
	s.coord.mu.Lock()
	s.coord.started = time.Now()
	s.coord.mu.Unlock()
	row := sysRow("Not sent: your agent is still stopping. Your message is still in the box — send it again in a moment.")
	for _, text := range []string{"do this instead", "work"} {
		if body := typed(t, s, text, here); !strings.Contains(body, row) || strings.Contains(body, chatBoxKept) || strings.Contains(body, "chat-wait") {
			t.Errorf("%q sent while the task is stopping:\n%s", text, body)
		}
	}
	if code, said := interjectPost(t, s, "do this instead", here); code != http.StatusConflict || said != "the task that is running is being stopped" {
		t.Errorf("added while the task is stopping: HTTP %d %q", code, said)
	}
	if got := s.coord.waiting(); len(got) != 0 {
		t.Errorf("waiting %q, want nothing", got)
	}
}

func TestChatSend_NothingStartsForTheOperatorOnceSignedOut(t *testing.T) {
	t.Run("nobody signed in", func(t *testing.T) {
		s, run, events := midTaskServer(t)
		typed(t, s, "work", here)
		run.next(t, "work", "person")
		addMidTask(t, s, "also do X", here)
		signOut(s, testSession)
		run.release <- struct{}{}
		onlyEvent(t, s, run, events, "Not sent: nobody was signed in when the task ended, and your agent had not read this message: also do X")
	})
	t.Run("the only other sign-in has run out", func(t *testing.T) {
		s, run, events := midTaskServer(t)
		typed(t, s, "work", here)
		run.next(t, "work", "person")
		addMidTask(t, s, "also do X", here)
		s.sessMu.Lock()
		s.sessions["an-old-browser"] = time.Now().Add(-time.Minute)
		s.sessMu.Unlock()
		signOut(s, testSession)
		run.release <- struct{}{}
		onlyEvent(t, s, run, events, notReadSignedOut+"also do X")
	})
	t.Run("the dashboard turned off", func(t *testing.T) {
		s, run, events := midTaskServer(t)
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		served := make(chan error, 1)
		go func() { served <- s.Serve(ctx, ln) }()
		typed(t, s, "work", here)
		run.next(t, "work", "person")
		addMidTask(t, s, "also do X", here)
		cancel()
		if err := <-served; err != nil {
			t.Fatal(err)
		}
		run.release <- struct{}{}
		onlyEvent(t, s, run, events, notReadSignedOut+"also do X")
	})
	t.Run("another browser signed in", func(t *testing.T) {
		s, run, _ := midTaskServer(t)
		s.newSession()
		typed(t, s, "work", here)
		run.next(t, "work", "person")
		addMidTask(t, s, "also do X", here)
		signOut(s, testSession)
		run.release <- struct{}{}
		run.next(t, "also do X", "person")
	})
	t.Run("a script's task", func(t *testing.T) {
		s, run, _ := midTaskServer(t)
		typed(t, s, "work", withKey)
		run.next(t, "work", "script")
		addMidTask(t, s, "also do X", withKey)
		signOut(s, testSession)
		run.release <- struct{}{}
		run.next(t, "also do X", "script")
	})
}

func TestChatSend_OnlyASignedInSenderAddsToASignedInTask(t *testing.T) {
	c := installCapture(t)
	refusals := func() (n int) {
		c.mu.Lock()
		defer c.mu.Unlock()
		for _, e := range c.events {
			if e.Provider != catalog.Security.Name || e.ID != 4303 {
				continue
			}
			for _, f := range e.Data {
				if f.Key == "reason" && f.Text() == "chat message added without a signed-in browser" {
					n++
				}
			}
		}
		return n
	}
	s, run, _ := midTaskServer(t)
	if code, said := interjectPost(t, s, "too early", here); code != http.StatusConflict || said != "no task is running" {
		t.Errorf("no task: HTTP %d %q", code, said)
	}
	typed(t, s, "work", here)
	run.next(t, "work", "person")
	code, said := interjectPost(t, s, "from a script", withKey)
	if code != http.StatusConflict || said != "only a signed-in browser can add a message to the task that is running" {
		t.Errorf("a script into the operator's task: HTTP %d %q", code, said)
	}
	if n := refusals(); n != 1 || len(s.coord.waiting()) != 0 {
		t.Errorf("%d security events, waiting %q, want one and none", n, s.coord.waiting())
	}
	row := sysRow("Not sent: only a signed-in browser can add a message to the task that is running. Your message is still in the box — send it again when it's done.")
	if body := typed(t, s, "from a script", withKey); !strings.Contains(body, row) || strings.Contains(body, chatBoxKept) || strings.Contains(body, "chat-wait") {
		t.Errorf("a script's send into the operator's task:\n%s", body)
	}
	if n := refusals(); n != 2 || len(s.coord.waiting()) != 0 {
		t.Errorf("after the send: %d security events, waiting %q, want two and none", n, s.coord.waiting())
	}
	addMidTask(t, s, "from the operator", here)
	if got := s.coord.waiting(); !slices.Equal(got, []string{"from the operator"}) {
		t.Errorf("waiting %q", got)
	}

	s, run, _ = midTaskServer(t)
	typed(t, s, "work", withKey)
	run.next(t, "work", "script")
	want := []string{"from a script", "from the operator"}
	addMidTask(t, s, want[0], withKey)
	addMidTask(t, s, want[1], here)
	if got := s.coord.waiting(); !slices.Equal(got, want) {
		t.Errorf("a script's task: waiting %q, want %q", got, want)
	}
	for _, text := range []string{"3", "4", "5", "6", "7", "8"} {
		addMidTask(t, s, text, here)
	}
	if code, said := interjectPost(t, s, "9", here); code != http.StatusConflict || said != "8 messages are already waiting for this task" {
		t.Errorf("the ninth: HTTP %d %q", code, said)
	}
	if n := refusals(); n != 2 {
		t.Errorf("%d security events, want two", n)
	}
	if s := New(Config{}, nil, &fakeTools{}, nil, nil, nil); s.coord.interject("x", true).reason() != "chat is not available on this Tenant" {
		t.Error("a Tenant with no agent does not say so")
	}
}

type realTask struct {
	s      *Server
	fake   *testllm.Fake
	set    *working.Set
	events <-chan agent.Event
}

func realTaskServer(t *testing.T, dispatch agent.DispatcherFunc) realTask {
	t.Helper()
	fake := testllm.New()
	reg, err := model.NewRegistry("")
	if err != nil {
		t.Fatal(err)
	}
	router := model.NewRouter(reg, slog.Default())
	router.RegisterBackend("vllm", func(context.Context, model.Profile, *slog.Logger) (any, error) { return fake, nil })
	tools := agent.NewStaticRegistry()
	tools.Register(model.ToolSpec{Name: "slow", Description: "takes a while", Parameters: json.RawMessage(`{"type":"object"}`)})
	broker := agent.NewBroker(0)
	events, unsub := broker.Subscribe()
	t.Cleanup(unsub)
	set := working.New()
	ag, err := agent.New(agent.Config{AgentID: "a", Router: router, Working: set, Tools: tools, Dispatcher: dispatch, Observer: broker.Publish})
	if err != nil {
		t.Fatal(err)
	}
	s := withSession(New(Config{Addr: "127.0.0.1:9770", Auth: "s3cret"}, ag, &fakeTools{}, nil, broker, nil))
	s.SetTranscript(ag.Conversation)
	t.Cleanup(func() { s.coord.stopActive() })
	return realTask{s, fake, set, events}
}

func (r realTask) untilEnd(t *testing.T) (seen map[agent.EventKind][]agent.Event) {
	t.Helper()
	seen = map[agent.EventKind][]agent.Event{}
	for limit := time.After(10 * time.Second); len(seen[agent.EventTurnEnd]) == 0; {
		select {
		case ev := <-r.events:
			seen[ev.Kind] = append(seen[ev.Kind], ev)
		case <-limit:
			t.Fatalf("the task never ended: %+v", seen)
		}
	}
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if busy, _ := r.s.coord.busy(); !busy {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the coordinator never went idle")
		}
	}
	for len(r.events) > 0 {
		ev := <-r.events
		seen[ev.Kind] = append(seen[ev.Kind], ev)
	}
	return seen
}

func arrived(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatalf("%s never started", what)
	}
}

func promptOf(req model.GenerateRequest) string {
	var b strings.Builder
	for _, m := range req.Messages {
		b.WriteString(m.Role + ": " + m.Content + "\n")
	}
	return b.String()
}

func TestChatSend_AMessageDuringATaskReachesThatTask(t *testing.T) {
	r := realTaskServer(t, func(context.Context, model.ToolCall) (string, bool, error) { return "", false, nil })
	writing, prompts := make(chan struct{}), make(chan string, 8)
	var calls atomic.Int32
	r.fake.GenerateFn = func(ctx context.Context, req model.GenerateRequest) (*model.GenerateResponse, error) {
		prompts <- promptOf(req)
		if calls.Add(1) > 1 {
			return &model.GenerateResponse{Text: "both done", FinishReason: "stop"}, nil
		}
		close(writing)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	typed(t, r.s, "do the big task", here)
	arrived(t, writing, "the model call")
	body := typed(t, r.s, "also say hello", here)
	if !strings.Contains(body, `<div id="chat-wait"`) || !strings.Contains(body, clearChatBox) || strings.Contains(body, "Not sent") || strings.Contains(body, "#chat-log") {
		t.Errorf("the answer to a message sent mid-task:\n%s", body)
	}
	seen := r.untilEnd(t)
	start, end, folded := seen[agent.EventTurnStart], seen[agent.EventTurnEnd], seen[agent.EventInterject]
	if len(start) != 1 || len(end) != 1 || start[0].TraceID == "" || start[0].TraceID != end[0].TraceID {
		t.Errorf("starts %+v, ends %+v, want one of each with one trace", start, end)
	}
	if len(folded) != 1 || folded[0].Text != "also say hello" {
		t.Errorf("interject events: %+v", folded)
	}
	if len(prompts) != 2 {
		t.Fatalf("%d model calls, want 2", len(prompts))
	}
	if first, second := <-prompts, <-prompts; strings.Contains(first, "also say hello") || !strings.Contains(second, "also say hello") {
		t.Errorf("prompts:\n%s\n---\n%s", first, second)
	}
	if msgs := r.set.Messages(); len(msgs) != 3 || msgs[2].Content != "both done" {
		t.Errorf("the working set: %+v", msgs)
	}
	if len(r.s.coord.waiting()) != 0 {
		t.Errorf("still waiting: %q", r.s.coord.waiting())
	}
	page := chatPage(t, r.s)
	if n := strings.Count(page, markedBubble("also say hello", "added mid-task")); n != 1 || strings.Contains(page, "interjected mid-task") {
		t.Errorf("a reload draws the marked message %d times, or draws its lead", n)
	}
}

func TestChatSend_TheCarriedQuestionIsDrawnOnce(t *testing.T) {
	s, run, _ := midTaskServer(t)
	s.SetTranscript(func() []working.Message { return nil })
	row := userBubble("also do X", "")
	draws := func(ps [][]byte) int { return strings.Count(string(bytes.Join(ps, nil)), row) }
	ch := make(chan agent.Event, 8)
	before, between := newChatStream(), newChatStream()
	typed(t, s, "work", here)
	run.next(t, "work", "person")
	n := draws(s.openChat(before, ch, ""))
	n += draws(s.chatEvent(before, ch, agent.Event{Kind: agent.EventTurnStart, TraceID: "1", Text: "work"}))
	live := openEvents(t, s, "/events")
	streamed(t, live, "the first question", func(out string) bool { return strings.Contains(out, userBubble("work", "")) }, nil)
	sendMidTask(t, s, "also do X", here)
	n += draws(s.chatEvent(before, ch, agent.Event{Kind: agent.EventTurnEnd, TraceID: "1"}))
	if n != 0 {
		t.Errorf("drawn %d times before its task", n)
	}
	run.release <- struct{}{}
	run.next(t, "also do X", "person")
	start := agent.Event{Kind: agent.EventTurnStart, TraceID: "2", Text: "also do X"}
	if n := draws(s.chatEvent(before, ch, start)); n != 1 {
		t.Errorf("a page open since the first task draws it %d times", n)
	}
	n = draws(s.openChat(between, ch, ""))
	if n += draws(s.chatEvent(between, ch, start)); n != 1 {
		t.Errorf("a page opened between the two tasks draws it %d times", n)
	}
	s.broker.Publish(start)
	out := streamed(t, live, "the carried question and an empty waiting list", func(out string) bool {
		at := strings.LastIndex(out, `<div id="chat-wait"`)
		return strings.Contains(out, row) && at > 0 && strings.HasPrefix(out[at:], waitRows(nil))
	}, nil)
	if strings.Count(out, row) != 1 {
		t.Errorf("the stream draws it %d times", strings.Count(out, row))
	}
}

func TestChatStream_ACarriedQuestionShowsBeforeItsTaskStarts(t *testing.T) {
	s, run, _ := midTaskServer(t)
	s.SetTranscript(func() []working.Message { return nil })
	row := userBubble("also do X", "")
	draws := func(ps [][]byte) int { return strings.Count(string(bytes.Join(ps, nil)), row) }
	ch := make(chan agent.Event, 8)
	cs := newChatStream()
	typed(t, s, "work", here)
	run.next(t, "work", "person")
	s.openChat(cs, ch, "")
	sendMidTask(t, s, "also do X", here)
	s.chatTick(cs, ch)
	run.release <- struct{}{}
	run.next(t, "also do X", "person")
	ch <- agent.Event{Kind: agent.EventFinal, Text: "the first answer"}
	if n := draws(s.chatTick(cs, ch)); n != 0 {
		t.Errorf("drawn %d times above an answer not drawn yet", n)
	}
	n := draws(s.chatEvent(cs, ch, <-ch))
	out := s.chatTick(cs, ch)
	if n += draws(out); n != 1 || eventID(string(bytes.Join(out, nil))) != "" {
		t.Errorf("drawn %d times before the task starts, want once and the page's position forgotten:\n%s", n, bytes.Join(out, nil))
	}
	n = draws(s.chatTick(cs, ch))
	n += draws(s.chatEvent(cs, ch, agent.Event{Kind: agent.EventTurnStart, TraceID: "job", Text: "a scheduled job"}))
	n += draws(s.chatEvent(cs, ch, agent.Event{Kind: agent.EventTurnStart, TraceID: "2", Text: "also do X"}))
	if n += draws(s.chatTick(cs, ch)); n != 0 {
		t.Errorf("drawn %d times more", n)
	}
	late := newChatStream()
	if n := draws(s.openChat(late, ch, "")) + draws(s.chatTick(late, ch)); n != 1 {
		t.Errorf("a page opened while it waits draws it %d times", n)
	}
}

func TestChatSend_AMessageWaitsWhileAToolRuns(t *testing.T) {
	running, release := make(chan struct{}), make(chan struct{})
	r := realTaskServer(t, func(ctx context.Context, _ model.ToolCall) (string, bool, error) {
		close(running)
		select {
		case <-release:
		case <-ctx.Done():
		}
		return "ok", false, nil
	})
	prompts := make(chan string, 8)
	var calls atomic.Int32
	r.fake.GenerateFn = func(_ context.Context, req model.GenerateRequest) (*model.GenerateResponse, error) {
		prompts <- promptOf(req)
		if calls.Add(1) > 1 {
			return &model.GenerateResponse{Text: "both done", FinishReason: "stop"}, nil
		}
		return &model.GenerateResponse{ToolCalls: []model.ToolCall{{ID: "c1", Name: "slow", Arguments: json.RawMessage(`{}`)}}, FinishReason: "tool_calls"}, nil
	}
	typed(t, r.s, "do the big task", here)
	arrived(t, running, "the tool")
	row := waitRows([]string{"also say hello"})
	if body := typed(t, r.s, "also say hello", here); !strings.Contains(body, row) {
		t.Errorf("the message is not shown waiting:\n%s", body)
	}
	if got := r.s.coord.waiting(); !slices.Equal(got, []string{"also say hello"}) {
		t.Errorf("waiting %q", got)
	}
	if page := chatPage(t, r.s); !strings.Contains(page, row) {
		t.Error("the page does not show what waits")
	}
	close(release)
	seen := r.untilEnd(t)
	if len(seen[agent.EventTurnStart]) != 1 || len(seen[agent.EventInterject]) != 1 || len(prompts) != 2 {
		t.Fatalf("%d starts, %d folds, %d model calls, want 1, 1 and 2", len(seen[agent.EventTurnStart]), len(seen[agent.EventInterject]), len(prompts))
	}
	<-prompts
	if second := <-prompts; !strings.Contains(second, "also say hello") {
		t.Errorf("the second prompt lacks the message:\n%s", second)
	}
	if page := chatPage(t, r.s); !strings.Contains(page, waitRows(nil)) {
		t.Error("the page still shows something waiting")
	}
}

func chatPage(t *testing.T, s *Server) string {
	t.Helper()
	r := httptest.NewRequest("GET", "/chat", nil)
	here(r)
	rec := httptest.NewRecorder()
	s.served().ServeHTTP(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /chat: HTTP %d", rec.Code)
	}
	return rec.Body.String()
}

func TestChatPage_ShowsWhatWaits(t *testing.T) {
	s, run, _ := midTaskServer(t)
	const empty = `<div id="chat-wait" class="chat-wait" aria-live="polite"></div>`
	if page := chatPage(t, s); strings.Count(page, empty) != 1 {
		t.Error("an idle page lacks the empty waiting list")
	}
	typed(t, s, "work", here)
	run.next(t, "work", "person")
	sendMidTask(t, s, "make it <b>bold</b>", here)
	want := `<div id="chat-wait" class="chat-wait" aria-live="polite"><div class="msg user"><div class="bubble">make it &lt;b&gt;bold&lt;/b&gt;</div><div class="via dim">waiting</div></div></div>`
	page := chatPage(t, s)
	if strings.Count(page, want) != 1 || strings.Index(page, want) > strings.Index(page, `<form class="composer"`) {
		t.Errorf("the waiting message is not above the box:\n%s", page)
	}
}

func TestChatSend_WhatIsNotAdded(t *testing.T) {
	s, run, _ := midTaskServer(t)
	s.SetTranscript(func() []working.Message {
		return []working.Message{{Role: "assistant", ToolCalls: []model.ToolCall{{ID: "c1", Name: "ui_render", Arguments: json.RawMessage(choicesArgs)}}}}
	})
	typed(t, s, "work", here)
	run.next(t, "work", "person")
	refused := func(what, body, row string) {
		t.Helper()
		if !strings.Contains(body, sysRow(row)) || strings.Contains(body, chatBoxKept) || strings.Contains(body, "chat-wait") {
			t.Errorf("%s: want only the row %q:\n%s", what, row, body)
		}
	}
	refused("a tap", postSend(s, `{"component":"c1","choice":0}`, "").Body.String(),
		"Not sent: your agent is still answering. Send it again when it's done, or press Stop.")
	refused("a command", typed(t, s, "/x", here), "Not sent: /x"+chatCommandUnknown)
	if got := s.coord.waiting(); len(got) != 0 {
		t.Errorf("waiting %q, want nothing", got)
	}
	want := []string{"1", "2", "3", "4", "5", "6", "7", "8"}
	for _, text := range want {
		sendMidTask(t, s, text, here)
	}
	refused("the ninth", typed(t, s, "9", here),
		"Not sent: 8 messages are already waiting for this task. Your message is still in the box — send it again in a moment, or press Stop.")
	if got := s.coord.waiting(); !slices.Equal(got, want) {
		t.Errorf("waiting %q, want %q", got, want)
	}
}

func TestChatSend_TheSameSendTwiceIsOne(t *testing.T) {
	s, run, _ := midTaskServer(t)
	typed(t, s, "work", here)
	run.next(t, "work", "person")
	s.coord.mu.Lock()
	s.coord.started = time.Now()
	s.coord.mu.Unlock()
	if body := typed(t, s, "work", here); !strings.Contains(body, clearChatBox) || strings.Contains(body, `class="msg`) || strings.Contains(body, "chat-wait") {
		t.Errorf("a double submit:\n%s", body)
	}
	if got := s.coord.waiting(); len(got) != 0 {
		t.Errorf("a double submit waits: %q", got)
	}
	sendMidTask(t, s, "also do X", here)
	sendMidTask(t, s, "also do X", here)
	if got := s.coord.waiting(); !slices.Equal(got, []string{"also do X"}) {
		t.Errorf("the newest again: waiting %q", got)
	}
	s.coord.mu.Lock()
	s.coord.started = time.Now().Add(-sameSendWindow)
	s.coord.mu.Unlock()
	sendMidTask(t, s, "work", here)
	if got := s.coord.waiting(); !slices.Equal(got, []string{"also do X", "work"}) {
		t.Errorf("the question again, later: waiting %q", got)
	}
}
