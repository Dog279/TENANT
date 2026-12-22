package dashboard

import (
	"bufio"
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"tenant/internal/agent"
)

type syncResponse struct {
	mu  sync.Mutex
	buf bytes.Buffer
	hdr http.Header
}

func (s *syncResponse) Header() http.Header {
	if s.hdr == nil {
		s.hdr = http.Header{}
	}
	return s.hdr
}
func (s *syncResponse) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(p)
}
func (s *syncResponse) WriteHeader(int) {}
func (s *syncResponse) Flush()          {}
func (s *syncResponse) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}

func TestSSR_Events_StreamsPublishedEvent(t *testing.T) {
	broker := agent.NewBroker(0)
	s := New(Config{}, nil, &fakeTools{}, nil, broker, nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rec := &syncResponse{}
	done := make(chan struct{})
	go func() {
		s.handleEventsSSE(rec, httptest.NewRequest("GET", "/events", nil).WithContext(ctx))
		close(done)
	}()

	deadline := time.After(2 * time.Second)
	for streamed := false; !streamed; {
		broker.Publish(agent.Event{Kind: agent.EventToolCall, Tool: "web_search", Args: "{}"})
		out := rec.String()
		if strings.Contains(out, "event: datastar-patch-elements") &&
			strings.Contains(out, "selector #chat-log") &&
			strings.Contains(out, "mode append") {
			streamed = true
			break
		}
		select {
		case <-deadline:
			t.Fatalf("no #chat-log patch streamed after publishing events:\n%q", out)
		case <-time.After(20 * time.Millisecond):
		}
	}

	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("handler did not return after cancel")
	}
}

func openEvents(t *testing.T, s *Server, path string, seen ...string) *syncResponse {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	rec := &syncResponse{}
	done := make(chan struct{})
	r := httptest.NewRequest("GET", path, nil).WithContext(ctx)
	for _, id := range seen {
		r.Header.Set("Last-Event-ID", id)
	}
	go func() {
		s.handleEventsSSE(rec, r)
		close(done)
	}()
	t.Cleanup(func() { cancel(); <-done })
	return rec
}

func streamed(t *testing.T, rec *syncResponse, what string, ok func(string) bool, poke func()) string {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		if poke != nil {
			poke()
		}
		if out := rec.String(); ok(out) {
			return out
		}
		if time.Now().After(deadline) {
			t.Fatalf("the stream never sent %s:\n%s", what, rec.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestEvents_ApprovalQueueLive(t *testing.T) {
	broker := agent.NewBroker(0)
	fq := &fakeQueue{}
	s := New(Config{}, nil, nil, nil, broker, nil)
	s.SetApprovals(fq)
	rec := openEvents(t, s, "/events")
	streamed(t, rec, "a snapshot", func(out string) bool {
		return strings.HasPrefix(out, "event: datastar-patch-elements\ndata: elements <div id=\"approval-queue\">") &&
			strings.Contains(out, "Nothing is waiting for you.")
	}, nil)

	fq.add(PendingApproval{ID: "ap-7", Category: "exec", Action: "os_exec", Detail: "uname -a", Origin: "local"})
	broker.Publish(agent.Event{Kind: agent.EventApprovalPending})
	streamed(t, rec, "the new request", func(out string) bool { return strings.Contains(out, `id="q-ap-7"`) }, nil)

	if err := fq.Decide("ap-7", "deny"); err != nil {
		t.Fatal(err)
	}
	at := len(rec.String())
	broker.Publish(agent.Event{Kind: agent.EventApprovalResolved})
	streamed(t, rec, "the empty queue", func(out string) bool { return strings.Contains(out[at:], "Nothing is waiting for you.") }, nil)
}

func TestEvents_ANewRequestClearsTheLastAnswersNote(t *testing.T) {
	broker := agent.NewBroker(0)
	s := New(Config{}, nil, nil, nil, broker, nil)
	s.SetApprovals(&fakeQueue{})
	const cleared = `elements <div id="approval-note"></div>`
	for _, path := range []string{"/events", "/events?only=approvals"} {
		rec := openEvents(t, s, path)
		streamed(t, rec, "a snapshot", func(out string) bool { return strings.Contains(out, `id="approval-queue"`) }, nil)
		at := len(rec.String())
		broker.Publish(agent.Event{Kind: agent.EventApprovalResolved})
		if out := streamed(t, rec, "the answered queue", func(out string) bool { return strings.Contains(out[at:], `id="approval-queue"`) }, nil); strings.Contains(out, cleared) {
			t.Errorf("%s: an answer clears its own note:\n%s", path, out)
		}
		broker.Publish(agent.Event{Kind: agent.EventApprovalPending})
		streamed(t, rec, "the cleared note", func(out string) bool { return strings.Contains(out, cleared) }, nil)
	}
}

func TestEvents_ApprovalQueueResyncs(t *testing.T) {
	old := queueResync
	queueResync = 30 * time.Millisecond
	t.Cleanup(func() { queueResync = old })
	fq := &fakeQueue{}
	s := New(Config{}, nil, nil, nil, nil, nil)
	s.SetApprovals(fq)
	rec := openEvents(t, s, "/events?only=approvals")
	streamed(t, rec, "a snapshot", func(out string) bool { return strings.Contains(out, `id="approval-queue"`) }, nil)
	fq.add(PendingApproval{ID: "ap-9", Category: "exec", Action: "os_exec", Origin: "local"})
	streamed(t, rec, "the request, unannounced", func(out string) bool { return strings.Contains(out, `id="q-ap-9"`) }, nil)
}

func TestEvents_OnlyApprovals(t *testing.T) {
	broker := agent.NewBroker(0)
	fq := &fakeQueue{}
	s := New(Config{}, nil, nil, nil, broker, nil)
	s.SetApprovals(fq)
	only := openEvents(t, s, "/events?only=approvals")
	all := openEvents(t, s, "/events")
	fq.add(PendingApproval{ID: "ap-3", Category: "exec", Action: "os_exec", Origin: "local"})
	poke := func() {
		broker.Publish(agent.Event{Kind: agent.EventToolCall, Tool: "web_search", Args: "{}"})
		broker.Publish(agent.Event{Kind: agent.EventApprovalPending})
	}
	streamed(t, all, "the chat and the queue", func(out string) bool {
		return strings.Contains(out, "selector #chat-log") && strings.Contains(out, `id="q-ap-3"`)
	}, poke)
	out := streamed(t, only, "the queue", func(out string) bool { return strings.Contains(out, `id="q-ap-3"`) }, poke)
	if strings.Contains(out, "#chat-log") {
		t.Errorf("?only=approvals streamed the chat:\n%s", out)
	}
}

func TestEvents_OutlivesWriteTimeoutPastSnapshot(t *testing.T) {
	broker := agent.NewBroker(0)
	s := New(Config{}, nil, nil, nil, broker, nil)
	const timeout = 40 * time.Millisecond
	hs := httptest.NewServer(s.handlerWithWriteTimeout(timeout))
	defer hs.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, hs.URL+"/events", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	time.Sleep(3 * timeout)
	broker.Publish(agent.Event{Kind: agent.EventToolCall, Tool: "web_search", Args: "{}"})
	got := make(chan bool, 1)
	go func() {
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			if strings.Contains(sc.Text(), "selector #chat-log") {
				got <- true
				return
			}
		}
		got <- false
	}()
	select {
	case ok := <-got:
		if !ok {
			t.Fatal("the stream closed before the event after the deadline")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no event after the write deadline")
	}
}

func TestEvents_ThinkingRowThenHowLong(t *testing.T) {
	old := thinkingEvery
	thinkingEvery = 20 * time.Millisecond
	t.Cleanup(func() { thinkingEvery = old })
	broker := agent.NewBroker(0)
	s := New(Config{}, nil, nil, nil, broker, nil)
	rec := openEvents(t, s, "/events")
	row := `id="chat-thinking"`
	streamed(t, rec, "the thinking row", func(out string) bool { return strings.Contains(out, row) }, func() {
		if !strings.Contains(rec.String(), row) {
			broker.Publish(agent.Event{Kind: agent.EventThinking, Iter: 1})
		}
	})
	streamed(t, rec, "a tick", func(out string) bool { return strings.Count(out, row) >= 3 }, nil)

	at := len(rec.String())
	broker.Publish(agent.Event{Kind: agent.EventThought, Iter: 1, Duration: 1500 * time.Millisecond})
	out := streamed(t, rec, "the call's end", func(out string) bool { return strings.Contains(out[at:], "thought for 1.5s") }, nil)
	if end := out[at:]; !strings.Contains(end, "mode remove\ndata: selector #chat-thinking\n") {
		t.Fatalf("the thinking row was not removed:\n%s", end)
	}
	after := len(out)
	time.Sleep(3 * thinkingEvery)
	if n := strings.Count(rec.String()[after:], row); n != 0 {
		t.Fatalf("the row kept ticking after the call ended (%d patches)", n)
	}

	at = len(rec.String())
	broker.Publish(agent.Event{Kind: agent.EventTurnEnd, Duration: 3 * time.Second, Think: 2 * time.Second, Tools: time.Second})
	streamed(t, rec, "the turn's split", func(out string) bool { return strings.Contains(out[at:], "turn 3s — thinking 2s · tools 1s") }, nil)

	at = len(rec.String())
	broker.Publish(agent.Event{Kind: agent.EventThinking, Agent: "writer"})
	broker.Publish(agent.Event{Kind: agent.EventToolCall, Tool: "marker", Args: "{}"})
	out = streamed(t, rec, "the marker", func(out string) bool { return strings.Contains(out[at:], "marker") }, nil)
	if strings.Contains(out[at:], row) {
		t.Fatalf("a sub-agent's call showed as the chat's:\n%s", out[at:])
	}
}

func TestThinkingRow(t *testing.T) {
	if got := thinkingRow(0); !strings.Contains(got, ">thinking…<") {
		t.Errorf("row at 0 = %s", got)
	}
	if got := thinkingRow(75 * time.Second); !strings.Contains(got, ">thinking… 1m 15s<") {
		t.Errorf("row at 75s = %s", got)
	}
}
