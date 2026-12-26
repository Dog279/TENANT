package main

import (
	"context"
	"errors"
	"strings"
	"testing"

	"tenant/internal/control"
	croneng "tenant/internal/cron"
	"tenant/internal/dashboard"
	cronp "tenant/internal/plugins/cron"
)

func words(s string) *string { return &s }

func TestThePersonEditsAJobTheAgentMayNot(t *testing.T) {
	l := newCronSetLab(t, croneng.JobDef{ID: "j1", Name: "nightly", Improve: croneng.ImproveAsk, Data: croneng.DataExternal, UseDefault: []string{croneng.SettingFleet}, Permissions: map[string]string{catWrite: croneng.ModeDeny}})
	l.set("j1", cronPermStarts, "outside")
	if _, _, err := l.m.engine.SetEnabled("j1", false); err != nil {
		t.Fatal(err)
	}
	was, _ := l.m.job("j1")
	l.ev.clear()
	if _, err := l.m.EditJob(context.Background(), l.seen("j1"), cronp.Edit{Prompt: words("the agent's text")}); err == nil || !strings.Contains(err.Error(), "a power only they give") {
		t.Errorf("the agent's edit: %v", err)
	}
	l.records()
	cronAgentOpen(l)
	call, _ := cronToolsOn(l, control.ApproveOnce)
	if out := call(operatorCtx(), "cron_edit", `{"id":"j1","prompt":"the agent's text"}`); !strings.Contains(out, "a power only they give") {
		t.Errorf("the agent's cron_edit: %q", out)
	}
	l.ev.clear()
	a := dashCron{l.m}
	const by = " actor=operator surface=dashboard"
	for _, c := range []struct {
		edit dashboard.CronJobEdit
		want string
	}{
		{dashboard.CronJobEdit{Prompt: words("line one\nline two PRIVATE")}, "security/4702 job=nightly id=j1 state=edited (prompt)" + by},
		{dashboard.CronJobEdit{Spec: words("@every 1h"), TZ: words("Europe/Oslo")}, "security/4702 job=nightly id=j1 state=edited (schedule, timezone)" + by},
		{dashboard.CronJobEdit{Name: words("mail")}, "security/4702 job=mail id=j1 state=edited (name)" + by},
	} {
		if err := a.Edit("j1", l.shown("j1"), c.edit); err != nil {
			t.Fatal(err)
		}
		l.records(c.want)
	}
	if err := a.Edit("j1", l.shown("j1"), dashboard.CronJobEdit{Name: words("mail")}); err != nil {
		t.Errorf("the same name again: %v", err)
	}
	l.records()
	now, err := l.m.job("j1")
	if err != nil {
		t.Fatal(err)
	}
	want := was.JobDef
	want.Prompt, want.Spec, want.TZ, want.Name = "line one\nline two PRIVATE", "@every 1h", "Europe/Oslo", "mail"
	wantSame(t, "the job after the edits: its text, schedule, zone and name moved and nothing else did", now.JobDef, want)
	if saved := l.file().Jobs[0]; saved.Prompt != want.Prompt || saved.TZ != want.TZ || saved.Name != "mail" || !saved.Outside || saved.Improve != want.Improve || saved.Data != want.Data || saved.Enabled {
		t.Errorf("config.json holds %+v", saved)
	}
}

func TestAnEditThatDoesNotReadChangesNothing(t *testing.T) {
	f := wiredLab(t)
	web := f.machine("web1", false)
	l := newCronSetLab(t, croneng.JobDef{ID: "j1", Name: "nightly"})
	a := dashCron{l.m}
	if err := a.Add(dashboard.CronAddSpec{Name: "disk", Spec: "@daily", Prompt: "df -h", Kind: "shell", Machine: web.id}); err != nil {
		t.Fatal(err)
	}
	far := ""
	for _, j := range l.m.engine.List() {
		if j.Machine != "" {
			far = j.ID
		}
	}
	before := l.file()
	l.ev.clear()
	for _, c := range []struct {
		name, id string
		edit     dashboard.CronJobEdit
		plain    string
	}{
		{"a bad schedule", "j1", dashboard.CronJobEdit{Spec: words("every tuesday"), Name: words("x")}, ""},
		{"a bad time zone", "j1", dashboard.CronJobEdit{TZ: words("Mars/Base")}, ""},
		{"no text", "j1", dashboard.CronJobEdit{Prompt: words(" ")}, ""},
		{"a job that is gone", "gone", dashboard.CronJobEdit{Name: words("x")}, ""},
		{"a text over the limit", "j1", dashboard.CronJobEdit{Prompt: words(strings.Repeat("x", 8193))}, "The job's prompt is 8193 bytes; at most 8192."},
		{"a destructive command on a machine", far, dashboard.CronJobEdit{Prompt: words("rm -rf /")}, "The command looks destructive"},
	} {
		err := a.Edit(c.id, l.shown(c.id), c.edit)
		var plain dashboard.PlainError
		if err == nil || errors.As(err, &plain) != (c.plain != "") || !strings.HasPrefix(string(plain), c.plain) {
			t.Errorf("%s: %T %v, want the page's words %q", c.name, err, err, c.plain)
		}
	}
	wantSame(t, "config.json after refused edits", l.file(), before)
	l.records()
	if err := a.Add(dashboard.CronAddSpec{Spec: "@daily", Prompt: strings.Repeat("x", 8193), Kind: "prompt"}); err != dashboard.PlainError("The job's prompt is 8193 bytes; at most 8192.") {
		t.Errorf("a new job over the limit: %v", err)
	}
	if err := a.Edit(far, l.shown(far), dashboard.CronJobEdit{Prompt: words("df -a")}); err != nil {
		t.Errorf("a command on a machine: %v", err)
	}
	if j, _ := l.m.job(far); j.Prompt != "df -a" || j.Machine != web.id {
		t.Errorf("the machine's job is %+v", j.JobDef)
	}
}

func TestAnEditedJobKeepsItsRunsAndItsSwitch(t *testing.T) {
	l := newCronRunLab(t, croneng.JobDef{ID: "s1", Kind: croneng.KindShell, Prompt: "echo one"})
	m := newCronManager(context.Background(), l.engine, l.gate, nil)
	l.run("s1")
	was, _ := m.job("s1")
	if err := (dashCron{m}).Edit("s1", cronSeenKey(was), dashboard.CronJobEdit{Prompt: words("echo two")}); err != nil {
		t.Fatal(err)
	}
	j, err := m.job("s1")
	if err != nil || j.Runs != 1 || j.LastRun.IsZero() || len(l.engine.History()) != 1 || l.engine.History()[0].JobID != "s1" {
		t.Errorf("after the edit (%v) the job has %d runs, history %+v", err, j.Runs, l.engine.History())
	}
	l.gate.set(false)
	if got := l.run("s1"); got != errCronSwitchOff.Error() {
		t.Errorf("an edited command with the switch off: %q", got)
	}
	l.gate.set(true)
	if rec, err := l.engine.RunNow(context.Background(), "s1"); err != nil || strings.TrimSpace(rec.Summary) != "two" {
		t.Errorf("the edited command ran as %+v %v", rec, err)
	}
}

func TestCronEditCommand(t *testing.T) {
	l := newCronSetLab(t, croneng.JobDef{ID: "j1", Name: "nightly"})
	l.set("j1", cronPermStarts, "outside")
	l.ev.clear()
	ctl := tuiCron{l.m}
	for _, c := range []struct{ field, text, says string }{
		{"prompt", `echo "a  b"`, "cron: j1 prompt changed — next run "},
		{"schedule", "0 9 * * 1-5", "cron: j1 schedule changed — next run "},
		{"tz", "UTC", "cron: j1 timezone changed — next run "},
		{"tz", "Default", "cron: j1 timezone changed — next run "},
		{"name", "the mail", "cron: j1 name changed — next run "},
		{"name", "none", "cron: j1 name changed — next run "},
		{"name", "none", "cron: j1 already has that, nothing changed"},
	} {
		if got, err := ctl.CronEdit("j1", c.field, c.text); err != nil || !strings.HasPrefix(got, c.says) {
			t.Errorf("%s %s: %q %v, want %q", c.field, c.text, got, err, c.says)
		}
	}
	l.records("security/4702 job=nightly id=j1 state=edited (prompt) actor=operator surface=tui",
		"security/4702 job=nightly id=j1 state=edited (schedule) actor=operator surface=tui",
		"security/4702 job=nightly id=j1 state=edited (timezone) actor=operator surface=tui",
		"security/4702 job=nightly id=j1 state=edited (timezone) actor=operator surface=tui",
		"security/4702 job=the mail id=j1 state=edited (name) actor=operator surface=tui",
		"security/4702 job=j1 id=j1 state=edited (name) actor=operator surface=tui")
	if j := l.file().Jobs[0]; j.Prompt != `echo "a  b"` || j.Spec != "0 9 * * 1-5" || j.TZ != "" || j.Name != "" || !j.Outside {
		t.Errorf("config.json holds %+v", j)
	}
	for _, c := range [][3]string{{"j1", "prompt", " "}, {"", "", ""}, {"j1", "kind", "shell"}} {
		if _, err := ctl.CronEdit(c[0], c[1], c[2]); err == nil || err.Error() != cronEditUsage {
			t.Errorf("%q: %v, want the usage", c, err)
		}
	}
	if _, err := ctl.CronEdit("j1", "schedule", "moon"); err == nil {
		t.Error("a schedule that does not read was taken")
	}
}
