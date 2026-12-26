package dashboard

import (
	"errors"
	"html"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/chromedp/chromedp"
)

func TestCronAdd_TheJobItself(t *testing.T) {
	f := &fakeCronCtl{}
	s := cronServer(f)
	page := get(t, s, "/cron").Body.String()
	what, ask, command, when := strings.Index(page, `<select name="kind">`), strings.Index(page, `<textarea name="prompt"`), strings.Index(page, `name="command"`), strings.Index(page, `<select name="preset">`)
	if what < 0 || what > ask || ask > command || command > when {
		t.Errorf("the add form's order: what it does at %d, instructions %d, command %d, when %d", what, ask, command, when)
	}
	for _, c := range []struct {
		name string
		form url.Values
		want string
	}{
		{"several lines of instructions", url.Values{"kind": {"prompt"}, "prompt": {" Read my email.\r\nThen:\r\n\r\n- list it "}, "command": {""}}, "Read my email.\nThen:\n\n- list it"},
		{"a command", url.Values{"kind": {"shell"}, "prompt": {""}, "command": {" df -h "}}, "df -h"},
		{"a command after instructions were typed", url.Values{"kind": {"shell"}, "prompt": {"rm it all"}, "command": {"df -h"}}, "df -h"},
		{"instructions after a command was typed", url.Values{"kind": {"prompt"}, "prompt": {"report"}, "command": {"df -h"}}, "report"},
		{"a script's one field", url.Values{"kind": {"shell"}, "prompt": {"df -h"}}, "df -h"},
		{"a command left empty never runs the instructions", url.Values{"kind": {"shell"}, "prompt": {"rm it all"}, "command": {" "}}, ""},
	} {
		f.set(func() { f.added = nil })
		body := sendForm(s.Handler(), http.MethodPost, "/cron/add", withField(c.form, "preset", "@every 1h", "spec", ""), inPlace).Body.String()
		if c.want == "" {
			if len(f.added) != 0 || !strings.Contains(body, cronAddNeeds) {
				t.Errorf("%s: added %+v:\n%s", c.name, f.added, body)
			}
			continue
		}
		if len(f.added) != 1 || f.added[0].Prompt != c.want || f.added[0].Kind != c.form.Get("kind") || f.added[0].Spec != "@every 1h" {
			t.Errorf("%s: added %+v, want the job %q", c.name, f.added, c.want)
		}
	}
}

func editable() *fakeCronPerms {
	return newCronPerms(
		CronJobView{ID: "j1", Name: "nightly", Spec: "0 7 * * 2", TZ: "Europe/Oslo", Prompt: "Read it.\nReport <b>it</b>.", Enabled: true},
		CronJobView{ID: "j2", Name: "sweep", Spec: "@every 1h", TZ: "UTC", Prompt: "df -h", Enabled: false, Kind: "shell"},
		CronJobView{ID: "j3", Spec: "@daily", Prompt: "cd work\nmake", Enabled: true, Kind: "shell"},
	)
}

func editForm(j CronJobView, kv ...string) url.Values {
	return withField(url.Values{"job": {j.ID}, "seen": {seenOf(j)}, "prompt": {strings.ReplaceAll(j.Prompt, "\n", "\r\n")}, "preset": {j.Spec}, "spec": {""}, "tz": {j.TZ}, "name": {j.Name}}, kv...)
}

func jobForm(body string) string {
	_, form, _ := strings.Cut(body, `<form method="POST" action="/cron/edit"`)
	form, _, _ = strings.Cut(form, `</form>`)
	return form
}

func TestCronEdit_PopupShowsTheJob(t *testing.T) {
	s := cronPermsServer(editable())
	open := func(id string) string {
		return jobForm(sendForm(s.Handler(), http.MethodGet, "/cron?job="+id, nil, datastar).Body.String())
	}
	const step = `<span class="c-open">Save</span>`
	for id, want := range map[string][]string{
		"j1": {`What to ask your agent`, `Report &lt;b&gt;it&lt;/b&gt;.</textarea>`, `<option value="0 7 * * 2" selected>0 7 * * 2</option>`, `<option value="Europe/Oslo" selected>Europe/Oslo</option>`, `value="nightly"`, `<button type="submit" class="btn on">Save</button>`},
		"j2": {`The command to run`, `<input type="text" name="prompt" class="cinput wide job-line" value="df -h"`, `<option value="@every 1h" selected>every hour</option>`, `<option value="UTC" selected>UTC</option>`, step, `<button type="submit" disabled hidden></button>`, cronSaveSaid},
		"j3": {`<textarea name="prompt" class="cinput wide job-text job-line" rows="4">cd work`, step},
	} {
		form := open(id)
		for _, w := range want {
			if !strings.Contains(form, w) {
				t.Errorf("%s's popup is missing %q:\n%s", id, w, form)
			}
		}
		if strings.Contains(form, `name="kind"`) || strings.Contains(form, `name="machine"`) || strings.Contains(form, "pick one") {
			t.Errorf("%s's popup offers its kind, its machine or no schedule:\n%s", id, form)
		}
	}
	if strings.Contains(open("j1"), step) {
		t.Error("a job that only reads saves behind a step")
	}
}

func TestCronEdit_SavesOnlyWhatChanged(t *testing.T) {
	str := func(s string) *string { return &s }
	j := editable().jobs
	for _, c := range []struct {
		name  string
		form  url.Values
		want  CronJobEdit
		toast string
	}{
		{"the text", editForm(j[0], "prompt", "Read it.\r\nThen stop."), CronJobEdit{Prompt: str("Read it.\nThen stop.")}, "Saved nightly."},
		{"the schedule", editForm(j[0], "preset", "@every 30m"), CronJobEdit{Spec: str("@every 30m")}, "Saved nightly."},
		{"a typed schedule", editForm(j[0], "spec", "5 4 * * *"), CronJobEdit{Spec: str("5 4 * * *")}, "Saved nightly."},
		{"a custom schedule", editForm(j[0], "preset", "custom", "repeat", "daily", "minute", "15", "slot", "0-6"), CronJobEdit{Spec: str("15 6 * * *")}, "Saved nightly."},
		{"the time zone", editForm(j[0], "tz", ""), CronJobEdit{TZ: str("")}, "Saved nightly."},
		{"the name", editForm(j[0], "name", " mail "), CronJobEdit{Name: str("mail")}, "Saved mail."},
		{"a command job's name takes no step on the server", editForm(j[1], "name", "disk"), CronJobEdit{Name: str("disk")}, "Saved disk."},
		{"a command", editForm(j[1], "prompt", "df -a", "confirm", "yes"), CronJobEdit{Prompt: str("df -a")}, "Saved sweep."},
		{"one field alone", url.Values{"job": {"j1"}, "seen": {seenOf(j[0])}, "name": {"mail"}}, CronJobEdit{Name: str("mail")}, "Saved mail."},
	} {
		f := editable()
		body := sendForm(cronPermsServer(f).Handler(), http.MethodPost, "/cron/edit", c.form, inPlace).Body.String()
		if len(f.edits) != 1 || !reflect.DeepEqual(f.edits[0], c.want) || !strings.Contains(body, `<span class="toast-text">`+c.toast+`</span>`) || !strings.Contains(body, `id="jobs-edit-head">Edit `) || !strings.Contains(body, `<div id="jobs-body">`) {
			t.Errorf("%s: saved %+v, want one change and the toast %q:\n%s", c.name, f.edits, c.toast, body)
		}
	}
	f := editable()
	body := sendForm(cronPermsServer(f).Handler(), http.MethodPost, "/cron/edit", editForm(j[2]), inPlace).Body.String()
	if len(f.edits) != 0 || !strings.Contains(body, "Nothing changed: j3 already says that.") {
		t.Errorf("a form sent back as it was drawn: saved %+v:\n%s", f.edits, body)
	}
}

func TestCronEdit_Refuses(t *testing.T) {
	j := editable().jobs
	for _, c := range []struct {
		name string
		form url.Values
		code int
		says string
		set  func(*fakeCronPerms)
		as   func(*http.Request)
	}{
		{name: "a command without its step", form: editForm(j[1], "prompt", "rm x"), code: http.StatusPreconditionRequired, says: notConfirmed},
		{name: "the text of a job that makes changes, without its step", form: editForm(j[0], "prompt", "x"), code: http.StatusPreconditionRequired, says: notConfirmed,
			set: func(f *fakeCronPerms) { f.jobs[0].Settings[0].Mode = "allow" }},
		{name: "nothing to do", form: editForm(j[0], "prompt", " \r\n "), says: cronAddNeeds},
		{name: "a custom schedule with no hour", form: editForm(j[0], "preset", "custom", "prompt", "x"), says: "Tick at least one hour in the week."},
		{name: "a schedule the control refuses", form: editForm(j[0], "spec", "every tuesday"), says: cronEditFailed, set: func(f *fakeCronPerms) { f.editErr = errors.New("cron: bad spec xyzzy") }},
		{name: "a job changed since it was opened", form: editForm(j[0], "name", "mail"), says: cronEditStale, set: func(f *fakeCronPerms) { f.jobs[0].Prompt = "new" }},
		{name: "a job that is gone", form: withField(editForm(j[0]), "job", "gone"), says: cronGone},
		{name: "a form that does not say what it showed", form: editForm(j[0], "name", "mail", "seen", ""), says: cronEditStale},
		{name: "a job whose machines changed since it was opened", form: editForm(j[0], "name", "mail"), says: cronEditStale, set: func(f *fakeCronPerms) { f.jobs[0].Fleet = &CronFleetView{Own: true, Targets: f.view.Choices[:1]} }},
		{name: "no job", form: url.Values{"prompt": {"x"}}, says: cronGone},
		{name: "a script with the API key", form: editForm(j[0], "name", "mail"), code: http.StatusForbidden, says: cronSignIn, as: datastar},
	} {
		f := editable()
		if c.set != nil {
			c.set(f)
		}
		as, code := inPlace, http.StatusOK
		if c.as != nil {
			as = c.as
		}
		if c.code != 0 {
			code = c.code
		}
		rec := sendForm(cronPermsServer(f).Handler(), http.MethodPost, "/cron/edit", c.form, as)
		body := html.UnescapeString(rec.Body.String())
		if rec.Code != code || !strings.Contains(body, c.says) || strings.Contains(body, "xyzzy") || len(f.edits) != 0 || strings.Contains(body, `id="jobs-edit"`) {
			t.Errorf("%s: %d, saved %+v, want %d and %q with the popup left alone:\n%s", c.name, rec.Code, f.edits, code, c.says, body)
		}
	}
}

const spaced = `document.querySelectorAll('.page, .page *').forEach(e => { e.style.letterSpacing = '%s' })`

func TestCronJobTextInChrome(t *testing.T) {
	f := editable()
	f.jobs[0].Settings[0].Mode = "deny"
	s := New(Config{Addr: "127.0.0.1:0", Auth: GenerateToken()}, nil, nil, nil, nil, nil)
	s.SetCron(f)
	c := newInlineChrome(t, s, "/cron", "cronjob")
	var bad []string
	var at []float64
	var ask, command, inside bool
	const seen = `document.querySelector('#jobs-add [name=%s]').checkVisibility()`
	see := func(name string, to *bool) chromedp.Action {
		return chromedp.Evaluate(strings.Replace(seen, "%s", name, 1), to)
	}
	fits := func(step string) {
		t.Helper()
		c.run(step, chromedp.Evaluate(strings.Replace(spaced, "%s", "0.06em", 1), nil), chromedp.Evaluate(fitsJS, &bad),
			chromedp.Evaluate(`[...document.querySelectorAll('.modal-card, #jobs-add')].every(e => e.scrollWidth <= e.clientWidth)`, &inside), chromedp.Evaluate(strings.Replace(spaced, "%s", "", 1), nil))
		if len(bad) != 0 || !inside {
			t.Errorf("%s, with wider text at 390px: %v, inside its card %v", step, bad, inside)
		}
	}
	var tall float64
	c.run("the add form opens on instructions", see("prompt", &ask), see("command", &command), c.shot("add-ask"),
		chromedp.Evaluate(`document.querySelector('#jobs-add textarea').clientHeight`, &tall))
	if !ask || command || tall < 90 {
		t.Errorf("Ask your agent: instructions shown %v (%.0fpx tall), command shown %v", ask, tall, command)
	}
	fits("the add form for instructions")
	c.run("a command", tapsOpen, markPlace(`#jobs-add`, `#jobs-add`, &at),
		chromedp.SendKeys(`#jobs-add textarea[name=prompt]`, "typed first", chromedp.ByQuery),
		chromedp.SetValue(`#jobs-add select[name=kind]`, "shell", chromedp.ByQuery),
		see("prompt", &ask), see("command", &command), c.shot("add-command"))
	if ask || !command {
		t.Errorf("Run a command: instructions shown %v, command shown %v", ask, command)
	}
	fits("the add form for a command")
	c.run("a command is added in place",
		chromedp.SendKeys(`#jobs-add input[name=command]`, "uptime", chromedp.ByQuery),
		chromedp.SetValue(`#jobs-add select[name=preset]`, "@every 1h", chromedp.ByQuery),
		chromedp.Click(`#jobs-add button[type=submit]`, chromedp.ByQuery),
		toastSays("ok", "Job scheduled."), stayed(t, "Schedule", `#jobs-add`, &at))
	f.set(func() {
		if len(f.added) != 1 || f.added[0].Prompt != "uptime" || f.added[0].Kind != "shell" {
			t.Errorf("added %+v, want the command", f.added)
		}
	})

	const seg = `#jobs-edit .seg[aria-label="Send messages"]`
	var typed, card string
	c.run("Edit shows the job", tapsOpen, markPlace(`#cron-j1`, `#cron-j1`, &at),
		chromedp.Click(`#cron-j1 a[href="/cron?job=j1"]`, chromedp.ByQuery),
		chromedp.WaitVisible(`#jobs-edit textarea[name=prompt]`, chromedp.ByQuery), c.shot("edit"))
	fits("the popup")
	c.run("a permission changed under it keeps what is typed",
		chromedp.SetValue(`#jobs-edit textarea[name=prompt]`, "Read it.\nThen stop.", chromedp.ByQuery),
		chromedp.SetValue(`#jobs-edit select[name=preset]`, "custom", chromedp.ByQuery),
		chromedp.WaitVisible(`#jobs-edit .when-card`, chromedp.ByQuery), c.shot("edit-custom"))
	fits("the popup with a custom schedule")
	c.run("a permission changed under it keeps what is typed",
		chromedp.Click(`#jobs-edit form.cronadd details.advanced > summary`, chromedp.ByQuery),
		chromedp.SendKeys(`#jobs-edit input[name=spec]`, "@every 30m", chromedp.ByQuery),
		chromedp.Click(seg+` button[value=deny]`, chromedp.ByQuery), toastSays("ok", "Send messages: Deny for nightly."), tapsOpen,
		chromedp.Evaluate(`(f => f.prompt.value + '|' + f.preset.value + '|' + f.spec.value)(document.querySelector('#jobs-edit form.cronadd').elements)`, &typed))
	if typed != "Read it.\nThen stop.|custom|@every 30m" {
		t.Errorf("after a permission changed the form holds %q", typed)
	}
	c.run("Save, in place",
		chromedp.Evaluate(`document.querySelector('#jobs-edit form.cronadd button.btn.on').scrollIntoView({block: 'center'})`, nil),
		doubleTap(`#jobs-edit form.cronadd button.btn.on`), toastSays("ok", "Saved nightly."), tapsOpen,
		chromedp.Evaluate(`(f => f.prompt.value + '|' + f.preset.value + '|' + f.spec.value)(document.querySelector('#jobs-edit form.cronadd').elements)`, &typed),
		chromedp.Text(`#cron-j1`, &card, chromedp.ByQuery), stayed(t, "Save", `#cron-j1`, &at),
		chromedp.Click(`#jobs-edit a.btn.on`, chromedp.ByQuery))
	if !strings.Contains(card, "Then stop.") || !strings.Contains(card, "@every 30m") || len(f.edits) != 1 || typed != "Read it.\nThen stop.|@every 30m|" {
		t.Errorf("after Save the card says %q, the form holds %q, saved %+v", card, typed, f.edits)
	}

	const step = `#jobs-edit form.cronadd details.confirm-step`
	var drawn float64
	c.run("a command's Save asks first, and Enter does not pass it",
		chromedp.Click(`#cron-j2 a[href="/cron?job=j2"]`, chromedp.ByQuery),
		chromedp.WaitVisible(`#jobs-edit input[name=prompt]`, chromedp.ByQuery),
		chromedp.SetValue(`#jobs-edit input[name=prompt]`, "df -a", chromedp.ByQuery),
		chromedp.SendKeys(`#jobs-edit input[name=prompt]`, "\r", chromedp.ByQuery),
		tapsOpen,
		chromedp.Click(step+` > summary`, chromedp.ByQuery), tapsOpen,
		chromedp.WaitVisible(step+`[open] .confirm-box button`, chromedp.ByQuery), c.shot("edit-step"),
		chromedp.Evaluate(`document.querySelector('#jobs-edit form.cronadd > button[hidden]').offsetHeight`, &drawn))
	if drawn != 0 {
		t.Errorf("the button that stops Enter is drawn %.0fpx tall", drawn)
	}
	fits("the popup with its step open")
	f.set(func() {
		if len(f.edits) != 1 {
			t.Errorf("Enter in the command's box saved it: %+v", f.edits)
		}
	})
	c.run("Yes, save", chromedp.Click(step+`[open] .confirm-box button`, chromedp.ByQuery), toastSays("ok", "Saved sweep."), tapsOpen,
		chromedp.Text(`#cron-j2 .prompt`, &card, chromedp.ByQuery))
	if card != "df -a" || len(f.edits) != 2 {
		t.Errorf("after Yes, save the card says %q, saved %+v", card, f.edits)
	}
}
