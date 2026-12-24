package agent_test

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"tenant/internal/agent"
	"tenant/internal/memory/archive"
	"tenant/internal/memory/working"
	"tenant/internal/model"
	"tenant/internal/model/testllm"
)

type inboxRig struct {
	agent *agent.Agent
	fake  *testllm.Fake
	set   *working.Set
	arch  *archive.Writer

	mu      sync.Mutex
	events  []agent.Event
	prompts []string
	onEvent func(agent.Event)
}

func newInboxRig(t *testing.T) *inboxRig {
	t.Helper()
	r := &inboxRig{arch: archive.NewWriter(t.TempDir())}
	noTools := agent.DispatcherFunc(func(context.Context, model.ToolCall) (string, bool, error) { return "", false, nil })
	r.agent, r.fake, r.set, _ = buildAgentFull(t, model.Profile{}, nil, noTools, nil, nil, func(c *agent.Config) {
		c.Archive = r.arch
		c.Observer = func(e agent.Event) {
			r.mu.Lock()
			r.events = append(r.events, e)
			r.mu.Unlock()
			if r.onEvent != nil {
				r.onEvent(e)
			}
		}
	})
	r.answer(func(context.Context, int) error { return nil })
	return r
}

func (r *inboxRig) answer(step func(ctx context.Context, call int) error) {
	r.mu.Lock()
	r.prompts = nil
	r.mu.Unlock()
	r.fake.GenerateFn = func(ctx context.Context, req model.GenerateRequest) (*model.GenerateResponse, error) {
		var b strings.Builder
		for _, m := range req.Messages {
			b.WriteString(m.Role + ": " + m.Content + "\n")
		}
		r.mu.Lock()
		r.prompts = append(r.prompts, b.String())
		call := len(r.prompts)
		r.mu.Unlock()
		if err := step(ctx, call); err != nil {
			return nil, err
		}
		return &model.GenerateResponse{Text: "done", FinishReason: "stop"}, nil
	}
}

func (r *inboxRig) turn(t *testing.T, box *agent.Inbox) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	res, err := r.agent.Turn(ctx, agent.TurnRequest{UserQuery: "do the big task", Inbox: box})
	if err != nil {
		t.Fatal(err)
	}
	if res.Error != nil || res.Response != "done" {
		t.Fatalf("turn ended with %q, %v", res.Response, res.Error)
	}
}

func (r *inboxRig) folded(text string) bool {
	return slices.ContainsFunc(r.set.Messages(), func(m working.Message) bool { return strings.Contains(m.Content, text) })
}

func awaitCancel(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(5 * time.Second):
		return nil
	}
}

func TestInbox_AMessageIsFoldedIntoItsOwnTurn(t *testing.T) {
	r := newInboxRig(t)
	box := &agent.Inbox{}
	r.answer(func(ctx context.Context, call int) error {
		if call > 1 {
			return nil
		}
		if !box.Add("  also say hello ") {
			t.Error("the inbox refused the message")
		}
		if got := box.Waiting(); !slices.Equal(got, []string{"also say hello"}) {
			t.Errorf("waiting = %q", got)
		}
		return awaitCancel(ctx)
	})
	r.turn(t, box)

	if len(r.prompts) != 2 {
		t.Fatalf("%d model calls, want the cancelled one and its repeat", len(r.prompts))
	}
	want := "[The user interjected mid-task. Address this now, then resume your " +
		"original task — unless it overrides the task.]\nalso say hello"
	if strings.Contains(r.prompts[0], "also say hello") || !strings.Contains(r.prompts[1], want) {
		t.Errorf("prompts = %q", r.prompts)
	}
	interjects := 0
	for _, e := range r.events {
		if e.Kind == agent.EventInterject {
			interjects++
			if e.Text != "also say hello" {
				t.Errorf("interject event text = %q", e.Text)
			}
		}
		if e.Kind == agent.EventThought && e.IsErr {
			t.Errorf("the reply cut short is reported as a failure: %+v", e)
		}
	}
	if interjects != 1 {
		t.Errorf("%d interject events, want 1", interjects)
	}
	if got := box.Waiting(); len(got) != 0 {
		t.Errorf("still waiting: %q", got)
	}
	r.checkMidTaskRecord(t, want)
}

func (r *inboxRig) checkMidTaskRecord(t *testing.T, content string) {
	t.Helper()
	marked := 0
	for _, m := range r.set.Messages() {
		text, ok := agent.MidTask(m)
		if !ok {
			continue
		}
		marked++
		if text != "also say hello" || m.Content != content || m.Meta["kind"] != "mid_task" {
			t.Errorf("mid-task message = %+v, read as %q", m, text)
		}
	}
	if marked != 1 {
		t.Errorf("%d mid-task messages in the working set, want 1", marked)
	}
	archived := 0
	for ev, err := range r.arch.Reader().Stream(archive.Filter{}) {
		if err != nil {
			t.Fatal(err)
		}
		if ev.Metadata["kind"] == "mid_task" {
			archived++
			if ev.Role != "user" || ev.Content != "also say hello" {
				t.Errorf("archived mid-task event = %+v", ev)
			}
		}
	}
	if archived != 1 {
		t.Errorf("%d mid-task events in the archive, want 1", archived)
	}
}

func TestInbox_AMessageBeforeTheModelCallStopsIt(t *testing.T) {
	r := newInboxRig(t)
	box := &agent.Inbox{}
	var once sync.Once
	r.onEvent = func(e agent.Event) {
		if e.Kind == agent.EventMemory {
			once.Do(func() { box.Add("wait, one more thing") })
		}
	}
	r.answer(func(ctx context.Context, call int) error {
		if call == 1 && ctx.Err() == nil {
			t.Error("the first model call started although a message was waiting")
		}
		return ctx.Err()
	})
	r.turn(t, box)
	if len(r.prompts) != 2 || strings.Contains(r.prompts[0], "one more thing") || !strings.Contains(r.prompts[1], "one more thing") {
		t.Fatalf("prompts = %q", r.prompts)
	}
}

func TestInbox_IsReadOnlyByItsOwnTurn(t *testing.T) {
	t.Run("another turn leaves it", func(t *testing.T) {
		r := newInboxRig(t)
		box := &agent.Inbox{}
		box.Add("for another task")
		r.turn(t, nil)
		r.turn(t, &agent.Inbox{})
		if got := box.Waiting(); !slices.Equal(got, []string{"for another task"}) || r.folded("for another task") {
			t.Fatalf("waiting = %q, working set = %+v", got, r.set.Messages())
		}
	})
	t.Run("its turn leaves the agent's queue", func(t *testing.T) {
		r := newInboxRig(t)
		box := &agent.Inbox{}
		r.answer(func(ctx context.Context, call int) error {
			if call > 1 {
				return nil
			}
			r.agent.Interject("from the terminal")
			select {
			case <-ctx.Done():
				t.Error("the terminal's message cancelled this turn's model call")
			case <-time.After(100 * time.Millisecond):
			}
			box.Add("from the page")
			return awaitCancel(ctx)
		})
		r.turn(t, box)
		if len(r.prompts) != 2 || !strings.Contains(r.prompts[1], "from the page") {
			t.Fatalf("the turn did not read its own message: %q", r.prompts)
		}
		if strings.Contains(strings.Join(r.prompts, ""), "from the terminal") || r.folded("from the terminal") {
			t.Fatalf("the turn read the terminal's message: %q", r.prompts)
		}
		r.answer(func(context.Context, int) error { return nil })
		r.turn(t, nil)
		if len(r.prompts) != 1 || !strings.Contains(r.prompts[0], "from the terminal") {
			t.Fatalf("the next turn did not read the terminal's message: %q", r.prompts)
		}
	})
	t.Run("a turn without one is still interrupted", func(t *testing.T) {
		r := newInboxRig(t)
		r.answer(func(ctx context.Context, call int) error {
			if call > 1 {
				return nil
			}
			r.agent.Interject("from the terminal")
			return awaitCancel(ctx)
		})
		r.turn(t, nil)
		if len(r.prompts) != 2 || !strings.Contains(r.prompts[1], "from the terminal") {
			t.Fatalf("prompts = %q", r.prompts)
		}
	})
}

func TestInbox_HoldsEight(t *testing.T) {
	var none *agent.Inbox
	if none.Add("x") || len(none.Waiting()) != 0 {
		t.Error("a missing inbox took a message")
	}
	box := &agent.Inbox{}
	if box.Add(" \n ") || len(box.Waiting()) != 0 {
		t.Error("a blank message was taken")
	}
	var want []string
	for i := range agent.InboxCap {
		text := "message " + strconv.Itoa(i)
		want = append(want, text)
		for range 2 {
			if !box.Add(text) {
				t.Fatalf("%q was refused", text)
			}
		}
	}
	if len(want) != 8 || !slices.Equal(box.Waiting(), want) {
		t.Fatalf("waiting = %q", box.Waiting())
	}
	if box.Add("message 8") || !slices.Equal(box.Waiting(), want) {
		t.Errorf("the ninth message was taken: %q", box.Waiting())
	}
}
