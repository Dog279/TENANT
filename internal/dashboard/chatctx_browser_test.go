package dashboard

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"tenant/internal/agent"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
)

const chatShownJS = `const shown = e => e && e.getClientRects().length > 0;
const inside = e => (r => r.width > 0 && r.height > 0 && r.left >= 0 && r.top >= 0 && r.right <= innerWidth && r.bottom <= innerHeight)(e.getBoundingClientRect());
const level = () => document.documentElement.scrollWidth <= innerWidth && (p => p.scrollWidth <= p.clientWidth + 1)(document.querySelector('.page'));
const pop = document.getElementById('ctx-pop'), box = document.getElementById('chat-input'), menu = document.getElementById('chat-cmds');`

func chatJS(body string) string { return `(() => {` + chatShownJS + body + `})()` }

type chatChrome struct {
	t    *testing.T
	ctx  context.Context
	name string
}

func (c chatChrome) step(name string, actions ...chromedp.Action) {
	c.t.Helper()
	if err := run(c.ctx, actions...); err != nil {
		c.t.Fatalf("%s: %v", name, err)
	}
}

func (c chatChrome) becomes(name, js string) {
	c.t.Helper()
	c.step(name, chromedp.Poll(chatJS(js), nil, chromedp.WithPollingTimeout(5*time.Second)))
}

func (c chatChrome) shot(name string) {
	c.t.Helper()
	dir := os.Getenv("TENANT_UI_SCREENSHOT")
	if dir == "" {
		return
	}
	var png []byte
	c.step("screenshot", chromedp.CaptureScreenshot(&png))
	if err := os.WriteFile(filepath.Join(dir, c.name+"-"+name+".png"), png, 0o644); err != nil {
		c.t.Fatal(err)
	}
}

func TestChatContextPopupInChrome(t *testing.T) {
	for _, size := range [][2]int{{1280, 800}, {390, 800}} {
		t.Run(strconv.Itoa(size[0]), func(t *testing.T) {
			r := &gateRunner{}
			r.idle = true
			s := harnessServer(t, Config{Addr: "127.0.0.1:0", Auth: GenerateToken()}, populated, r)
			s.SetChat(ChatControl{Context: func() agent.ContextReport { return fullReport() }, Commands: newFakeHost().commands()})
			ctx, _ := chromeSignedIn(t, s, size[0], size[1], "/chat")
			popupInChrome(chatChrome{t, ctx, "chat-context-" + strconv.Itoa(size[0])}, r)
		})
	}
}

func popupInChrome(c chatChrome, r *gateRunner) {
	const (
		fresh = `#ctx-pop .ctx-idle .confirm-step:first-child`
		open  = `if (!pop.matches(':popover-open')) return false;`
	)
	c.becomes("the meter is in the composer's row", `const m = document.getElementById('ctx-meter'), f = document.querySelector('form.composer');
const a = m.getBoundingClientRect(), b = box.getBoundingClientRect(), send = f.querySelector('button[type=submit]').getBoundingClientRect();
return f.contains(m) && inside(m) && a.left >= b.right && a.right <= send.left && a.top < b.bottom && b.top < a.bottom && level() && !shown(pop);`)
	c.step("open the popup", tapsOpen,
		chromedp.Evaluate(`document.getElementById('chat-log').insertAdjacentHTML('beforeend', '<div class="msg">old</div>')`, nil),
		chromedp.Click(`#ctx-meter`, chromedp.ByQuery))
	c.becomes("the popup is open inside the screen", open+`return inside(pop) && level() && pop.scrollWidth <= pop.clientWidth + 1 && pop.textContent.includes('12,345 of 64,000 tokens');`)
	c.shot("open")
	c.step("press New conversation", chromedp.Click(fresh+` > summary`, chromedp.ByQuery))
	c.becomes("the confirm box is inside the screen", open+`const b = document.querySelector('`+fresh+`[open] .confirm-box'); return b && shown(b) && inside(b) && inside(b.querySelector('button')) && level();`)
	c.shot("confirm")
	c.step("confirm", tapsOpen, chromedp.Click(fresh+` .confirm-box button[type=submit]`, chromedp.ByQuery))
	c.becomes("the log is emptied, the step closes, the popup stays", open+`const log = document.getElementById('chat-log');
return !log.textContent.includes('old') && log.querySelector('#conv-conv1') && !pop.querySelector('details[open]');`)
	if got := r.ConversationID(); got != "conv1" {
		c.t.Errorf("after one press the conversation is %q, want conv1", got)
	}
	const buttons = `const named = n => [...pop.querySelectorAll('.ctx-actions button, .ctx-actions summary')].filter(e => shown(e) && (e.querySelector('.c-open') || e).textContent === n);
const all = ['Compact', 'New conversation'].map(named);`
	c.becomes("idle: both can be pressed", open+buttons+`return named('Clear').length === 0 && all.every(b => b.length === 1 && !b[0].disabled);`)
	r.active.Store(true)
	c.becomes("busy: neither can be pressed", open+buttons+`return named('Clear').length === 0 && all.every(b => b.length === 1 && b[0].matches('button:disabled'));`)
	c.shot("busy")
	r.active.Store(false)
	c.becomes("idle again", open+buttons+`return all.every(b => b.length === 1 && !b[0].disabled);`)
	c.step("Esc", chromedp.KeyEvent(kb.Escape))
	c.becomes("Esc closes the popup", `return !pop.matches(':popover-open') && !shown(pop);`)
}

func TestChatCommandMenuInChrome(t *testing.T) {
	r := &clearRunner{idle: true}
	r.turns = make(chan string, 4)
	s := harnessServer(t, Config{Addr: "127.0.0.1:0", Auth: GenerateToken()}, populated, r)
	ctx, _ := chromeSignedIn(t, s, 390, 800, "/chat")
	c := chatChrome{t, ctx, "chat-commands-390"}
	const (
		names   = `const names = [...menu.querySelectorAll('.cmd-opt')].filter(shown).map(e => e.value).join(' ');`
		emptied = `return box.value === '' && !shown(menu);`
	)
	typeIn := func(text string) chromedp.Action { return chromedp.SendKeys(`#chat-input`, text, chromedp.ByQuery) }
	empty := chromedp.Evaluate(chatJS(`box.value = ''; box.dispatchEvent(new Event('input', {bubbles: true}));`), nil)
	c.becomes("closed at first", `return menu && !shown(menu);`)
	c.step("type /", typeIn("/"))
	c.becomes("the whole list is above the box", names+`return names.split(' ').length === 12 && inside(menu) && menu.getBoundingClientRect().bottom <= box.getBoundingClientRect().top && inside(box) && level() && menu.scrollWidth <= menu.clientWidth + 1;`)
	c.shot("all")
	c.step("type cl", typeIn("cl"))
	c.becomes("only /clear is left", names+`return names === '/clear' && inside(menu);`)
	c.step("choose it", tapsOpen, chromedp.Click(`.cmd-opt[value="/clear"]`, chromedp.ByQuery))
	c.becomes("the box holds the command and the focus", `return box.value === '/clear ' && document.activeElement === box && !shown(menu);`)
	if got := r.ConversationID(); got != "" {
		t.Errorf("choosing a command ran it: the conversation is %q", got)
	}
	c.step("Enter", typeIn("\r"))
	c.becomes("Enter runs it", `return box.value === '' && document.querySelector('#chat-log #conv-conv1');`)
	c.step("type a capital", typeIn("/CL"))
	c.becomes("capitals match", names+`return names === '/clear';`)
	c.step("type a name that is none", typeIn("x"))
	c.becomes("no empty box is drawn", `return box.value === '/CLx' && !shown(menu);`)
	c.step("empty the box", empty)
	c.becomes("an empty box shows no list", emptied)
	c.step("type a word", typeIn("/"))
	c.becomes("the list is back", `return shown(menu);`)
	c.step("type hello", empty, typeIn("hello"))
	c.becomes("a word shows no list", `return box.value === 'hello' && !shown(menu);`)
	c.step("a long text", empty, typeIn("please read /clear and then tell me what it does"))
	c.becomes("a long text shows no list", `return box.value.endsWith('it does') && !shown(menu) && level();`)
	noTurn(t, r, "the command list")
}
