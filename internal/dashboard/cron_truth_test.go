package dashboard

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestCron_PageExplainsNothing(t *testing.T) {
	fc := &fakeCronCtl{jobs: []CronJobView{{ID: "j1", Name: "tidy", Spec: "@daily", Enabled: true}}}
	body := get(t, cronServer(fc), "/cron").Body.String()
	for _, gone := range []string{"While this is off", "can only look things up", "Tick the", "What you type here"} {
		if strings.Contains(body, gone) {
			t.Errorf("the page still explains itself: %q", gone)
		}
	}
	for _, kept := range []string{`<strong>Scheduled jobs may make changes:</strong> <span class="dim">off</span>`, `<legend>Custom schedule</legend>`, `aria-label="A typed schedule"`} {
		if !strings.Contains(body, kept) {
			t.Errorf("the page lost %q", kept)
		}
	}
}

func TestCron_SwitchOffIsShownOnTheJobsItStops(t *testing.T) {
	fc := &fakeCronCtl{execOn: true, jobs: []CronJobView{
		{ID: "j1", Name: "tidy", Spec: "@daily", Enabled: true, Exec: true},
		{ID: "j2", Name: "sweep", Spec: "@daily", Enabled: true, Kind: "shell"},
		{ID: "j3", Name: "reader", Spec: "@daily", Enabled: true},
	}}
	s := cronServer(fc)
	card := func(body, id string) string {
		_, c, _ := strings.Cut(body, `id="cron-`+id+`"`)
		c, _, _ = strings.Cut(c, `<div class="card cronjob"`)
		return c
	}
	const pill, run = `<span class="act-errtag">fails while changes are off</span>`, `<button type="submit" class="btn sm" disabled>Run now</button>`
	if body := get(t, s, "/cron").Body.String(); strings.Contains(body, pill) || strings.Contains(body, run) {
		t.Errorf("with the switch on no job is marked:\n%s", body)
	}
	fc.set(func() { fc.execOn = false })
	body := get(t, s, "/cron").Body.String()
	for _, id := range []string{"j1", "j2"} {
		if c := card(body, id); !strings.Contains(c, pill) || !strings.Contains(c, run) {
			t.Errorf("%s makes changes or runs a command: with the switch off its card says it fails, and Run now is greyed:\n%s", id, c)
		}
	}
	if c := card(body, "j3"); strings.Contains(c, pill) || strings.Contains(c, run) {
		t.Errorf("a job that makes no changes still runs with the switch off:\n%s", c)
	}
	fc.set(func() { fc.execOn = true })
	rec := sendForm(s.Handler(), http.MethodPost, "/cron/exec", url.Values{"enabled": {"false"}}, datastar)
	if !strings.Contains(rec.Body.String(), "Scheduled jobs can&#39;t make changes now. A job that runs a command or makes changes fails until this is on again.") {
		t.Errorf("the answer to Turn off says what happens to those jobs:\n%s", rec.Body)
	}
}
