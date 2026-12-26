package dashboard

import (
	"html"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/chromedp/chromedp"
)

func jobPowers(fixed bool) []CronSetting {
	return []CronSetting{
		{Key: CronKeySandbox, Title: "Leave the sandbox", Mode: "deny", JobOnly: true, Fixed: fixed},
		{Key: CronKeyComputer, Title: "Use the computer", Mode: "deny", JobOnly: true, Fixed: fixed},
		{Key: CronKeyStarts, Title: "Starts", Mode: "deny", JobOnly: true, Fixed: fixed},
	}
}

func jobsWithPowers() *fakeCronPerms {
	run := CronSetting{Key: CronKeyRun, Title: "Run commands", Can: "run commands and programs on this computer", Mode: "allow"}
	return newCronPerms(
		CronJobView{ID: "j1", Name: "nightly", Spec: "@daily", Prompt: "report", Enabled: true,
			Settings: append(cronRows(false, "allow", "allow", "allow", "deny", "allow")[:5], jobPowers(false)...)},
		CronJobView{ID: "bare2", Name: "df", Spec: "@daily", Prompt: "df -h", Enabled: true, Kind: "shell", Machine: "build-box",
			Settings: append([]CronSetting{run}, jobPowers(true)...)},
	)
}

func popupRow(body, title string) string {
	_, row, _ := strings.Cut(body, `<div class="perm-text"><b>`+title+`</b></div>`)
	row, _, _ = strings.Cut(row, `<div class="perm-text">`)
	return row
}

func TestCronPowers_OneJobAtATime(t *testing.T) {
	f := jobsWithPowers()
	s := cronPermsServer(f)
	popup := func(query string) string {
		return sendForm(s.Handler(), http.MethodGet, "/cron?"+query, nil, datastar).Body.String()
	}
	const greyed = `<button type="button" class="btn sm on" disabled aria-pressed="true">Deny</button>`
	said := map[string]string{
		"Leave the sandbox": "When the sandbox stops a command of this job, the command runs again outside it without asking you, even while nobody is watching. Out there it can read and change whatever your account can, Tenant's own settings included.",
		"Use the computer":  "When it makes changes and computer use is on, this job can then see this computer's screen, and click and type in any program, without asking you, even while nobody is watching.",
	}
	for title, line := range said {
		if row := popupRow(popup("job=j1"), title); !strings.Contains(row, "<p>"+html.EscapeString(line)+"</p>") || !strings.Contains(row, greyed) || strings.Contains(row, "Default") {
			t.Errorf("%s on a job: want Allow behind its step, Deny pressed and no Default:\n%s", title, row)
		}
		if row := popupRow(popup("job=bare2"), title); !strings.Contains(row, greyed) || strings.Contains(row, "<form") {
			t.Errorf("%s on a job of a fleet machine: want it greyed:\n%s", title, row)
		}
	}
	const inside = `<button type="button" class="btn sm on" disabled aria-pressed="true">In the sandbox</button>`
	const starts = "Every command of this job then runs outside the sandbox, from the first one, without asking you, even while nobody is watching. Out there it can read and change whatever your account can, Tenant's own settings included."
	if row := popupRow(popup("job=j1"), "Starts"); !strings.Contains(row, inside) || !strings.Contains(row, `<span class="c-open">Outside the sandbox</span>`) || !strings.Contains(row, "<p>"+html.EscapeString(starts)+"</p>") {
		t.Errorf("Starts on a job: want two choices, the second behind its step:\n%s", row)
	}
	if row := popupRow(popup("job=bare2"), "Starts"); !strings.Contains(row, inside) || strings.Contains(row, "Outside") {
		t.Errorf("Starts on a job of a fleet machine: want it greyed:\n%s", row)
	}
	if strings.Contains(popup("defaults=1"), "<b>Starts</b>") {
		t.Error("the defaults offer where a job starts")
	}
	if row := popupRow(popup("defaults=1"), "Leave the sandbox"); !strings.Contains(row, greyed) || strings.Contains(strings.SplitN(row, "Fleet machines", 2)[0], "<form") {
		t.Errorf("Leave the sandbox in the defaults: want it fixed:\n%s", row)
	}
	post := func(form string) (int, string) {
		v, _ := url.ParseQuery(form)
		rec := sendForm(s.Handler(), http.MethodPost, "/cron/permission", f.asShown(v), inPlace)
		return rec.Code, rec.Body.String()
	}
	for _, key := range []string{CronKeyComputer, CronKeyStarts} {
		if code, _ := post("job=j1&mode=allow&category=" + key); code != http.StatusPreconditionRequired || f.said() != "" {
			t.Errorf("%s without its step: %d, calls %q", key, code, f.said())
		}
	}
	for _, c := range []struct{ form, says string }{
		{"job=j1&category=category.sandbox&mode=allow&confirm=yes", "Leave the sandbox: Allow for nightly."},
		{"job=j1&category=category.computer&mode=allow&confirm=yes", "Use the computer: Allow for nightly."},
		{"job=bare2&category=category.sandbox&mode=allow&confirm=yes", cronNotForJob},
		{"job=bare2&category=category.computer&mode=allow&confirm=yes", cronNotForJob},
		{"job=j1&category=starts&mode=allow&confirm=yes", "Starts: Outside the sandbox for nightly."},
		{"job=bare2&category=starts&mode=allow&confirm=yes", cronNotForJob},
		{"category=starts&mode=allow&confirm=yes", cronNoSetting},
		{"category=category.sandbox&mode=allow&confirm=yes", cronFixed},
	} {
		if _, body := post(c.form); !strings.Contains(body, html.EscapeString(c.says)) {
			t.Errorf("%s: want %q:\n%s", c.form, c.says, body)
		}
	}
	if want := `set "j1" category.sandbox=allow; set "j1" category.computer=allow; set "j1" starts=allow`; f.said() != want {
		t.Errorf("the control was called with %q, want %q", f.said(), want)
	}
	page := get(t, s, "/cron").Body.String()
	for _, pill := range []string{`<span class="risk">may leave the sandbox</span>`, `<span class="risk">may use the computer</span>`, `<span class="risk">starts outside the sandbox</span>`} {
		if !strings.Contains(cronCard(page, "j1"), pill) || strings.Contains(cronCard(page, "bare2"), pill) {
			t.Errorf("%s: want it on the job that has it and on no other", pill)
		}
	}
}

func TestCronPowersInChrome(t *testing.T) {
	f := jobsWithPowers()
	s := New(Config{Addr: "127.0.0.1:0", Auth: GenerateToken()}, nil, nil, nil, nil, nil)
	s.SetCron(f)
	c := newInlineChrome(t, s, "/cron", "cronpowers")
	var bad []string
	var card string
	c.run("the popup opens",
		tapsOpen,
		chromedp.Click(`#cron-j1 a[href="/cron?job=j1"]`, chromedp.ByQuery),
		chromedp.WaitVisible(`#jobs-edit .modal-card`, chromedp.ByQuery),
		chromedp.Evaluate(fitsJS, &bad),
		c.shot("popup"),
	)
	if len(bad) != 0 {
		t.Errorf("the popup at 390px: %v", bad)
	}
	for _, title := range []string{"Leave the sandbox", "Use the computer", "Starts"} {
		said := "Allow"
		if title == "Starts" {
			said = cronStartsOut
		}
		seg := `#jobs-edit .seg[aria-label="` + title + `"]`
		c.run(title+" asks first",
			chromedp.Evaluate(`document.querySelector('`+seg+`').scrollIntoView({block: 'center'})`, nil),
			chromedp.Click(seg+` details.confirm-step > summary`, chromedp.ByQuery),
			tapsOpen,
			chromedp.WaitVisible(seg+` details[open] .confirm-box button`, chromedp.ByQuery),
			chromedp.Evaluate(fitsJS, &bad),
			c.shot(strings.Fields(strings.ToLower(title))[0]),
			chromedp.Click(seg+` details[open] .confirm-box button`, chromedp.ByQuery),
			toastSays("ok", title+": "+said+" for nightly."),
			tapsOpen,
		)
		if len(bad) != 0 {
			t.Errorf("%s, its open step at 390px: %v", title, bad)
		}
	}
	c.run("the job's card says so and fits",
		chromedp.Click(`#jobs-edit a.btn.on`, chromedp.ByQuery),
		chromedp.Text(`#cron-j1 .ghead`, &card, chromedp.ByQuery),
		chromedp.Evaluate(fitsJS, &bad),
		c.shot("card"),
	)
	if !strings.Contains(card, "may leave the sandbox") || !strings.Contains(card, "may use the computer") || !strings.Contains(card, "starts outside the sandbox") || len(bad) != 0 {
		t.Errorf("the card says %q and at 390px: %v", card, bad)
	}
}
