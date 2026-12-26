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

func TestCronImprove_SetFromTheRow(t *testing.T) {
	f := twoJobs()
	s := cronPermsServer(f)
	body := get(t, s, "/cron").Body.String()
	wantAll(t, cronCard(body, "j1"), `<button type="button" class="btn sm on" disabled aria-pressed="true">Off</button>`,
		`<button type="submit" name="mode" value="ask" class="btn sm">Ask</button>`, `<button type="submit" name="mode" value="allow" class="btn sm">Allow</button>`)
	if shell := cronCard(body, "j2"); strings.Contains(shell, `action="/cron/improve"`) || strings.Count(shell, `disabled aria-pressed="false"`) != 3 {
		t.Errorf("a shell job's control is not greyed out:\n%s", shell)
	}
	wantAll(t, postCron(t, s, "/cron/improve", url.Values{"job": {"j1"}, "mode": {"ask"}}), "Improvement: Ask for nightly.")
	for _, c := range []struct{ job, mode, says string }{
		{"j2", "ask", "A job that runs a command has no improvement."},
		{"j1", "deny", "Choose Off, Ask or Allow."},
		{"", "ask", "there any more."},
	} {
		wantAll(t, postCron(t, s, "/cron/improve", url.Values{"job": {c.job}, "mode": {c.mode}}), c.says)
	}
	f.view.ImproveOff = true
	if card := cronCard(get(t, s, "/cron").Body.String(), "j1"); strings.Contains(card, `action="/cron/improve"`) {
		t.Errorf("with improvement off the control still works:\n%s", card)
	}
	wantAll(t, postCron(t, s, "/cron/improve", url.Values{"job": {"j1"}, "mode": {"allow"}}), "Improvement is switched off.")
	if got := f.said(); got != `set "j1" improve=ask` {
		t.Errorf("calls %q", got)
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
