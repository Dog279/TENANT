package main

import (
	"slices"
	"strings"
	"testing"

	"tenant/internal/config"
	croneng "tenant/internal/cron"
	"tenant/internal/fleet"
	"tenant/internal/tui"
)

const cronDefaultsText = `Scheduled job defaults: a job follows each one unless it has its own value
  execute      off
  fleet        none
  exec         allow   run commands
  write        allow   change files
  destructive  deny    irreversible actions
  web          allow   act on websites
  send         allow   send messages
  egress       allow   share private data
  mcp          deny    connect remote services (fixed)
  sandbox      deny    leave the sandbox (fixed)
  computer     deny    use the computer (fixed)
What your agent may schedule
  host         ask     a job on this computer only, execute off
  host-exec    deny    a job on this computer only, execute on
  fleet        deny    a job that runs on or reaches a fleet machine, execute off
  fleet-exec   deny    a job that runs on or reaches a fleet machine, execute on
cron exec is OFF: no job executes, whatever these say (/cron exec on).
/cron defaults execute on|off · fleet <machine|group>...|none · set <category> allow|deny · agent <host|host-exec|fleet|fleet-exec> allow|ask|deny`

const cronJobText = `Job nightly (id j1), a prompt job
  execute      on      default
  fleet        group Lab, web1   its own
  exec         allow   default
  write        deny    its own
  destructive  deny    default
  web          allow   default
  send         allow   default
  egress       allow   default
  mcp          deny    fixed
  sandbox      deny    default
  computer     deny    default
  starts       inside   default
  improve      off
  data         internal
/cron job j1 prompt <text> · schedule <sched> · tz <zone>|default · name <text>|none · execute on|off|default · fleet <machine|group>...|none|default · set <category> allow|deny|default · starts inside|outside · improve off|ask|allow · data internal|external · reset`

const cronShellJobText = `Job backup (id s1), a shell job: it runs one command and has no execute or fleet setting
  exec         allow   default
  sandbox      deny    default
  computer     deny    fixed
  starts       inside   default
/cron job s1 prompt <command> · schedule <sched> · tz <zone>|default · name <text>|none · set exec allow|deny|default · set sandbox allow|deny · starts inside|outside · reset`

func TestCronPermsCommand(t *testing.T) {
	f := newFleetLab(t)
	f.master()
	f.confirm("web1", f.enroll("web1", fleet.Reported{}))
	if _, err := defaultFleet.CreateGroup("Lab"); err != nil {
		t.Fatal(err)
	}
	both := []string{croneng.SettingExec, croneng.SettingFleet}
	l := newCronSetLab(t, croneng.JobDef{ID: "j1", Name: "nightly", UseDefault: both}, croneng.JobDef{ID: "j2", UseDefault: both},
		croneng.JobDef{ID: "s1", Name: "backup", Kind: croneng.KindShell}, croneng.JobDef{ID: "own", Permissions: map[string]string{"write": "allow"}})
	l.m.execGate = &execGate{}
	ctl := tuiCron{l.m}
	says := func(line, want string) {
		t.Helper()
		if got, err := ctl.CronPerms(strings.Fields(line)); err != nil || got != want {
			t.Errorf("/cron %s: %v\n%s\nwant\n%s", line, err, got, want)
		}
	}
	const reach = " and no other fleet machine; each call is still checked by that machine's scheme, and unattended, ask means no"

	const got = "\n  the job: write the report"

	says("defaults", cronDefaultsText)
	says("job s1", cronShellJobText)
	placed := croneng.Job{JobDef: croneng.JobDef{ID: "far", Kind: croneng.KindShell, Machine: "m0000000000000001"}}
	if got := renderCronJob(cronJobPerms(placed)); !strings.Contains(got, "a shell job") || strings.Contains(got+errCronShellJob.Error(), "this computer") {
		t.Errorf("a job on a machine is said to run here:\n%s", got)
	}
	for _, c := range [][2]string{
		{"defaults execute on", "cron defaults: execute on — 2 job(s) follow it"},
		{"Defaults Fleet web1 lab", "cron defaults: fleet group Lab, web1 — 2 job(s) follow it"},
		{"defaults fleet none", "cron defaults: fleet none — 2 job(s) follow it"},
		{"defaults set write deny", "cron defaults: write deny — 2 job(s) follow it"},
		{"defaults set exec allow", "cron defaults: exec allow — 4 job(s) follow it"},
		{"defaults set Write allow", "cron defaults: write allow — 2 job(s) follow it"},
		{"defaults agent host-exec ask", "cron defaults: your agent may schedule host-exec: ask"},
		{"defaults agent host allow", "cron defaults: your agent may schedule host: allow"},
		{"job j2 execute off", "cron: j2 execute off (its own)"},
		{"job j2 execute default", "cron: j2 execute follows the default (now on)"},
		{"job j2 fleet web1", "cron: j2 may reach web1" + reach},
		{"job j2 fleet none", "cron: j2 reaches no fleet machine"},
		{"job j2 fleet default", "cron: j2 fleet follows the default (now none)"},
		{"job j2 set write block", "cron: j2 write deny (its own)"},
		{"job j2 set write default", "cron: j2 write follows the default (now allow)"},
		{"job j2 set web deny", "cron: j2 web deny (its own)"},
		{"job j2 reset", "cron: j2 is back on the defaults"},
		{"job s1 set exec deny", "cron: s1 exec deny (its own)"},
		{"job s1 set sandbox allow", "cron: s1 sandbox allow (its own)" + got},
		{"job s1 starts outside", "cron: s1 starts outside the sandbox" + got},
		{"job s1 starts inside", "cron: s1 starts inside the sandbox"},
		{"job j2 starts Outside", "cron: j2 starts outside the sandbox" + got},
		{"job s1 set sandbox deny", "cron: s1 sandbox follows the default (now deny)"},
		{"job j2 set computer allow", "cron: j2 computer allow (its own)" + got},
		{"job j2 execute on", "cron: j2 execute on (its own)" + got},
		{"job j2 set destructive allow", "cron: j2 destructive allow (its own)" + got},
		{"job j2 reset", "cron: j2 is back on the defaults"},
		{"job s1 reset", "cron: s1 is back on the defaults"},
		{"job j1 fleet web1 lab", "cron: j1 may reach group Lab, web1" + reach},
		{"job j1 set write deny", "cron: j1 write deny (its own)"},
		{"job j1", cronJobText},
	} {
		says(c[0], c[1])
	}
	if r := l.row("j2", "category.web"); r.Own || r.Value != "allow" {
		t.Errorf("after reset j2's web setting is %+v", r)
	}

	l.m.execGate.set(true)
	if got, err := ctl.CronPerms([]string{"defaults"}); err != nil || !strings.Contains(got, "\ncron exec is ON.\n/cron defaults ") || strings.Contains(got, "OFF") {
		t.Errorf("with the switch on: %v\n%s", err, got)
	}
	cronPermsRefusals(t, l)
}

func cronPermsRefusals(t *testing.T, l *cronSetLab) {
	t.Helper()
	const usage = "usage: /cron defaults [execute on|off | fleet <machine|group>...|none | set <category> allow|deny | agent <host|host-exec|fleet|fleet-exec> allow|ask|deny]   |   /cron job <id> [prompt <text> | schedule <sched> | tz <zone>|default | name <text>|none | execute on|off|default | fleet <machine|group>...|none|default | set <category> allow|deny|default | starts inside|outside | improve off|ask|allow | data internal|external | reset]"
	before := l.file()
	l.ev.clear()
	for _, c := range [][2]string{
		{"", usage},
		{"job", usage},
		{"moon", usage},
		{"defaults moon", usage},
		{"defaults reset", usage},
		{"defaults execute", usage},
		{"defaults execute on off", usage},
		{"defaults fleet", usage},
		{"defaults set write", usage},
		{"defaults agent host", usage},
		{"job j1 agent host allow", usage},
		{"job j1 reset now", usage},
		{"defaults starts outside", usage},
		{"job j1 starts", usage},
		{"job j1 starts elsewhere", "a job starts inside or outside the sandbox"},
		{"defaults set write ask", "a scheduled job runs with nobody to ask, so ask would mean deny: choose allow or deny"},
		{"job j1 set write ask", "a scheduled job runs with nobody to ask, so ask would mean deny: choose allow or deny"},
		{"defaults set sandbox allow", "sandbox stays blocked by default and is allowed for one job at a time: /cron job <id> set sandbox allow"},
		{"job j1 set mcp allow", "mcp stays blocked for every scheduled job and cannot be allowed here"},
		{"job s1 set computer allow", "a job that runs a command never uses the screen: only a job for your agent can use the computer"},
		{"job s1 execute on", errCronShellJob.Error()},
		{"job nope", `no job with id "nope"`},
		{"job nope reset", `no job with id "nope"`},
		{"defaults fleet" + strings.Repeat(" web1", 65), "at most 64 machines and groups"},
		{"defaults fleet" + strings.Repeat(" web1", 69), "at most 70 words"},
		{"job " + strings.Repeat("j", 129), "that value is too long"},
	} {
		if got, err := (tuiCron{l.m}).CronPerms(strings.Fields(c[0])); errText(err) != c[1] || got != "" {
			t.Errorf("/cron %.60s: %q %v, want %q", c[0], got, err, c[1])
		}
	}
	l.records()
	if after := l.file(); !slices.EqualFunc(after.Jobs, before.Jobs, func(a, b config.CronJob) bool {
		return a.Exec == b.Exec && slices.Equal(a.Fleet, b.Fleet) && slices.Equal(a.UseDefault, b.UseDefault)
	}) {
		t.Errorf("refused commands changed the jobs: %+v, was %+v", after.Jobs, before.Jobs)
	}
}

func TestCronAddedInTheTerminalStartsOnTheDefaults(t *testing.T) {
	l := newCronSetLab(t)
	for _, c := range []struct {
		spec tui.CronAddSpec
		want []string
		exec bool
	}{
		{tui.CronAddSpec{}, []string{"exec", "fleet"}, false},
		{tui.CronAddSpec{Exec: true}, []string{"fleet"}, true},
		{tui.CronAddSpec{Kind: croneng.KindShell}, nil, false},
		{tui.CronAddSpec{Kind: croneng.KindShell, Exec: true}, nil, true},
	} {
		c.spec.Spec, c.spec.Prompt = "@daily", "write the report"
		v, err := (tuiCron{l.m}).Add(c.spec)
		if err != nil {
			t.Fatalf("%+v: %v", c.spec, err)
		}
		jobs := l.file().Jobs
		if j := jobs[len(jobs)-1]; j.ID != v.ID || !slices.Equal(j.UseDefault, c.want) || j.Exec != c.exec {
			t.Errorf("%+v is stored as %+v, want use_default %v", c.spec, j, c.want)
		}
	}
	first := l.file().Jobs[0].ID
	l.set("", "execute", "on")
	if following := l.row(first, "execute"); following.Value != "on" || following.Own {
		t.Errorf("a job added in the terminal does not follow the default: %+v", following)
	}
}

func TestCronJobViewKeepsANameOnOneLine(t *testing.T) {
	l := newCronSetLab(t, croneng.JobDef{ID: "j1", Name: "nightly\n  sandbox      allow"})
	got, err := (tuiCron{l.m}).CronPerms([]string{"job", "j1"})
	if err != nil || strings.Count(got, "\n") != 15 {
		t.Errorf("%v\n%s", err, got)
	}
}
