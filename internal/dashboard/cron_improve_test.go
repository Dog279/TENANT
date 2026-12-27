package dashboard

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func postCron(t *testing.T, s *Server, path string, v url.Values) string {
	t.Helper()
	return sendForm(s.Handler(), http.MethodPost, path, v, inPlace).Body.String()
}

func TestCronImprove_AJobThatChangedAfterThePageWasDrawnKeepsItsSetting(t *testing.T) {
	f := twoJobs()
	s := cronPermsServer(f)
	wantAll(t, cronCard(get(t, s, "/cron").Body.String(), "j1"), `<input type="hidden" name="seen" value="`+f.Jobs()[0].Seen+`"><button type="submit" name="mode" value="external"`)
	form := f.asShown(url.Values{"job": {"j1"}, "mode": {"external"}})
	f.set(func() { f.jobs[0].Prompt = "the agent's words" })
	wantAll(t, sendForm(s.Handler(), http.MethodPost, "/cron/data", form, inPlace).Body.String(), cronMoved)
	if f.said() != "" {
		t.Errorf("calls %q", f.said())
	}
}

func TestCronImprove_SetFromTheRow(t *testing.T) {
	f := twoJobs()
	s := cronPermsServer(f)
	body := get(t, s, "/cron").Body.String()
	wantAll(t, cronCard(body, "j1"), `<button type="button" class="btn sm on" disabled aria-pressed="true">Off</button>`,
		`<button type="submit" name="mode" value="ask" class="btn sm">Ask</button>`, `<button type="submit" name="mode" value="allow" class="btn sm">Allow</button>`)
	if shell := cronCard(body, "j2"); strings.Contains(shell, `action="/cron/improve"`) || strings.Contains(shell, `action="/cron/data"`) || strings.Count(shell, `disabled aria-pressed="false"`) != 5 {
		t.Errorf("a shell job's control is not greyed out:\n%s", shell)
	}
	wantAll(t, postCron(t, s, "/cron/improve", f.asShown(url.Values{"job": {"j1"}, "mode": {"ask"}})), "Improvement: Ask for nightly.")
	for _, c := range []struct{ job, mode, says string }{
		{"j2", "ask", "A job that runs a command has no improvement."},
		{"j1", "deny", "Choose Off, Ask or Allow."},
		{"", "ask", "there any more."},
	} {
		wantAll(t, postCron(t, s, "/cron/improve", url.Values{"job": {c.job}, "mode": {c.mode}}), c.says)
	}
	wantAll(t, cronCard(body, "j1"), `<button type="button" class="btn sm on" disabled aria-pressed="true">Internal</button>`,
		`action="/cron/data" data-on:submit__prevent__throttle.1s="@post('\/cron\/data', `, `<button type="submit" name="mode" value="external" class="btn sm">External</button>`)
	wantAll(t, postCron(t, s, "/cron/data", f.asShown(url.Values{"job": {"j1"}, "mode": {"external"}})), "Data: External for nightly.")
	wantAll(t, postCron(t, s, "/cron/data", url.Values{"job": {"j1"}, "mode": {"ask"}}), "Choose Internal or External.")
	wantAll(t, postCron(t, s, "/cron/data", url.Values{"job": {"j2"}, "mode": {"external"}}), "A job that runs a command has no improvement.")
	f.view.ImproveOff = true
	if card := cronCard(get(t, s, "/cron").Body.String(), "j1"); strings.Contains(card, `action="/cron/improve"`) || strings.Contains(card, `action="/cron/data"`) {
		t.Errorf("with improvement off the control still works:\n%s", card)
	}
	wantAll(t, postCron(t, s, "/cron/improve", url.Values{"job": {"j1"}, "mode": {"allow"}}), "Improvement is switched off.")
	wantAll(t, postCron(t, s, "/cron/data", url.Values{"job": {"j1"}, "mode": {"internal"}}), "Improvement is switched off.")
	f.view.ImproveOff, f.view.JobsOff = false, true
	if card := cronCard(get(t, s, "/cron").Body.String(), "j1"); strings.Contains(card, `action="/cron/improve"`) || !strings.Contains(card, `action="/cron/data"`) {
		t.Errorf("with the pass off, Improvement still works or Data does not:\n%s", card)
	}
	wantAll(t, postCron(t, s, "/cron/improve", url.Values{"job": {"j1"}, "mode": {"allow"}}), "Suggestions for scheduled jobs are switched off.")
	if got := f.said(); got != "set \"j1\" improve=ask; set \"j1\" data=external" {
		t.Errorf("calls %q", got)
	}
}

func TestCronImprove_AJobThatMakesChangesHasNoAllow(t *testing.T) {
	f := twoJobs()
	f.jobs[0].AsksFirst, f.jobs[0].Improve = true, "ask"
	s := cronPermsServer(f)
	wantAll(t, cronCard(get(t, s, "/cron").Body.String(), "j1"), `disabled aria-pressed="true">Ask</button>`, `disabled aria-pressed="false">Allow</button>`, `name="mode" value="off"`, `name="mode" value="external"`)
	wantAll(t, postCron(t, s, "/cron/improve", f.asShown(url.Values{"job": {"j1"}, "mode": {"allow"}})), "A change to this job waits for your OK")
	if f.said() != "" {
		t.Errorf("calls %q", f.said())
	}
}

func TestCronImprove_OwnSetupAndReset(t *testing.T) {
	f := twoJobs()
	f.jobs[0].OwnSetup = true
	s := cronPermsServer(f)
	body := get(t, s, "/cron").Body.String()
	wantAll(t, cronCard(body, "j1"), `<span class="tag">Own setup</span>`, `action="/cron/setup/reset"`)
	if strings.Contains(cronCard(body, "j2"), "/cron/setup/reset") {
		t.Error("a job that follows the agent has a Reset")
	}
	postCron(t, s, "/cron/setup/reset", url.Values{"job": {"j1"}})
	if f.said() != "" {
		t.Fatalf("reset without the confirm step: %q", f.said())
	}
	body = postCron(t, s, "/cron/setup/reset", url.Values{"job": {"j1"}, "confirm": {"yes"}})
	wantAll(t, body, "nightly follows your agent again.")
	if f.said() != `reset setup "j1"` || strings.Contains(body, "Own setup") {
		t.Errorf("calls %q:\n%s", f.said(), body)
	}
}

func TestCronImprove_TheRowSaysASuggestionWaitsOrWhyItIsSkipped(t *testing.T) {
	f := twoJobs()
	s := cronPermsServer(f)
	if card := cronCard(get(t, s, "/cron").Body.String(), "j1"); strings.Contains(card, "Suggestion waiting") {
		t.Errorf("nothing waits:\n%s", card)
	}
	f.jobs[0].Improving, f.jobs[0].Skipped, f.jobs[0].Data = "Suggestion waiting", "Skipped: the model is external", "external"
	wantAll(t, cronCard(get(t, s, "/cron").Body.String(), "j1"), `<a class="tag" href="/eval">Suggestion waiting</a>`, `<span class="risk">Skipped: the model is external</span>`,
		`disabled aria-pressed="true">External</button>`)
}
