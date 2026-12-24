package dashboard

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chromedp/chromedp"

	"tenant/internal/agent"
	"tenant/internal/memory/working"
	"tenant/internal/model"
)

type clearRunner struct {
	chatRunner
	idle    bool
	cleared int
	conv    atomic.Pointer[string]
}

func (c *clearRunner) ConversationID() string {
	if id := c.conv.Load(); id != nil {
		return *id
	}
	return ""
}

func (c *clearRunner) clear() {
	c.cleared++
	id := "conv" + strconv.Itoa(c.cleared)
	c.conv.Store(&id)
}

func (c *clearRunner) ClearIdle() bool {
	if c.idle {
		c.clear()
	}
	return c.idle
}

func TestChatClear(t *testing.T) {
	yes := url.Values{"confirm": {"yes"}}
	const emptied = "data: mode inner\ndata: selector #chat-log:not(:has(#conv-"
	datastar := func(r *http.Request) { r.Header.Set("Datastar-Request", "true") }

	c := &clearRunner{idle: true}
	s := New(Config{}, c, &fakeTools{}, nil, nil, nil)
	if page := get(t, s, "/chat").Body.String(); !strings.Contains(page, `action="/chat/clear"`) || !strings.Contains(page, "New conversation") {
		t.Errorf("the Chat page has no New conversation control:\n%s", page)
	}
	if rec := sendForm(s.Handler(), http.MethodPost, "/chat/clear", nil, datastar); rec.Code != http.StatusPreconditionRequired || c.cleared != 0 {
		t.Errorf("without the second click: %d, cleared %d", rec.Code, c.cleared)
	}
	if body := sendForm(s.Handler(), http.MethodPost, "/chat/clear", yes, datastar).Body.String(); c.cleared != 1 || !strings.Contains(body, emptied) || !strings.Contains(body, "Started a new conversation.") {
		t.Errorf("cleared %d:\n%s", c.cleared, body)
	}
	if rec := sendForm(s.Handler(), http.MethodPost, "/chat/clear", yes, nil); rec.Code != http.StatusSeeOther || c.cleared != 2 {
		t.Errorf("a plain post: %d, cleared %d", rec.Code, c.cleared)
	} else if page := get(t, s, rec.Header().Get("Location")).Body.String(); !strings.Contains(page, `<div class="banner ok" role="status">Started a new conversation.</div>`) {
		t.Errorf("the page a plain post lands on (%s) does not say what happened", rec.Header().Get("Location"))
	}

	c.idle = false
	if body := sendForm(s.Handler(), http.MethodPost, "/chat/clear", yes, datastar).Body.String(); c.cleared != 2 || strings.Contains(body, emptied) || !strings.Contains(body, "Not cleared: your agent is still answering.") {
		t.Errorf("busy: cleared %d:\n%s", c.cleared, body)
	}

	s = New(Config{}, &chatRunner{}, &fakeTools{}, nil, nil, nil)
	if page := get(t, s, "/chat").Body.String(); strings.Contains(page, "/chat/clear") {
		t.Error("the control is offered where the conversation can't be cleared")
	}
	if body := sendForm(s.Handler(), http.MethodPost, "/chat/clear", yes, datastar).Body.String(); strings.Contains(body, emptied) || !strings.Contains(body, "use /clear") {
		t.Errorf("no clearer:\n%s", body)
	}
}

func TestChatClear_AnotherPageOpensOneBeforeTheAnswer(t *testing.T) {
	s, l := liveChatServer()
	l.idle = true
	press := func() string {
		return sendForm(s.Handler(), http.MethodPost, "/chat/clear", url.Values{"confirm": {"yes"}}, datastar).Body.String()
	}
	if body := press(); !strings.Contains(body, string(clearedChat("conv1"))) {
		t.Errorf("a clear alone does not empty the page:\n%s", body)
	}
	s.SetChat(ChatControl{Drop: func() { l.show("opened", talk("opened question", "opened answer")...) }})
	if body := press(); !strings.Contains(body, drawnAs("opened", l.transcript())) || strings.Contains(body, "no longer sees the earlier messages") {
		t.Errorf("not the conversation the agent is in:\n%s", body)
	}
}

func TestChatNewConversationInChrome(t *testing.T) {
	c := &clearRunner{idle: true}
	s := harnessServer(t, Config{Addr: "127.0.0.1:0", Auth: GenerateToken()}, populated, c)
	ctx, _ := chromeSignedIn(t, s, 1280, 700, "/chat")
	const log = `document.getElementById('chat-log')`
	err := run(ctx,
		chromedp.WaitReady(`#chat-new summary`, chromedp.ByQuery),
		chromedp.Evaluate(log+`.insertAdjacentHTML('beforeend', '<div class="msg">old</div>')`, nil),
		chromedp.Focus(`#chat-new summary`, chromedp.ByQuery),
		chromedp.SendKeys(`#chat-new summary`, "\r", chromedp.ByQuery),
		chromedp.WaitVisible(`#chat-new button[type=submit]`, chromedp.ByQuery),
		tapsOpen,
		chromedp.SendKeys(`#chat-new button[type=submit]`, "\r", chromedp.ByQuery),
		chromedp.Poll(log+`.children.length === 1 && `+log+`.textContent.includes('New conversation') && !document.querySelector('#chat-new details').open`, nil, chromedp.WithPollingTimeout(5*time.Second)),
	)
	if err != nil {
		t.Fatalf("new conversation by keyboard: %v", err)
	}
	if c.cleared != 1 {
		t.Errorf("cleared %d", c.cleared)
	}
}

func TestChatClearReachesEveryOpenPage(t *testing.T) {
	c := &clearRunner{idle: true}
	broker := agent.NewBroker(0)
	s := New(Config{}, c, &fakeTools{}, nil, broker, nil)
	const wiped = "data: mode inner\ndata: selector #chat-log:not(:has(#conv-conv1))\n"
	open := openEvents(t, s, "/events")
	only := openEvents(t, s, "/events?only=approvals")
	streamed(t, open, "the queue", func(out string) bool { return strings.Contains(out, "approval-queue") }, nil)
	if out := open.String(); strings.Contains(out, "mode inner") {
		t.Errorf("a page is emptied with nothing cleared:\n%s", out)
	}
	c.clear()
	streamed(t, open, "the cleared conversation", func(out string) bool { return strings.Contains(out, wiped) }, nil)
	late := openEvents(t, s, "/events")
	streamed(t, late, "the cleared conversation to a page that was away", func(out string) bool { return strings.Contains(out, wiped) }, nil)
	time.Sleep(3 * streamEvery)
	if n := strings.Count(open.String(), "mode inner"); n != 1 {
		t.Errorf("one clear was sent %d times", n)
	}
	if strings.Contains(only.String(), "#chat-log") {
		t.Error("the approvals-only stream touches the chat")
	}
	if page := get(t, s, "/chat").Body.String(); !strings.Contains(page, `<span id="conv-conv1" hidden></span>`) {
		t.Error("a page opened after the clear does not name its conversation, so its stream would empty it")
	}
}

func TestChatStream_AClearEndsWhatWasOpen(t *testing.T) {
	cs := newChatStream()
	cs.patches(agent.Event{Kind: agent.EventToolCall, Tool: "a", ToolCallID: "1"})
	cs.patches(agent.Event{Kind: agent.EventToken, Text: "old"})
	cs.lost = true
	cs.sync("new", 0, func() []working.Message { return nil })
	if !cs.lost {
		t.Error("a clear forgets that events were dropped")
	}
	if cs.run != nil || cs.open || cs.cur.Len() != 0 {
		t.Errorf("the old conversation's state is still there: %+v", cs)
	}
	if got := cs.sync("new", 0, func() []working.Message { return nil }); got != nil {
		t.Errorf("the same conversation again: %q", got)
	}
}

type liveChat struct {
	clearRunner
	mu   sync.Mutex
	msgs []working.Message
}

func (l *liveChat) add(ms ...working.Message) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, m := range ms {
		m.Timestamp = time.Now()
		l.msgs = append(l.msgs, m)
	}
}

func (l *liveChat) transcript() []working.Message {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.msgs)
}

func (l *liveChat) clear() {
	l.mu.Lock()
	l.msgs = nil
	l.mu.Unlock()
	l.clearRunner.clear()
}

func (l *liveChat) show(conv string, msgs ...working.Message) {
	l.mu.Lock()
	l.msgs = nil
	l.mu.Unlock()
	l.add(msgs...)
	l.conv.Store(&conv)
}

func liveChatServer() (*Server, *liveChat) {
	l := &liveChat{}
	s := New(Config{}, l, &fakeTools{}, nil, agent.NewBroker(0), nil)
	s.SetTranscript(l.transcript)
	return s, l
}

func asks(ids ...string) working.Message {
	m := working.Message{Role: "assistant"}
	for _, id := range ids {
		m.ToolCalls = append(m.ToolCalls, model.ToolCall{ID: id, Name: "web_read", Arguments: json.RawMessage(`{}`)})
	}
	return m
}

func got(id string) working.Message {
	return working.Message{Role: "tool", ToolCallID: id, Content: "page of " + id}
}

func call(id string) agent.Event {
	return agent.Event{Kind: agent.EventToolCall, Tool: "web_read", ToolCallID: id, Args: "{}"}
}

func done(id string) agent.Event {
	return agent.Event{Kind: agent.EventToolResult, Tool: "web_read", ToolCallID: id, Args: "{}", Result: "page of " + id}
}

func eventID(out string) string {
	id := "none"
	for l := range strings.Lines(out) {
		if v, ok := strings.CutPrefix(l, "id:"); ok {
			id = strings.TrimSpace(v)
		}
	}
	return id
}

func TestChatPageCatchesUpWhenTheTurnsEndWasDropped(t *testing.T) {
	for _, cleared := range []bool{false, true} {
		s, l := liveChatServer()
		b := agent.NewBroker(4)
		ch, unsub := b.Subscribe()
		defer unsub()
		cs := newChatStream()
		s.openChat(cs, ch, "")
		if cleared {
			for range 4 {
				b.Publish(agent.Event{Kind: agent.EventToken, Text: "old "})
			}
			l.clear()
		}
		b.Publish(agent.Event{Kind: agent.EventTurnStart})
		l.add(working.Message{Role: "user", Content: "go"})
		for range 10 {
			b.Publish(agent.Event{Kind: agent.EventToken, Text: "w "})
		}
		l.add(working.Message{Role: "assistant", Content: "whole answer"})
		b.Publish(agent.Event{Kind: agent.EventFinal, Text: "whole answer"})
		b.Publish(agent.Event{Kind: agent.EventTurnEnd})
		s.chatTick(cs, ch)
		for len(ch) > 0 {
			s.chatEvent(cs, ch, <-ch)
		}
		if out := string(bytes.Join(s.chatTick(cs, ch), nil)); strings.Count(out, "whole answer") != 1 {
			t.Errorf("cleared %v: the answer whose events were dropped never comes: %s", cleared, out)
		}
		if out := s.chatTick(cs, ch); out != nil {
			t.Errorf("cleared %v: the log is sent again: %q", cleared, out)
		}
		if out := string(bytes.Join(s.chatEvent(cs, ch, agent.Event{Kind: agent.EventFinal, Text: "next"}), nil)); !strings.Contains(out, "next") {
			t.Errorf("cleared %v: what follows is held back: %s", cleared, out)
		}
	}
}

func TestChatPositionIsOnlyWhatThePageWasSent(t *testing.T) {
	s, l := liveChatServer()
	ch := make(chan agent.Event, 64)
	cs := newChatStream()
	s.openChat(cs, ch, "")
	send := func(kind agent.EventKind, trace, text string) string {
		return eventID(string(bytes.Join(s.chatEvent(cs, ch, agent.Event{Kind: kind, TraceID: trace, Text: text}), nil)))
	}
	l.add(working.Message{Role: "user", Content: "one"}, working.Message{Role: "assistant", Content: "first"})
	send(agent.EventTurnStart, "a", "")
	send(agent.EventFinal, "a", "first")
	ch <- agent.Event{Kind: agent.EventTurnStart, TraceID: "b"}
	l.add(working.Message{Role: "user", Content: "two"}, working.Message{Role: "assistant", Content: "second"})
	if id := send(agent.EventTurnEnd, "a", ""); id != "none" {
		t.Errorf("with the next turn still queued the page is said to be at %q", id)
	}
	<-ch
	send(agent.EventTurnStart, "b", "")
	send(agent.EventTurnStart, "c", "")
	if id := send(agent.EventTurnEnd, "c", ""); id != "none" {
		t.Errorf("with another turn open the page is said to be at %q", id)
	}
	if id := send(agent.EventTurnEnd, "b", ""); id == "none" || id == "" {
		t.Errorf("the last turn's end names no position: %q", id)
	}
	send(agent.EventTurnStart, "d", "asked in the terminal")
	l.add(working.Message{Role: "user", Content: "asked in the terminal"}, working.Message{Role: "assistant", Content: "fourth"})
	if id := send(agent.EventTurnEnd, "d", ""); id != "none" {
		t.Errorf("with a question it never drew the page is said to be at %q", id)
	}
	s.coord.active, s.coord.started, s.coord.query = true, time.Now(), "asked here"
	send(agent.EventTurnStart, "e", "asked here")
	if id := send(agent.EventTurnEnd, "e", ""); id != "none" {
		t.Errorf("a later turn forgets the question that was not drawn: %q", id)
	}
	s.openChat(cs, ch, "")
	send(agent.EventTurnStart, "f", "asked here")
	if id := send(agent.EventTurnEnd, "f", ""); id == "none" || id == "" {
		t.Errorf("a question asked here withholds the position: %q", id)
	}
}

func TestChatQuestionNotYetInTheLogIsKept(t *testing.T) {
	s, l := liveChatServer()
	l.add(working.Message{Role: "user", Content: "old"}, working.Message{Role: "assistant", Content: "older answer"})
	for i := range l.msgs {
		l.msgs[i].Timestamp = l.msgs[i].Timestamp.Add(-time.Minute)
	}
	s.coord.active, s.coord.started, s.coord.query = true, time.Now(), "my <question>"
	ch := make(chan agent.Event, 8)
	log := func() string { return string(bytes.Join(s.openChat(newChatStream(), ch, "stale"), nil)) }
	if out := log(); strings.Count(out, "my &lt;question&gt;") != 1 {
		t.Errorf("a question the agent has not taken up yet is wiped: %s", out)
	}
	l.add(working.Message{Role: "user", Content: "my <question>"})
	if out := log(); strings.Count(out, "my &lt;question&gt;") != 1 {
		t.Errorf("a question in the log is drawn again: %s", out)
	}
	s.coord.active = false
	if out := log(); strings.Count(out, "my &lt;question&gt;") != 1 {
		t.Errorf("an answered question: %s", out)
	}
}

func TestChatReconnectShowsWhatAReloadWould(t *testing.T) {
	s, l := liveChatServer()
	l.add(working.Message{Role: "user", Content: "go"}, asks("a", "b"), got("a"))
	ch := make(chan agent.Event, 8)
	cs := newChatStream()
	all := func(ps [][]byte) string { return string(bytes.Join(ps, nil)) }
	send := func(ev agent.Event) string { return all(s.chatEvent(cs, ch, ev)) }

	ch <- done("a")
	first := all(s.openChat(cs, ch, "run-abcdefgh-1.2.0"))
	if !strings.Contains(first, "mode inner\ndata: selector #chat-log\n") || strings.Count(first, "page of a") != 1 {
		t.Fatalf("the call that finished while the page was away is not on it once:\n%s", first)
	}
	running := `<details class="tool running" id="tool-` + cs.cardID("b") + `"`
	if strings.Count(first, running) != 1 || strings.Contains(first, `id="tool-b"`) {
		t.Errorf("the call still running is not on the page once:\n%s", first)
	}
	if out := send(<-ch); strings.Contains(out, "page of a") {
		t.Errorf("a result queued before the log was read is drawn twice: %s", out)
	}
	if out := send(call("b")); strings.Contains(out, "<details") {
		t.Errorf("the running call is drawn twice: %s", out)
	}
	if out := send(done("b")); !strings.Contains(out, `id="tool-`+cs.cardID("b")+`"`) || strings.Contains(out, "selector #chat-log") {
		t.Errorf("the result does not settle the running card: %s", out)
	}
	l.add(got("b"), working.Message{Role: "assistant", Content: "Both read."})

	late := newChatStream()
	s.openChat(late, ch, "")
	if out := all(s.chatEvent(late, ch, agent.Event{Kind: agent.EventFinal, Text: "Both read."})); strings.Contains(out, "bubble") {
		t.Errorf("an answer already in the log is drawn again: %s", out)
	}

	send(agent.Event{Kind: agent.EventFinal, Text: "Both read."})
	if end := send(agent.Event{Kind: agent.EventTurnEnd}); eventID(end) != "none" {
		t.Errorf("a turn the page joined halfway names a position: %s", end)
	}
	if start := send(agent.Event{Kind: agent.EventTurnStart}); eventID(start) != "" {
		t.Errorf("a turn's start leaves the old position in place: %s", start)
	}
	end := send(agent.Event{Kind: agent.EventTurnEnd})
	mark := eventID(end)
	if mark == "" || mark == "none" {
		t.Fatalf("the turn's end does not name the page's position: %s", end)
	}
	if again := all(s.openChat(newChatStream(), ch, mark)); strings.Contains(again, "mode inner") ||
		!strings.Contains(again, "mode remove\ndata: selector #chat-cur\n") || !strings.Contains(again, "mode remove\ndata: selector #chat-thinking\n") {
		t.Errorf("a page that missed nothing is redrawn, or keeps a half-written answer: %q", again)
	}
	l.add(working.Message{Role: "user", Content: "more"})
	if again := all(s.openChat(newChatStream(), ch, mark)); !strings.Contains(again, "more") {
		t.Errorf("a page that missed a message is not redrawn: %s", again)
	}
}

func TestChatRedrawKeepsTheJudgesWarning(t *testing.T) {
	const note = "\n\n— judge: not confirmed (half of it)"
	s := New(Config{}, nil, nil, nil, agent.NewBroker(0), nil)
	set := working.New()
	s.SetTranscript(set.Messages)
	set.Append(working.Message{Role: "user", Content: "send it"})
	set.Append(working.Message{Role: "assistant", Content: "Sent."})
	set.NoteAnswer("Sent.", set.Messages()[1].Timestamp, note)
	ch := make(chan agent.Event, 8)
	final := agent.Event{Kind: agent.EventFinal, Text: "Sent." + note}
	for _, queued := range []bool{true, false} {
		if queued {
			ch <- final
		}
		cs := newChatStream()
		out := string(bytes.Join(s.openChat(cs, ch, ""), nil))
		if queued {
			<-ch
		}
		out += string(bytes.Join(s.chatEvent(cs, ch, final), nil))
		if strings.Count(out, "not confirmed (half of it)") != 1 || strings.Count(out, "Sent.") != 1 {
			t.Errorf("queued %v: the answer and its warning are not there once: %s", queued, out)
		}
	}
	if page := get(t, s, "/chat").Body.String(); strings.Count(page, "not confirmed (half of it)") != 1 {
		t.Error("a reload loses the warning")
	}
}

func TestChatReconnectSettlesACallWhoseResultItMissed(t *testing.T) {
	s, l := liveChatServer()
	l.add(working.Message{Role: "user", Content: "go"}, asks("a"))
	ch := make(chan agent.Event, 8)
	cs := newChatStream()
	s.openChat(cs, ch, "")
	l.add(got("a"), working.Message{Role: "assistant", Content: "Read."})
	out := string(bytes.Join(s.chatEvent(cs, ch, agent.Event{Kind: agent.EventTurnEnd, Duration: time.Second, Tools: time.Second}), nil))
	if !strings.Contains(out, "mode inner") || !strings.Contains(out, "page of a") || strings.Contains(out, "running…") || strings.Index(out, "turn 1s") < strings.Index(out, "page of a") {
		t.Errorf("the card is left running after its turn: %s", out)
	}
}

func TestChatPageThatFellBehindCatchesUpAtTheTurnsEnd(t *testing.T) {
	s, l := liveChatServer()
	ch := make(chan agent.Event, 2)
	cs := newChatStream()
	s.openChat(cs, ch, "")
	s.chatEvent(cs, ch, agent.Event{Kind: agent.EventTurnStart})
	ch <- call("a")
	ch <- done("a")
	s.chatEvent(cs, ch, <-ch)
	s.chatEvent(cs, ch, <-ch)
	l.add(working.Message{Role: "user", Content: "go"}, asks("a", "b"), got("a"), got("b"), working.Message{Role: "assistant", Content: "Both read."})
	if out := string(bytes.Join(s.chatEvent(cs, ch, agent.Event{Kind: agent.EventTurnEnd}), nil)); !strings.Contains(out, "page of b") || eventID(out) != "none" {
		t.Errorf("a call whose events were dropped is still missing, or the page is given a position: %s", out)
	}
}

func TestChatReconnectOverHTTPSendsTheLogBack(t *testing.T) {
	s, l := liveChatServer()
	l.add(working.Message{Role: "user", Content: "go"})
	first := openEvents(t, s, "/events")
	streamed(t, first, "the conversation so far", func(out string) bool { return strings.Contains(out, "go</div>") }, nil)
	s.broker.Publish(agent.Event{Kind: agent.EventTurnStart})
	s.broker.Publish(agent.Event{Kind: agent.EventTurnEnd})
	named := func(out string) bool { return eventID(out) != "none" && eventID(out) != "" }
	mark := eventID(streamed(t, first, "its position", named, nil))
	same := openEvents(t, s, "/events", mark)
	if out := streamed(t, same, "the sweep", func(out string) bool { return strings.Contains(out, "selector #chat-thinking") }, nil); strings.Contains(out, "mode inner") {
		t.Errorf("a page that missed nothing gets the log: %s", out)
	}
	l.add(asks("a"), got("a"))
	again := openEvents(t, s, "/events", mark)
	streamed(t, again, "what the page missed", func(out string) bool { return strings.Contains(out, "page of a") }, nil)
	only := openEvents(t, s, "/events?only=approvals")
	if out := streamed(t, only, "the queue", func(out string) bool { return strings.Contains(out, "approval-queue") }, nil); strings.Contains(out, "#chat-log") {
		t.Errorf("the approvals-only stream touches the chat: %s", out)
	}
}

func TestChatEventFromBeforeAClearStaysOffTheNewPage(t *testing.T) {
	s, l := liveChatServer()
	l.clear()
	ch := make(chan agent.Event, 8)
	cs := newChatStream()
	s.openChat(cs, ch, "")
	send := func(ev agent.Event) string { return string(bytes.Join(s.chatEvent(cs, ch, ev), nil)) }
	final := func(text string) agent.Event { return agent.Event{Kind: agent.EventFinal, Text: text} }

	if out := send(final("before")); !strings.Contains(out, "selector #chat-log:has(#conv-conv1)\n") {
		t.Errorf("a patch does not name the conversation it is for: %s", out)
	}
	ch <- agent.Event{Kind: agent.EventError, Text: "old trouble"}
	ch <- agent.Event{Kind: agent.EventThinking}
	l.clear()
	out := send(final("late words"))
	if !strings.Contains(out, "New conversation") || strings.Contains(out, "late words") {
		t.Errorf("an old answer lands on the cleared page: %s", out)
	}
	for len(ch) > 0 {
		if out := send(<-ch); strings.Contains(out, "selector #chat-log") {
			t.Errorf("an old event lands on the cleared page: %s", out)
		}
	}
	if out := send(agent.Event{Kind: agent.EventError, Text: "no model"}); !strings.Contains(out, "no model") {
		t.Errorf("a new message's failure is dropped: %s", out)
	}
	send(agent.Event{Kind: agent.EventTurnStart})
	if out := send(final("new words")); !strings.Contains(out, "new words") || !strings.Contains(out, "selector #chat-log:has(#conv-conv2)\n") {
		t.Errorf("the new conversation's answer: %s", out)
	}
}

func TestChatComponentAnswersToTheCallsOwnID(t *testing.T) {
	cs := newChatStream()
	for _, ev := range []agent.Event{
		{Kind: agent.EventToolCall, Tool: "ui_render", ToolCallID: "f1", Args: formArgs},
		{Kind: agent.EventToolResult, Tool: "ui_render", ToolCallID: "f1", Args: formArgs, Result: "shown"},
	} {
		out := string(bytes.Join(cs.patches(ev), nil))
		if !strings.Contains(out, `$component='f1';`) || !strings.Contains(out, "data-bind:f_f1_total") || !strings.Contains(out, `id="tool-`+cs.cardID("f1")+`"`) {
			t.Errorf("a live form posts an id the transcript does not know: %s", out)
		}
	}
}

func TestChatOtherTabAndReconnectInChrome(t *testing.T) {
	l := &liveChat{}
	l.idle = true
	s := harnessServer(t, Config{Addr: "127.0.0.1:0", Auth: GenerateToken()}, populated, l)
	s.SetTranscript(l.transcript)
	l.add(working.Message{Role: "user", Content: "read three"})
	ctx, _ := chromeSignedIn(t, s, 1280, 700, "/chat")
	wait := func(js string) chromedp.Action {
		return chromedp.Poll(js, nil, chromedp.WithPollingTimeout(10*time.Second))
	}
	do := func(fn func()) chromedp.Action {
		return chromedp.ActionFunc(func(context.Context) error { fn(); return nil })
	}
	send := func(evs ...agent.Event) chromedp.Action {
		return do(func() {
			for _, ev := range evs {
				s.broker.Publish(ev)
			}
		})
	}
	const (
		log   = `document.getElementById('chat-log')`
		cards = `document.querySelectorAll('#chat-log details.tool').length`
		hide  = `Object.defineProperty(document, 'hidden', {value: true, configurable: true}); document.dispatchEvent(new Event('visibilitychange'))`
		show  = `Object.defineProperty(document, 'hidden', {value: false, configurable: true}); document.dispatchEvent(new Event('visibilitychange'))`
	)
	text := func(want string) string { return log + `.textContent.includes('` + want + `')` }
	form := asks()
	form.ToolCalls = []model.ToolCall{{ID: "f1", Name: "ui_render", Arguments: json.RawMessage(formArgs)}}
	var where string
	step := func(name string) chromedp.Action { return do(func() { where = name }) }
	err := run(ctx,
		step("open"),
		wait(`document.querySelector('#approval-queue')?.children.length > 0`),
		do(func() { l.add(asks("1", "2", "3")) }),
		send(call("1"), call("2"), done("1"), call("3")),
		wait(cards+` === 3`),
		chromedp.SendKeys(`#chat-input`, "half typed", chromedp.ByQuery),
		step("a call finishes while the tab is hidden"),
		chromedp.Evaluate(hide, nil),
		chromedp.Sleep(3*streamEvery),
		do(func() { l.add(got("1"), got("2")) }),
		send(done("2")),
		chromedp.Evaluate(show, nil),
		wait(text("page of 2")+` && `+cards+` === 3 && document.querySelectorAll('#chat-log details.tool.running').length === 1`),
		wait(`document.getElementById('chat-input').value === 'half typed'`),
		step("the running call settles in place"),
		do(func() { l.add(got("3")) }),
		send(done("3")),
		wait(cards+` === 3 && `+text("page of 3")+` && !document.querySelector('#chat-log .running')`),
		step("a form keeps what was typed"),
		do(func() { l.add(form) }),
		send(agent.Event{Kind: agent.EventToolCall, Tool: "ui_render", ToolCallID: "f1", Args: formArgs}),
		chromedp.WaitVisible(`#chat-log input[type=number]`, chromedp.ByQuery),
		chromedp.SendKeys(`#chat-log input[type=number]`, "42", chromedp.ByQuery),
		do(func() {
			l.add(working.Message{Role: "tool", ToolCallID: "f1", Content: "shown"}, working.Message{Role: "assistant", Content: "Fill it in."})
		}),
		chromedp.Evaluate(hide, nil),
		chromedp.Evaluate(show, nil),
		wait(text("Fill it in.")+` && document.querySelectorAll('#chat-log input[type=number]').length === 1 && document.querySelector('#chat-log input[type=number]').value === '42'`),
		step("nothing missed, nothing redrawn"),
		send(agent.Event{Kind: agent.EventTurnStart}, agent.Event{Kind: agent.EventTurnEnd, Duration: time.Second, Tools: time.Second}),
		wait(text("turn 1s")),
		chromedp.Evaluate(hide, nil),
		chromedp.Evaluate(log+`.insertAdjacentHTML('beforeend', '<div id="chat-cur">half</div>')`, nil),
		chromedp.Evaluate(show, nil),
		wait(`!document.getElementById('chat-cur') && `+text("turn 1s")),
		step("a clear"),
		do(l.clear),
		wait(cards+` === 0 && `+text("New conversation")),
		send(agent.Event{Kind: agent.EventFinal, Text: "late words"}, agent.Event{Kind: agent.EventTurnStart}, agent.Event{Kind: agent.EventFinal, Text: "after the clear"}),
		wait(text("after the clear")+` && !`+text("late words")),
	)
	if err != nil {
		t.Fatalf("%s: %v", where, err)
	}
}
