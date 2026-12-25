package dashboard

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
)

const (
	pickerLink  = `.chat-bar a[href="/chat?sessions=1"]`
	pickerShown = `document.querySelectorAll('#chat-sessions .modal .sess-row').length > 0`
	pickerGone  = `document.getElementById('chat-sessions').childElementCount === 0`
	tapsOpenJS  = `!(performance.now() < document.querySelector('.app').tapUntil)`
	otherRows   = `[...document.querySelectorAll('.sess-row:not([aria-current]) .sess-pick')]`
	barInReach  = `(b => b.length === 2 && b.every(e => (r => e.contains(document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2)))(e.getBoundingClientRect())))([...document.querySelectorAll('.chat-bar a, .chat-bar summary')])`
	rowsHeld    = otherRows + `.length > 0 && ` + otherRows + `.every(b => b.disabled)`
	rowsFree    = otherRows + `.length > 0 && ` + otherRows + `.every(b => !b.disabled)`
)

type namedChats struct{ *pastChat }

func (n namedChats) Sessions() ([]ChatSession, error) {
	open := "alpha"
	if ids := n.loaded(); len(ids) > 0 {
		open = ids[len(ids)-1]
	}
	rows := slices.Clone(n.rows)
	for i := range rows {
		rows[i].Current = rows[i].ID == open
	}
	return rows, nil
}

func untilJS(js string) chromedp.Action {
	return chromedp.Poll(js, nil, chromedp.WithPollingInterval(50*time.Millisecond), chromedp.WithPollingTimeout(10*time.Second))
}

func pickRow(id string) string { return `.sess-open:has(input[value="` + id + `"]) .sess-pick` }

func markedRow(id string) string {
	return `(m => m.length === 1 && m[0].querySelector('input[name=session]').value === '` + id + `')(document.querySelectorAll('.sess-row[aria-current]'))`
}

func logHolds(id, not string) string {
	return `(t => t.includes('answer of ` + id + `') && !t.includes('answer of ` + not + `'))(document.getElementById('chat-log').textContent)`
}

func press(sel string) chromedp.Action {
	return chromedp.Tasks{untilJS(tapsOpenJS), chromedp.Click(sel, chromedp.ByQuery)}
}

func pressByScript(sel string) chromedp.Action {
	return chromedp.Tasks{untilJS(tapsOpenJS), chromedp.Evaluate(`document.querySelector('`+sel+`').click()`, nil)}
}

func secondPage(t *testing.T, ctx context.Context, url string) context.Context {
	t.Helper()
	id, err := target.CreateTarget("about:blank").WithNewWindow(true).Do(cdp.WithExecutor(ctx, chromedp.FromContext(ctx).Browser))
	if err != nil {
		t.Fatalf("opening a second window: %v", err)
	}
	two, cancel := chromedp.NewContext(ctx, chromedp.WithTargetID(id))
	t.Cleanup(cancel)
	if err := run(two, chromedp.Navigate(url), untilJS(datastarUpJS)); err != nil {
		t.Fatalf("the second page: %v", err)
	}
	return two
}

func TestChatSwitchShowsOnBothPagesInChrome(t *testing.T) {
	p := &pastChat{rows: []ChatSession{
		{ID: "alpha", Title: "Alpha", Used: pastUsed, Messages: 2},
		{ID: "beta", Title: "Beta", Used: pastUsed.Add(-time.Hour), Messages: 2},
	}}
	p.show("start", talk("question of alpha", "answer of alpha")...)
	s := harnessServer(t, Config{Addr: "127.0.0.1:0", Auth: GenerateToken()}, populated, p)
	s.SetTranscript(p.transcript)
	s.SetChatSessions(namedChats{p})
	one, srv := chromeSignedIn(t, s, 1280, 700, "/chat")
	two := secondPage(t, one, srv.URL+"/chat")
	step := func(what string, page context.Context, actions ...chromedp.Action) {
		t.Helper()
		if err := run(page, actions...); err != nil {
			t.Fatalf("%s: %v (loaded %q)", what, err, p.loaded())
		}
	}
	var reach bool
	const keep, kept = `window.pageMark = 'kept'`, `window.pageMark === 'kept'`

	step("page one at first", one, untilJS(logHolds("alpha", "beta")), chromedp.Evaluate(keep, nil))
	step("page two at first", two, untilJS(logHolds("alpha", "beta")), chromedp.Evaluate(keep, nil))

	step("page one opens beta", one,
		press(pickerLink), untilJS(pickerShown+` && `+markedRow("alpha")),
		press(pickRow("beta")), untilJS(pickerGone), toastSays("ok", chatSessionOpened), chromedp.Evaluate(barInReach, &reach), untilJS(logHolds("beta", "alpha")))
	if !reach {
		t.Error("the toast lies over a button of Chat's bar")
	}
	step("page two follows to beta", two, untilJS(logHolds("beta", "alpha")))

	step("page two opens alpha", two,
		pressByScript(pickerLink), untilJS(pickerShown+` && `+markedRow("beta")),
		pressByScript(pickRow("alpha")), untilJS(pickerGone+` && `+logHolds("alpha", "beta")))
	step("page one follows to alpha", one, untilJS(logHolds("alpha", "beta")))

	step("page one's list", one, press(pickerLink), untilJS(rowsFree))
	step("page two's list", two, pressByScript(pickerLink), untilJS(rowsFree))
	p.running.Store(true)
	step("page one while a task runs", one, untilJS(rowsHeld))
	step("page two while a task runs", two, untilJS(rowsHeld))
	p.running.Store(false)
	step("page one after the task", one, untilJS(rowsFree))
	step("page two after the task", two, untilJS(rowsFree))

	step("page two opens beta", two, pressByScript(pickRow("beta")), untilJS(pickerGone+` && `+logHolds("beta", "alpha")))
	step("page one behind its open list", one, untilJS(pickerShown+` && `+logHolds("beta", "alpha")))

	step("page one never reloaded", one, untilJS(kept))
	step("page two never reloaded", two, untilJS(kept))
	if got := p.loaded(); !slices.Equal(got, []string{"beta", "alpha", "beta"}) || p.unmarked != 0 {
		t.Errorf("loaded %q, %d without the operator's mark; want beta, alpha, beta, all with it", got, p.unmarked)
	}
}

func TestChatSessionsPickerInChrome(t *testing.T) {
	p := &pastChat{rows: pastRows(chatSessionsShown + 1), entered: make(chan struct{}), release: make(chan struct{})}
	p.show("start", talk("question of sess_01", "answer of sess_01")...)
	s := harnessServer(t, Config{Addr: "127.0.0.1:0", Auth: GenerateToken()}, populated, p)
	s.SetTranscript(p.transcript)
	s.SetChatSessions(p)
	ctx, _ := chromeSignedIn(t, s, 390, 844, "/chat")
	step := func(what string, actions ...chromedp.Action) {
		t.Helper()
		if err := run(ctx, actions...); err != nil {
			t.Fatalf("%s: %v (loaded %q, renamed %q)", what, err, p.loaded(), p.renamed)
		}
	}
	fits := func(what string) {
		t.Helper()
		var bad []string
		step(what, chromedp.Evaluate(fitsJS, &bad))
		for _, b := range bad {
			t.Errorf("%s at 390px: %s", what, b)
		}
	}
	const focusInside = `document.querySelector('#chat-sessions .modal').contains(document.activeElement)`

	step("the button", chromedp.WaitVisible(pickerLink, chromedp.ByQuery))
	fits("the button")
	var low []string
	var rows int
	step("the list", press(pickerLink), untilJS(pickerShown+` && `+focusInside),
		chromedp.Evaluate(`document.querySelectorAll('.sess-pick').length`, &rows),
		chromedp.Evaluate(`[...document.querySelectorAll('.sess-pick')].map(b => Math.round(b.getBoundingClientRect().height)).filter(h => h < 44).map(String)`, &low))
	fits("the list")
	if rows != chatSessionsShown || len(low) > 0 {
		t.Errorf("%d rows, want %d; rows under 44px tall: %q", rows, chatSessionsShown, low)
	}

	step("Escape", chromedp.KeyEvent(kb.Escape), untilJS(pickerGone))
	step("Close", press(pickerLink), untilJS(pickerShown), press(`.sess-head a`), untilJS(pickerGone))

	const renamed = `.sess-row:has(input[value="sess_02"]) `
	step("the rename box", press(pickerLink), untilJS(pickerShown),
		press(renamed+`summary`), chromedp.WaitVisible(renamed+`.cinput`, chromedp.ByQuery))
	fits("the rename box")
	step("Save", chromedp.SetValue(renamed+`.cinput`, "Trip plans", chromedp.ByQuery), press(renamed+`.sess-rename button`),
		toastSays("ok", chatRenamed), untilJS(`document.querySelector('`+renamed+`.nm').textContent === 'Trip plans'`))
	if !slices.Equal(p.renamed, []string{"sess_02|Trip plans"}) {
		t.Errorf("renamed %q", p.renamed)
	}

	step("a double tap", untilJS(tapsOpenJS), doubleTap(pickRow("sess_02")))
	arrived(t, p.entered, "the load")
	step("while it opens", untilJS(`document.querySelector('.sess-head .loading').getClientRects().length > 0 && `+rowsHeld))
	fits("the list while one opens")
	select {
	case p.release <- struct{}{}:
	case <-time.After(5 * time.Second):
		t.Fatal("the load did not wait")
	}
	var posts int
	step("the opened conversation", untilJS(pickerGone+` && `+logHolds("sess_02", "sess_01")), toastSays("ok", chatSessionOpened),
		chromedp.Evaluate(`performance.getEntriesByType('resource').filter(e => e.name.endsWith('/chat/sessions/open')).length`, &posts))
	if got := p.loaded(); !slices.Equal(got, []string{"sess_02"}) || posts != 1 {
		t.Errorf("a double tap loaded %q with %d requests, want sess_02 once", got, posts)
	}

	const stillThere = `document.getElementById('chat-log').textContent.includes('answer of sess_02')`
	step("opening another", press(pickerLink), untilJS(pickerShown), press(pickRow("sess_03")))
	arrived(t, p.entered, "the second load")
	step("the popup's Stop", chromedp.Click(`.sess-head .chat-stop`, chromedp.ByQuery), toastSays("err", chatSessionStopped), untilJS(pickerShown+` && `+stillThere))
	idleSoon(t, s)
	step("opening a third", press(pickRow("sess_00")))
	arrived(t, p.entered, "the third load")
	step("the message box's Stop", chromedp.KeyEvent(kb.Escape), untilJS(pickerGone), chromedp.Click(`.composer .chat-stop`, chromedp.ByQuery))
	idleSoon(t, s)
	step("after both", untilJS(stillThere))
}
