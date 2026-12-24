package dashboard

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/chromedp/chromedp"
)

func TestCronPermsInChrome(t *testing.T) {
	var jobs []CronJobView
	for i := 1; i <= 6; i++ {
		jobs = append(jobs, CronJobView{ID: fmt.Sprintf("j%d", i), Name: fmt.Sprintf("job %d", i), Spec: "0 9 * * 1-5",
			Prompt: "Read the day's messages and post a short summary to Discord.", Enabled: true, NextRun: "2026-09-29 09:00"})
	}
	f := newCronPerms(jobs...)
	s := New(Config{Addr: "127.0.0.1:0", Auth: GenerateToken()}, nil, nil, nil, nil, nil)
	s.SetCron(f)
	c := newInlineChrome(t, s, "/cron", "cronperms")

	const seg = `#jobs-edit .seg[aria-label="Send messages"]`
	var head, pressed, card string
	var bad []string
	var at []float64
	c.run("Permissions opens the popup over the page",
		tapsOpen,
		markPlace(`#cron-j5`, `#cron-j5`, &at),
		chromedp.Click(`#cron-j5 a[href="/cron?job=j5"]`, chromedp.ByQuery),
		chromedp.WaitVisible(`#jobs-edit .modal-card`, chromedp.ByQuery),
		chromedp.Text(`#jobs-edit-head`, &head, chromedp.ByQuery),
		chromedp.Evaluate(fitsJS, &bad),
		c.shot("popup"),
		stayed(t, "Permissions", `#cron-j5`, &at),
	)
	if !strings.EqualFold(head, "Permissions for job 5") || len(bad) != 0 {
		t.Errorf("the popup is headed %q and at 390px: %v", head, bad)
	}

	var scrolled, after float64
	c.run("a double tap on Deny saves once, in place",
		chromedp.Evaluate(`(c => (c.scrollTop = c.scrollHeight, c.scrollTop))(document.querySelector('#jobs-edit .modal-card'))`, &scrolled),
		doubleTap(seg+` button[value=deny]`),
		toastSays("ok", "Send messages: Deny for job 5."),
		tapsOpen,
		chromedp.Text(seg+` button[aria-pressed=true]`, &pressed, chromedp.ByQuery),
		chromedp.Evaluate(`document.querySelector('#jobs-edit .modal-card').scrollTop`, &after),
		chromedp.Text(`#cron-j5 .ghead`, &card, chromedp.ByQuery),
		c.shot("deny"),
	)
	if pressed != "Deny" || !strings.Contains(card, "own settings") || f.said() != `set "j5" category.send=deny` || (scrolled > 0 && after == 0) {
		t.Errorf("Deny: pressed %q, the card says %q, calls %q, the popup scrolled %.0fpx then %.0fpx", pressed, card, f.said(), scrolled, after)
	}

	const changes = `#jobs-edit .seg[aria-label="Make changes"]`
	c.run("Allow asks first",
		chromedp.Evaluate(`document.querySelector('#jobs-edit .modal-card').scrollTop = 0`, nil),
		chromedp.Click(changes+` details.confirm-step > summary`, chromedp.ByQuery),
		tapsOpen,
		chromedp.WaitVisible(changes+` details[open] .confirm-box button`, chromedp.ByQuery),
		chromedp.Evaluate(fitsJS, &bad),
		c.shot("allow-step"),
		chromedp.Click(changes+` details[open] .confirm-box button`, chromedp.ByQuery),
		toastSays("ok", "Make changes: Allow for job 5."),
		tapsOpen,
		chromedp.Text(`#cron-j5 .ghead`, &card, chromedp.ByQuery),
	)
	if !strings.Contains(card, "own settings") || len(bad) != 0 {
		t.Errorf("Allow: the card says %q; the open step at 390px: %v", card, bad)
	}

	var reach string
	var picked int
	var cancel bool
	c.run("a machine is added behind a step",
		chromedp.Evaluate(`document.querySelector('#jobs-edit select[name=target] option[value=m00000000000000a1]').selected = true`, nil),
		chromedp.Evaluate(`document.querySelector('#jobs-edit form[action="/cron/fleet"] details.confirm-step > summary').scrollIntoView({block: 'center'})`, nil),
		chromedp.Click(`#jobs-edit form.cronactions[action="/cron/fleet"] details.confirm-step > summary`, chromedp.ByQuery),
		tapsOpen,
		chromedp.WaitVisible(`#jobs-edit form.cronactions details[open] .confirm-box button`, chromedp.ByQuery),
		chromedp.Evaluate(fitsJS, &bad),
		c.shot("add-step"),
		chromedp.Evaluate(`(() => {
			const card = document.querySelector('#jobs-edit .modal-card'), step = card.querySelector('details[open]'), was = card.scrollTop;
			card.scrollTop = card.scrollHeight;
			const clear = step.querySelector('summary').getBoundingClientRect().bottom <= step.querySelector('.confirm-box').getBoundingClientRect().top;
			card.scrollTop = was;
			return clear;
		})()`, &cancel),
		chromedp.Click(`#jobs-edit form.cronactions details[open] .confirm-box button`, chromedp.ByQuery),
		toastSays("ok", "Added to job 5's list: mac-studio."),
		tapsOpen,
		chromedp.Text(`#cron-j5 > .dim:nth-of-type(3)`, &reach, chromedp.ByQuery),
		chromedp.Evaluate(`document.querySelectorAll('#jobs-edit select[name=target] option:checked').length`, &picked),
		c.shot("machine"),
	)
	if !cancel {
		t.Error("the open step covers its own Cancel, and the popup can't be scrolled to bring it out")
	}
	if !strings.Contains(reach, "reaches mac-studio") || picked != 0 || len(bad) != 0 {
		t.Errorf("after a machine is added the job's card says %q, and %d of the machines left are still picked; the open step at 390px: %v", reach, picked, bad)
	}

	var open, disabled bool
	c.run("Use the defaults puts the job back, and Done closes the popup",
		chromedp.Evaluate(`document.querySelector('#jobs-edit .modal-card > div.cronactions details.confirm-step > summary').scrollIntoView({block: 'center'})`, nil),
		chromedp.Click(`#jobs-edit .modal-card > div.cronactions details.confirm-step > summary`, chromedp.ByQuery),
		tapsOpen,
		chromedp.WaitVisible(`#jobs-edit .modal-card > div.cronactions details[open] .confirm-box button`, chromedp.ByQuery),
		chromedp.Click(`#jobs-edit .modal-card > div.cronactions details[open] .confirm-box button`, chromedp.ByQuery),
		toastSays("ok", "job 5 is back on the defaults."),
		tapsOpen,
		chromedp.Evaluate(`document.querySelector('#jobs-edit .modal-card > div.cronactions > button').disabled`, &disabled),
		chromedp.Text(`#cron-j5 .ghead`, &card, chromedp.ByQuery),
		c.shot("defaults"),
		chromedp.Click(`#jobs-edit a.btn.on`, chromedp.ByQuery),
		chromedp.Evaluate(`document.querySelector('#jobs-edit .modal') !== null`, &open),
		stayed(t, "Done", `#cron-j5`, &at),
	)
	if !disabled || strings.Contains(card, "own settings") || open {
		t.Errorf("Use the defaults: its button greyed %v, the card says %q, the popup still open %v", disabled, card, open)
	}

	c.run("the defaults' popup",
		tapsOpen,
		chromedp.Evaluate(`document.querySelector('#jobs-defaults a.btn').scrollIntoView({block: 'center'})`, nil),
		chromedp.Click(`#jobs-defaults a.btn`, chromedp.ByQuery),
		chromedp.WaitVisible(`#jobs-edit .modal-card`, chromedp.ByQuery),
		chromedp.Text(`#jobs-edit-head`, &head, chromedp.ByQuery),
		chromedp.Evaluate(fitsJS, &bad),
		c.shot("defaults-popup"),
	)
	var rows int
	c.run("a double tap on Take out takes one machine out, and Escape closes the popup",
		chromedp.Evaluate(`document.querySelectorAll('#jobs-edit select[name=target] option').forEach(o => { o.selected = o.value !== 'group:web-servers' })`, nil),
		chromedp.Evaluate(`document.querySelector('#jobs-edit form.cronactions details.confirm-step > summary').scrollIntoView({block: 'center'})`, nil),
		chromedp.Click(`#jobs-edit form.cronactions details.confirm-step > summary`, chromedp.ByQuery),
		tapsOpen,
		chromedp.WaitVisible(`#jobs-edit form.cronactions details[open] .confirm-box button`, chromedp.ByQuery),
		chromedp.Click(`#jobs-edit form.cronactions details[open] .confirm-box button`, chromedp.ByQuery),
		toastSays("ok", "Added to the default list: mac-studio, build-box."),
		tapsOpen,
		chromedp.Evaluate(`document.querySelector('#jobs-edit .ghead form button').scrollIntoView({block: 'center'})`, nil),
		doubleTap(`#jobs-edit .ghead form button`),
		toastSays("ok", "Taken out of the default list: mac-studio."),
		tapsOpen,
		chromedp.Evaluate(`document.querySelectorAll('#jobs-edit .ghead').length`, &rows),
		c.shot("take-out"),
		chromedp.KeyEvent("\x1b"),
		chromedp.Evaluate(`document.querySelector('#jobs-edit .modal') !== null`, &open),
	)
	if !strings.EqualFold(head, "Defaults for jobs") || open || len(bad) != 0 || rows != 1 {
		t.Errorf("the defaults' popup is headed %q, open after Escape %v, at 390px: %v, machines left in its list %d (want 1)", head, open, bad, rows)
	}
	var back, kept bool
	var was, listed, picks, first string
	const targets = `[...document.querySelectorAll('.cronperms select[name=target] option:checked')].map(o => o.value).join()`
	c.run("a new job's own settings fit, and are not offered for a command",
		chromedp.Click(`.cronadd .cronperms > summary`, chromedp.ByQuery),
		chromedp.WaitVisible(`.cronperms select[name=target]`, chromedp.ByQuery),
		chromedp.Evaluate(fitsJS, &bad),
		chromedp.Text(`.cronperms > label .dim`, &was, chromedp.ByQuery),
		c.shot("add-permissions"),
		chromedp.SetValue(`.cronadd select[name=kind]`, "shell", chromedp.ByQuery),
		chromedp.WaitNotVisible(`.cronperms`, chromedp.ByQuery),
		chromedp.SetValue(`.cronadd select[name=kind]`, "prompt", chromedp.ByQuery),
		chromedp.SetValue(`.cronadd select[name=machine]`, "m00000000000000a1", chromedp.ByQuery),
		chromedp.WaitNotVisible(`.cronperms`, chromedp.ByQuery),
		chromedp.SetValue(`.cronadd select[name=machine]`, "", chromedp.ByQuery),
		chromedp.Evaluate(`document.querySelector('.cronperms').checkVisibility()`, &back),
		chromedp.SetValue(`.cronperms select[name=set]`, "execute=allow", chromedp.ByQuery),
		chromedp.Evaluate(`document.querySelector('.cronperms option[value=m00000000000000b2]').selected = true`, nil),
		chromedp.ActionFunc(func(context.Context) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.view.Choices = append([]CronTarget{{ID: "m00000000000000d4", Name: "alpha-box"}}, f.view.Choices...)
			return nil
		}),
		chromedp.Click(`#jobs-defaults a.btn`, chromedp.ByQuery),
		chromedp.WaitVisible(`#jobs-edit .ghead form button`, chromedp.ByQuery),
		chromedp.Click(`#jobs-edit .ghead form button`, chromedp.ByQuery),
		toastSays("ok", "Taken out of the default list: build-box."),
		chromedp.Text(`.cronperms > label .dim`, &listed, chromedp.ByQuery),
		chromedp.Evaluate(`document.querySelector('.cronperms').open && document.querySelector('.cronperms select[name=set]').value === 'execute=allow'`, &kept),
		chromedp.Evaluate(targets, &picks),
		chromedp.Evaluate(`document.querySelector('.cronperms select[name=target]').options[1].text`, &first),
	)
	if first != "alpha-box" || picks != "m00000000000000b2" {
		t.Errorf("after %q came to the head of the list the picked machine is %q, want build-box still", first, picks)
	}
	if !back || len(bad) != 0 {
		t.Errorf("the add form's settings come back for a prompt %v, and open at 390px: %v", back, bad)
	}
	if was != "Default: build-box" || listed != "Default: no fleet machine" || !kept {
		t.Errorf("after a change to the default list the add form went from %q to %q, and is still open with its pick %v", was, listed, kept)
	}
	addJob := func(id string) chromedp.Action {
		return chromedp.Tasks{
			tapsOpen,
			chromedp.SetValue(`.cronadd select[name=preset]`, "@every 1h", chromedp.ByQuery),
			chromedp.SendKeys(`.cronadd input[name=prompt]`, "Report.", chromedp.ByQuery),
			chromedp.Click(`.cronadd button[type=submit]`, chromedp.ByQuery),
			chromedp.WaitVisible(`#cron-`+id, chromedp.ByQuery),
			toastSays("ok", "Job scheduled."),
		}
	}
	var stale string
	c.run("the form is empty again after a job is added, its permissions too",
		tapsOpen,
		chromedp.Click(`#jobs-edit a.btn.on`, chromedp.ByQuery),
		addJob("new1"),
		chromedp.Evaluate(`document.querySelector('.cronperms').open`, &open),
		chromedp.Evaluate(`[...document.querySelectorAll('.cronperms select[name=set]')].map(s => s.value).join('')`, &stale),
		chromedp.Evaluate(targets, &picks),
		addJob("new2"),
	)
	if open || stale != "" || picks != "" {
		t.Errorf("after a job is added its permissions are open %v, with %q and the machines %q still picked", open, stale, picks)
	}
	f.mu.Lock()
	added := f.added
	f.mu.Unlock()
	if len(added) != 2 || added[0].Set[CronKeyChanges] != "allow" || fmt.Sprint(added[0].Fleet) != "[m00000000000000b2]" || len(added[1].Set) != 0 || added[1].OwnFleet {
		t.Errorf("the jobs added are %+v, want the first with its own settings and the second on the defaults", added)
	}
	want := `set "j5" category.send=deny; set "j5" execute=allow; fleet "j5" m00000000000000a1; default "j5" ; fleet "" m00000000000000a1,m00000000000000b2; fleet "" m00000000000000b2; fleet "" `
	if f.said() != want {
		t.Errorf("the control was called with\n%s\nwant\n%s", f.said(), want)
	}
}
