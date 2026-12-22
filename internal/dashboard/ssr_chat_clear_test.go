package dashboard

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chromedp/chromedp"

	"tenant/internal/agent"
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

func TestChatNewConversationInChrome(t *testing.T) {
	c := &clearRunner{idle: true}
	s := harnessServer(t, Config{Addr: "127.0.0.1:0", Auth: GenerateToken()}, populated, c)
	ctx, _ := chromeSignedIn(t, s, 1280, 700, "/chat")
	const log = `document.getElementById('chat-log')`
	run1 := func(id, cards string) string {
		return log + `.insertAdjacentHTML('beforeend', '<div class="toolrun" id="` + id + `"><div class="toolrun-body">` + cards + `</div></div>')`
	}
	const running, done = `<details class="tool running"></details>`, `<details class="tool"></details>`
	var dead string
	err := run(ctx,
		chromedp.WaitReady(`#chat-new summary`, chromedp.ByQuery),
		chromedp.Evaluate(run1("dead", running+running), nil),
		chromedp.Evaluate(run1("half", done+running), nil),
		chromedp.Evaluate(run1("whole", done), nil),
		chromedp.Evaluate(`[...document.querySelectorAll('`+deadRuns+`')].map(e => e.id).join()`, &dead),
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
	if dead != "dead" || c.cleared != 1 {
		t.Errorf("runs swept on reconnect = %q, want only the one with nothing finished; cleared %d", dead, c.cleared)
	}
}

func TestChatClearReachesEveryOpenPage(t *testing.T) {
	c := &clearRunner{idle: true}
	broker := agent.NewBroker(0)
	s := New(Config{}, c, &fakeTools{}, nil, broker, nil)
	const wiped = "data: mode inner\ndata: selector #chat-log:not(:has(#conv-conv1))\n"
	open := openEvents(t, s, "/events")
	only := openEvents(t, s, "/events?only=approvals")
	streamed(t, open, "the opening sweep", func(out string) bool { return strings.Contains(out, "details.tool.running") }, nil)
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
	cs.sync("new")
	if cs.run != nil || cs.open || cs.cur.Len() != 0 {
		t.Errorf("the old conversation's state is still there: %+v", cs)
	}
	if got := cs.sync("new"); got != nil {
		t.Errorf("the same conversation again: %q", got)
	}
}

func TestChatOtherTabAndReconnectInChrome(t *testing.T) {
	c := &clearRunner{idle: true}
	s := harnessServer(t, Config{Addr: "127.0.0.1:0", Auth: GenerateToken()}, populated, c)
	ctx, _ := chromeSignedIn(t, s, 1280, 700, "/chat")
	wait := func(js string) chromedp.Action {
		return chromedp.Poll(js, nil, chromedp.WithPollingTimeout(10*time.Second))
	}
	send := func(evs ...agent.Event) chromedp.Action {
		return chromedp.ActionFunc(func(context.Context) error {
			for _, ev := range evs {
				s.broker.Publish(ev)
			}
			return nil
		})
	}
	call := func(id string) agent.Event {
		return agent.Event{Kind: agent.EventToolCall, Tool: "web_read", ToolCallID: id}
	}
	done := func(id string) agent.Event {
		return agent.Event{Kind: agent.EventToolResult, Tool: "web_read", ToolCallID: id}
	}
	const summary = `document.querySelector('.toolrun-fold summary')?.textContent`
	const reconnect = `document.dispatchEvent(new Event('visibilitychange'))`
	var before string
	err := run(ctx,
		wait(`document.querySelector('.approvals, #approval-queue')?.children.length > 0`),
		send(call("1"), call("2"), done("1"), done("2"), call("3")),
		wait(summary+` === '3 tools web_read running…'`),
		chromedp.Evaluate(summary, &before),
		chromedp.Evaluate(reconnect, nil),
		wait(summary+` === 'Ran 2 tools'`),
		wait(`document.querySelectorAll('#chat-log details.tool').length === 2`),
		chromedp.ActionFunc(func(context.Context) error { c.clear(); return nil }),
		wait(`document.querySelectorAll('#chat-log .toolrun').length === 0 && document.getElementById('chat-log').textContent.includes('New conversation')`),
		send(agent.Event{Kind: agent.EventFinal, Text: "after the clear"}),
		wait(`document.getElementById('chat-log').textContent.includes('after the clear')`),
		chromedp.Evaluate(reconnect, nil),
		chromedp.ActionFunc(func(context.Context) error { time.Sleep(3 * streamEvery); return nil }),
		send(call("4"), done("4")),
		wait(`document.querySelectorAll('#chat-log details.tool').length === 1`),
		wait(`document.getElementById('chat-log').textContent.includes('after the clear')`),
	)
	if err != nil {
		t.Fatalf("summary before the reconnect %q: %v", before, err)
	}
}
