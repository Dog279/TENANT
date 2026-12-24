package dashboard

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"tenant/internal/agent"
	"tenant/internal/logs/catalog"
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
	for who, set := range map[string]func(*http.Request){"person": here, "script": withKey} {
		s, run, _ := midTaskServer(t)
		typed(t, s, "work", set)
		run.next(t, "work", who)
		if s.coord.carriedOver() {
			t.Errorf("%s: a typed task counts as carried over", who)
		}
		addMidTask(t, s, "also do X", set)
		addMidTask(t, s, "and Y", set)
		if got := s.coord.waiting(); !slices.Equal(got, []string{"also do X", "and Y"}) {
			t.Errorf("%s: waiting %q", who, got)
		}
		run.release <- struct{}{}
		run.next(t, "also do X\n\nand Y", who)
		if !s.coord.carriedOver() || len(s.coord.waiting()) != 0 {
			t.Errorf("%s: carried %v, waiting %q", who, s.coord.carriedOver(), s.coord.waiting())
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
		if s.coord.carriedOver() || len(run.started) != 0 {
			t.Errorf("%s: something was carried over twice", who)
		}
	}
}

func TestChatSend_StopWithholdsWhatWasWaiting(t *testing.T) {
	s, run, events := midTaskServer(t)
	typed(t, s, "work", here)
	run.next(t, "work", "person")
	addMidTask(t, s, "also do X", here)
	r := httptest.NewRequest("POST", "/chat/stop", nil)
	here(r)
	rec := httptest.NewRecorder()
	s.served().ServeHTTP(rec, r)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("stop: HTTP %d %q", rec.Code, rec.Body)
	}
	onlyEvent(t, s, run, events, "Not sent: the task was stopped before your agent read this message: also do X")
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
	if n := refusals(); n != 1 {
		t.Errorf("%d security events, want one", n)
	}
	if s := New(Config{}, nil, &fakeTools{}, nil, nil, nil); s.coord.interject("x", true).reason() != "chat is not available on this Tenant" {
		t.Error("a Tenant with no agent does not say so")
	}
}
