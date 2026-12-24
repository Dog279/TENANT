package dashboard

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	"tenant/internal/model"

	"github.com/chromedp/chromedp"
)

func TestChatMidTaskMessageInChrome(t *testing.T) {
	running, release := make(chan struct{}), make(chan struct{})
	r := realTaskServer(t, func(ctx context.Context, _ model.ToolCall) (string, bool, error) {
		close(running)
		select {
		case <-release:
		case <-ctx.Done():
		}
		return "ok", false, nil
	})
	r.s.cfg.Addr = "127.0.0.1:0"
	var calls atomic.Int32
	r.fake.GenerateFn = func(context.Context, model.GenerateRequest) (*model.GenerateResponse, error) {
		if calls.Add(1) > 1 {
			return &model.GenerateResponse{Text: "both done", FinishReason: "stop"}, nil
		}
		return &model.GenerateResponse{ToolCalls: []model.ToolCall{{ID: "c1", Name: "slow", Arguments: json.RawMessage(`{}`)}}, FinishReason: "tool_calls"}, nil
	}
	ctx, _ := chromeSignedIn(t, r.s, 390, 800, "/chat")
	const (
		log     = `document.getElementById('chat-log')`
		box     = `document.getElementById('chat-input')`
		waiting = `document.querySelector('#chat-wait .msg.user')`
		fits    = `(() => {
  const w = ` + waiting + `.getBoundingClientRect(), b = ` + box + `.getBoundingClientRect(), p = document.querySelector('.page');
  return w.height > 0 && w.top >= 0 && w.left >= 0 && w.right <= innerWidth && w.bottom <= b.top && b.bottom <= innerHeight && p.scrollWidth <= p.clientWidth + 1;
})()`
		folded = `(() => {
  const m = [...document.querySelectorAll('#chat-log .msg')], at = m.findIndex(e => e.querySelector('.via')?.textContent === 'added mid-task');
  return at > 0 && m[at].querySelector('.bubble').textContent === 'also say hello' && m.slice(at + 1).some(e => e.classList.contains('a') && e.textContent.includes('both done'));
})()`
	)
	wait := chromedp.WithPollingTimeout(10 * time.Second)
	var fit bool
	var where string
	step := func(name string, fn func()) chromedp.Action {
		return chromedp.ActionFunc(func(context.Context) error { where = name; fn(); return nil })
	}
	err := run(ctx,
		step("the first message", func() {}),
		chromedp.WaitReady(`#chat-input`, chromedp.ByQuery),
		chromedp.SendKeys(`#chat-input`, "do the big task\r", chromedp.ByQuery),
		chromedp.Poll(log+`.textContent.includes('do the big task') && `+box+`.value === ''`, nil, wait),
		step("a message while the tool runs", func() { arrived(t, running, "the tool") }),
		chromedp.SendKeys(`#chat-input`, "also say hello\r", chromedp.ByQuery),
		chromedp.Poll(box+`.value === '' && `+waiting+`?.querySelector('.bubble').textContent === 'also say hello' && `+waiting+`.querySelector('.via').textContent === 'waiting'`, nil, wait),
		chromedp.Evaluate(fits, &fit),
		step("the tool ends", func() { close(release) }),
		chromedp.Poll(`!`+waiting+` && `+folded, nil, wait),
	)
	if err != nil {
		t.Fatalf("%s: %v", where, err)
	}
	if !fit {
		t.Error("the waiting message is not inside the screen above the box, or the page scrolls sideways")
	}
	r.untilEnd(t)
}
