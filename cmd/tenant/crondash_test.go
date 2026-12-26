package main

import (
	"errors"
	"html"
	"net/http"
	"net/http/httptest"
	stdreflect "reflect"
	"slices"
	"strings"
	"testing"

	"tenant/internal/approval"
	"tenant/internal/config"
	croneng "tenant/internal/cron"
	"tenant/internal/dashboard"
	"tenant/internal/fleet"
)

func dashCronRows(modes, own map[string]string) []dashboard.CronSetting {
	out := []dashboard.CronSetting{{Key: "execute", Mode: modes["execute"], Own: own["execute"]}}
	for _, cat := range approval.Categories {
		key, plain := "category."+cat, approval.CategoryPlain[cat]
		_, settable := cronFirstModes[cat]
		out = append(out, dashboard.CronSetting{Key: key, Title: plain.Title, Can: plain.Can, Mode: modes[cat], Own: own[cat], Fixed: !settable})
	}
	return out
}

func dashJobRows(modes, own map[string]string) []dashboard.CronSetting {
	out := dashCronRows(modes, own)
	for i, st := range out {
		if croneng.JobOnly(strings.TrimPrefix(st.Key, "category.")) {
			out[i].Fixed, out[i].JobOnly = false, true
		}
	}
	return append(out, dashboard.CronSetting{Key: "starts", Title: "Starts", Mode: "deny", JobOnly: true})
}

func dashCronModes(changes map[string]string) map[string]string {
	out := map[string]string{
		"execute": "deny", "exec": "allow", "write": "allow", "destructive": "deny", "web": "allow", "send": "allow",
		"egress": "allow", "mcp": "deny", "sandbox": "deny", "computer": "deny",
	}
	for k, v := range changes {
		out[k] = v
	}
	return out
}

func wantSame(t *testing.T, what string, got, want any) {
	t.Helper()
	if !stdreflect.DeepEqual(got, want) {
		t.Errorf("%s:\n%+v\nwant\n%+v", what, got, want)
	}
}

func TestDashCronShowsTheSettings(t *testing.T) {
	f := wiredLab(t)
	web, build, old := f.machine("web1", false), f.machine("build1", false), f.machine("old1", false)
	f.enroll("new1", fleet.Reported{})
	f.must("pause", "web1")
	f.must("revoke", "old1", "--keep-scheme")
	if _, err := defaultFleet.CreateGroup("lab"); err != nil {
		t.Fatal(err)
	}
	l := newCronSetLab(t,
		croneng.JobDef{ID: "follows", UseDefault: []string{croneng.SettingExec, croneng.SettingFleet}},
		croneng.JobDef{ID: "own", Exec: true, Fleet: []string{old.id, "group:lab", "group:moon"}, Permissions: map[string]string{"write": "deny", "destructive": "allow", "computer": "allow"}},
		croneng.JobDef{ID: "sweep", Kind: croneng.KindShell, Permissions: map[string]string{"exec": "deny"}},
	)
	l.set("", "category.send", "deny")
	l.set("", "fleet", "build1", "web1")
	reach := []dashboard.CronTarget{{ID: build.id, Name: "build1"}, {ID: web.id, Name: "web1"}}
	slices.SortFunc(reach, func(a, b dashboard.CronTarget) int { return strings.Compare(a.ID, b.ID) })

	v := dashCron{l.m}.Permissions()
	if v.Err != nil {
		t.Fatal(v.Err)
	}
	modes := dashCronModes(map[string]string{"send": "deny"})
	wantSame(t, "the defaults", v.Settings, dashCronRows(modes, nil))
	if fixed := slices.DeleteFunc(slices.Clone(v.Settings), func(st dashboard.CronSetting) bool { return !st.Fixed }); len(fixed) != 3 {
		t.Errorf("%d fixed settings, want 3: %+v", len(fixed), fixed)
	}
	wantSame(t, "the default list", v.Fleet, dashboard.CronFleetView{Targets: reach})
	wantSame(t, "what the agent may do", v.Agent, map[string]string{"agent.host": "ask", "agent.host_exec": "deny", "agent.fleet": "deny", "agent.fleet_exec": "deny"})
	wantSame(t, "the machines and groups to choose from", v.Choices, []dashboard.CronTarget{
		{ID: build.id, Name: "build1"}, {ID: web.id, Name: "web1"}, {ID: "group:lab", Name: "lab", Group: true},
	})

	jobs := dashCron{l.m}.Jobs()
	if len(jobs) != 3 {
		t.Fatalf("%d jobs, want 3", len(jobs))
	}
	wantSame(t, "a job on the defaults", jobs[0].Settings, dashJobRows(modes, nil))
	wantSame(t, "its machines", jobs[0].Fleet, &dashboard.CronFleetView{Targets: reach})
	own := map[string]string{"execute": "allow", "write": "deny", "destructive": "allow", "computer": "allow"}
	wantSame(t, "a job with its own values", jobs[1].Settings, dashJobRows(dashCronModes(map[string]string{"send": "deny", "execute": "allow", "write": "deny", "destructive": "allow", "computer": "allow"}), own))
	wantSame(t, "its own machines", jobs[1].Fleet.Own, true)
	left := map[string]dashboard.CronTarget{}
	for _, target := range jobs[1].Fleet.Targets {
		left[target.ID] = target
	}
	wantSame(t, "what is left of its list", left, map[string]dashboard.CronTarget{
		old.id:       {ID: old.id, Name: "old1", Gone: true},
		"group:lab":  {ID: "group:lab", Name: "lab", Group: true},
		"group:moon": {ID: "group:moon", Name: "moon", Group: true, Gone: true},
	})
	run := approval.CategoryPlain["exec"]
	wantSame(t, "a command job", jobs[2].Settings, []dashboard.CronSetting{{Key: "category.exec", Title: run.Title, Can: run.Can, Own: "deny", Mode: "deny"},
		{Key: "category.sandbox", Title: "Leave the sandbox", Can: approval.CategoryPlain["sandbox"].Can, Mode: "deny", JobOnly: true},
		{Key: "category.computer", Title: "Use the computer", Can: approval.CategoryPlain["computer"].Can, Mode: "deny", JobOnly: true, Fixed: true}, {Key: "starts", Title: "Starts", Mode: "deny", JobOnly: true}})
	if jobs[2].Fleet != nil {
		t.Errorf("a command job has a machine list: %+v", jobs[2].Fleet)
	}

	defaultFleet.LoadLayers(nil, []byte(`"not groups"`))
	v = dashCron{l.m}.Permissions()
	if v.Err != nil || v.FleetErr == nil || v.Choices != nil {
		t.Errorf("groups that cannot be read: %+v", v)
	}
	wantSame(t, "the defaults while the groups cannot be read", v.Settings, dashCronRows(modes, nil))
	wantSame(t, "what the agent may do while the groups cannot be read", len(v.Agent), 4)
}

func TestDashCronSetsWhatThePageSends(t *testing.T) {
	f := wiredLab(t)
	web := f.machine("web1", false)
	if _, err := defaultFleet.CreateGroup("lab"); err != nil {
		t.Fatal(err)
	}
	l := newCronSetLab(t, croneng.JobDef{ID: "j1", Name: "nightly", UseDefault: []string{croneng.SettingExec, croneng.SettingFleet}})
	a := dashCron{l.m}
	const by = " actor=operator surface=dashboard"
	const job = "security/4702 job=nightly id=j1 state="
	for _, c := range []struct {
		name        string
		do          func() error
		record      string
		id, setting string
		value       string
		own         bool
	}{
		{"changes allowed by default", func() error { return a.SetPermission("", "execute", "allow", "") }, "security/4706 setting=execute value=on was=off" + by, "", "execute", "on", false},
		{"changes denied by default", func() error { return a.SetPermission("", "execute", "deny", "") }, "security/4706 setting=execute value=off was=on" + by, "", "execute", "off", false},
		{"a default denied", func() error { return a.SetPermission("", "category.send", "deny", "") }, "security/4706 setting=send value=deny was=allow" + by, "", "category.send", "deny", false},
		{"a job's changes allowed", func() error { return a.SetPermission("j1", "execute", "allow", l.shown("j1")) }, job + "execute on" + by, "j1", "execute", "on", true},
		{"a job's own value", func() error { return a.SetPermission("j1", "category.write", "deny", l.shown("j1")) }, job + "write deny" + by, "j1", "category.write", "deny", true},
		{"a power given to one job", func() error { return a.SetPermission("j1", "category.sandbox", "allow", l.shown("j1")) }, job + "sandbox allow" + by, "j1", "category.sandbox", "allow", true},
		{"and taken back", func() error { return a.SetPermission("j1", "category.sandbox", "deny", l.shown("j1")) }, job + "sandbox deny" + by, "j1", "category.sandbox", "deny", false},
		{"a job started outside", func() error { return a.SetPermission("j1", "starts", "allow", l.shown("j1")) }, job + "starts outside" + by, "j1", "starts", "outside", true},
		{"and inside again", func() error { return a.SetPermission("j1", "starts", "deny", l.shown("j1")) }, job + "starts inside" + by, "j1", "starts", "inside", false},
		{"one setting back", func() error { return a.UseDefault("j1", "execute", l.shown("j1")) }, job + "execute follows the default" + by, "j1", "execute", "off", false},
		{"a default list", func() error { return a.SetFleet("", []string{web.id}, l.shown("")) }, "security/4706 setting=fleet value=" + web.id + " was=none" + by, "", "fleet", "web1", false},
		{"an own empty list", func() error { return a.SetFleet("j1", nil, l.shown("j1")) }, job + "fleet machines: " + by, "j1", "fleet", "none", true},
		{"an own list", func() error { return a.SetFleet("j1", []string{"group:lab"}, l.shown("j1")) }, job + "fleet machines: group:lab" + by, "j1", "fleet", "group lab", true},
		{"the list back", func() error { return a.UseDefault("j1", "fleet", l.shown("j1")) }, job + "fleet machines follow the default" + by, "j1", "fleet", "web1", false},
		{"everything back", func() error { return a.UseDefault("j1", "", l.shown("j1")) }, job + "back on the defaults" + by, "j1", "category.write", "allow", false},
		{"the default list emptied", func() error { return a.SetFleet("", nil, l.shown("")) }, "security/4706 setting=fleet value=none was=" + web.id + by, "", "fleet", "none", false},
		{"a rule about the agent", func() error { return a.SetAgentRule("agent.fleet_exec", "ask") }, "security/4706 setting=agent.fleet_exec value=ask was=deny" + by, "", "agent.fleet_exec", "ask", false},
	} {
		if err := c.do(); err != nil {
			t.Errorf("%s: %v", c.name, err)
		}
		l.records(c.record)
		if r := l.row(c.id, c.setting); r.Value != c.value || r.Own != c.own {
			t.Errorf("%s: %s shows %q, own %v; want %q, %v", c.name, c.setting, r.Value, r.Own, c.value, c.own)
		}
	}
	before := l.file()
	for name, do := range map[string]func() error{
		"changes set to ask":   func() error { return a.SetPermission("", "execute", "ask", "") },
		"a fixed kind":         func() error { return a.SetPermission("j1", "category.mcp", "allow", l.shown("j1")) },
		"a job that is gone":   func() error { return a.UseDefault("gone", "", l.shown("gone")) },
		"every job outside":    func() error { return a.SetPermission("", "starts", "allow", "") },
		"an unknown machine":   func() error { return a.SetFleet("j1", []string{"m0123456789abcdef"}, l.shown("j1")) },
		"a rule nobody has":    func() error { return a.SetAgentRule("agent.moon", "allow") },
		"a default of default": func() error { return a.UseDefault("", "execute", l.shown("")) },
	} {
		if err := do(); err == nil {
			t.Errorf("%s was not refused", name)
		}
	}
	l.records()
	wantSame(t, "config.json after refused changes", l.file(), before)
}

func TestDashCronAddStartsOnTheDefaults(t *testing.T) {
	f := wiredLab(t)
	web := f.machine("web1", false)
	l := newCronSetLab(t)
	a := dashCron{l.m}
	both := []string{croneng.SettingExec, croneng.SettingFleet}
	for _, c := range []struct {
		name   string
		spec   dashboard.CronAddSpec
		want   config.CronJob
		record string
	}{
		{"nothing own", dashboard.CronAddSpec{}, config.CronJob{Kind: "prompt", UseDefault: both}, "kind=prompt exec=false"},
		{"the key alone", dashboard.CronAddSpec{Set: map[string]string{"execute": "deny"}, OwnFleet: true}, config.CronJob{Kind: "prompt"}, "kind=prompt exec=false"},
		{"own kinds of action", dashboard.CronAddSpec{Set: map[string]string{"category.write": "deny", "category.destructive": "allow"}},
			config.CronJob{Kind: "prompt", UseDefault: both, Permissions: map[string]string{"write": "deny", "destructive": "allow"}},
			"kind=prompt exec=false permissions=destructive=allow,write=deny"},
		{"own changes and machines", dashboard.CronAddSpec{Kind: "prompt", Set: map[string]string{"execute": "allow"}, OwnFleet: true, Fleet: []string{web.id}},
			config.CronJob{Kind: "prompt", Exec: true, Fleet: []string{web.id}}, "kind=prompt exec=true fleet=" + web.id},
		{"a command", dashboard.CronAddSpec{Kind: "shell", OwnFleet: true, Fleet: []string{web.id},
			Set: map[string]string{"execute": "allow", "category.exec": "deny", "category.write": "deny"}},
			config.CronJob{Kind: "shell", Permissions: map[string]string{"exec": "deny"}}, "kind=shell exec=true permissions=exec=deny"},
		{"a plain command", dashboard.CronAddSpec{Kind: "shell"}, config.CronJob{Kind: "shell"}, "kind=shell exec=true"},
	} {
		c.spec.Name, c.spec.Spec, c.spec.Prompt = c.name, "@daily", "tidy up"
		if err := a.Add(c.spec); err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		jobs := l.file().Jobs
		got := jobs[len(jobs)-1]
		c.want.ID, c.want.Name, c.want.Spec, c.want.Prompt, c.want.Enabled = got.ID, c.name, "@daily", "tidy up", true
		wantSame(t, c.name, got, c.want)
		l.records("security/4701 job=" + c.name + " id=" + got.ID + " spec=@daily " + c.record + " actor=operator surface=dashboard")
	}
	n := len(l.file().Jobs)
	if err := a.Add(dashboard.CronAddSpec{Spec: "@daily", Prompt: "tidy up", OwnFleet: true, Fleet: []string{"m0123456789abcdef"}}); err == nil || len(l.file().Jobs) != n {
		t.Errorf("a job for a machine that is not there: %v, %d jobs, want %d", err, len(l.file().Jobs), n)
	}
}

func TestDashCronKeysAreTheManagersSettings(t *testing.T) {
	for page, manager := range map[string]string{
		dashboard.CronKeyChanges: cronPermExecute,
		dashboard.CronKeyFleet:   cronPermFleet,
		dashboard.CronKeyRun:     cronPermCategory + catExec,

		dashboard.CronKeyStarts:   cronPermStarts,
		dashboard.CronKeySandbox:  cronPermCategory + catSandbox,
		dashboard.CronKeyComputer: cronPermCategory + catComputer,
	} {
		if page != manager {
			t.Errorf("the page's key %q is the manager's %q", page, manager)
		}
	}
	l := newCronSetLab(t)
	srv := dashboard.New(dashboard.Config{}, nil, nil, nil, nil, nil)
	srv.SetCron(dashCron{l.m})
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/cron?defaults=1", nil))
	_, popup, _ := strings.Cut(rec.Body.String(), `id="jobs-edit"`)
	titles := []string{
		"Make changes",
		"A job on the computer running Tenant that makes no changes",
		"A job on the computer running Tenant that makes changes",
		"A job that uses a fleet machine and makes no changes",
		"A job that uses a fleet machine and makes changes",
	}
	for _, plain := range approval.CategoryPlain {
		titles = append(titles, plain.Title)
	}
	for _, title := range titles {
		if !strings.Contains(popup, "<b>"+html.EscapeString(title)+"</b>") {
			t.Errorf("the popup has no row %q:\n%s", title, popup)
		}
	}
}

func TestDashCronPlacesAJobOnAMachine(t *testing.T) {
	f := wiredLab(t)
	web := f.machine("web1", false)
	l := newCronSetLab(t)
	a := dashCron{l.m}
	for _, kind := range []string{"shell", ""} {
		if err := a.Add(dashboard.CronAddSpec{Spec: "@daily", Prompt: "uptime", Kind: kind, Machine: web.id}); err != nil {
			t.Fatalf("kind %q: %v", kind, err)
		}
	}
	for _, j := range l.m.engine.List() {
		if j.Machine != web.id || j.KindOf() != croneng.KindShell {
			t.Errorf("the job was not placed: %+v", j)
		}
	}
	err := a.Add(dashboard.CronAddSpec{Spec: "@daily", Prompt: "say hi", Kind: "prompt", Machine: web.id})
	want := dashboard.PlainError("A job on another machine runs a command there, since only this computer has a model to ask: make it a command.")
	if err != want {
		t.Errorf("a job for the agent on a machine: %T %v, want %v", err, err, want)
	}
	var plain dashboard.PlainError
	if err := a.Add(dashboard.CronAddSpec{Spec: "nope", Prompt: "uptime", Kind: "shell", Machine: web.id}); err == nil || errors.As(err, &plain) {
		t.Errorf("a schedule that does not read: %T %v, want an error the page words itself", err, err)
	}
	if n := len(l.m.engine.List()); n != 2 {
		t.Errorf("%d jobs, want 2", n)
	}
}
