package dashboard

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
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
		out[i].Seen = seenOf(out[i])
	}
	return out
}

func seenOf(j CronJobView) string {
	j.Enabled, j.Runs, j.Seen = false, "", ""
	b, err := json.Marshal(j)
	if err != nil {
		panic(err)
	}
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

func (f *fakeCronPerms) moved(job, seen string) error {
	if i := slices.IndexFunc(f.jobs, func(j CronJobView) bool { return j.ID == job }); i >= 0 && seenOf(f.jobs[i]) != seen {
		return ErrCronMoved
	}
	return nil
}

func (f *fakeCronPerms) asShown(v url.Values) url.Values {
	for _, j := range f.Jobs() {
		if j.ID == v.Get("job") && !v.Has("seen") {
			return withField(v, "seen", j.Seen)
		}
	}
	return v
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

func (f *fakeCronPerms) SetPermission(job, key, mode, seen string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.moved(job, seen); err != nil && mode != "deny" {
		return err
	}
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

func (f *fakeCronPerms) UseDefault(job, key, seen string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.moved(job, seen); err != nil {
		return err
	}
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

func (f *fakeCronPerms) SetFleet(job string, ids []string, seen string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, j := range f.jobs {
		adds := slices.ContainsFunc(ids, func(id string) bool { return j.Fleet == nil || !hasTarget(j.Fleet.Targets, id) })
		if err := f.moved(job, seen); err != nil && j.ID == job && adds {
			return err
		}
	}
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

func (f *fakeCronPerms) ResetSetup(job string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("reset setup %q", job); err != nil {
		return err
	}
	for i := range f.jobs {
		if f.jobs[i].ID == job {
			f.jobs[i].OwnSetup = false
		}
	}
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
		case 2:
			f.jobs[i] = CronJobView{ID: f.jobs[i].ID, Name: f.jobs[i].Name, Spec: f.jobs[i].Spec, Prompt: f.jobs[i].Prompt, Enabled: true, Kind: "shell",
				Machine: longName(i)[:40], State: []string{"unknown", "not placed", "waiting", "held", "running"}[i/3%5],
				Note: longName(i)[:40] + " is offline since 2026-09-28 03:00", LastRun: "2026-09-28 03:00", LastStatus: "missed",
				LastError: "missed 1 run, due 2026-09-28 03:00: the machine was paused"}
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
		`<a class="btn sm" href="/cron?job=j1" data-on:click__prevent="@get(el.href, {retryMaxCount:0})">Edit</a>`,
		`<a class="btn sm" href="/cron?job=j2"`, `<a class="btn sm" href="/cron?job=bare3"`, `<div id="jobs-edit"></div>`,
		`<summary>Permissions</summary>`, `<option value="">Default: Deny</option>`, `<option value="category.exec=allow">Allow</option>`, `<option value="none">No fleet machine</option>`,
		`<option id="own-group:web-servers" value="group:web-servers">web-servers (group)</option>`, `Fleet machines <span class="dim">Default: no fleet machine</span>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the page is missing %q", want)
		}
	}
	for _, gone := range []string{"While this is off", "Tick the", "What you type here", "old-box", `name="exec"`, `value="category.sandbox=allow"`} {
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
	if strings.Contains(plain, "Defaults for jobs") || strings.Contains(plain, ">Permissions<") || strings.Contains(plain, "cronperms") || !strings.Contains(plain, `name="exec"`) {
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
		`<option value="m00000000000000a1">mac-studio</option>`, `<option value="group:web-servers">web-servers (group)</option>`, `No fleet machine.`,
		`<p>Every job that uses the default list can then work on what you add, with nobody watching. Each machine&#39;s own settings still apply.</p>`, `>Done</a>`,
	} {
		if !strings.Contains(popup, want) {
			t.Errorf("the defaults popup is missing %q:\n%s", want, popup)
		}
	}
	if strings.Contains(popup, ">Default<") || strings.Contains(popup, ">Default:") || strings.Contains(popup, "Use the defaults") || strings.Contains(popup, "old-box") || strings.Contains(popup, `value="category.sandbox"`) {
		t.Errorf("the defaults popup offers Default, a machine that left the fleet, or a form for a fixed setting:\n%s", popup)
	}
	if n := strings.Count(popup, ">Ask<"); n != 4 {
		t.Errorf("Ask shows %d times, want 4: once for each rule about your agent, never for a job's setting (a job has nobody to ask)", n)
	}

	rec := sendForm(s.Handler(), http.MethodGet, "/cron?job=j1", nil, datastar)
	body := rec.Body.String()
	for _, want := range []string{
		`data: elements <div id="jobs-edit">`, `id="jobs-edit-head">Edit nightly</div>`,
		`<button type="button" class="btn sm on" disabled aria-pressed="true">Default: Deny</button>`,
		`<button type="button" class="btn sm on" disabled aria-pressed="true">Default: Allow</button>`,
		`<input type="hidden" name="job" value="j1">`, `<p>This job can then change things without asking you, even while nobody is watching.</p>`,
		`<button type="button" class="btn sm" disabled>Use the defaults</button>`,
		`<div class="perm-text"><b>Fleet machines</b></div>`, `<button type="button" class="btn sm on" disabled aria-pressed="true">Default</button>`,
		`<p>This job can then work on what you add, with nobody watching. Each machine&#39;s own settings still apply.</p>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("a job's popup is missing %q:\n%s", want, body)
		}
	}
	if rec.Header().Get("Content-Type") != "text/event-stream" || strings.Contains(body, `id="jobs-body"`) || strings.Contains(body, "What your agent may schedule") {
		t.Errorf("a tap on Permissions answers with the popup alone, and a job's has no agent rules:\n%s", body)
	}
	body = sendForm(s.Handler(), http.MethodGet, "/cron?job=j2", nil, datastar).Body.String()
	if !strings.Contains(body, `id="jobs-edit-head">Edit sweep</div>`) || !strings.Contains(body, `aria-label="Run commands"`) ||
		strings.Contains(body, "Make changes") || strings.Contains(body, "Change files") || strings.Contains(body, "Fleet machines") {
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
		rec := sendForm(s.Handler(), http.MethodPost, "/cron/permission", f.asShown(v), set)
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
		{"job=j1&category=fleet&mode=unset&confirm=yes", "nightly follows the default list of fleet machines.", `id="jobs-edit-head">Edit nightly`},
		{"job=j2&category=category.exec&mode=allow&confirm=yes", "Run commands: Allow for sweep.", `id="jobs-edit-head">Edit sweep`},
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

func TestCronPerms_FleetMachines(t *testing.T) {
	f := twoJobs()
	s := cronPermsServer(f)
	post := func(form string) (int, string) {
		v, _ := url.ParseQuery(form)
		rec := sendForm(s.Handler(), http.MethodPost, "/cron/fleet", f.asShown(v), inPlace)
		return rec.Code, rec.Body.String()
	}
	if code, _ := post("action=add&target=m00000000000000a1"); code != http.StatusPreconditionRequired || f.said() != "" {
		t.Fatalf("adding a machine without its confirm step = %d, calls %q; want 428 and none", code, f.said())
	}
	for _, c := range []struct{ form, toast, shows string }{
		{"action=add&confirm=yes&target=m00000000000000a1&target=group:web-servers", "Added to the default list: mac-studio, web-servers.", `<span class="dim">Fleet machines</span> <span>mac-studio, web-servers</span>`},
		{"job=j1&action=add&confirm=yes&target=m00000000000000b2", "Added to nightly&#39;s list: build-box.", `reaches mac-studio, web-servers, build-box`},
		{"action=remove&target=group:web-servers", "Taken out of the default list: web-servers.", `<span class="dim">Fleet machines</span> <span>mac-studio</span></div>`},
		{"job=j1&action=remove&target=m00000000000000a1", "Taken out of nightly&#39;s list: mac-studio.", `reaches web-servers, build-box`},
	} {
		code, body := post(c.form)
		if code != http.StatusOK || !strings.Contains(body, `<span class="toast-text">`+c.toast+`</span>`) || !strings.Contains(body, c.shows) || !strings.Contains(body, `<div class="modal" role="dialog"`) {
			t.Errorf("%s = %d, want the toast %q and %q on the page, the popup still open:\n%s", c.form, code, c.toast, c.shows, body)
		}
	}
	want := `fleet "" m00000000000000a1,group:web-servers; fleet "j1" m00000000000000a1,group:web-servers,m00000000000000b2; fleet "" m00000000000000a1; fleet "j1" group:web-servers,m00000000000000b2`
	if f.said() != want {
		t.Errorf("the control was called with\n%s\nwant\n%s (a job on the default list starts its own from a copy of it)", f.said(), want)
	}
	if _, body := post("job=j1&action=remove&target=group:web-servers"); !strings.Contains(body, `<span class="c-open">Default</span>`) ||
		!strings.Contains(body, "This job then follows the default list, which is mac-studio now.") {
		t.Errorf("a job with its own list is offered the default's, by what it holds:\n%s", body)
	}
	many := url.Values{"action": {"add"}, "confirm": {"yes"}}
	for i := range maxCronTargets + 1 {
		many.Add("target", fmt.Sprintf("m%016x", i))
	}
	for form, alert := range map[string]string{
		"action=add&confirm=yes&target=m00000000000000c3":             cronTargetBad,
		"action=add&confirm=yes&target=m0000000000000fff":             cronTargetBad,
		"action=add&confirm=yes&target=" + url.QueryEscape(injection): cronTargetBad,
		"action=remove&target=m00000000000000b2":                      cronTargetBad,
		"action=add&confirm=yes":                                      cronTargetsNone,
		many.Encode():                                                 cronTargetsNone,
		"action=purge&confirm=yes&target=m00000000000000a1":           cronSetBad,
		"action=purge&confirm=yes&target=m0000000000000fff":           cronSetBad,
		"job=j2&action=add&confirm=yes&target=group:web-servers":      cronNoSetting,
		"job=gone&action=remove&target=group:web-servers":             cronGone,
	} {
		before := f.said()
		if _, body := post(form); !strings.Contains(body, `role="alert"><span class="toast-text">`+html.EscapeString(alert)) || f.said() != before {
			t.Errorf("%s: want the alert %q and no call (%q):\n%s", form, alert, f.said(), body)
		}
	}
	if _, body := post("action=add&confirm=yes&target=m00000000000000b2&target=m00000000000000b2"); !strings.Contains(body, "Added to the default list: build-box.") ||
		!strings.HasSuffix(f.said(), `; fleet "" m00000000000000a1,m00000000000000b2`) {
		t.Errorf("a machine sent twice is added, and named, once: %q\n%s", f.said(), body)
	}
	f.set(func() {
		f.view.Choices = nil
		for i := range maxCronTargets + 1 {
			f.view.Choices = append(f.view.Choices, CronTarget{ID: fmt.Sprintf("m%016x", i), Name: fmt.Sprintf("box-%d", i)})
		}
		f.view.Fleet.Targets = slices.Clone(f.view.Choices[:maxCronTargets])
	})
	before := f.said()
	if _, body := post("action=add&confirm=yes&target=" + f.view.Choices[maxCronTargets].ID); !strings.Contains(body, cronTargetsMany) || f.said() != before {
		t.Errorf("one more than %d: want the alert %q and no call (%q):\n%s", maxCronTargets, cronTargetsMany, f.said(), body)
	}
	f.set(func() { f.err = errors.New("config.json is locked") })
	if _, body := post("action=remove&target=" + f.view.Choices[0].ID); !strings.Contains(body, html.EscapeString(cronFleetFailed)) || strings.Contains(body, "locked") {
		t.Errorf("a failed change: want the plain alert, not the control's words:\n%s", body)
	}
}

func TestCronPerms_AChangeDropsWhatLeftTheFleet(t *testing.T) {
	f := twoJobs()
	f.view.Fleet.Targets = []CronTarget{f.view.Choices[3], f.view.Choices[0], f.view.Choices[1], {ID: "m00000000000000d4", Gone: true}}
	s := cronPermsServer(f)
	page := get(t, s, "/cron?defaults=1").Body.String()
	if !strings.Contains(page, `<span class="nm">old-box</span> <span class="dim">no longer in the fleet</span>`) || !strings.Contains(page, `<span class="nm">m00000000000000d4</span>`) {
		t.Fatalf("a machine that left the fleet is not marked in the list:\n%s", page)
	}
	rec := sendForm(s.Handler(), http.MethodPost, "/cron/fleet", url.Values{"action": {"remove"}, "target": {"m00000000000000a1"}}, inPlace)
	if !strings.Contains(rec.Body.String(), "Taken out of the default list: mac-studio.") || f.said() != `fleet "" m00000000000000b2` {
		t.Errorf("taking one machine out: %q, want the list without it and without the one that left the fleet:\n%s", f.said(), rec.Body)
	}
	f.set(func() { f.view.Fleet.Targets = []CronTarget{f.view.Choices[3]} })
	rec = sendForm(s.Handler(), http.MethodPost, "/cron/fleet", url.Values{"action": {"remove"}, "target": {"m00000000000000c3"}}, inPlace)
	if !strings.Contains(rec.Body.String(), "Taken out of the default list: old-box.") || !strings.HasSuffix(f.said(), `; fleet "" `) {
		t.Errorf("the departed machine itself can be taken out: %q\n%s", f.said(), rec.Body)
	}
}

type meetingCron struct {
	*fakeCronPerms
	meet chan struct{}
}

func (m meetingCron) Permissions() CronPermsView {
	v := m.fakeCronPerms.Permissions()
	select {
	case m.meet <- struct{}{}:
	case <-m.meet:
	case <-time.After(300 * time.Millisecond):
	}
	return v
}

func TestCronPerms_TwoFleetChangesAtOnceBothHold(t *testing.T) {
	f := twoJobs()
	f.view.Fleet.Targets = slices.Clone(f.view.Choices[:3])
	h := cronPermsServer(meetingCron{f, make(chan struct{})}).Handler()
	var wg sync.WaitGroup
	for _, id := range []string{"m00000000000000a1", "m00000000000000b2"} {
		wg.Go(func() {
			sendForm(h, http.MethodPost, "/cron/fleet", url.Values{"action": {"remove"}, "target": {id}}, inPlace)
		})
	}
	wg.Wait()
	if got := f.view.Fleet.Targets; len(got) != 1 || got[0].ID != "group:web-servers" {
		t.Errorf("two machines taken out at the same moment left %+v, want only the group (calls %q)", got, f.said())
	}
}

func TestCronPerms_SignedInBrowserOnly(t *testing.T) {
	c := installCapture(t)
	f := twoJobs()
	s := withSession(New(Config{Addr: "example.com", Auth: "s3cret"}, nil, nil, nil, nil, nil))
	s.SetCron(f)
	h := s.served()
	form := url.Values{"category": {CronKeyRun}, "mode": {"deny"}}
	for route, v := range map[string]url.Values{"/cron/permission": form, "/cron/fleet": {"action": {"remove"}, "target": {"group:web-servers"}},
		"/cron/add": {"spec": {"@daily"}, "prompt": {"report"}, "set": {"execute=allow"}}, "/cron/add?x=1": {"spec": {"@daily"}, "prompt": {"report"}, "target": {"m00000000000000a1"}},
		"/cron/add?x=2": {"spec": {"@daily"}, "prompt": {"report"}, "set": {"nope=allow"}},
		"/cron/add?x=3": {"spec": {"@daily"}, "prompt": {"uptime"}, "kind": {"shell"}, "machine": {"m00000000000000a1"}}} {
		if rec := sendForm(h, http.MethodPost, route, v, bearer("s3cret")); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), cronSignIn) {
			t.Errorf("%s with the key alone = %d %q, want 403 and the reason", route, rec.Code, rec.Body)
		}
	}
	if n := c.countSecurity("reason=scheduled", "route=POST"); n != 6 || f.said() != "" || f.addCalls != 0 {
		t.Errorf("the refusals are recorded %d times, want 6, the control was called with %q and %d jobs were added: %q", n, f.said(), f.addCalls, c.security())
	}
	added := func(v url.Values, as func(*http.Request)) CronAddSpec {
		t.Helper()
		n := len(f.added)
		if rec := sendForm(h, http.MethodPost, "/cron/add", v, as); rec.Code != http.StatusSeeOther || len(f.added) != n+1 {
			t.Fatalf("adding %v = %d, %d jobs added, want 303 and one", v, rec.Code, len(f.added)-n)
		}
		return f.added[n]
	}
	plain := url.Values{"spec": {"@daily"}, "prompt": {"report"}, "set": {""}}
	if got := added(url.Values{"spec": {"@daily"}, "prompt": {"report"}, "exec": {"true"}, "kind": {"shell"}}, bearer("s3cret")); got.Set[CronKeyChanges] != "allow" || got.Set[CronKeyIrreversible] != "deny" || !got.OwnFleet || got.Fleet != nil {
		t.Errorf("the key can still add what it could before this page had settings: %+v", got)
	}
	if got := added(plain, bearer("s3cret")); got.Set[CronKeyChanges] != "deny" || got.Set[CronKeyIrreversible] != "deny" || !got.OwnFleet || got.Fleet != nil {
		t.Errorf("a job added with the key alone has its own values, as it always had (no changes, nothing irreversible, no machine), not the defaults': %+v", got)
	}
	if got := added(plain, from("http://example.com")); len(got.Set) != 0 || got.OwnFleet {
		t.Errorf("the same form in a signed-in browser follows the defaults: %+v", got)
	}
	if got := added(url.Values{"spec": {"@daily"}, "prompt": {"uptime"}, "kind": {"shell"}, "machine": {"m00000000000000a1"}}, from("http://example.com")); got.Machine != "m00000000000000a1" {
		t.Errorf("a machine named in a signed-in browser did not reach the control: %+v", got)
	}
	if rec := sendForm(h, http.MethodPost, "/cron/permission", form, from("http://example.com")); rec.Code != http.StatusSeeOther || f.said() != `set "" category.exec=deny` {
		t.Errorf("the page's own form in a signed-in browser = %d, calls %q", rec.Code, f.said())
	}
}

func TestCronPerms_AddWithItsOwnSettings(t *testing.T) {
	f := twoJobs()
	s := cronPermsServer(f)
	add := func(form string) (*httptest.ResponseRecorder, CronAddSpec) {
		v, _ := url.ParseQuery("spec=@daily&prompt=report&" + form)
		rec := sendForm(s.Handler(), http.MethodPost, "/cron/add", v, inPlace)
		f.mu.Lock()
		defer f.mu.Unlock()
		if len(f.added) == 0 {
			return rec, CronAddSpec{}
		}
		return rec, f.added[len(f.added)-1]
	}
	if _, got := add("set=&set=&set="); len(got.Set) != 0 || got.OwnFleet || got.Fleet != nil {
		t.Errorf("a job added with every box at Default has settings of its own: %+v", got)
	}
	_, got := add("set=execute=allow&set=&set=category.write=deny&target=m00000000000000b2&target=group:web-servers&target=group:web-servers")
	if fmt.Sprint(got.Set) != "map[category.write:deny execute:allow]" || !got.OwnFleet || fmt.Sprint(got.Fleet) != "[m00000000000000b2 group:web-servers]" {
		t.Errorf("own settings reached the control as %+v", got)
	}
	if _, got = add("set=&target=none"); !got.OwnFleet || len(got.Fleet) != 0 {
		t.Errorf("No fleet machine is a list of the job's own, with nothing in it: %+v", got)
	}
	for _, where := range []string{"kind=shell", "kind=shell&machine=m00000000000000a1", "kind=prompt&machine=m00000000000000a1"} {
		n := f.addCalls
		if _, got = add(where + "&set=category.exec=allow&set=execute=allow&target=m00000000000000b2"); f.addCalls != n+1 || len(got.Set) != 0 || got.OwnFleet || got.Fleet != nil {
			t.Errorf("%s: the page hides Permissions, yet what was picked there reached the control: %+v", where, got)
		}
	}
	rec := sendForm(s.Handler(), http.MethodPost, "/cron/permission", url.Values{"category": {CronKeyChanges}, "mode": {"allow"}, "confirm": {"yes"}}, inPlace)
	if _, own, _ := strings.Cut(rec.Body.String(), `id="jobs-own"`); !strings.Contains(own, `<option value="">Default: Allow</option>`) {
		t.Errorf("a change to a default redraws what the add form says it is:\n%s", rec.Body)
	}
	n := f.addCalls
	for form, alert := range map[string]string{
		"set=execute=ask":                                 cronSetBad,
		"set=nope=allow":                                  cronSetBad,
		"set=agent.host=allow":                            cronSetBad,
		"set=category.sandbox=allow":                      cronSetBad,
		"set=allow":                                       cronSetBad,
		"set=" + url.QueryEscape(injection+"=allow"):      cronSetBad,
		"target=none&target=group:web-servers":            cronNoneAndSome,
		"target=m00000000000000c3":                        cronTargetBad,
		"target=nope":                                     cronTargetBad,
		"target=":                                         cronTargetBad,
		"machine=group:web-servers":                       cronTargetBad,
		"machine=m00000000000000c3":                       cronTargetBad,
		"machine=mac-studio":                              cronTargetBad,
		strings.Repeat("set=execute=deny&", maxCronSet+1): cronSetBad,
		strings.Repeat("target=group:web-servers&", maxCronTargets+1): cronTargetsMany,
	} {
		if rec, _ := add(form); !strings.Contains(rec.Body.String(), `role="alert"><span class="toast-text">`+html.EscapeString(alert)) || f.addCalls != n {
			t.Errorf("%s: want the alert %q and no job added (%d):\n%s", form, alert, f.addCalls-n, rec.Body)
		}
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
	if strings.Contains(body, `class="cronfact"`) || strings.Contains(body, `class="modal"`) || strings.Contains(body, ">Edit<") || strings.Contains(body, ">Permissions<") || strings.Contains(body, `id="jobs-own"`) {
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

func TestCronPerms_FleetThatCannotBeRead(t *testing.T) {
	c := installCapture(t)
	f := twoJobs()
	f.view.FleetErr, f.view.Choices = errors.New(rawStoreClosed), nil
	f.jobs[0].Fleet.Targets = []CronTarget{{ID: "group:web-servers", Name: "web-servers", Group: true, Gone: true}}
	s := cronPermsServer(f)
	banner := `<div class="banner err" role="alert">` + html.EscapeString(cronFleetBroken) + `</div>`
	for _, page := range []string{"/cron?defaults=1", "/cron?job=j1"} {
		body := get(t, s, page).Body.String()
		_, popup, _ := strings.Cut(body, `id="jobs-edit"`)
		if !strings.Contains(popup, banner) || !strings.Contains(popup, "<b>Run commands</b>") || strings.Contains(popup, "Take out") || strings.Contains(body, rawStoreClosed) {
			t.Errorf("%s: want the settings, and the plain banner in place of the list:\n%s", page, body)
		}
	}
	if !c.has("2201 ", "action=cron fleet list") {
		t.Errorf("the reason isn't logged: %q", c.lines())
	}
	post := func(path, form string) string {
		v, _ := url.ParseQuery(form)
		return sendForm(s.Handler(), http.MethodPost, path, v, inPlace).Body.String()
	}
	alert := `role="alert"><span class="toast-text">` + html.EscapeString(cronFleetBroken)
	for _, form := range []string{"job=j1&action=remove&target=group:web-servers", "action=add&confirm=yes&target=m00000000000000a1"} {
		if body := post("/cron/fleet", form); !strings.Contains(body, alert) || f.said() != "" {
			t.Errorf("%s: want the alert and no call, got %q:\n%s", form, f.said(), body)
		}
	}
	post("/cron/permission", "category="+CronKeyRun+"&mode=deny")
	post("/cron/permission", "category=agent.host&mode=deny")
	if got := f.said(); !strings.Contains(got, CronKeyRun+"=deny") || !strings.Contains(got, "agent.host") {
		t.Errorf("a kind of action and a rule about the agent were not set: %q", got)
	}
}
