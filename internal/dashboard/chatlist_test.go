package dashboard

import (
	"context"
	"errors"
	"html"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"tenant/internal/agent"
	"tenant/internal/cmdreg"
	"tenant/internal/logs/catalog"
	"tenant/internal/memory/working"
	"tenant/internal/model"
	"tenant/internal/model/testllm"
)

const (
	compactStart   = "compacting the conversation…"
	expandStart    = "reading what the last summary replaced…"
	compactRefused = "not compacted: a task is still running. Try again when it&#39;s done."
	slowStopped    = "stopped: nothing was changed"
)

type fakeHost struct {
	mu    sync.Mutex
	calls []string
	err   error
	hold  chan struct{}
	begun chan struct{}
}

func newFakeHost() *fakeHost { return &fakeHost{begun: make(chan struct{}, 8)} }

func (f *fakeHost) note(call string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call)
	return f.err
}

func (f *fakeHost) take() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	got := f.calls
	f.calls = nil
	return got
}

func (f *fakeHost) wait(ctx context.Context) error {
	f.begun <- struct{}{}
	if f.hold == nil {
		return nil
	}
	select {
	case <-f.hold:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (f *fakeHost) commands() cmdreg.ChatHost {
	return cmdreg.ChatHost{
		Compact: func(ctx context.Context) (int, int, bool, bool, error) {
			err := f.note("compact")
			return 12, 3, true, false, errors.Join(err, f.wait(ctx))
		},
		Expand: func(ctx context.Context) (string, error) {
			err := f.note("expand")
			return "first <b>\nsecond", errors.Join(err, f.wait(ctx))
		},
		Whoami: func() (string, string, string) { _ = f.note("whoami"); return "main", "vllm", "big-model" },
		Ack:    func() (string, error) { return "marked good", f.note("ack") },
		Undo:   func() (string, error) { return "marked bad", f.note("undo") },
		Image: func(_ context.Context, arg string) (string, bool) {
			_ = f.note("image " + arg)
			return "attached " + arg, true
		},
	}
}

func listServer(t *testing.T, run AgentRunner, cmds cmdreg.ChatHost) (*Server, <-chan agent.Event) {
	t.Helper()
	broker := agent.NewBroker(0)
	events, unsub := broker.Subscribe()
	t.Cleanup(unsub)
	s := withSession(New(Config{Addr: "127.0.0.1:9770", Auth: "s3cret"}, run, &fakeTools{}, nil, broker, nil))
	s.SetChat(ChatControl{Commands: cmds})
	t.Cleanup(func() { s.coord.stopActive(); s.job.stop() })
	return s, events
}

func commandResult(t *testing.T, events <-chan agent.Event) string {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case ev := <-events:
			if ev.Kind == chatCommandDone {
				return ev.Text
			}
		case <-deadline:
			t.Fatal("the slow command never said how it ended")
		}
	}
}

func noCommandResult(t *testing.T, events <-chan agent.Event) {
	t.Helper()
	deadline := time.After(100 * time.Millisecond)
	for {
		select {
		case ev := <-events:
			if ev.Kind == chatCommandDone {
				t.Errorf("a second result: %q", ev.Text)
			}
		case <-deadline:
			return
		}
	}
}

func idleSoon(t *testing.T, s *Server) {
	t.Helper()
	for deadline := time.Now().Add(2 * time.Second); s.turnRunning(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("still busy two seconds later")
		}
	}
}

func begins(t *testing.T, began <-chan struct{}) {
	t.Helper()
	select {
	case <-began:
	case <-time.After(5 * time.Second):
		t.Fatal("the slow command never began")
	}
}

func pressCompact(s *Server) string {
	return sendForm(s.served(), http.MethodPost, "/chat/compact", nil, and(here, header("Datastar-Request", "true"))).Body.String()
}

func refusedRow(t *testing.T, what, body, want string) {
	t.Helper()
	if !strings.Contains(body, want) || strings.Contains(body, chatBoxKept) || strings.Contains(body, chatEmptied) || strings.Contains(body, `class="msg user"`) {
		t.Errorf("%s: want only the row %q and the box kept:\n%s", what, want, body)
	}
}

func TestChatCommands_EachOneThroughTheDashboard(t *testing.T) {
	who := "agent:    main\ndata: elements backend:  vllm\ndata: elements model:    big-model</pre>"
	for _, tc := range []struct{ line, call, said, result string }{
		{"/clear", "clear", "", ""},
		{"/new", "clear", "", ""},
		{"/compact", "compact", compactStart, "compacted the conversation: 12 → 3 messages"},
		{"/compress", "compact", compactStart, "compacted the conversation: 12 → 3 messages"},
		{"/expand", "expand", expandStart, "first <b>\nsecond"},
		{"/whoami", "whoami", who, ""},
		{"/who", "whoami", who, ""},
		{"/ack", "ack", "marked good", ""},
		{"/undo", "undo", "marked bad", ""},
		{"/image a  b.png", "image a  b.png", "attached a  b.png", ""},
		{"/img x", "image x", "attached x", ""},
		{"/help", "", "Commands in this chat:\ndata: elements   /clear, /new", ""},
		{"/?", "", "Commands in this chat:\ndata: elements   /clear, /new", ""},
		{"!big /whoami", "whoami", who, ""},
		{"!local /compact", "compact", compactStart, "compacted the conversation: 12 → 3 messages"},
	} {
		t.Run(tc.line, func(t *testing.T) {
			host, run := newFakeHost(), &clearRunner{chatRunner: chatRunner{turns: make(chan string, 4)}, idle: true}
			s, events := listServer(t, run, host.commands())
			body := typed(t, s, tc.line, here)
			if !strings.Contains(body, clearChatBox) || !strings.Contains(body, tc.said) || !strings.Contains(body, `id="ui-status"`) || strings.Contains(body, `class="msg user"`) {
				t.Errorf("answered:\n%s", body)
			}
			if got := strings.Contains(body, chatEmptied); got != (tc.call == "clear") {
				t.Errorf("conversation emptied: %v:\n%s", got, body)
			}
			if tc.result == "" {
				noCommandResult(t, events)
			} else if got := commandResult(t, events); got != tc.result {
				t.Errorf("the result is %q, want %q", got, tc.result)
			}
			idleSoon(t, s)
			var want []string
			if tc.call != "" && tc.call != "clear" {
				want = []string{tc.call}
			}
			if got := host.take(); !slices.Equal(got, want) || (run.cleared == 1) != (tc.call == "clear") {
				t.Errorf("the host was asked %q and cleared %d times, want %q", got, run.cleared, tc.call)
			}
			noTurn(t, run, tc.line)
		})
	}
}

func TestChatCommands_ContextChangersAreRefusedDuringATask(t *testing.T) {
	host, run := newFakeHost(), &busyClearer{wsFakeRunner: newWSFakeRunner()}
	s, _ := listServer(t, run, host.commands())
	typed(t, s, "work", here)
	<-run.started
	for line, want := range map[string]string{
		"/clear":    "Not cleared: your agent is still answering. Try again when it&#39;s done, or press Stop.",
		"/new":      "Not cleared: your agent is still answering. Try again when it&#39;s done, or press Stop.",
		"/compact":  compactRefused,
		"/compress": compactRefused,
	} {
		refusedRow(t, line, typed(t, s, line, here), want)
	}
	if got := host.take(); run.cleared != 0 || len(got) != 0 {
		t.Errorf("a refused command ran: cleared %d, asked %q", run.cleared, got)
	}
	says(t, "/whoami", typed(t, s, "/whoami", here), clearChatBox, "big-model")
	says(t, "/help", typed(t, s, "/help", here), clearChatBox, "Commands in this chat:")
	if got := run.interjections(); len(got) != 0 {
		t.Errorf("a command was added to the task: %q", got)
	}
	close(run.release)
	idleSoon(t, s)
	if got := run.turns(); !slices.Equal(got, []string{"work"}) {
		t.Errorf("the model was sent %q", got)
	}
}

func TestChatCommands_OneSlowCommandAtATime(t *testing.T) {
	host := newFakeHost()
	host.hold = make(chan struct{})
	s, events := listServer(t, &clearRunner{idle: true}, host.commands())
	typed(t, s, "/compact", here)
	begins(t, host.begun)
	if !s.turnRunning() {
		t.Error("the page is not busy while a compaction runs")
	}
	refusedRow(t, "/expand", typed(t, s, "/expand", here), "Not run: another command is still running. Try again when it&#39;s done, or press Stop.")
	refusedRow(t, "a second /compact", typed(t, s, "/compact", here), compactRefused)
	if body := pressCompact(s); !strings.Contains(body, "Not compacted: your agent is still answering.") {
		t.Errorf("the button during a compaction:\n%s", body)
	}
	close(host.hold)
	if got := commandResult(t, events); got != "compacted the conversation: 12 → 3 messages" {
		t.Errorf("the result: %q", got)
	}
	idleSoon(t, s)
	if got := host.take(); !slices.Equal(got, []string{"compact"}) {
		t.Errorf("the host was asked %q", got)
	}
}

func TestChatCommands_StopEndsACompaction(t *testing.T) {
	for name, start := range map[string]func(*testing.T, *Server) string{
		"typed":  func(t *testing.T, s *Server) string { return typed(t, s, "/compact", here) },
		"button": func(_ *testing.T, s *Server) string { return pressCompact(s) },
	} {
		t.Run(name, func(t *testing.T) {
			c, host, run := installCapture(t), newFakeHost(), &clearRunner{idle: true}
			host.hold = make(chan struct{})
			s, events := listServer(t, run, host.commands())
			start(t, s)
			begins(t, host.begun)
			if rec := sendForm(s.served(), http.MethodPost, "/chat/stop", nil, here); rec.Code != http.StatusNoContent {
				t.Fatalf("Stop: HTTP %d", rec.Code)
			}
			if got := commandResult(t, events); got != slowStopped {
				t.Errorf("the result: %q", got)
			}
			idleSoon(t, s)
			noCommandResult(t, events)
			if c.has("2201 ") {
				t.Errorf("a stop is logged as a failure: %q", c.lines())
			}
			if body := typed(t, s, "/clear", here); run.cleared != 1 || !strings.Contains(body, chatEmptied) {
				t.Errorf("a clear after it: cleared %d:\n%s", run.cleared, body)
			}
		})
	}
}

type compactFunc func(context.Context, []working.Message) ([]working.Message, bool, error)

func (f compactFunc) Compact(ctx context.Context, msgs []working.Message) ([]working.Message, bool, error) {
	return f(ctx, msgs)
}

func compactingAgent(t *testing.T, fake *testllm.Fake, compact compactFunc) (*agent.Agent, *working.Set) {
	t.Helper()
	reg, err := model.NewRegistry("")
	if err != nil {
		t.Fatal(err)
	}
	router := model.NewRouter(reg, slog.Default())
	router.RegisterBackend("vllm", func(context.Context, model.Profile, *slog.Logger) (any, error) { return fake, nil })
	w := working.New()
	cfg := agent.Config{AgentID: "a", Router: router, Working: w, Tools: agent.NewStaticRegistry(),
		Dispatcher: agent.DispatcherFunc(func(context.Context, model.ToolCall) (string, bool, error) { return "", false, nil })}
	if compact != nil {
		cfg.Compactor = compact
	}
	ag, err := agent.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return ag, w
}

func TestChatCommands_StopEndsACompactionAndTheTaskBehindIt(t *testing.T) {
	asked := make(chan struct{}, 8)
	fake := testllm.New()
	fake.GenerateFn = func(context.Context, model.GenerateRequest) (*model.GenerateResponse, error) {
		asked <- struct{}{}
		return &model.GenerateResponse{Text: "done"}, nil
	}
	compacting := make(chan struct{}, 1)
	ag, w := compactingAgent(t, fake, func(ctx context.Context, msgs []working.Message) ([]working.Message, bool, error) {
		compacting <- struct{}{}
		<-ctx.Done()
		return msgs[:1], true, ctx.Err()
	})
	w.Append(working.Message{Role: "user", Content: "one"})
	w.Append(working.Message{Role: "assistant", Content: "two"})
	s, events := listServer(t, ag, cmdreg.ChatHost{Compact: ag.CompactNow})
	typed(t, s, "/compact", here)
	begins(t, compacting)
	says(t, "a message during it", typed(t, s, "and now?", here), `class="msg user"`)
	select {
	case <-asked:
		t.Fatal("the task asked the model while the compaction held the conversation")
	case <-time.After(200 * time.Millisecond):
	}
	if busy, _ := s.coord.busy(); !busy {
		t.Fatal("the message started no task")
	}
	sendForm(s.served(), http.MethodPost, "/chat/stop", nil, here)
	if got := commandResult(t, events); got != slowStopped {
		t.Errorf("the result: %q", got)
	}
	idleSoon(t, s)
	msgs := w.Messages()
	if len(msgs) < 2 || msgs[0].Content != "one" || msgs[1].Content != "two" {
		t.Errorf("a stopped compaction changed the conversation: %+v", msgs)
	}
	for _, m := range msgs {
		if m.Kind != "" {
			t.Errorf("the conversation holds a %s", m.Kind)
		}
	}
	if len(asked) != 0 {
		t.Error("the stopped task asked the model")
	}
	if !ag.ClearIdle() {
		t.Error("the conversation can't be cleared after Stop")
	}
}

func TestChatCommands_NotAvailable(t *testing.T) {
	run := &clearRunner{idle: true}
	s, _ := listServer(t, run, cmdreg.ChatHost{})
	for line, want := range map[string]string{
		"/compact": "compacting is not available here",
		"/whoami":  "who is running is not available here",
		"/ack":     "feedback isn&#39;t available here",
		"/undo":    "feedback isn&#39;t available here",
		"/image x": "images can&#39;t be attached here",
	} {
		refusedRow(t, line, typed(t, s, line, here), want)
	}
	s, events := listServer(t, run, cmdreg.ChatHost{})
	typed(t, s, "/expand", here)
	if got := commandResult(t, events); got != "showing what a summary replaced is not available here" {
		t.Errorf("/expand: %q", got)
	}
	says(t, "/help", typed(t, s, "/help", here), "Commands in this chat:")
	if body := typed(t, s, "/clear", here); run.cleared != 1 || !strings.Contains(body, chatEmptied) {
		t.Errorf("/clear: cleared %d:\n%s", run.cleared, body)
	}
}

func TestChatCommands_HostErrorsArePlain(t *testing.T) {
	const raw = "dial tcp 203.0.113.7:8000: refused"
	const plain = "it didn't work. The Logs page has the reason."
	for _, tc := range []struct{ line, action, start string }{
		{"/compact", "chat compact", "not compacted: "},
		{"/expand", "chat expand", "could not read it: "},
		{"/ack", "chat ack", "not marked: "},
		{"/undo", "chat undo", "not marked: "},
	} {
		run := func(err error) (string, *capture) {
			c, host := installCapture(t), newFakeHost()
			host.err = err
			s, events := listServer(t, &clearRunner{idle: true}, host.commands())
			body := typed(t, s, tc.line, here)
			if s.cmds.Lookup(tc.line).Run.Slow {
				body = commandResult(t, events)
			}
			return strings.ReplaceAll(body, "&#39;", "'"), c
		}
		if said, c := run(errors.New(raw)); !strings.Contains(said, tc.start+plain) || strings.Contains(said, raw) || !c.has("2201 ", "action="+tc.action, raw) {
			t.Errorf("%s failing said %q and logged %q", tc.line, said, c.lines())
		}
		if said, c := run(PlainError("the disk is full.")); !strings.Contains(said, tc.start+"the disk is full.") || c.has("2201 ") {
			t.Errorf("%s with a plain error said %q and logged %q", tc.line, said, c.lines())
		}
	}
}

func TestChatCommands_UnknownAndTooLong(t *testing.T) {
	host, run := newFakeHost(), &clearRunner{chatRunner: chatRunner{turns: make(chan string, 4)}, idle: true}
	s, _ := listServer(t, run, host.commands())
	for _, word := range []string{"/model", "/cls"} {
		refusedRow(t, word, typed(t, s, word, here), "Not sent: "+word+" is not a command here. Your agent did not see it. /help lists the commands. To send it as a message, start with a word.")
	}
	refusedRow(t, "a long line", typed(t, s, "/image "+strings.Repeat("a", 5000), here), "Not sent: that command is too long. Your agent did not see it.")
	if got := host.take(); len(got) != 0 {
		t.Errorf("the host was asked %q", got)
	}
	noTurn(t, run, "a refused command")
}

func TestChatCompactRoute(t *testing.T) {
	c := installCapture(t)
	refusals := func() (n int) {
		c.mu.Lock()
		defer c.mu.Unlock()
		for _, e := range c.events {
			if e.Provider != catalog.Security.Name || e.ID != 4303 {
				continue
			}
			for _, f := range e.Data {
				if f.Key == "reason" && f.Text() == "chat compact without a signed-in browser" {
					n++
				}
			}
		}
		return n
	}
	host := newFakeHost()
	host.hold = make(chan struct{})
	s, events := listServer(t, &clearRunner{idle: true}, host.commands())
	noOrigin := func(r *http.Request) { here(r); r.Header.Del("Origin") }
	for i, tc := range []struct {
		h   http.Handler
		set func(*http.Request)
	}{{s.served(), withKey}, {s.Handler(), noOrigin}} {
		rec := sendForm(tc.h, http.MethodPost, "/chat/compact", nil, tc.set)
		if rec.Code != http.StatusForbidden || strings.TrimSpace(rec.Body.String()) != chatCompactSignIn || refusals() != i+1 {
			t.Errorf("sender %d: HTTP %d %q, %d refusals recorded", i, rec.Code, rec.Body.String(), refusals())
		}
	}
	if got := host.take(); len(got) != 0 {
		t.Fatalf("a refused sender compacted: %q", got)
	}
	says(t, "signed in", pressCompact(s), "Compacting the conversation.")
	begins(t, host.begun)
	close(host.hold)
	commandResult(t, events)
	idleSoon(t, s)
	if got := host.take(); !slices.Equal(got, []string{"compact"}) {
		t.Errorf("the host was asked %q", got)
	}
	rec := sendForm(s.served(), http.MethodPost, "/chat/compact", nil, here)
	if _, msg, errMsg := fleetFlash(rec); rec.Code != http.StatusSeeOther || msg != chatCompactStarted || errMsg != "" {
		t.Errorf("a plain post: HTTP %d, msg %q, err %q", rec.Code, msg, errMsg)
	}
	commandResult(t, events)

	busy := newWSFakeRunner()
	s, _ = listServer(t, busy, host.commands())
	typed(t, s, "work", here)
	<-busy.started
	says(t, "during a task", pressCompact(s), "Not compacted: your agent is still answering. Try again when it&#39;s done.")
	s, _ = listServer(t, &clearRunner{}, cmdreg.ChatHost{})
	says(t, "no compactor", pressCompact(s), "This Tenant&#39;s conversation can&#39;t be compacted from here.")
}

func TestChatCommandResult_IsDrawnAndSurvivesAClear(t *testing.T) {
	run := &clearRunner{idle: true}
	s, _ := listServer(t, run, cmdreg.ChatHost{})
	cs, ch := newChatStream(), make(chan agent.Event, 8)
	draw := func(ev agent.Event) string {
		var out strings.Builder
		for _, p := range s.chatEvent(cs, ch, ev) {
			out.Write(p)
		}
		return out.String()
	}
	result := agent.Event{Kind: chatCommandDone, Text: "one <b>\ntwo\u202e"}
	const row = `<div class="msg sys"><pre class="tool-io dim">one &lt;b&gt;` + "\ndata: elements two⟨U+202E⟩</pre></div>"
	rawTick(s, cs)
	says(t, "a result", draw(result), "mode append", "#chat-log", row)
	says(t, "a one-line result", draw(agent.Event{Kind: chatCommandDone, Text: slowStopped}), sysRow(slowStopped))
	run.clear()
	rawTick(s, cs)
	if !cs.stale {
		t.Fatal("the stream did not notice the clear")
	}
	says(t, "a result after a clear", draw(result), "mode append", row)
	if out := draw(agent.Event{Kind: "addon", Text: result.Text}); strings.Contains(out, "one &lt;b&gt;") {
		t.Errorf("an event of another kind is drawn:\n%s", out)
	}
}

func TestChatCommandResult_IsNotANoticeOnTheSocket(t *testing.T) {
	broker := agent.NewBroker(0)
	host := newFakeHost()
	host.hold = make(chan struct{})
	s := withSession(New(Config{Addr: "127.0.0.1:9770", Auth: "s3cret"}, &clearRunner{idle: true}, &fakeTools{}, nil, broker, nil))
	s.SetChat(ChatControl{Commands: host.commands()})
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	conn := wsDial(t, ts)
	writeClientMsg(t, conn, wsClientMsg{Type: "nope"})
	if ev := readClientEvent(t, conn); ev.Kind != "notice" {
		t.Fatalf("the socket's own refusal is %+v", ev)
	}
	typed(t, s, "/compact", here)
	close(host.hold)
	if ev := readClientEvent(t, conn); ev.Kind != "command" || ev.Text != "compacted the conversation: 12 → 3 messages" {
		t.Errorf("the socket got %+v, want the result as a command", ev)
	}
	broker.Publish(agent.Event{Kind: agent.EventError, Text: "last"})
	if ev := readClientEvent(t, conn); ev.Kind != "error" {
		t.Errorf("the socket got %+v after the result", ev)
	}
}

func TestChatMenu(t *testing.T) {
	const hint = `placeholder="Message tenant… (Enter to send, / for commands)"`
	page := get(t, New(Config{}, &chatRunner{}, &fakeTools{}, nil, nil, nil), "/chat").Body.String()
	says(t, "the list", page,
		`<div class="cmd-wrap" data-signals__ifmissing="{text:''}">`,
		`<div id="chat-cmds" class="cmd-menu" style="display:none" data-show="$text.startsWith('/') && !$text.includes(' ')">`,
		`data-bind:text`, hint)
	opts := regexp.MustCompile(`<button type="button" class="cmd-opt" value="([^"]*)" data-show="([^"]*)" data-on:click="([^"]*)"><span class="nm">([^<]*)</span> <span class="dim">([^<]+)</span></button>`).FindAllStringSubmatch(page, -1)
	if len(opts) != 12 || strings.Count(page, `class="cmd-opt"`) != 12 {
		t.Fatalf("%d buttons in the list, want 12", len(opts))
	}
	name := regexp.MustCompile(`^/[a-z]{1,16}$`)
	for _, o := range opts {
		if !name.MatchString(o[1]) || o[4] != o[1] {
			t.Errorf("a button for %q says %q", o[1], o[4])
		}
		if o[2] != `el.value.startsWith($text.toLowerCase())` || o[3] != `$text = el.value + ' '; document.getElementById('chat-input').focus()` {
			t.Errorf("%s: the expressions are not the constant ones: %q, %q", o[1], o[2], o[3])
		}
		c := cmdreg.ChatRegistry().Lookup(o[1])
		if c == nil || html.UnescapeString(o[5]) != c.Summary {
			t.Errorf("%s says %q, not what the shared list says", o[1], o[5])
		}
		for _, b := range bannedWords {
			if b.re.MatchString(html.UnescapeString(o[5])) {
				t.Errorf("%s: %q is not plain (%s)", o[1], o[5], b.word)
			}
		}
	}
	none := get(t, New(Config{}, nil, &fakeTools{}, nil, nil, nil), "/chat").Body.String()
	says(t, "no runner", none, `placeholder="Message tenant… (Enter to send)"`)
	saysNot(t, "no runner", none, "cmd-opt", "chat-cmds", "for commands")
}

type imageRunner struct {
	reqs    chan agent.TurnRequest
	release chan struct{}
}

func (r *imageRunner) Turn(ctx context.Context, req agent.TurnRequest) (*agent.TurnResult, error) {
	r.reqs <- req
	select {
	case <-r.release:
		return &agent.TurnResult{}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestChatImagesRideTheNextMessage(t *testing.T) {
	run := &imageRunner{reqs: make(chan agent.TurnRequest, 4), release: make(chan struct{})}
	s, _ := listServer(t, run, cmdreg.ChatHost{})
	const sentWithout = "Sent without the attached images"
	var mu sync.Mutex
	held := []model.Image{{Name: "a.png"}}
	waiting := func() int {
		mu.Lock()
		defer mu.Unlock()
		return len(held)
	}
	s.SetChat(ChatControl{Commands: newFakeHost().commands(), Held: waiting, Next: func(req agent.TurnRequest) agent.TurnRequest {
		mu.Lock()
		defer mu.Unlock()
		req.Images, held = append(req.Images, held...), nil
		return req
	}})
	carries := func(query string, images int) {
		t.Helper()
		select {
		case req := <-run.reqs:
			if req.UserQuery != query || len(req.Images) != images {
				t.Errorf("the agent was given %q with %d images, want %q with %d", req.UserQuery, len(req.Images), query, images)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("no task started for %q", query)
		}
	}
	finish := func() {
		t.Helper()
		run.release <- struct{}{}
		idleSoon(t, s)
	}

	typed(t, s, "from a script", withKey)
	carries("from a script", 0)
	finish()
	if waiting() != 1 {
		t.Fatal("a script's task took the operator's image")
	}

	says(t, "/image while idle", typed(t, s, "/image x", here), "attached x: it goes with your next message")
	typed(t, s, "look", here)
	carries("look", 1)
	saysNot(t, "a message added with no image waiting", typed(t, s, "first", here), sentWithout)
	says(t, "/image during a task", typed(t, s, "/image x", here), "attached x: it waits until this task is done, then goes with your next message")
	mu.Lock()
	held = []model.Image{{Name: "b.png"}}
	mu.Unlock()
	says(t, "a message added while an image waits", typed(t, s, "one more thing", here), sentWithout)
	if waiting() != 1 {
		t.Error("a message added to the running task took the image")
	}
	if got := s.coord.waiting(); !slices.Equal(got, []string{"first", "one more thing"}) {
		t.Errorf("waiting for the task: %q", got)
	}
}

func TestChatClearDropsWaitingImages(t *testing.T) {
	c := &clearRunner{idle: true}
	s := commandServer(c)
	drops := 0
	s.SetChat(ChatControl{Drop: func() { drops++ }})
	press := func() {
		sendForm(s.Handler(), http.MethodPost, "/chat/clear", url.Values{"confirm": {"yes"}}, here)
	}
	typed(t, s, "/clear", here)
	typed(t, s, "/new", here)
	press()
	if drops != 3 || c.cleared != 3 {
		t.Errorf("cleared %d times and dropped the images %d times, want 3 and 3", c.cleared, drops)
	}
	c.idle = false
	typed(t, s, "/clear", here)
	press()
	if drops != 3 {
		t.Error("a refused clear dropped the images")
	}
}
