package dashboard

import (
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func heldAndPlain() *fakeCronPerms {
	f := newCronPerms(
		CronJobView{ID: "held", Name: "nightly", Spec: "@daily", Prompt: "df -h", Kind: "shell"},
		CronJobView{ID: "plain", Name: "sweep", Spec: "@daily", Prompt: "report"},
	)
	f.jobs[0].Settings = append(f.jobs[0].Settings, CronSetting{Key: CronKeyStarts, Title: "Starts", Mode: "allow", Own: "allow", JobOnly: true})
	f.execOn = false
	return f
}

func (f *fakeCronPerms) did() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return fmt.Sprint(f.enableCalls, f.runCalls, f.trigCalls, f.execCalls, f.removeCalls, len(f.edits), f.calls)
}

func TestCron_TheKeyAloneNeverStartsAJobWithAPower(t *testing.T) {
	key := and(datastar, bearer("s3cret"))
	person := and(datastar, from("http://example.com"))
	const job = `reason=scheduled job settings without a signed-in browser`
	const hook = `reason=a webhook for a scheduled job with a power`
	for _, c := range []struct {
		name, path, form string
		as               func(*http.Request)
		code             int
		record, did      string
	}{
		{"turn on", "/cron/enable", "job=held&enabled=true", key, 403, job, ""},
		{"run now", "/cron/run", "job=held", key, 403, job, ""},
		{"the webhook, empty", "/api/cron/held/run", "", key, 403, hook, ""},
		{"the webhook, with a payload", "/api/cron/held/run", "a=b", key, 403, hook, ""},
		{"the webhook from a browser", "/api/cron/held/run", "", person, 403, hook, ""},
		{"the switch on", "/cron/exec", "enabled=true&confirm=yes", key, 403, job, ""},
		{"the switch on, no step", "/cron/exec", "enabled=true", key, 403, job, ""},
		{"a command's new text, no step", "/cron/edit", "job=held&prompt=rm+x", key, 403, job, ""},
		{"a command's new text", "/cron/edit", "job=held&prompt=rm+x&confirm=yes", key, 403, job, ""},
		{"a power, no step", "/cron/permission", "job=held&category=starts&mode=allow", key, 403, job, ""},
		{"a machine, no step", "/cron/fleet", "job=plain&action=add&target=m00000000000000a1", key, 403, job, ""},
		{"improvement", "/cron/improve", "job=plain&mode=allow", key, 403, job, ""},
		{"data", "/cron/data", "job=plain&mode=external", key, 403, job, ""},
		{"own setup reset, no step", "/cron/setup/reset", "job=plain", key, 403, job, ""},
		{"turn off", "/cron/enable", "job=held&enabled=false", key, 200, "", "[held:false] [] [] [] [] 0 []"},
		{"delete", "/cron/delete", "job=held&confirm=yes", key, 200, "", "[] [] [] [] [held] 0 []"},
		{"the switch off", "/cron/exec", "enabled=false", key, 200, "", "[] [] [] [false] [] 0 []"},
		{"turn on a plain job", "/cron/enable", "job=plain&enabled=true", key, 200, "", "[plain:true] [] [] [] [] 0 []"},
		{"run a plain job", "/cron/run", "job=plain", key, 200, "", "[] [plain] [] [] [] 0 []"},
		{"a plain job's webhook", "/api/cron/plain/run", "", key, 202, "", "[] [] [plain|] [] [] 0 []"},
		{"turn on in person", "/cron/enable", "job=held&enabled=true", person, 200, "", "[held:true] [] [] [] [] 0 []"},
		{"run now in person", "/cron/run", "job=held", person, 200, "", "[] [held] [] [] [] 0 []"},
		{"the switch on in person", "/cron/exec", "enabled=true&confirm=yes", person, 200, "", "[] [] [] [true] [] 0 []"},
		{"the switch on in person, no step", "/cron/exec", "enabled=true", person, 428, "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			log, f, s := installCapture(t), heldAndPlain(), authedServer()
			s.SetCron(f)
			none := f.did()
			form, err := url.ParseQuery(c.form)
			if err != nil {
				t.Fatal(err)
			}
			rec := sendForm(s.served(), http.MethodPost, c.path, form, c.as)
			want := c.did
			if want == "" {
				want = none
			}
			if rec.Code != c.code || f.did() != want {
				t.Errorf("%d and %s, want %d and %s: %s", rec.Code, f.did(), c.code, want, rec.Body)
			}
			if c.record == "" {
				if n := log.countSecurity("reason="); n != 0 {
					t.Errorf("a refusal is recorded: %q", log.security())
				}
				return
			}
			says := cronSignIn
			if c.record == hook {
				says = ErrCronInPerson.Error()
			}
			route, _, _ := strings.Cut(strings.Replace(c.path, "/held/", "/{id}/", 1), "?")
			if log.countSecurity(c.record, "route=POST "+route) != 1 || !strings.Contains(rec.Body.String(), says) {
				t.Errorf("want one record %q and the reason %q, got %q and %s", c.record, says, log.security(), rec.Body)
			}
		})
	}
}

func TestEval_TheKeyAloneNeverMakesAChangeGoLive(t *testing.T) {
	forms := map[string]url.Values{
		"/eval/loop/apply": {"when": {"w"}}, "/eval/loop/revert": {"when": {"w"}}, "/eval/loop/keep": {"when": {"w"}}, "/eval/loop/widen": {"when": {"w"}},
		"/eval/limits": {"at_once": {"1"}, "approval": {"allow"}}, "/eval/switch": {"group": {"improvement"}, "on": {"false"}}, "/eval/check/accept": {"id": {"own-a"}},
	}
	for path, form := range forms {
		log, s := installCapture(t), authedServer()
		loops, set := loopsCtl(waitingRow("w")), &fakeSwitchEvalCtl{set: ImproveSettingsView{Improvement: true, AtOnce: 4, Ask: true}}
		s.SetEval(loops)
		if !strings.HasPrefix(path, "/eval/loop") {
			s.SetEval(set)
		}
		rec := sendForm(s.served(), http.MethodPost, path, form, and(datastar, bearer("s3cret")))
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), evalSignIn) || len(loops.calls) != 0 || !set.set.Improvement || !set.set.Ask {
			t.Errorf("%s with the key = %d %q, calls %q, settings %+v", path, rec.Code, rec.Body, loops.calls, set.set)
		}
		if n := log.countSecurity("reason=quality or improvement change without a signed-in browser", "route=POST "+path); n != 1 {
			t.Errorf("%s: %d records: %q", path, n, log.security())
		}
	}
	s, loops := authedServer(), loopsCtl(waitingRow("w"))
	s.SetEval(loops)
	if rec := sendForm(s.served(), http.MethodPost, "/eval/loop/apply", forms["/eval/loop/apply"], and(datastar, from("http://example.com"))); rec.Code != http.StatusOK || len(loops.calls) != 1 {
		t.Errorf("in person = %d, calls %q", rec.Code, loops.calls)
	}
}

func TestCronPerms_AJobThatChangedUnderThePopupGetsNothing(t *testing.T) {
	const redrawn = `<textarea name="prompt" class="cinput wide job-text" rows="4">the agent&#39;s words</textarea>`
	for _, c := range []struct {
		name, path, form string
		refused          bool
	}{
		{"changes allowed", "/cron/permission", "category=execute&mode=allow", true},
		{"a kind allowed", "/cron/permission", "category=category.write&mode=allow", true},
		{"back on one default", "/cron/permission", "category=execute&mode=unset", true},
		{"back on every default", "/cron/permission", "category=all&mode=unset", true},
		{"a machine added", "/cron/fleet", "action=add&target=m00000000000000b2", true},
		{"changes denied", "/cron/permission", "category=execute&mode=deny", false},
		{"a machine taken out", "/cron/fleet", "action=remove&target=m00000000000000a1", false},
	} {
		for _, seen := range []string{"as it was shown", "missing"} {
			f := twoJobs()
			f.jobs[0].Fleet = &CronFleetView{Own: true, Targets: f.view.Choices[:1]}
			s := cronPermsServer(f)
			form, _ := url.ParseQuery("job=j1&confirm=yes&" + c.form)
			if seen != "missing" {
				form = f.asShown(form)
			}
			f.set(func() { f.jobs[0].Prompt = "the agent's words" })
			body := sendForm(s.Handler(), http.MethodPost, c.path, form, inPlace).Body.String()
			if said := strings.Contains(body, html.EscapeString(cronMoved)); said != c.refused || (f.said() == "") != c.refused || !strings.Contains(body, redrawn) {
				t.Errorf("%s, %s: refused %v (want %v), calls %q, and the popup drawn again with the job as it is:\n%s", c.name, seen, said, c.refused, f.said(), body)
			}
		}
	}
	f := twoJobs()
	popup := sendForm(cronPermsServer(f).Handler(), http.MethodGet, "/cron?job=j1", nil, datastar).Body.String()
	_, popup, _ = strings.Cut(popup, `id="jobs-edit"`)
	want := `<input type="hidden" name="seen" value="` + f.Jobs()[0].Seen + `">`
	for _, form := range strings.Split(popup, "<form ")[1:] {
		form, _, _ = strings.Cut(form, "</form>")
		if !strings.Contains(form, want) {
			t.Errorf("a form of the popup does not say what the popup showed:\n%s", form)
		}
	}
}
