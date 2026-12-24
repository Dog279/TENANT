package dashboard

import (
	"errors"
	"fmt"
	"html"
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
	v.Settings, v.Fleet.Targets = slices.Clone(v.Settings), slices.Clone(v.Fleet.Targets)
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
		`<strong>Defaults for jobs</strong>`,
		`<span class="dim">Make changes</span> <span class="act-errtag">Deny</span>`,
		`<span class="dim">Allowed</span> <span>Run commands, Change files, Send messages</span>`,
		`<span class="dim">Denied</span> <span>Irreversible actions, Leave the sandbox</span>`,
		`<span class="dim">Fleet machines</span> <span>no fleet machine</span>`,
		`<span>A job that uses a fleet machine and makes changes</span> <span class="act-errtag">Deny</span>`,
		`<span>A job on the computer running Tenant that makes no changes</span> <span class="risk">Ask</span>`,
		`runs on the computer running Tenant · reaches mac-studio, build-box</div>`, `<span class="tag">own settings</span>`,
		`runs on the computer running Tenant</div>`, `runs on build-box</div>`,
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
	if strings.Contains(plain, "Defaults for jobs") || !strings.Contains(plain, `name="exec"`) {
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

func TestCronPerms_SettingsThatCannotBeRead(t *testing.T) {
	c := installCapture(t)
	f := twoJobs()
	f.view.Err = errors.New(rawStoreClosed)
	body := get(t, cronPermsServer(f), "/cron").Body.String()
	if !strings.Contains(body, `<div class="banner err" role="alert">`+html.EscapeString(cronPermsBroken)+`</div>`) || strings.Contains(body, rawStoreClosed) {
		t.Errorf("settings that can't be read: want the plain banner without the control's words:\n%s", body)
	}
	if strings.Contains(body, `class="cronfact"`) {
		t.Errorf("settings that can't be read are shown all the same:\n%s", body)
	}
	if !c.has("2201 ", "action=cron settings") {
		t.Errorf("the reason isn't logged: %q", c.lines())
	}
}
