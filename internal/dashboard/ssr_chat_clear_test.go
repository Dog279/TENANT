package dashboard

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
)

type clearRunner struct {
	chatRunner
	idle    bool
	cleared int
}

func (c *clearRunner) ClearIdle() bool {
	if c.idle {
		c.cleared++
	}
	return c.idle
}

func TestChatClear(t *testing.T) {
	yes := url.Values{"confirm": {"yes"}}
	const emptied = "data: mode inner\ndata: selector #chat-log\n"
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
		chromedp.Sleep(500*time.Millisecond),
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
