package dashboard

import (
	"slices"
	"strings"
	"testing"

	"github.com/chromedp/chromedp"
)

// Removing a helper on a phone (390x844), signed in through the form: the
// first tap only opens the confirm step, which fits the screen; Yes removes
// the helper and says so in a toast. The edit popup fits too, opens from a
// tap on Edit without the page loading again, and Cancel closes it.
func TestAgentsRemoveInChrome(t *testing.T) {
	s := harnessServer(t, Config{Addr: "127.0.0.1:0", Auth: GenerateToken()}, populated, nil)
	fa := s.agents.(*fakeAgents)
	name := fa.rows[2].Name // the operator's own helper
	ctx, _ := chromeSignedIn(t, s, 390, 844, "/agents")
	row := `#agent-` + name
	var boxBad, editBad []string
	var before, flash, saved string
	var same bool
	edit := row + ` .actions > a.btn`
	err := run(ctx,
		chromedp.WaitVisible(row, chromedp.ByQuery),
		chromedp.Click(row+` details.confirm-step > summary`, chromedp.ByQuery),
		tapsOpen, // a step just opened
		chromedp.WaitVisible(row+` details[open] .confirm-box`, chromedp.ByQuery),
		chromedp.Text(row+` details[open] .confirm-box p`, &before, chromedp.ByQuery),
		chromedp.Evaluate(fitsJS, &boxBad),
		chromedp.Click(row+` details[open] .confirm-box button`, chromedp.ByQuery),
		chromedp.WaitVisible(`#toast.ok`, chromedp.ByQuery),
		chromedp.Text(`#toast .toast-text`, &flash, chromedp.ByQuery),
		// Edit opens the popup over the page, which is not loaded again.
		chromedp.Evaluate(`window.samePage = true`, nil),
		tapsOpen,
		chromedp.Click(edit, chromedp.ByQuery),
		chromedp.WaitVisible(`#edit`, chromedp.ByQuery),
		chromedp.Click(`#edit details.advanced > summary`, chromedp.ByQuery),
		chromedp.WaitVisible(`#edit textarea[name=soul]`, chromedp.ByQuery),
		chromedp.Evaluate(fitsJS, &editBad),
		// Cancel closes it and saves nothing.
		chromedp.Click(`#edit a[href="/agents"]`, chromedp.ByQuery),
		chromedp.WaitNotPresent(`#edit`, chromedp.ByQuery),
		// OK saves the one box that was typed in (the keys go in at its start),
		// and closes it.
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
