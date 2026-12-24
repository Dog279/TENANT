package dashboard

import (
	"context"
	"encoding/json"
	"net"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gobwas/ws"
	"github.com/gobwas/ws/wsutil"

	"tenant/internal/agent"
)

type wsFakeRunner struct {
	mu        sync.Mutex
	turnQuery []string
	inbox     *agent.Inbox

	started  chan string
	release  chan struct{}
	canceled chan struct{}
}

func newWSFakeRunner() *wsFakeRunner {
	return &wsFakeRunner{
		started:  make(chan string, 8),
		release:  make(chan struct{}),
		canceled: make(chan struct{}, 8),
	}
}

func (f *wsFakeRunner) Turn(ctx context.Context, r agent.TurnRequest) (*agent.TurnResult, error) {
	f.mu.Lock()
	f.turnQuery = append(f.turnQuery, r.UserQuery)
	f.inbox = r.Inbox
	f.mu.Unlock()

	select {
	case f.started <- r.UserQuery:
	default:
	}

	select {
	case <-f.release:
		return &agent.TurnResult{Response: "ok"}, nil
	case <-ctx.Done():
		select {
		case f.canceled <- struct{}{}:
		default:
		}
		return nil, ctx.Err()
	}
}

func (f *wsFakeRunner) turns() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.turnQuery...)
}

func (f *wsFakeRunner) interjections() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.inbox.Waiting()
}

func wsTestServer(t *testing.T, runner AgentRunner) (*agent.Broker, *httptest.Server) {
	t.Helper()
	broker := agent.NewBroker(0)
	s := New(Config{}, runner, nil, nil, broker, nil)
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	return broker, ts
}

func wsDial(t *testing.T, ts *httptest.Server) net.Conn {
	t.Helper()
	url := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	conn, _, _, err := ws.Dial(ctx, url)
	if err != nil {
		t.Fatalf("ws dial: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func readClientEvent(t *testing.T, conn net.Conn) wsEventOut {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	data, err := wsutil.ReadServerText(conn)
	if err != nil {
		t.Fatalf("read server frame: %v", err)
	}
	var ev wsEventOut
	if err := json.Unmarshal(data, &ev); err != nil {
		t.Fatalf("decode frame %q: %v", data, err)
	}
	return ev
}

func writeClientMsg(t *testing.T, conn net.Conn, m wsClientMsg) {
	t.Helper()
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("marshal client msg: %v", err)
	}
	if err := wsutil.WriteClientText(conn, b); err != nil {
		t.Fatalf("write client frame: %v", err)
	}
}

func TestWSStreamsBrokerEvents(t *testing.T) {
	broker, ts := wsTestServer(t, newWSFakeRunner())
	conn := wsDial(t, ts)

	want := agent.Event{
		Kind:   agent.EventToolResult,
		Iter:   2,
		Tool:   "web_read",
		Result: "page text",
		IsErr:  false,
	}
	got := make(chan wsEventOut, 1)
	go func() {
		got <- readClientEvent(t, conn)
	}()

	deadline := time.After(3 * time.Second)
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		broker.Publish(want)
		select {
		case ev := <-got:
			if ev.Kind != string(want.Kind) || ev.Tool != want.Tool ||
				ev.Result != want.Result || ev.Iter != want.Iter {
				t.Fatalf("frame = %+v, want kind/tool/result/iter from %+v", ev, want)
			}
			return
		case <-tick.C:
		case <-deadline:
			t.Fatal("client never received the published event")
		}
	}
}

func TestWSDispatchesTurn(t *testing.T) {
	runner := newWSFakeRunner()
	_, ts := wsTestServer(t, runner)
	conn := wsDial(t, ts)

	writeClientMsg(t, conn, wsClientMsg{Type: "turn", Text: "hi"})

	select {
	case q := <-runner.started:
		if q != "hi" {
			t.Fatalf("Turn query = %q, want %q", q, "hi")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Turn was not invoked")
	}
	if turns := runner.turns(); len(turns) != 1 || turns[0] != "hi" {
		t.Fatalf("recorded turns = %v, want [hi]", turns)
	}
	close(runner.release)
}

func TestWSInterject(t *testing.T) {
	runner := newWSFakeRunner()
	_, ts := wsTestServer(t, runner)
	conn := wsDial(t, ts)

	writeClientMsg(t, conn, wsClientMsg{Type: "interject", Text: "before any turn"})
	if ev := readClientEvent(t, conn); ev.Kind != "notice" || ev.Text != "not added: no task is running" {
		t.Fatalf("a message with no task running: %+v", ev)
	}
	writeClientMsg(t, conn, wsClientMsg{Type: "turn", Text: "hi"})
	select {
	case <-runner.started:
	case <-time.After(3 * time.Second):
		t.Fatal("Turn was not invoked")
	}
	writeClientMsg(t, conn, wsClientMsg{Type: "interject", Text: "also do X"})
	waitInterjections(t, runner, "also do X")
	close(runner.release)
}

func waitInterjections(t *testing.T, runner *wsFakeRunner, want ...string) {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		if got := runner.interjections(); slices.Equal(got, want) {
			return
		}
		select {
		case <-deadline:
			t.Fatalf("interjections %q, want %q", runner.interjections(), want)
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func TestWSSerializesTurns(t *testing.T) {
	runner := newWSFakeRunner()
	_, ts := wsTestServer(t, runner)
	conn := wsDial(t, ts)

	writeClientMsg(t, conn, wsClientMsg{Type: "turn", Text: "first"})
	select {
	case q := <-runner.started:
		if q != "first" {
			t.Fatalf("first turn query = %q", q)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("first turn never started")
	}

	writeClientMsg(t, conn, wsClientMsg{Type: "turn", Text: "second"})
	ev := readClientEvent(t, conn)
	if ev.Kind != "notice" {
		t.Fatalf("expected notice frame, got %+v", ev)
	}

	select {
	case q := <-runner.started:
		t.Fatalf("second turn unexpectedly started with %q", q)
	case <-time.After(100 * time.Millisecond):
	}
	if turns := runner.turns(); len(turns) != 1 {
		t.Fatalf("recorded turns = %v, want exactly one", turns)
	}
	close(runner.release)
}

func TestWSStopCancelsTurn(t *testing.T) {
	runner := newWSFakeRunner()
	_, ts := wsTestServer(t, runner)
	conn := wsDial(t, ts)

	writeClientMsg(t, conn, wsClientMsg{Type: "turn", Text: "work"})
	select {
	case <-runner.started:
	case <-time.After(3 * time.Second):
		t.Fatal("turn never started")
	}

	writeClientMsg(t, conn, wsClientMsg{Type: "stop"})
	select {
	case <-runner.canceled:
	case <-time.After(3 * time.Second):
		t.Fatal("stop did not cancel the in-flight turn")
	}
}

func TestWSDisconnectCancelsTurn(t *testing.T) {
	runner := newWSFakeRunner()
	_, ts := wsTestServer(t, runner)
	conn := wsDial(t, ts)

	writeClientMsg(t, conn, wsClientMsg{Type: "turn", Text: "work"})
	select {
	case <-runner.started:
	case <-time.After(3 * time.Second):
		t.Fatal("turn never started")
	}

	_ = conn.Close()
	select {
	case <-runner.canceled:
	case <-time.After(3 * time.Second):
		t.Fatal("disconnect did not cancel the in-flight turn")
	}
}

func TestWSBroadcastsToAllClients(t *testing.T) {
	broker, ts := wsTestServer(t, newWSFakeRunner())
	connA := wsDial(t, ts)
	connB := wsDial(t, ts)

	want := agent.Event{Kind: agent.EventToolResult, Iter: 1, Tool: "web_read", Result: "shared"}

	gotA := make(chan wsEventOut, 1)
	gotB := make(chan wsEventOut, 1)
	go func() { gotA <- readClientEvent(t, connA) }()
	go func() { gotB <- readClientEvent(t, connB) }()

	deadline := time.After(3 * time.Second)
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	doneA, doneB := false, false
	for !doneA || !doneB {
		broker.Publish(want)
		select {
		case ev := <-gotA:
			if ev.Tool != want.Tool || ev.Result != want.Result {
				t.Fatalf("client A frame = %+v, want tool/result from %+v", ev, want)
			}
			doneA = true
		case ev := <-gotB:
			if ev.Tool != want.Tool || ev.Result != want.Result {
				t.Fatalf("client B frame = %+v, want tool/result from %+v", ev, want)
			}
			doneB = true
		case <-tick.C:
		case <-deadline:
			t.Fatalf("not all clients received the event (A=%v B=%v)", doneA, doneB)
		}
	}
}

func TestWSServerWideSerialization(t *testing.T) {
	runner := newWSFakeRunner()
	_, ts := wsTestServer(t, runner)
	connA := wsDial(t, ts)
	connB := wsDial(t, ts)

	writeClientMsg(t, connA, wsClientMsg{Type: "turn", Text: "from-A"})
	select {
	case q := <-runner.started:
		if q != "from-A" {
			t.Fatalf("first turn query = %q, want from-A", q)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("client A's turn never started")
	}

	writeClientMsg(t, connB, wsClientMsg{Type: "turn", Text: "from-B"})
	ev := readClientEvent(t, connB)
	if ev.Kind != "notice" {
		t.Fatalf("client B expected a busy notice, got %+v", ev)
	}
	select {
	case q := <-runner.started:
		t.Fatalf("client B's turn unexpectedly started with %q", q)
	case <-time.After(100 * time.Millisecond):
	}
	if got := runner.turns(); len(got) != 1 || got[0] != "from-A" {
		t.Fatalf("recorded turns = %v, want exactly [from-A]", got)
	}

	close(runner.release)
	deadline := time.After(3 * time.Second)
	for {
		writeClientMsg(t, connB, wsClientMsg{Type: "turn", Text: "from-B-again"})
		select {
		case q := <-runner.started:
			if q != "from-B-again" {
				t.Fatalf("client B's later turn query = %q", q)
			}
			return
		case <-time.After(50 * time.Millisecond):
		case <-deadline:
			t.Fatal("client B could not start a turn after A's completed")
		}
	}
}

func TestWSNonOwnerStopIgnored(t *testing.T) {
	runner := newWSFakeRunner()
	_, ts := wsTestServer(t, runner)
	connA := wsDial(t, ts)
	connB := wsDial(t, ts)

	writeClientMsg(t, connA, wsClientMsg{Type: "turn", Text: "owned-by-A"})
	select {
	case <-runner.started:
	case <-time.After(3 * time.Second):
		t.Fatal("client A's turn never started")
	}

	writeClientMsg(t, connB, wsClientMsg{Type: "stop"})
	select {
	case <-runner.canceled:
		t.Fatal("non-owner stop canceled the active turn")
	case <-time.After(200 * time.Millisecond):
	}

	writeClientMsg(t, connA, wsClientMsg{Type: "stop"})
	select {
	case <-runner.canceled:
	case <-time.After(3 * time.Second):
		t.Fatal("owner stop did not cancel the active turn")
	}
}

func TestWSNonOwnerDisconnectKeepsTurn(t *testing.T) {
	runner := newWSFakeRunner()
	_, ts := wsTestServer(t, runner)
	connA := wsDial(t, ts)
	connB := wsDial(t, ts)

	writeClientMsg(t, connA, wsClientMsg{Type: "turn", Text: "owned-by-A"})
	select {
	case <-runner.started:
	case <-time.After(3 * time.Second):
		t.Fatal("client A's turn never started")
	}

	_ = connB.Close()
	select {
	case <-runner.canceled:
		t.Fatal("non-owner disconnect canceled the active turn")
	case <-time.After(200 * time.Millisecond):
	}

	_ = connA.Close()
	select {
	case <-runner.canceled:
	case <-time.After(3 * time.Second):
		t.Fatal("owner disconnect did not cancel the active turn")
	}
}
