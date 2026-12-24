package dashboard

import (
	"errors"
	"fmt"
	"html"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
)

type fakeCronPerms struct {
	*fakeCronCtl
	view  CronPermsView
	calls []string
	err   error
}

func cronRows(own bool, modes ...string) []CronSetting {
	titles := []struct{ key, title, can string }{
		{CronKeyChanges, "", ""},
		{CronKeyRun, "Run commands", "run commands and programs on this computer"},
		{"category.write", "Change files", "create and change files on this computer"},
		{"category.destructive", "Irreversible actions", "do things that can't be undone"},
		{"category.send", "Send messages", "send email, texts and posts in your name"},
	}
	out := make([]CronSetting, len(titles), len(titles)+1)
	for i, c := range titles {
		out[i] = CronSetting{Key: c.key, Title: c.title, Can: c.can, Mode: modes[i]}
		if own {
			out[i].Own = modes[i]
		}
	}
	return append(out, CronSetting{Key: "category.sandbox", Title: "Leave the sandbox", Mode: "deny", Fixed: true})
}

func newCronPerms(jobs ...CronJobView) *fakeCronPerms {
	defaults := cronRows(true, "deny", "allow", "allow", "deny", "allow")
	for i := range jobs {
		switch {
		case strings.HasPrefix(jobs[i].ID, "bare"):
		case jobs[i].Kind == "shell":
			jobs[i].Settings = []CronSetting{{Key: CronKeyRun, Title: "Run commands", Can: "run commands and programs on this computer", Mode: "allow"}}
		default:
			if jobs[i].Settings == nil {
				jobs[i].Settings = cronRows(false, "deny", "allow", "allow", "deny", "allow")
			}
			if jobs[i].Fleet == nil {
				jobs[i].Fleet = &CronFleetView{}
			}
		}
	}
	return &fakeCronPerms{fakeCronCtl: &fakeCronCtl{jobs: jobs, execOn: true}, view: CronPermsView{
		Settings: defaults,
		Agent:    map[string]string{"agent.host": "ask", "agent.host_exec": "deny", "agent.fleet": "deny", "agent.fleet_exec": "deny"},
		Choices: []CronTarget{{ID: "m00000000000000a1", Name: "mac-studio"}, {ID: "m00000000000000b2", Name: "build-box"},
			{ID: "group:web-servers", Name: "web-servers", Group: true}, {ID: "m00000000000000c3", Name: "old-box", Gone: true}},
	}}
}

func (f *fakeCronPerms) Permissions() CronPermsView {
	f.mu.Lock()
	defer f.mu.Unlock()
	v := f.view
	v.Settings, v.Fleet.Targets, v.Agent = slices.Clone(v.Settings), slices.Clone(v.Fleet.Targets), maps.Clone(v.Agent)
	return v
}

func (f *fakeCronPerms) Jobs() []CronJobView {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := slices.Clone(f.jobs)
	for i := range out {
		out[i].Settings = slices.Clone(out[i].Settings)
		if out[i].Fleet != nil {
			out[i].Fleet = &CronFleetView{Own: out[i].Fleet.Own, Targets: slices.Clone(out[i].Fleet.Targets)}
		}
	}
	return out
}

func (f *fakeCronPerms) call(format string, args ...any) error {
	if f.err != nil {
		return f.err
	}
	f.calls = append(f.calls, fmt.Sprintf(format, args...))
	return nil
}

func (f *fakeCronPerms) row(job, key string) *CronSetting {
	rows := f.view.Settings
	if i := slices.IndexFunc(f.jobs, func(j CronJobView) bool { return j.ID == job }); i >= 0 {
		rows = f.jobs[i].Settings
	}
	if i := slices.IndexFunc(rows, func(st CronSetting) bool { return st.Key == key }); i >= 0 {
		return &rows[i]
	}
	return &CronSetting{}
}

func (f *fakeCronPerms) targets(ids []string) []CronTarget {
	var out []CronTarget
	for _, id := range ids {
		t := CronTarget{ID: id, Name: id}
		if i := slices.IndexFunc(f.view.Choices, func(c CronTarget) bool { return c.ID == id }); i >= 0 {
			t = f.view.Choices[i]
		}
		out = append(out, t)
	}
	return out
}

func (f *fakeCronPerms) SetPermission(job, key, mode string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("set %q %s=%s", job, key, mode); err != nil {
		return err
	}
	st := f.row(job, key)
	st.Own, st.Mode = mode, mode
	for i := range f.jobs {
		if own := f.row(f.jobs[i].ID, key); job == "" && own.Own == "" {
			own.Mode = mode
		}
	}
	return nil
}

func (f *fakeCronPerms) UseDefault(job, key string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("default %q %s", job, key); err != nil {
		return err
	}
	i := slices.IndexFunc(f.jobs, func(j CronJobView) bool { return j.ID == job })
	if i < 0 {
		return errors.New("no such job")
	}
	for k := range f.jobs[i].Settings {
		if st := &f.jobs[i].Settings[k]; key == "" || key == st.Key {
			st.Own, st.Mode = "", f.row("", st.Key).Mode
		}
	}
	if f.jobs[i].Fleet != nil && (key == "" || key == CronKeyFleet) {
		f.jobs[i].Fleet = &CronFleetView{Targets: slices.Clone(f.view.Fleet.Targets)}
	}
	return nil
}

func (f *fakeCronPerms) SetFleet(job string, ids []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("fleet %q %s", job, strings.Join(ids, ",")); err != nil {
		return err
	}
	if job == "" {
		f.view.Fleet.Targets = f.targets(ids)
		for i := range f.jobs {
			if fl := f.jobs[i].Fleet; fl != nil && !fl.Own {
				fl.Targets = f.targets(ids)
			}
		}
		return nil
	}
	if i := slices.IndexFunc(f.jobs, func(j CronJobView) bool { return j.ID == job }); i >= 0 {
		f.jobs[i].Fleet = &CronFleetView{Own: true, Targets: f.targets(ids)}
	}
	return nil
}

func (f *fakeCronPerms) SetAgentRule(key, mode string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("agent %s=%s", key, mode); err != nil {
		return err
	}
	f.view.Agent[key] = mode
	return nil
}

func (f *fakeCronPerms) said() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.calls, "; ")
}

func harnessCron(jobs []CronJobView) *fakeCronPerms {
	f := newCronPerms(jobs...)
	for i := range 12 {
		f.view.Choices = append(f.view.Choices, CronTarget{ID: fmt.Sprintf("m%016x", i), Name: longName(i)[:40]})
	}
	f.view.Fleet.Targets = slices.Clone(f.view.Choices[4:9])
	for i := range f.jobs {
		switch i % 3 {
		case 0:
			f.jobs[i].Fleet = &CronFleetView{Own: true, Targets: slices.Clone(f.view.Choices[:3])}
			f.jobs[i].Settings[0].Own, f.jobs[i].Settings[0].Mode = "allow", "allow"
		case 1:
			f.jobs[i].Fleet = &CronFleetView{Targets: slices.Clone(f.view.Fleet.Targets)}
			f.jobs[i].Machine = longName(i)[:40]
		}
	}
	return f
}

func init() {
	harnessPages = append(harnessPages, "/cron?defaults=1", "/cron?job=j0")
}

func cronPermsServer(f CronControl) *Server {
	s := withSession(New(Config{}, nil, nil, nil, nil, nil))
	s.SetCron(f)
	return s
}

func inPlace(r *http.Request) { here(r); datastar(r) }

func twoJobs() *fakeCronPerms {
	return newCronPerms(
		CronJobView{ID: "j1", Name: "nightly", Spec: "@daily", Prompt: "report", Enabled: true},
		CronJobView{ID: "j2", Name: "sweep", Spec: "@hourly", Prompt: "rm -rf tmp", Enabled: true, Kind: "shell"},
	)
}

func cronCard(body, id string) string {
	_, c, _ := strings.Cut(body, `id="cron-`+id+`"`)
	c, _, _ = strings.Cut(c, `<div class="card cronjob"`)
	return c
}

func TestCronPerms_PageShowsStateOnly(t *testing.T) {
	f := newCronPerms(
		CronJobView{ID: "j1", Name: "nightly", Spec: "@daily", Prompt: "report", Enabled: true},
		CronJobView{ID: "j2", Name: "sweep", Spec: "@hourly", Prompt: "rm -rf tmp", Enabled: true, Kind: "shell"},
		CronJobView{ID: "bare3", Name: "df", Spec: "@daily", Prompt: "df -h", Enabled: true, Kind: "shell", Machine: "build-box"},
	)
	f.jobs[0].Fleet = &CronFleetView{Own: true, Targets: f.view.Choices[:2]}
	body := get(t, cronPermsServer(f), "/cron").Body.String()
	for _, want := range []string{
		`<strong>Defaults for jobs</strong>`, `<a class="btn sm" href="/cron?defaults=1" data-on:click__prevent="@get(el.href, {retryMaxCount:0})">Edit</a>`,
		`<span class="dim">Make changes</span> <span class="act-errtag">Deny</span>`,
		`<span class="dim">Allowed</span> <span>Run commands, Change files, Send messages</span>`,
		`<span class="dim">Denied</span> <span>Irreversible actions, Leave the sandbox</span>`,
		`<span class="dim">Fleet machines</span> <span>no fleet machine</span>`,
		`<span>A job that uses a fleet machine and makes changes</span> <span class="act-errtag">Deny</span>`,
		`<span>A job on the computer running Tenant that makes no changes</span> <span class="risk">Ask</span>`,
		`runs on the computer running Tenant · reaches mac-studio, build-box</div>`, `<span class="tag">own settings</span>`,
		`runs on the computer running Tenant</div>`, `runs on build-box</div>`,
		`<a class="btn sm" href="/cron?job=j1" data-on:click__prevent="@get(el.href, {retryMaxCount:0})">Permissions</a>`,
		`<a class="btn sm" href="/cron?job=j2"`, `<button type="button" class="btn sm" disabled>Permissions</button>`, `<div id="jobs-edit"></div>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the page is missing %q", want)
		}
	}
	for _, gone := range []string{"While this is off", "Tick the", "What you type here", "old-box"} {
		if strings.Contains(body, gone) {
			t.Errorf("the page still says %q", gone)
		}
	}
	if c := cronCard(body, "j2"); strings.Contains(c, "own settings") || strings.Contains(c, "reaches") {
		t.Errorf("a command job on the defaults has no settings of its own and no list:\n%s", c)
	}
	f.set(func() {
		f.view.Fleet.Targets = append(slices.Clone(f.view.Choices), CronTarget{ID: "m00000000000000d4"})
	})
	if body = get(t, cronPermsServer(f), "/cron").Body.String(); !strings.Contains(body, `<span>mac-studio, build-box, web-servers and 2 more</span>`) {
		t.Errorf("a long list is its first three names and a count:\n%s", body)
	}
	plain := get(t, cronServer(&fakeCronCtl{jobs: []CronJobView{{ID: "j1", Spec: "@daily"}}}), "/cron").Body.String()
	if strings.Contains(plain, "Defaults for jobs") || strings.Contains(plain, ">Permissions<") || !strings.Contains(plain, `name="exec"`) {
		t.Errorf("a control without the settings shows them, or lost its own box:\n%s", plain)
	}
}

func TestCronPerms_AJobThatCannotRunSaysSo(t *testing.T) {
	f := twoJobs()
	f.jobs[0].Settings[0].Own, f.jobs[0].Settings[0].Mode = "allow", "allow"
	f.jobs = append(f.jobs,
		CronJobView{ID: "j3", Name: "reader", Spec: "@daily", Enabled: true, Exec: true, Settings: cronRows(false, "deny", "allow", "allow", "deny", "allow")},
		CronJobView{ID: "j4", Name: "df", Spec: "@daily", Enabled: true, Kind: "shell", Machine: "build-box"})
	s := cronPermsServer(f)
	const off, denied, run = `<span class="act-errtag">fails while changes are off</span>`, `<span class="act-errtag">fails while Run commands is Deny</span>`, `<button type="submit" class="btn sm" disabled>Run now</button>`
	body := get(t, s, "/cron").Body.String()
	if strings.Contains(body, "act-errtag\">fails") || strings.Contains(body, run) {
		t.Errorf("with the switch on and nothing denied no job is marked:\n%s", body)
	}
	f.set(func() { f.execOn = false })
	body = get(t, s, "/cron").Body.String()
	for _, id := range []string{"j1", "j2"} {
		if c := cronCard(body, id); !strings.Contains(c, off) || !strings.Contains(c, run) {
			t.Errorf("%s makes changes or runs a command: with the switch off its card says it fails, and Run now is greyed:\n%s", id, c)
		}
	}
	for _, id := range []string{"j3", "j4"} {
		if c := cronCard(body, id); strings.Contains(c, "act-errtag\">fails") || strings.Contains(c, run) {
			t.Errorf("%s makes no changes here (its setting says Deny, or it runs on a machine, which says its own state): not marked:\n%s", id, c)
		}
	}
	f.set(func() { f.execOn = true; f.jobs[1].Settings[0].Own, f.jobs[1].Settings[0].Mode = "deny", "deny" })
	if c := cronCard(get(t, s, "/cron").Body.String(), "j2"); !strings.Contains(c, denied) || !strings.Contains(c, run) {
		t.Errorf("a job that runs a command, with Run commands at Deny: its card says it fails:\n%s", c)
	}
}

func TestCronPerms_PopupOpens(t *testing.T) {
	s := cronPermsServer(twoJobs())
	page := get(t, s, "/cron?defaults=1").Body.String()
	_, popup, _ := strings.Cut(page, `<div id="jobs-edit">`)
	for _, want := range []string{
		`<div class="modal" role="dialog" aria-modal="true" aria-labelledby="jobs-edit-head"`, `id="jobs-edit-head">Defaults for jobs</div>`,
		`<div class="perm-text"><b>Make changes</b></div>`, `<div class="seg" role="group" aria-label="Run commands">`,
		`<button type="button" class="btn sm on" disabled aria-pressed="true">Allow</button>`,
		`<p>Jobs that use the default and make changes can then do things that can&#39;t be undone without asking you, even while nobody is watching.</p>`,
		`<div class="seg" role="group" aria-label="Leave the sandbox"><button type="button" class="btn sm on" disabled aria-pressed="true">Deny</button></div>`,
		`<h2>What your agent may schedule</h2>`, `aria-label="A job that uses a fleet machine and makes changes"`,
		`<p>In a conversation you start in the terminal app or in Chat, your agent can then schedule, change, run and remove a job that uses a fleet machine and makes changes without asking you.</p>`,
		`<button type="button" class="btn sm on" disabled aria-pressed="true">Ask</button>`,
		`>Done</a>`,
	} {
		if !strings.Contains(popup, want) {
			t.Errorf("the defaults popup is missing %q:\n%s", want, popup)
		}
	}
	if strings.Contains(popup, ">Default<") || strings.Contains(popup, ">Default:") || strings.Contains(popup, "Use the defaults") || strings.Contains(popup, `value="category.sandbox"`) {
		t.Errorf("the defaults popup offers Default, or a form for a fixed setting:\n%s", popup)
	}
	if n := strings.Count(popup, ">Ask<"); n != 4 {
		t.Errorf("Ask shows %d times, want 4: once for each rule about your agent, never for a job's setting (a job has nobody to ask)", n)
	}

	rec := sendForm(s.Handler(), http.MethodGet, "/cron?job=j1", nil, datastar)
	body := rec.Body.String()
	for _, want := range []string{
		`data: elements <div id="jobs-edit">`, `id="jobs-edit-head">Permissions for nightly</div>`,
		`<button type="button" class="btn sm on" disabled aria-pressed="true">Default: Deny</button>`,
		`<button type="button" class="btn sm on" disabled aria-pressed="true">Default: Allow</button>`,
		`<input type="hidden" name="job" value="j1">`, `<p>This job can then change things without asking you, even while nobody is watching.</p>`,
		`<button type="button" class="btn sm" disabled>Use the defaults</button>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("a job's popup is missing %q:\n%s", want, body)
		}
	}
	if rec.Header().Get("Content-Type") != "text/event-stream" || strings.Contains(body, `id="jobs-body"`) || strings.Contains(body, "What your agent may schedule") {
		t.Errorf("a tap on Permissions answers with the popup alone, and a job's has no agent rules:\n%s", body)
	}
	body = sendForm(s.Handler(), http.MethodGet, "/cron?job=j2", nil, datastar).Body.String()
	if !strings.Contains(body, `id="jobs-edit-head">Permissions for sweep</div>`) || !strings.Contains(body, `aria-label="Run commands"`) ||
		strings.Contains(body, "Make changes") || strings.Contains(body, "Change files") {
		t.Errorf("a job that runs a command has one setting, Run commands:\n%s", body)
	}
	body = sendForm(s.Handler(), http.MethodGet, "/cron?job=gone", nil, datastar).Body.String()
	if !strings.Contains(body, `data: elements <div id="jobs-edit"></div>`) || !strings.Contains(body, "That job isn&#39;t there any more.") {
		t.Errorf("a job that is gone: want no popup and an alert:\n%s", body)
	}
}

func TestCronPerms_SetOneAtATime(t *testing.T) {
	f := twoJobs()
	s := cronPermsServer(f)
	post := func(form string, set func(*http.Request)) (int, string) {
		v, _ := url.ParseQuery(form)
		rec := sendForm(s.Handler(), http.MethodPost, "/cron/permission", v, set)
		return rec.Code, rec.Body.String()
	}
	for _, loosens := range []string{"category=category.destructive&mode=allow", "job=j1&category=execute&mode=allow", "job=j1&category=category.exec&mode=unset",
		"job=j1&category=all&mode=unset", "job=j1&category=fleet&mode=unset", "category=agent.host_exec&mode=allow", "category=category.exec&mode=ALLOW", "category=category.exec"} {
		if code, _ := post(loosens, inPlace); code != http.StatusPreconditionRequired {
			t.Errorf("%s without its confirm step = %d, want 428", loosens, code)
		}
	}
	if f.said() != "" {
		t.Fatalf("a change without its confirm step reached the control: %s", f.said())
	}
	for _, c := range []struct{ form, toast, shows string }{
		{"category=category.destructive&mode=allow&confirm=yes", "Irreversible actions: Allow is the default now.", `id="jobs-edit-head">Defaults for jobs`},
		{"category=category.exec&mode=deny", "Run commands: Deny is the default now.", `<span class="dim">Denied</span> <span>Run commands`},
		{"category=execute&mode=allow&confirm=yes", "Make changes: Allow is the default now.", `<span class="dim">Make changes</span> <span class="tag">Allow</span>`},
		{"job=j1&category=execute&mode=deny", "Make changes: Deny for nightly.", `aria-pressed="true">Deny</button>`},
		{"job=j1&category=category.write&mode=allow&confirm=yes", "Change files: Allow for nightly.", `<span class="tag">own settings</span>`},
		{"job=j1&category=execute&mode=unset&confirm=yes", "Make changes: nightly follows the default, which is Allow.", `aria-pressed="true">Default: Allow</button>`},
		{"job=j1&category=all&mode=unset&confirm=yes", "nightly is back on the defaults.", `<button type="button" class="btn sm" disabled>Use the defaults</button>`},
		{"job=j1&category=fleet&mode=unset&confirm=yes", "nightly follows the default list of fleet machines.", `id="jobs-edit-head">Permissions for nightly`},
		{"job=j2&category=category.exec&mode=allow&confirm=yes", "Run commands: Allow for sweep.", `id="jobs-edit-head">Permissions for sweep`},
		{"category=agent.fleet&mode=allow&confirm=yes", "A job that uses a fleet machine and makes no changes: your agent goes ahead without asking.", `<span class="tag">Allow</span>`},
		{"category=agent.fleet&mode=ask", "A job that uses a fleet machine and makes no changes: your agent asks you first.", `<span class="risk">Ask</span>`},
		{"category=agent.host&mode=deny", "A job on the computer running Tenant that makes no changes: your agent can&#39;t.", `id="jobs-edit-head">Defaults for jobs`},
	} {
		code, body := post(c.form, inPlace)
		if code != http.StatusOK || !strings.Contains(body, `class="toast ok"><span class="toast-text">`+c.toast+`</span>`) || !strings.Contains(body, c.shows) ||
			!strings.Contains(body, `<div id="jobs-body">`) || !strings.Contains(body, `<div class="modal" role="dialog"`) {
			t.Errorf("%s = %d, want the toast %q, the page's state and the popup drawn again with %q:\n%s", c.form, code, c.toast, c.shows, body)
		}
	}
	want := `set "" category.destructive=allow; set "" category.exec=deny; set "" execute=allow; set "j1" execute=deny; set "j1" category.write=allow; ` +
		`default "j1" execute; default "j1" ; default "j1" fleet; set "j2" category.exec=allow; agent agent.fleet=allow; agent agent.fleet=ask; agent agent.host=deny`
	if f.said() != want {
		t.Errorf("the control was called with\n%s\nwant\n%s", f.said(), want)
	}
	for form, alert := range map[string]string{
		"category=nope&mode=deny":                                      cronNoSetting,
		"category=category.exec&mode=ask":                              "Choose Allow or Deny. Nothing changed.",
		"category=category.exec&mode=unset&confirm=yes":                "Choose Allow or Deny. Nothing changed.",
		"job=j1&category=category.exec&mode=ask":                       "Choose Allow, Deny or Default. Nothing changed.",
		"job=j1&category=agent.host&mode=deny":                         cronNoSetting,
		"category=agent.host&mode=unset&confirm=yes":                   "Choose Ask, Allow or Deny. Nothing changed.",
		"category=all&mode=unset&confirm=yes":                          cronNoSetting,
		"category=category.sandbox&mode=allow&confirm=yes":             cronFixed,
		"job=j1&category=category.sandbox&mode=deny":                   cronFixed,
		"job=j2&category=execute&mode=deny":                            cronNoSetting,
		"job=j2&category=fleet&mode=unset&confirm=yes":                 cronNoSetting,
		"job=gone&category=category.exec&mode=deny":                    cronGone,
		"job=j1&category=all&mode=allow&confirm=yes":                   cronNoSetting,
		"job=j1&category=" + url.QueryEscape(injection) + "&mode=deny": cronNoSetting,
	} {
		_, body := post(form, inPlace)
		if !strings.Contains(body, `role="alert"><span class="toast-text">`+html.EscapeString(alert)) || strings.Contains(body, `id="jobs-body"`) {
			t.Errorf("%s: want the alert %q and nothing drawn again:\n%s", form, alert, body)
		}
	}
	if f.said() != want {
		t.Errorf("a refused change reached the control: %s", f.said())
	}
	f.set(func() { f.err = errors.New("config.json is locked") })
	if _, body := post("category=category.exec&mode=deny", inPlace); !strings.Contains(body, html.EscapeString(cronPermFailed)) || strings.Contains(body, "locked") {
		t.Errorf("a failed change: want the plain alert, not the control's words:\n%s", body)
	}
	f.set(func() { f.err = nil })
	rec := sendForm(s.Handler(), http.MethodPost, "/cron/permission", url.Values{"job": {"j1"}, "category": {CronKeyRun}, "mode": {"deny"}}, here)
	if loc := rec.Header().Get("Location"); rec.Code != http.StatusSeeOther || !strings.HasPrefix(loc, "/cron?job=j1&msg=Run+commands%3A+Deny+for+nightly.") {
		t.Errorf("a plain post: %d to %q, want 303 back to the job's popup with its flash", rec.Code, loc)
	}
}

func TestCronPerms_SignedInBrowserOnly(t *testing.T) {
	c := installCapture(t)
	f := twoJobs()
	s := withSession(New(Config{Addr: "example.com", Auth: "s3cret"}, nil, nil, nil, nil, nil))
	s.SetCron(f)
	h := s.served()
	form := url.Values{"category": {CronKeyRun}, "mode": {"deny"}}
	if rec := sendForm(h, http.MethodPost, "/cron/permission", form, bearer("s3cret")); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), cronSignIn) {
		t.Errorf("a setting with the key alone = %d %q, want 403 and the reason", rec.Code, rec.Body)
	}
	if n := c.countSecurity("reason=scheduled", "route=POST"); n != 1 || f.said() != "" {
		t.Errorf("the refusal is recorded %d times, want 1, and the control was called with %q: %q", n, f.said(), c.security())
	}
	if rec := sendForm(h, http.MethodPost, "/cron/permission", form, from("http://example.com")); rec.Code != http.StatusSeeOther || f.said() != `set "" category.exec=deny` {
		t.Errorf("the page's own form in a signed-in browser = %d, calls %q", rec.Code, f.said())
	}
}

func TestCronPerms_SettingsThatCannotBeRead(t *testing.T) {
	c := installCapture(t)
	f := twoJobs()
	f.view.Err = errors.New(rawStoreClosed)
	s := cronPermsServer(f)
	body := get(t, s, "/cron?defaults=1").Body.String()
	if !strings.Contains(body, `<div class="banner err" role="alert">`+html.EscapeString(cronPermsBroken)+`</div>`) || strings.Contains(body, rawStoreClosed) {
		t.Errorf("settings that can't be read: want the plain banner without the control's words:\n%s", body)
	}
	if strings.Contains(body, `class="cronfact"`) || strings.Contains(body, `class="modal"`) || strings.Contains(body, ">Edit<") || strings.Contains(body, ">Permissions<") {
		t.Errorf("settings that can't be read are shown, or can be set, all the same:\n%s", body)
	}
	if !c.has("2201 ", "action=cron settings") {
		t.Errorf("the reason isn't logged: %q", c.lines())
	}
	alert := `role="alert"><span class="toast-text">` + html.EscapeString(cronPermsBroken)
	if body = sendForm(s.Handler(), http.MethodGet, "/cron?job=j1", nil, inPlace).Body.String(); !strings.Contains(body, alert) || strings.Contains(body, `class="modal"`) {
		t.Errorf("a tap on Permissions while the settings can't be read: want the alert and no popup:\n%s", body)
	}
	body = sendForm(s.Handler(), http.MethodPost, "/cron/permission", url.Values{"category": {CronKeyRun}, "mode": {"deny"}}, inPlace).Body.String()
	if !strings.Contains(body, alert) || f.said() != "" {
		t.Errorf("a change while the settings can't be read: want the alert and no call, got %q:\n%s", f.said(), body)
	}
}
