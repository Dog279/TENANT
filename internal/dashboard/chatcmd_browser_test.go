package dashboard

import (
	"testing"
	"time"

	"github.com/chromedp/chromedp"
)

func TestChatTypedCommandsInChrome(t *testing.T) {
	c := &clearRunner{idle: true}
	c.turns = make(chan string, 4)
	s := harnessServer(t, Config{Addr: "127.0.0.1:0", Auth: GenerateToken()}, populated, c)
	ctx, _ := chromeSignedIn(t, s, 390, 800, "/chat")
	const (
		log = `document.getElementById('chat-log')`
		box = `document.getElementById('chat-input').value`
	)
	wait := chromedp.WithPollingTimeout(5 * time.Second)
	var wide bool
	err := run(ctx,
		chromedp.WaitReady(`#chat-input`, chromedp.ByQuery),
		chromedp.Evaluate(log+`.insertAdjacentHTML('beforeend', '<div class="msg">old</div>')`, nil),
		chromedp.SendKeys(`#chat-input`, "/nope\r", chromedp.ByQuery),
		chromedp.Poll(log+`.textContent.includes('/nope is not a command here') && `+box+` === '/nope' && `+log+`.textContent.includes('old')`, nil, wait),
		chromedp.Evaluate(`(p => p.scrollWidth > p.clientWidth + 1)(document.querySelector('.page'))`, &wide),
		chromedp.SendKeys(`#chat-input`, "\b\b\b\bclear\r", chromedp.ByQuery),
		chromedp.Poll(log+`.children.length === 1 && `+log+`.textContent.includes('New conversation') && `+box+` === ''`, nil, wait),
	)
	if err != nil {
		t.Fatalf("typed commands: %v (conversation %q)", err, c.ConversationID())
	}
	if wide {
		t.Error("at phone width the refusal makes the page scroll sideways")
	}
	if got := c.ConversationID(); got != "conv1" {
		t.Errorf("after one /clear the conversation is %q, want conv1", got)
	}
	noTurn(t, c, "typed commands")
}
