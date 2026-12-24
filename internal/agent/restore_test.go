package agent_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"tenant/internal/agent"
	"tenant/internal/logs/event/eventtest"
	"tenant/internal/memory/archive"
	"tenant/internal/memory/assemble"
	"tenant/internal/memory/compress"
	"tenant/internal/memory/episodic"
	"tenant/internal/memory/working"
	"tenant/internal/model"
	"tenant/internal/model/testllm"
	"tenant/internal/plugins/desktop"
	"tenant/internal/plugins/web"
)

const interrupted = "interrupted: this tool call has no result on record. The task was cut off before it finished, so it may or may not have taken effect. Check before you repeat it."

var (
	operator   = agent.ByOperator(context.Background())
	noteSpec   = model.ToolSpec{Name: "note", Parameters: json.RawMessage(`{}`)}
	recallSpec = model.ToolSpec{Name: "recall", Parameters: json.RawMessage(`{}`), Gate: "recall"}
	savedAt    = time.Date(2026, 5, 21, 12, 0, 0, 0, time.UTC)
)

type sessionRig struct {
	*agent.Agent
	fake     *testllm.Fake
	w        *working.Set
	episodes *episodic.Store
}

func rig(t *testing.T, dir, session string, tools []model.ToolSpec, d agent.ToolDispatcher, mutate ...func(*agent.Config)) sessionRig {
	t.Helper()
	own := func(c *agent.Config) { c.SessionID, c.Archive = session, archive.NewWriter(dir) }
	a, fake, w, episodes := buildAgentFull(t, model.Profile{}, tools, d, nil, nil, append([]func(*agent.Config){own}, mutate...)...)
	scriptCalls(fake)
	return sessionRig{a, fake, w, episodes}
}

func (r sessionRig) load(t *testing.T, id string) agent.LoadedSession {
	t.Helper()
	got, err := r.LoadSession(operator, id)
	if err != nil {
		t.Fatalf("load %s: %v", id, err)
	}
	if got.SessionID != id || r.SessionID() != id || got.Messages != r.w.Len() {
		t.Fatalf("loaded %+v, the agent is in %s with %d messages", got, r.SessionID(), r.w.Len())
	}
	strictPairs(t, requestShape(r.w.Messages()))
	return got
}

func (r sessionRig) follow(t *testing.T, query string) []model.Message {
	t.Helper()
	r.fake.Reset()
	ask(t, r.Agent, query)
	if len(r.fake.Generated) == 0 {
		t.Fatal("the model was not asked")
	}
	msgs := r.fake.Generated[0].Messages
	strictPairs(t, msgs)
	return msgs
}

func (r sessionRig) state(t *testing.T) string {
	t.Helper()
	raw, err := json.Marshal(r.w.Messages())
	if err != nil {
		t.Fatal(err)
	}
	return r.SessionID() + "|" + r.ConversationID() + "|" + string(raw)
}

func requestShape(msgs []working.Message) []model.Message {
	var out []model.Message
	for _, m := range msgs {
		out = append(out, model.Message{Role: m.Role, Content: m.Content, ToolCalls: m.ToolCalls, ToolCallID: m.ToolCallID})
	}
	return out
}

func strictPairs(t *testing.T, msgs []model.Message) {
	t.Helper()
	open, started := map[string]int{}, false
	for i, m := range msgs {
		if m.Role == "system" {
			continue
		}
		if !started && m.Role != "user" {
			t.Errorf("the first message is a %s message, want user", m.Role)
		}
		started = true
		if m.Role == "tool" {
			if open[m.ToolCallID] == 0 {
				t.Errorf("message %d answers %q, which the message before it did not call", i, m.ToolCallID)
				continue
			}
			if open[m.ToolCallID]--; open[m.ToolCallID] == 0 {
				delete(open, m.ToolCallID)
			}
			continue
		}
		if len(open) > 0 {
			t.Errorf("message %d (%s) comes before the results of %v", i, m.Role, open)
		}
		open = map[string]int{}
		for _, tc := range m.ToolCalls {
			open[tc.ID]++
		}
	}
	if len(open) > 0 {
		t.Errorf("the list ends without the results of %v", open)
	}
	if !started {
		t.Error("no message at all")
	}
}

func save(t *testing.T, dir, session string, events ...archive.Event) {
	t.Helper()
	w := archive.NewWriter(dir)
	for i, ev := range events {
		ev.SessionID = session
		if ev.AgentID == "" {
			ev.AgentID = "test-agent"
		}
		if ev.Timestamp.IsZero() {
			ev.Timestamp = savedAt.Add(time.Duration(i) * time.Second)
		}
		if err := w.Append(ev); err != nil {
			t.Fatal(err)
		}
	}
}

func appendRaw(t *testing.T, dir, session string, raw []byte) {
	t.Helper()
	f, err := os.OpenFile(archive.PathFor(dir, savedAt, session), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func said(role, text string) archive.Event { return archive.Event{Role: role, Content: text} }

func asked(ids ...string) archive.Event {
	ev := archive.Event{Role: "assistant"}
	for _, id := range ids {
		ev.ToolCalls = append(ev.ToolCalls, archive.ToolCall{ID: id, Name: "note", Arguments: json.RawMessage(`{}`)})
	}
	return ev
}

func result(id, text string) archive.Event {
	return archive.Event{Role: "tool", ToolResult: &archive.ToolResult{CallID: id, Content: text}}
}

func contents(msgs []working.Message) string {
	var out []string
	for _, m := range msgs {
		out = append(out, m.Role+":"+m.Content)
	}
	return strings.Join(out, " | ")
}

func requestText(msgs []model.Message) string {
	var b strings.Builder
	for _, m := range msgs {
		b.WriteString(m.Content + "\n")
	}
	return b.String()
}

func TestLoadSession_ToolCallsRoundTrip(t *testing.T) {
	dir := t.TempDir()
	tools := []model.ToolSpec{noteSpec, recallSpec}
	long := "the pear is ripe\n" + strings.Repeat("0123456789abcdef\n", 6000)
	d := agent.DispatcherFunc(func(_ context.Context, c model.ToolCall) (string, bool, error) {
		if c.ID == "c2" {
			return "no such note", true, nil
		}
		return long, false, nil
	})
	readOn := func(c *agent.Config) {
		p, err := c.Router.ForRole(model.RolePlanner)
		if err != nil {
			t.Fatal(err)
		}
		p.Capabilities = map[string]any{"recall": true}
		if err := c.Router.SetProfiles([]model.Profile{p}); err != nil {
			t.Fatal(err)
		}
	}
	a := rig(t, dir, "sess-a", tools, d, readOn)
	scriptCalls(a.fake, call("c1", "note", map[string]any{"n": 1}), call("c2", "note", map[string]any{"n": 2}))
	ask(t, a.Agent, "read my notes")

	b := rig(t, dir, "sess-b", tools, d, readOn)
	got := b.load(t, "sess-a")
	if got.Messages != 6 || got.Repaired+got.Dropped+got.Skipped+got.Clipped != 0 || got.Current || got.Compacted {
		t.Errorf("loaded %+v, want 6 messages and nothing repaired", got)
	}
	shape := func(msgs []working.Message) string {
		var out strings.Builder
		for _, m := range msgs {
			fmt.Fprintf(&out, "%s %q %s %v\n", m.Role, m.Content, m.ToolCallID, m.ToolError)
			for _, tc := range m.ToolCalls {
				fmt.Fprintf(&out, "  %s %s %s\n", tc.ID, tc.Name, tc.Arguments)
			}
		}
		return out.String()
	}
	if want, have := shape(a.w.Messages()), shape(b.w.Messages()); have != want {
		t.Errorf("the rebuilt messages differ from the live ones:\nlive\n%.900s\nrebuilt\n%.900s", want, have)
	}
	if m := b.w.Messages()[2]; !strings.Contains(m.Content, `recall(call_id="c1"`) {
		t.Errorf("the long result was not cut with a note to read on; the test does not cover it: …%q", m.Content[max(0, len(m.Content)-300):])
	}
	sent := requestText(b.follow(t, "and now?"))
	for _, want := range []string{"read my notes", "the pear is ripe", "no such note", "and now?"} {
		if !strings.Contains(sent, want) {
			t.Errorf("the next request lacks %q", want)
		}
	}
}

func TestLoadSession_KeepsWritingToTheSameSession(t *testing.T) {
	dir := t.TempDir()
	save(t, dir, "sess-a", said("user", "old question"), said("assistant", "old answer"))
	var sawSession string
	b := rig(t, dir, "sess-b", []model.ToolSpec{noteSpec}, agent.DispatcherFunc(func(ctx context.Context, _ model.ToolCall) (string, bool, error) {
		sawSession = agent.Conversation(ctx)
		return "noted", false, nil
	}))
	b.load(t, "sess-a")
	scriptCalls(b.fake, call("c1", "note", map[string]any{}))
	b.follow(t, "go on")
	if sawSession != "sess-a" {
		t.Errorf("the tool ran in session %q, want sess-a", sawSession)
	}
	if events := archivedEvents(t, dir, "sess-a"); len(events) != 6 || events[2].Content != "go on" || events[5].Content != "done" {
		t.Errorf("sess-a holds %d events: %+v", len(events), events)
	}
	if events := archivedEvents(t, dir, "sess-b"); len(events) != 0 {
		t.Errorf("the session left was written to: %+v", events)
	}
	eps, err := b.episodes.List(context.Background(), episodic.ListFilter{})
	if err != nil || len(eps) != 1 || eps[0].SessionID != "sess-a" {
		t.Errorf("episodes = %+v, %v, want one of sess-a", eps, err)
	}
}

func TestLoadSession_InterruptedTurn(t *testing.T) {
	t.Run("cancelled inside a tool", func(t *testing.T) {
		dir := t.TempDir()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		a := rig(t, dir, "sess-a", []model.ToolSpec{noteSpec}, agent.DispatcherFunc(func(ctx context.Context, _ model.ToolCall) (string, bool, error) {
			cancel()
			return "", false, ctx.Err()
		}), func(c *agent.Config) { c.Stopping = func() bool { return true } })
		scriptCalls(a.fake, call("c1", "note", map[string]any{}))
		if res, err := a.Turn(ctx, agent.TurnRequest{UserQuery: "start the job"}); err != nil || !errors.Is(res.Error, context.Canceled) {
			t.Fatalf("the turn was not cut off: %+v, %v", res, err)
		}
		b := rig(t, dir, "sess-b", []model.ToolSpec{noteSpec}, dispatchOK("unused"))
		if got := b.load(t, "sess-a"); got.Messages != 3 {
			t.Errorf("loaded %d messages, want the question, the call and its result: %s", got.Messages, contents(b.w.Messages()))
		}
		if sent := requestText(b.follow(t, "what happened?")); !strings.Contains(sent, "start the job") {
			t.Errorf("the next request lost the cut-off task: %s", sent)
		}
	})
	t.Run("one of two calls unanswered", func(t *testing.T) {
		dir := t.TempDir()
		save(t, dir, "sess-a", said("user", "do both"), asked("c1", "c2"), result("c2", "second done"))
		b := rig(t, dir, "sess-b", nil, dispatchOK("unused"))
		if got := b.load(t, "sess-a"); got.Repaired != 1 || got.Dropped != 0 || got.Messages != 4 {
			t.Errorf("loaded %+v, want one repaired call and 4 messages", got)
		}
		if m := b.w.Messages()[2]; m.ToolCallID != "c1" || m.Content != interrupted || !m.ToolError {
			t.Errorf("the unanswered call got %+v", m)
		}
		if sent := requestText(b.follow(t, "go on")); !strings.Contains(sent, interrupted) || !strings.Contains(sent, "second done") {
			t.Errorf("the next request lacks a result: %s", sent)
		}
	})
}

func TestLoadSession_RefusedWhileATurnRuns(t *testing.T) {
	dir := t.TempDir()
	save(t, dir, "sess-a", said("user", "old question"), said("assistant", "old answer"))
	b := rig(t, dir, "sess-b", nil, dispatchOK("unused"))
	started, release := make(chan struct{}), make(chan struct{})
	b.fake.GenerateFn = func(context.Context, model.GenerateRequest) (*model.GenerateResponse, error) {
		close(started)
		<-release
		return &model.GenerateResponse{Text: "done"}, nil
	}
	ended := make(chan error, 1)
	go func() {
		_, err := b.Turn(context.Background(), agent.TurnRequest{UserQuery: "hi"})
		ended <- err
	}()
	<-started
	was := b.state(t)
	if _, err := b.LoadSession(operator, "sess-a"); !errors.Is(err, agent.ErrSessionBusy) {
		t.Errorf("a load under a running turn: %v, want busy", err)
	}
	if now := b.state(t); now != was {
		t.Errorf("the refused load changed the agent:\n%s\n%s", was, now)
	}
	close(release)
	if err := <-ended; err != nil {
		t.Fatal(err)
	}
	b.load(t, "sess-a")
}

func TestLoadSession_RefusedWhileCompacting(t *testing.T) {
	dir := t.TempDir()
	save(t, dir, "sess-a", said("user", "old question"))
	c := blockedCompactor{make(chan struct{}), make(chan struct{})}
	b := rig(t, dir, "sess-b", nil, dispatchOK("unused"), func(cfg *agent.Config) { cfg.Compactor = c })
	b.w.Append(working.Message{Role: "user", Content: "current"})
	ended := make(chan struct{})
	go func() { defer close(ended); _, _, _ = b.CompactNow(context.Background()) }()
	<-c.started
	was := b.state(t)
	if _, err := b.LoadSession(operator, "sess-a"); !errors.Is(err, agent.ErrSessionBusy) {
		t.Errorf("a load under a compaction: %v, want busy", err)
	}
	if now := b.state(t); now != was {
		t.Errorf("the refused load changed the agent:\n%s\n%s", was, now)
	}
	close(c.release)
	<-ended
	b.load(t, "sess-a")
}

func TestLoadSession_AgainstTurnsStarting(t *testing.T) {
	dir := t.TempDir()
	ids := []string{"sess-a", "sess-c"}
	for _, id := range ids {
		save(t, dir, id, said("user", "question of "+id), said("assistant", "answer"))
	}
	b := rig(t, dir, "sess-b", nil, dispatchOK("unused"))
	b.fake.GenerateFn = func(_ context.Context, req model.GenerateRequest) (*model.GenerateResponse, error) {
		before := b.w.Messages()
		time.Sleep(time.Millisecond)
		after := b.w.Messages()
		if len(before) == 0 || contents(before) != contents(after) || !strings.HasPrefix(before[len(before)-1].Content, "turn ") {
			t.Errorf("a turn saw its messages replaced: %s, then %s", contents(before), contents(after))
		}
		return &model.GenerateResponse{Text: "done"}, nil
	}
	var loads atomic.Int64
	over, deadline := make(chan struct{}), time.Now().Add(20*time.Second)
	var wg sync.WaitGroup
	wg.Go(func() {
		defer close(over)
		for i := 0; i < 30 || (loads.Load() < 3 && time.Now().Before(deadline)); i++ {
			if _, err := b.Turn(context.Background(), agent.TurnRequest{UserQuery: fmt.Sprintf("turn %d", i)}); err != nil {
				t.Error(err)
			}
			time.Sleep(200 * time.Microsecond)
		}
	})
	wg.Go(func() {
		for i := 0; ; i++ {
			select {
			case <-over:
				return
			default:
			}
			got, err := b.LoadSession(operator, ids[i%2])
			if err != nil && !errors.Is(err, agent.ErrSessionBusy) {
				t.Error(err)
			}
			if err == nil && !got.Current {
				loads.Add(1)
			}
			time.Sleep(100 * time.Microsecond)
		}
	})
	wg.Wait()
	if loads.Load() < 3 {
		t.Error("too few loads ran between the turns; the test does not cover it")
	}
}

func TestLoadSession_Refusals(t *testing.T) {
	dir := t.TempDir()
	save(t, dir, "sess-a", said("user", "old question"))
	save(t, dir, "sess-mute", said("assistant", "nobody asked"), result("c1", "x"))
	counted := 0
	hook := func(c *agent.Config) { c.OnSessionLoad = func() { counted++ } }
	b := rig(t, dir, "sess-b", nil, dispatchOK("unused"), hook)
	bare := rig(t, dir, "sess-b", nil, dispatchOK("unused"), hook, func(c *agent.Config) { c.Archive = nil })
	rec := eventtest.Capture(t)
	for _, tc := range []struct {
		name string
		on   sessionRig
		ctx  context.Context
		id   string
		want error
	}{
		{"not the operator", b, context.Background(), "sess-a", agent.ErrNotOperator},
		{"no archive", bare, operator, "sess-a", agent.ErrSessionNotFound},
		{"empty id", b, operator, "", agent.ErrSessionNotFound},
		{"path in the id", b, operator, "../sess-a", agent.ErrSessionNotFound},
		{"id too long", b, operator, strings.Repeat("a", 129), agent.ErrSessionNotFound},
		{"unknown id", b, operator, "sess-none", agent.ErrSessionNotFound},
		{"no question in it", b, operator, "sess-mute", agent.ErrSessionNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			was := tc.on.state(t)
			got, err := tc.on.LoadSession(tc.ctx, tc.id)
			if !errors.Is(err, tc.want) || got != (agent.LoadedSession{}) {
				t.Errorf("got %+v, %v, want %v", got, err, tc.want)
			}
			if now := tc.on.state(t); now != was {
				t.Errorf("the refusal changed the agent:\n%s\n%s", was, now)
			}
		})
	}
	if counted != 0 || len(rec.Events()) != 0 {
		t.Errorf("refusals called the hook %d times and logged %d events", counted, len(rec.Events()))
	}
}

func TestLoadSession_CancelledIsQuiet(t *testing.T) {
	dir := t.TempDir()
	save(t, dir, "sess-a", said("user", "old question"))
	b := rig(t, dir, "sess-b", nil, dispatchOK("unused"))
	rec := eventtest.Capture(t)
	ctx, cancel := context.WithCancel(operator)
	cancel()
	was := b.state(t)
	if _, err := b.LoadSession(ctx, "sess-a"); !errors.Is(err, context.Canceled) {
		t.Errorf("a cancelled load: %v", err)
	}
	if now := b.state(t); now != was || len(rec.Events()) != 0 {
		t.Errorf("a cancelled load logged %d events and left %s", len(rec.Events()), now)
	}
}

func TestLoadSession_OtherAgentsSessionIsNotFound(t *testing.T) {
	dir := t.TempDir()
	save(t, dir, "sess-other", archive.Event{AgentID: "someone-else", Role: "user", Content: "theirs"})
	save(t, dir, "sess-relay", said("user", "mine"), archive.Event{Origin: archive.OriginRelay, Role: "user", Content: "from the relay"})
	save(t, dir, "sess-own", archive.Event{Origin: archive.OriginOperator, Role: "user", Content: "mine"}, said("assistant", "from before origins"))
	b := rig(t, dir, "sess-b", nil, dispatchOK("unused"), func(c *agent.Config) { c.Origin = archive.OriginOperator })
	was := b.state(t)
	for _, id := range []string{"sess-other", "sess-relay"} {
		if _, err := b.LoadSession(operator, id); !errors.Is(err, agent.ErrSessionNotFound) {
			t.Errorf("%s: %v, want not found", id, err)
		}
	}
	if now := b.state(t); now != was {
		t.Errorf("the agent changed: %s", now)
	}
	b.load(t, "sess-own")
}

func TestLoadSession_CurrentSessionIsANoOp(t *testing.T) {
	b := rig(t, t.TempDir(), "sess-b", nil, dispatchOK("unused"), func(c *agent.Config) {
		c.OnSessionLoad = func() { t.Error("the hook ran for the session already open") }
	})
	ask(t, b.Agent, "hello")
	was := b.state(t)
	got, err := b.LoadSession(operator, "sess-b")
	if err != nil || got != (agent.LoadedSession{SessionID: "sess-b", Messages: 2, Current: true}) {
		t.Errorf("got %+v, %v", got, err)
	}
	if now := b.state(t); now != was {
		t.Errorf("the no-op changed the agent:\n%s\n%s", was, now)
	}
}

func egressTools(t *testing.T, sensitivity string) []model.ToolSpec {
	t.Helper()
	return []model.ToolSpec{
		{Name: "os_read_file", Parameters: json.RawMessage(`{}`), ResultLabels: []model.InfoFlowLabel{{Sensitivity: sensitivity, Provenance: model.ProvenanceLocalFile}}},
		toolSpec(t, web.NewDispatcher(nil, web.Policy{}, "").Tools(), "web_search"),
	}
}

func quoteOutside(t *testing.T, r sessionRig, d *recordingDispatcher) (searched bool) {
	t.Helper()
	before := len(d.names())
	scriptCalls(r.fake, call("out", "web_search", map[string]any{"query": osSentinel}))
	r.follow(t, "look it up")
	return len(d.names()) > before
}

func TestLoadSession_RestoredLabelsStillGuardEgress(t *testing.T) {
	for _, sensitivity := range []string{model.SensitivitySensitive, model.SensitivityUntrusted} {
		t.Run(sensitivity, func(t *testing.T) {
			dir, d, tools := t.TempDir(), &recordingDispatcher{}, egressTools(t, sensitivity)
			a := rig(t, dir, "sess-a", tools, d)
			scriptCalls(a.fake, call("read", "os_read_file", map[string]any{}))
			ask(t, a.Agent, "read the file")

			asks := 0
			confirm := func(c *agent.Config) {
				c.ConfirmSensitiveEgress = func(context.Context, string, string) bool { asks++; return false }
			}
			control := rig(t, dir, "sess-c", tools, d, confirm)
			if !quoteOutside(t, control, d) || asks != 0 {
				t.Fatalf("control: an agent that did not load was asked %d times", asks)
			}
			b := rig(t, dir, "sess-b", tools, d, confirm)
			b.load(t, "sess-a")
			if quoteOutside(t, b, d) || asks != 1 {
				t.Errorf("quoting a restored %s result outside: asked %d times, want once and blocked", sensitivity, asks)
			}
		})
	}
}

func TestLoadSession_LeftSessionStaysTracked(t *testing.T) {
	dir, d, asks := t.TempDir(), &recordingDispatcher{}, 0
	save(t, dir, "sess-a", said("user", "old question"), said("assistant", "old answer"))
	b := rig(t, dir, "sess-b", egressTools(t, model.SensitivitySensitive), d, func(c *agent.Config) {
		c.ConfirmSensitiveEgress = func(context.Context, string, string) bool { asks++; return false }
	})
	scriptCalls(b.fake, call("read", "os_read_file", map[string]any{}))
	ask(t, b.Agent, "read the file")
	b.load(t, "sess-a")
	if quoteOutside(t, b, d) || asks != 1 {
		t.Errorf("quoting what the session left had read: asked %d times, want once and blocked", asks)
	}
}

func TestLoadSession_CallsOnSessionLoadOnce(t *testing.T) {
	dir, counted := t.TempDir(), 0
	save(t, dir, "sess-a", said("user", "old question"))
	save(t, dir, "sess-long", said("user", "old question"))
	appendRaw(t, dir, "sess-long", append(bytes.Repeat([]byte("x"), 5<<20), '\n'))
	b := rig(t, dir, "sess-b", nil, dispatchOK("unused"), func(c *agent.Config) { c.OnSessionLoad = func() { counted++ } })
	if _, err := b.LoadSession(operator, "sess-long"); err == nil || counted != 0 {
		t.Errorf("a failed load: %v, hook called %d times", err, counted)
	}
	b.load(t, "sess-a")
	if counted != 1 {
		t.Errorf("hook called %d times after one load", counted)
	}
	b.load(t, "sess-a")
	if counted != 1 {
		t.Errorf("hook called %d times after a no-op", counted)
	}
}

func TestLoadSession_DropsQueuedInterjection(t *testing.T) {
	dir := t.TempDir()
	save(t, dir, "sess-a", said("user", "old question"))
	b := rig(t, dir, "sess-b", nil, dispatchOK("unused"))
	b.Interject("for the session left")
	b.load(t, "sess-a")
	b.follow(t, "go on")
	if have := contents(b.w.Messages()); strings.Contains(have, "for the session left") || !strings.Contains(have, "go on") {
		t.Errorf("after the next turn: %s", have)
	}
}

func TestLoadSession_PicturesBecomeNotes(t *testing.T) {
	dir := t.TempDir()
	pic := model.Image{Path: "/d/attachments/aa.png", MIME: "image/png", Width: 8, Height: 8, Name: "shot.png"}
	a := rig(t, dir, "sess-a", nil, dispatchOK("unused"))
	if _, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "what is this", Images: []model.Image{pic}}); err != nil {
		t.Fatal(err)
	}
	b := rig(t, dir, "sess-b", nil, dispatchOK("unused"))
	b.load(t, "sess-a")
	const want = "user:what is this\n[image: shot.png 8×8, saved at /d/attachments/aa.png; no longer shown] | assistant:done"
	if have := contents(b.w.Messages()); have != want {
		t.Errorf("messages = %s\nwant %s", have, want)
	}
	for _, m := range b.w.Messages() {
		if m.Images != nil {
			t.Errorf("a restored %s message carries pictures", m.Role)
		}
	}
	for _, m := range b.follow(t, "go on") {
		if len(m.Images) != 0 {
			t.Errorf("the request sends a restored picture: %+v", m.Images)
		}
	}
}

func TestLoadSession_InterjectionAndNudge(t *testing.T) {
	dir := t.TempDir()
	j := &fakeJudge{task: true, verdicts: []agent.Verdict{notDone, done}, max: 3}
	a := rig(t, dir, "sess-a", []model.ToolSpec{noteSpec}, dispatchOK("noted"), func(c *agent.Config) { c.Judge = j })
	calls := 0
	a.fake.GenerateFn = func(context.Context, model.GenerateRequest) (*model.GenerateResponse, error) {
		if calls++; calls == 1 {
			a.Interject("also say hello")
			return &model.GenerateResponse{ToolCalls: []model.ToolCall{call("c1", "note", map[string]any{})}}, nil
		}
		return &model.GenerateResponse{Text: fmt.Sprintf("answer %d", calls)}, nil
	}
	ask(t, a.Agent, "do two things")
	const nudge = "user:[A check of your answer] finish the second part"
	if live := contents(a.w.Messages()); !strings.Contains(live, "[The user interjected mid-task") || !strings.Contains(live, nudge) {
		t.Fatalf("the live session lacks an interjection or a nudge: %s", live)
	}
	b := rig(t, dir, "sess-b", nil, dispatchOK("unused"))
	b.load(t, "sess-a")
	have := contents(b.w.Messages())
	if !strings.Contains(have, "| user:also say hello |") || !strings.Contains(have, "| "+nudge+" |") {
		t.Errorf("messages = %s", have)
	}
}

func TestLoadSession_SkipsUnreadableLines(t *testing.T) {
	dir := t.TempDir()
	save(t, dir, "sess-a", said("user", "one"))
	appendRaw(t, dir, "sess-a", []byte("not json\n{\"role\":7}\n"))
	save(t, dir, "sess-a", said("assistant", "two"))
	b := rig(t, dir, "sess-b", nil, dispatchOK("unused"))
	if got := b.load(t, "sess-a"); got.Skipped != 2 || contents(b.w.Messages()) != "user:one | assistant:two" {
		t.Errorf("loaded %+v: %s", got, contents(b.w.Messages()))
	}
}

func eventFields(t *testing.T, rec *eventtest.Recorder, id uint32) (msg string, fields map[string]string) {
	t.Helper()
	found := 0
	for _, e := range rec.Events() {
		if e.Provider != "turns" || e.ID != id {
			continue
		}
		found++
		msg, fields = e.Msg, map[string]string{}
		for _, f := range e.Data {
			fields[f.Key] = f.Text()
		}
	}
	if found != 1 {
		t.Fatalf("%d turns/%d events, want 1", found, id)
	}
	return msg, fields
}

func TestLoadSession_OversizeLineRefuses(t *testing.T) {
	dir := t.TempDir()
	save(t, dir, "sess-a", said("user", "one"))
	appendRaw(t, dir, "sess-a", append(bytes.Repeat([]byte("x"), 5<<20), '\n'))
	b := rig(t, dir, "sess-b", nil, dispatchOK("unused"))
	rec := eventtest.Capture(t)
	was := b.state(t)
	_, err := b.LoadSession(operator, "sess-a")
	if !errors.Is(err, bufio.ErrTooLong) || !strings.HasPrefix(err.Error(), "session sess-a can't be read: ") {
		t.Errorf("err = %v", err)
	}
	if now := b.state(t); now != was {
		t.Errorf("the failed load changed the agent: %s", now)
	}
	if _, f := eventFields(t, rec, 2302); f["session"] != "sess-a" || f["agent"] != "test-agent" || f["err"] == "" {
		t.Errorf("turns/2302 = %v", f)
	}
}

func TestLoadSession_AcrossMonths(t *testing.T) {
	dir := t.TempDir()
	at := func(month time.Month, ev archive.Event) archive.Event {
		ev.Timestamp = time.Date(2026, month, 28, 9, 0, 0, 0, time.UTC)
		return ev
	}
	save(t, dir, "sess-a", at(5, said("user", "in May")), at(5, said("assistant", "yes")), at(6, said("user", "in June")), at(6, said("assistant", "still")))
	if files := sessionFiles(t, dir); len(files) != 2 {
		t.Fatalf("files %v, want one a month", files)
	}
	b := rig(t, dir, "sess-b", nil, dispatchOK("unused"))
	b.load(t, "sess-a")
	if have := contents(b.w.Messages()); have != "user:in May | assistant:yes | user:in June | assistant:still" {
		t.Errorf("messages = %s", have)
	}
	b.follow(t, "and now")
	name := filepath.Base(archive.PathFor(dir, savedAt, "sess-a"))
	if files := sessionFiles(t, dir); len(files) != 3 || filepath.Base(files[2]) != name {
		t.Errorf("files %v, want a third month of the same session", files)
	}
}

func TestLoadSession_LogsReopened(t *testing.T) {
	dir := t.TempDir()
	save(t, dir, "sess-a", said("user", "one"), asked("c1"), result("c9", "orphan"))
	appendRaw(t, dir, "sess-a", []byte("not json\n"))
	b := rig(t, dir, "sess-b", nil, dispatchOK("unused"))
	rec := eventtest.Capture(t)
	b.load(t, "sess-a")
	msg, f := eventFields(t, rec, 1302)
	if msg != "Session sess-a reopened with 3 messages" {
		t.Errorf("message = %q", msg)
	}
	size := 0
	for _, m := range b.w.Messages() {
		size += len(m.Role) + len(m.Content)
		for _, tc := range m.ToolCalls {
			size += len(tc.Name) + len(tc.Arguments)
		}
	}
	for k, want := range map[string]string{"agent": "test-agent", "session": "sess-a", "was": "sess-b", "messages": "3", "tokens": fmt.Sprint((size + 3) / 4),
		"skipped": "1", "repaired": "1", "dropped": "1", "clipped": "0", "compacted": "false"} {
		if f[k] != want {
			t.Errorf("%s = %q, want %q", k, f[k], want)
		}
	}
}

func TestLoadSession_NewConversationID(t *testing.T) {
	dir := t.TempDir()
	save(t, dir, "sess-a", said("user", "one"), said("assistant", "two"))
	var b sessionRig
	during, held, summarizing := "unset", 0, "unset"
	b = rig(t, dir, "sess-b", nil, dispatchOK("unused"), budget(t, 10), func(c *agent.Config) {
		c.OnSessionLoad = func() { during, held = b.ConversationID(), b.w.Len() }
		c.Compactor = compactorFunc(func(_ context.Context, msgs []working.Message) ([]working.Message, bool, error) {
			summarizing = b.ConversationID()
			return msgs, false, nil
		})
	})
	if !b.ClearIdle() {
		t.Fatal("not cleared")
	}
	was := b.ConversationID()
	b.load(t, "sess-a")
	if during != was || held != 2 {
		t.Errorf("while the messages were put in place the conversation id was %q (before: %q) over %d messages", during, was, held)
	}
	if summarizing != was {
		t.Errorf("while the session was summarized the conversation id was %q, want %q still", summarizing, was)
	}
	if now := b.ConversationID(); now == was || now == "" {
		t.Errorf("conversation id %q, was %q", now, was)
	}
}

func TestLoadSession_CompactedSessionComesBackInFull(t *testing.T) {
	dir := t.TempDir()
	a := rig(t, dir, "sess-a", nil, dispatchOK("unused"), func(c *agent.Config) {
		c.Compactor = &compress.Compressor{Router: c.Router, TailTokens: 1, MinMessages: 1}
	})
	var want []string
	for i := range 5 {
		ask(t, a.Agent, fmt.Sprintf("question %d", i))
		want = append(want, fmt.Sprintf("user:question %d", i), "assistant:done")
	}
	if before, after, err := a.CompactNow(context.Background()); err != nil || after >= before {
		t.Fatalf("compaction: %d to %d messages, %v", before, after, err)
	}
	b := rig(t, dir, "sess-b", nil, dispatchOK("unused"))
	b.load(t, "sess-a")
	if have := contents(b.w.Messages()); have != strings.Join(want, " | ") {
		t.Errorf("messages = %s", have)
	}
	for _, m := range b.w.Messages() {
		if m.Kind != "" {
			t.Errorf("a restored message has kind %q", m.Kind)
		}
	}
}

type compactorFunc func(context.Context, []working.Message) ([]working.Message, bool, error)

func (f compactorFunc) Compact(ctx context.Context, msgs []working.Message) ([]working.Message, bool, error) {
	return f(ctx, msgs)
}

func plannerWith(t *testing.T, r *model.Router, tokens int) model.Profile {
	t.Helper()
	p, err := r.ForRole(model.RolePlanner)
	if err != nil {
		t.Fatal(err)
	}
	p.ReserveSoul, p.ReserveSystemPrompt, p.ReserveToolDefs, p.ReserveResponse = 0, 0, 0, 0
	p.OperationalContextBudget = tokens
	return p
}

func budget(t *testing.T, tokens int) func(*agent.Config) {
	return func(c *agent.Config) {
		t.Helper()
		if err := c.Router.SetProfiles([]model.Profile{plannerWith(t, c.Router, tokens)}); err != nil {
			t.Fatal(err)
		}
	}
}

func exchanges(n, size int) []archive.Event {
	var out []archive.Event
	for i := range n {
		out = append(out, said("user", fmt.Sprintf("pear question %d %s", i, strings.Repeat("x", size))), asked("c1"), result("c1", "noted"), said("assistant", "answered"))
	}
	return out
}

func TestLoadSession_CompactsWhenOverThePoint(t *testing.T) {
	dir := t.TempDir()
	save(t, dir, "sess-a", exchanges(5, 1000)...)
	calls, wait := 0, time.Duration(0)
	summarize := compactorFunc(func(ctx context.Context, msgs []working.Message) ([]working.Message, bool, error) {
		calls++
		if until, ok := ctx.Deadline(); ok {
			wait = time.Until(until)
		}
		summary := working.Message{Role: "user", Content: "the short version", Kind: compress.KindCompactionSummary}
		return append([]working.Message{summary}, msgs[len(msgs)-4:]...), true, nil
	})
	size := 0
	plain := rig(t, dir, "sess-c", nil, dispatchOK("unused"))
	plain.load(t, "sess-a")
	for _, m := range plain.w.Messages() {
		size += len(m.Role) + len(m.Content)
		for _, tc := range m.ToolCalls {
			size += len(tc.Name) + len(tc.Arguments)
		}
	}
	tokens := (size + 3) / 4
	var over, under int
	for b := range 3 * tokens {
		switch assemble.CompactionPoint(plannerWith(t, plain.Router(), b)) {
		case tokens:
			over = b
		case tokens + 1:
			under = b
		}
	}
	if over == 0 || under == 0 {
		t.Fatalf("no budget puts the point at %d and at %d", tokens, tokens+1)
	}

	b := rig(t, dir, "sess-b", nil, dispatchOK("unused"), budget(t, under), func(c *agent.Config) { c.Compactor = summarize })
	if got := b.load(t, "sess-a"); calls != 0 || got.Compacted || got.Messages != 20 {
		t.Errorf("one token under the point: %d compactions, %+v", calls, got)
	}
	b = rig(t, dir, "sess-b", nil, dispatchOK("unused"), budget(t, over), func(c *agent.Config) { c.Compactor = summarize })
	rec := eventtest.Capture(t)
	if got := b.load(t, "sess-a"); calls != 1 || !got.Compacted || got.Messages != 5 {
		t.Errorf("at the point: %d compactions, %+v", calls, got)
	}
	if wait <= time.Minute || wait > 2*time.Minute {
		t.Errorf("the summary may take %s, want at most two minutes", wait)
	}
	if _, f := eventFields(t, rec, 1302); f["compacted"] != "true" || f["messages"] != "5" {
		t.Errorf("logged %v", f)
	}
	if sent := requestText(b.follow(t, "and now?")); !strings.Contains(sent, "the short version") || strings.Contains(sent, "pear question 0") {
		t.Errorf("the next request is not the compacted session: %.600s", sent)
	}
}

func TestLoadSession_CompactionReadsTheLoadedSession(t *testing.T) {
	dir := t.TempDir()
	save(t, dir, "sess-a", exchanges(5, 1000)...)
	b := rig(t, dir, "sess-b", nil, dispatchOK("unused"), budget(t, 3000), func(c *agent.Config) {
		c.Compactor = &compress.Compressor{Router: c.Router, Role: model.RolePlanner, TailTokens: 1}
	})
	ask(t, b.Agent, "plum question")
	b.fake.Reset()
	if got := b.load(t, "sess-a"); !got.Compacted {
		t.Fatalf("not compacted: %+v", got)
	}
	if len(b.fake.Generated) != 1 {
		t.Fatalf("the model was asked %d times, want once", len(b.fake.Generated))
	}
	if read := requestText(b.fake.Generated[0].Messages); !strings.Contains(read, "pear question 0") || strings.Contains(read, "plum") {
		t.Errorf("the summary was made from %.600s", read)
	}
	if m := b.w.Messages()[0]; m.Kind != compress.KindCompactionSummary || m.Meta["source_session"] != "sess-a" || m.Meta["source_origin"] != "archive" {
		t.Errorf("the first message is %q with %v", m.Kind, m.Meta)
	}
	b.follow(t, "and now?")
}

func TestLoadSession_CompactionFailureStillLoads(t *testing.T) {
	for _, tc := range []struct {
		name string
		stop bool
		err  error
		logs int
	}{
		{"the summarizer fails", false, errors.New("no summarizer"), 1},
		{"stopped during the summary", true, nil, 1},
		{"nothing to summarize", false, nil, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			save(t, dir, "sess-a", exchanges(5, 1000)...)
			ctx, cancel := context.WithCancel(operator)
			defer cancel()
			calls := 0
			b := rig(t, dir, "sess-b", nil, dispatchOK("unused"), budget(t, 3000), func(c *agent.Config) {
				c.Compactor = compactorFunc(func(ctx context.Context, msgs []working.Message) ([]working.Message, bool, error) {
					calls++
					if tc.stop {
						cancel()
						<-ctx.Done()
						return msgs, false, ctx.Err()
					}
					return msgs, false, tc.err
				})
			})
			rec := eventtest.Capture(t)
			got, err := b.LoadSession(ctx, "sess-a")
			if err != nil || calls != 1 || got.Compacted || got.Messages != 20 || b.w.Len() != 20 || b.SessionID() != "sess-a" {
				t.Errorf("loaded %+v, %v after %d compactions; the agent is in %s with %d messages", got, err, calls, b.SessionID(), b.w.Len())
			}
			failed := 0
			for _, e := range rec.Events() {
				if e.Provider == "turns" && e.ID == 2106 {
					failed++
				}
			}
			if failed != tc.logs {
				t.Errorf("%d turns/2106 events, want %d", failed, tc.logs)
			}
		})
	}
}

func TestLoadSession_ClippedIsAlwaysCompacted(t *testing.T) {
	for _, tc := range []struct{ messages, clipped, calls int }{{2, 0, 0}, {3, 1, 1}} {
		dir := t.TempDir()
		var events []archive.Event
		for range tc.messages {
			events = append(events, said("user", strings.Repeat("x", 3<<20)))
		}
		save(t, dir, "sess-a", events...)
		calls := 0
		b := rig(t, dir, "sess-b", nil, dispatchOK("unused"), budget(t, 100_000_000), func(c *agent.Config) {
			c.Compactor = compactorFunc(func(_ context.Context, msgs []working.Message) ([]working.Message, bool, error) {
				calls++
				return []working.Message{{Role: "user", Content: "short", Kind: compress.KindCompactionSummary}}, true, nil
			})
		})
		if got := b.load(t, "sess-a"); got.Clipped != tc.clipped || calls != tc.calls || got.Compacted != (tc.calls > 0) {
			t.Errorf("%d messages of 3 MiB: %+v after %d compactions, want %d clipped and %d compactions", tc.messages, got, calls, tc.clipped, tc.calls)
		}
	}
}

func bigSteps(n, size int, step func(i int, text string) []archive.Event) []archive.Event {
	var out []archive.Event
	for i := range n {
		out = append(out, step(i, fmt.Sprintf("step %d ", i)+strings.Repeat("x", size))...)
	}
	return out
}

func TestLoadSession_LongTaskKeepsItsQuestion(t *testing.T) {
	question := said("user", "move the pear archive")
	results := func(i int, text string) []archive.Event {
		id := fmt.Sprintf("c%d", i)
		return []archive.Event{asked(id), result(id, text)}
	}
	answers := func(_ int, text string) []archive.Event { return []archive.Event{said("assistant", text)} }
	after := []archive.Event{said("user", "thanks"), said("assistant", "welcome")}
	join := func(parts ...[]archive.Event) []archive.Event {
		return append([]archive.Event{question}, slices.Concat(parts...)...)
	}
	const note = "[This conversation was too long to reopen whole: "
	for _, tc := range []struct {
		name      string
		events    []archive.Event
		messages  int
		clipped   int
		compacted bool
		first     string
	}{
		{"long results", join(bigSteps(600, 32<<10, results)), 1201, 0, false, "move the pear archive"},
		{"long results, then a short exchange", join(bigSteps(600, 32<<10, results), after), 3, 0, true, "- move the pear archive"},
		{"long answers", join(bigSteps(4, 3<<20, answers)), 3, 2, false, "move the pear archive\n" + note + "2 of its older messages are left out here.]"},
		{"a later request alone is over the size", join(after, bigSteps(3, 3<<20, answers)), 3, 3, false, "thanks\n" + note + "3 of its older messages are left out here.]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			save(t, dir, "sess-a", tc.events...)
			b := rig(t, dir, "sess-b", nil, dispatchOK("unused"), budget(t, 200_000), func(c *agent.Config) {
				c.Compactor = &compress.Compressor{Router: c.Router}
			})
			got := b.load(t, "sess-a")
			if got.Messages != tc.messages || got.Clipped != tc.clipped || got.Compacted != tc.compacted {
				t.Errorf("loaded %+v, want %d messages, %d clipped, compacted %v", got, tc.messages, tc.clipped, tc.compacted)
			}
			first := b.w.Messages()[0].Content
			if !strings.Contains(first, tc.first) || strings.Contains(first, note) != (tc.clipped > 0) {
				t.Errorf("the first message is %.300q, want %q in it", first, tc.first)
			}
			if tc.clipped > 0 {
				return
			}
			if sent := requestText(b.follow(t, "and now?")); !strings.Contains(sent, tc.first) {
				t.Errorf("the next request does not hold the task")
			}
		})
	}
}

func TestLoadSession_ScreenToolsAreTrackedByWhatTheyRead(t *testing.T) {
	specs := desktop.NewDispatcher(nil, desktop.Policy{}).Tools()
	tools := []model.ToolSpec{toolSpec(t, specs, desktop.ToolLook), toolSpec(t, specs, desktop.ToolType)}
	for _, failed := range []bool{false, true} {
		for text, asks := range map[string]int{"put this information in the document": 0, "open " + screenTitle: 1} {
			t.Run(fmt.Sprintf("failed %v, %s", failed, text), func(t *testing.T) {
				dir, d, asked := t.TempDir(), &screenDispatcher{lookFails: failed}, 0
				a := rig(t, dir, "sess-a", tools, d)
				scriptCalls(a.fake, look())
				ask(t, a.Agent, "look at the screen")
				b := rig(t, dir, "sess-b", tools, d, func(c *agent.Config) {
					c.ConfirmSensitiveEgress = func(context.Context, string, string) bool { asked++; return false }
				})
				b.load(t, "sess-a")
				scriptCalls(b.fake, typing(text))
				b.follow(t, "type it")
				if typed := len(d.names()) == 2; asked != asks || typed != (asks == 0) {
					t.Errorf("asked %d times, typed %v; want %d questions", asked, typed, asks)
				}
			})
		}
	}
}

func TestLoadSession_ScriptedScreenCallIsTrackedByWhatItRead(t *testing.T) {
	dir := t.TempDir()
	specs := desktop.NewDispatcher(nil, desktop.Policy{}).Tools()
	d := &scriptDisp{
		script: func(ctx context.Context, call model.ScriptCaller) string {
			_, _ = call(ctx, desktop.ToolLook, json.RawMessage(`{}`))
			return "done"
		},
		extra: func(ctx context.Context, _ model.ToolCall) (string, bool, error) {
			model.NoteRead(ctx, screenTitle)
			return screenWords, true, nil
		},
	}
	a := rig(t, dir, "sess-a", []model.ToolSpec{scriptSpec, toolSpec(t, specs, desktop.ToolLook)}, d, func(c *agent.Config) {
		p := plannerWith(t, c.Router, 100_000)
		p.ScriptTools = true
		if err := c.Router.SetProfiles([]model.Profile{p}); err != nil {
			t.Fatal(err)
		}
	})
	scriptCalls(a.fake, call("py", "tool_script", map[string]any{"code": "..."}))
	ask(t, a.Agent, "use a script")
	for _, ev := range archivedEvents(t, dir, "sess-a") {
		if r := ev.ToolResult; r != nil && r.CallID != "py" {
			if r.Read == nil || r.Read.Text != screenTitle || len(r.Read.Labels) == 0 || !r.IsError {
				t.Errorf("the scripted call was archived as %+v, read %+v", r, r.Read)
			}
			return
		}
	}
	t.Error("the scripted call is not in the archive")
}
