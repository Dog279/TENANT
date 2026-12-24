package dashboard

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"tenant/internal/agent"
	"tenant/internal/memory/working"
	"tenant/internal/model"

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

func TestChatTypedAfterATapInChrome(t *testing.T) {
	c := &clearRunner{idle: true}
	c.turns = make(chan string, 4)
	s := harnessServer(t, Config{Addr: "127.0.0.1:0", Auth: GenerateToken()}, populated, c)
	s.SetTranscript(func() []working.Message {
		if c.ConversationID() != "" {
			return nil
		}
		return []working.Message{
			{Role: "user", Content: "which model?"},
			{Role: "assistant", ToolCalls: []model.ToolCall{{ID: "c1", Name: "ui_render", Arguments: json.RawMessage(choicesArgs)}}},
			{Role: "tool", ToolCallID: "c1", Content: "drawn"},
		}
	})
	ctx, _ := chromeSignedIn(t, s, 390, 800, "/chat")
	const (
		second = `.comp-choices button:nth-of-type(2)`
		last   = `[...document.querySelectorAll('#chat-log .msg.user')].at(-1)`
		box    = `document.getElementById('chat-input').value`
	)
	wait := chromedp.WithPollingTimeout(5 * time.Second)
	reached := func(want string) chromedp.Action {
		return chromedp.ActionFunc(func(context.Context) error {
			sent(t, c, want)
			for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
				if busy, _ := s.coord.busy(); !busy {
					return nil
				}
			}
			return context.DeadlineExceeded
		})
	}
	streaming := chromedp.ActionFunc(func(ctx context.Context) error {
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			s.broker.Publish(agent.Event{Kind: agent.EventBus, Text: "ready"})
			var lines int
			if err := chromedp.Evaluate(`document.getElementById('activity-rail').children.length`, &lines).Do(ctx); err != nil || lines > 0 {
				return err
			}
		}
		return context.DeadlineExceeded
	})
	tap := chromedp.Tasks{
		chromedp.Click(second, chromedp.ByQuery),
		reached("Switch to the fastest model"),
		chromedp.Poll(last+`?.querySelector('.via')?.textContent === 'via choices' && performance.now() > document.querySelector('.app').tapUntil`, nil, wait),
	}
	err := run(ctx,
		chromedp.WaitVisible(second, chromedp.ByQuery),
		streaming,
		tap,
		chromedp.SendKeys(`#chat-input`, "and by speed?\r", chromedp.ByQuery),
		reached("and by speed?"),
		chromedp.Poll(last+`.textContent.includes('and by speed?') && !`+last+`.querySelector('.via') && `+box+` === ''`, nil, wait),
		tap,
		chromedp.SendKeys(`#chat-input`, "/clear\r", chromedp.ByQuery),
		chromedp.Poll(`document.querySelectorAll('#chat-log .msg').length === 1 && document.querySelector('#chat-log #conv-conv1') && `+box+` === ''`, nil, wait),
	)
	if err != nil {
		t.Fatalf("typed after a tap: %v (conversation %q)", err, c.ConversationID())
	}
	if got := c.ConversationID(); got != "conv1" {
		t.Errorf("after a tap and one /clear the conversation is %q, want conv1", got)
	}
	noTurn(t, c, "typed after a tap")
}
