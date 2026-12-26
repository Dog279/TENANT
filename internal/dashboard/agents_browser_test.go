package dashboard

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
)

func TestAgentsRemoveInChrome(t *testing.T) {
	s := harnessServer(t, Config{Addr: "127.0.0.1:0", Auth: GenerateToken()}, populated, nil)
	fa := s.agents.(*fakeAgents)
	name := fa.rows[2].Name
	ctx, _ := chromeSignedIn(t, s, 390, 844, "/agents")
	row := `#agent-` + name
	var boxBad, editBad []string
	var before, flash, saved string
	var same bool
	edit := row + ` .actions > a.btn`
	err := run(ctx,
		chromedp.WaitVisible(row, chromedp.ByQuery),
		chromedp.Click(row+` details.confirm-step > summary`, chromedp.ByQuery),
		tapsOpen,
		chromedp.WaitVisible(row+` details[open] .confirm-box`, chromedp.ByQuery),
		chromedp.Text(row+` details[open] .confirm-box p`, &before, chromedp.ByQuery),
		chromedp.Evaluate(fitsJS, &boxBad),
		chromedp.Click(row+` details[open] .confirm-box button`, chromedp.ByQuery),
		chromedp.WaitVisible(`#toast.ok`, chromedp.ByQuery),
		chromedp.Text(`#toast .toast-text`, &flash, chromedp.ByQuery),
		chromedp.Evaluate(`window.samePage = true`, nil),
		tapsOpen,
		chromedp.Click(edit, chromedp.ByQuery),
		chromedp.WaitVisible(`#edit`, chromedp.ByQuery),
		chromedp.Click(`#edit details.advanced > summary`, chromedp.ByQuery),
		chromedp.WaitVisible(`#edit textarea[name=soul]`, chromedp.ByQuery),
		chromedp.Evaluate(fitsJS, &editBad),
		chromedp.Click(`#edit a[href="/agents"]`, chromedp.ByQuery),
		chromedp.WaitNotPresent(`#edit`, chromedp.ByQuery),
		chromedp.Click(edit, chromedp.ByQuery),
		chromedp.WaitVisible(`#edit input[name=model]`, chromedp.ByQuery),
		chromedp.SendKeys(`#edit input[name=model]`, "-v2", chromedp.ByQuery),
		chromedp.Click(`#edit button[form=agent-edit-form]`, chromedp.ByQuery),
		chromedp.WaitNotPresent(`#edit`, chromedp.ByQuery),
		chromedp.Text(`#toast .toast-text`, &saved, chromedp.ByQuery),
		chromedp.Evaluate(`window.samePage === true`, &same),
	)
	if err != nil {
		t.Fatalf("removing a helper: %v", err)
	}
	if !strings.HasPrefix(before, "Remove "+name+"?") {
		t.Errorf("the confirm step says %q", before)
	}
	if flash != "Removed "+name+"." {
		t.Errorf("flash %q; want the Remove of %s", flash, name)
	}
	if want := []string{"Remove|" + name, "SetModel|" + name + "|" + fa.rows[2].Provider + "|-v2" + fa.rows[2].Model}; !slices.Equal(fa.changes(), want) {
		t.Errorf("calls %q, want %q: one Remove, nothing from Cancel, and OK's one save", fa.changes(), want)
	}
	if !same || !strings.Contains(saved, "from its next task.") {
		t.Errorf("the popup: page kept %v, OK said %q", same, saved)
	}
	for _, b := range append(boxBad, editBad...) {
		t.Errorf("at 390px: %s", b)
	}
}

func TestAgentsLimitInChrome(t *testing.T) {
	s := harnessServer(t, Config{Addr: "127.0.0.1:0", Auth: GenerateToken()}, populated, nil)
	fa := s.agents.(*fakeAgents)
	ctx, _ := chromeSignedIn(t, s, 390, 844, "/agents")
	row := `#limit-max_wall_time`
	var bad []string
	var refused, saved, value, typed string
	var same, closed bool
	if err := run(ctx,
		chromedp.Evaluate(`window.samePage = true`, nil),
		chromedp.WaitVisible(row, chromedp.ByQuery),
		chromedp.SendKeys(`form[action="/agents/add"] input[name=name]`, "half", chromedp.ByQuery),
		chromedp.Evaluate(`document.querySelectorAll('#limits details').forEach(d => { d.open = true })`, nil),
		chromedp.Evaluate(fitsJS, &bad),
		chromedp.Evaluate(`document.querySelectorAll('#limits details').forEach(d => { d.open = false })`, nil),
		tapsOpen,
		chromedp.Click(row+` summary`, chromedp.ByQuery),
		chromedp.WaitVisible(row+` input[name=value]`, chromedp.ByQuery),
		chromedp.SendKeys(row+` input[name=value]`, "abc", chromedp.ByQuery),
		chromedp.Click(row+` button`, chromedp.ByQuery),
		chromedp.WaitVisible(`#toast.err`, chromedp.ByQuery),
		chromedp.Text(`#toast .toast-text`, &refused, chromedp.ByQuery),
		chromedp.Value(row+` input[name=value]`, &typed, chromedp.ByQuery),
		chromedp.Sleep(1100*time.Millisecond),
		chromedp.SetValue(row+` input[name=value]`, "30m", chromedp.ByQuery),
		tapsOpen,
		chromedp.Click(row+` button`, chromedp.ByQuery),
		chromedp.WaitVisible(`#toast.ok`, chromedp.ByQuery),
		chromedp.Text(`#toast .toast-text`, &saved, chromedp.ByQuery),
		chromedp.Text(row+` .tag`, &value, chromedp.ByQuery),
		chromedp.Evaluate(`!document.querySelector('`+row+` details').open`, &closed),
		chromedp.Evaluate(`window.samePage === true && document.querySelector('form[action="/agents/add"] input[name=name]').value === 'half'`, &same),
	); err != nil {
		t.Fatalf("editing a limit: %v", err)
	}
	if !strings.HasPrefix(refused, "Type a time like 30m") || typed != "abc" {
		t.Errorf("a bad value: %q, with %q left in the box", refused, typed)
	}
	if saved != "Time per run: 30m, from the next run." || value != "30m" || !closed || !same {
		t.Errorf("saved %q, row shows %q, closed %v, page and half-typed text kept %v", saved, value, closed, same)
	}
	if want := []string{"SetLimit|max_wall_time|30m"}; !slices.Equal(fa.changes(), want) {
		t.Errorf("calls %q, want %q", fa.changes(), want)
	}
	for _, b := range bad {
		t.Errorf("at 390px: %s", b)
	}
}
