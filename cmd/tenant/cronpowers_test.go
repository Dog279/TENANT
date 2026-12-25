package main

import (
	"context"
	"encoding/json"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"tenant/internal/agent"
	"tenant/internal/approval"
	"tenant/internal/config"
	"tenant/internal/control"
	croneng "tenant/internal/cron"
	"tenant/internal/dashboard"
	"tenant/internal/model"
	cronp "tenant/internal/plugins/cron"
	"tenant/internal/plugins/desktop"
	"tenant/internal/sandbox"
)

var cronBothPowers = map[string]string{catSandbox: croneng.ModeAllow, catComputer: croneng.ModeAllow}

func TestAJobsPowersNeverComeFromTheDefaults(t *testing.T) {
	byHand := &launchConfig{Cron: config.Cron{Defaults: config.CronDefaults{Exec: true, Permissions: maps.Clone(cronBothPowers)},
		Jobs: []config.CronJob{
			{ID: "follows", Spec: "@daily", Prompt: "p", UseDefault: []string{croneng.SettingExec}},
			{ID: "own", Spec: "@daily", Prompt: "p", Exec: true, Permissions: maps.Clone(cronBothPowers)},
			{ID: "shell", Spec: "@daily", Prompt: "p", Kind: croneng.KindShell, Permissions: maps.Clone(cronBothPowers)}}}}
	m := cronManagerOn(t, t.TempDir(), byHand)
	want := map[string][2]bool{"follows": {false, false}, "own": {true, true}, "shell": {true, false}}
	for _, j := range m.engine.List() {
		allows := cronAllows("", t.TempDir(), t.TempDir(), nil, j.Modes)
		got := [2]bool{allows(actionExecUnsandboxed, "cat x"), allows(desktop.ToolClick, "left click")}
		if got != want[j.ID] {
			t.Errorf("job %s may leave the sandbox and use the computer: %v, want %v", j.ID, got, want[j.ID])
		}
		if allows("mcp_add", "x") || allows("cron_add", "x") || allows(actionAroundFleet, "ssh web1") {
			t.Errorf("job %s: a power opened more than itself", j.ID)
		}
	}
	for _, r := range cronPermRows(true, nil, cronBothPowers) {
		if croneng.JobOnly(strings.TrimPrefix(r.Setting, cronPermCategory)) && (r.Value != croneng.ModeDeny || !r.Fixed) {
			t.Errorf("the defaults show %+v, want a fixed deny", r)
		}
	}
}

func TestScreenAllowedEveryOrigin(t *testing.T) {
	surfaces := append(slices.Clone(execSurfaces), "elsewhere", "")
	for _, surface := range surfaces {
		for bits := range 16 {
			o := turnOrigin{surface: surface, operator: bits&1 != 0, offsite: bits&2 != 0, script: bits&4 != 0, jobScreen: bits&8 != 0}
			want := false
			switch surface {
			case surfaceLocal:
				want = o.operator && !o.offsite && !o.script
			case surfaceCronExec:
				want = o.jobScreen && !o.script
			}
			if got := screenAllowed(o); got != want {
				t.Errorf("%+v: %v, want %v", o, got, want)
			}
		}
	}
}

func TestOnlyAJobGivenTheComputerHasTheScreen(t *testing.T) {
	d := cronAgentDeps{cfgDir: t.TempDir(), dataDir: t.TempDir()}
	given := croneng.Job{JobDef: croneng.JobDef{ID: "j", Exec: true}, Modes: cronModesWith(map[string]string{catComputer: croneng.ModeAllow})}
	plain, reads := given, given
	plain.Modes, reads.Exec = cronFirstModes, false
	op := agent.ByOperator(context.Background())
	yes := func(context.Context, string, string) bool { return true }
	for _, c := range []struct {
		name string
		ctx  context.Context
		want bool
	}{
		{"on its schedule", d.runCtx(context.Background(), given), true},
		{"started from the operator's own turn", d.runCtx(op, given), true},
		{"its helper", inheritExecSurface(context.Background(), d.runCtx(context.Background(), given)), true},
		{"a job without the setting", d.runCtx(op, plain), false},
		{"a job that makes no changes", d.runCtx(op, reads), false},
		{"a script behind it", d.runCtx(dashboard.ScriptTurn(context.Background()), given), false},
		{"its modes on another surface", withExecSurface(withOffsiteConfirm(withCronModes(op, given.Modes), yes), surfaceDiscord), false},
		{"its modes in a shell job", withExecSurface(withCronModes(op, given.Modes), surfaceCronShell), false},
	} {
		if got := screenTurn(c.ctx); got != c.want {
			t.Errorf("%s: the screen tools are served %v, want %v", c.name, got, c.want)
		}
		if operatorTurn(c.ctx) || onepasswordPresent(c.ctx) {
			t.Errorf("%s: it counts as a turn with the operator present", c.name)
		}
	}
	if ctx := d.runCtx(context.Background(), given); !originConfirm(nil)(ctx, desktop.ToolClick, "left click") {
		t.Error("the job's own click was not approved")
	}
	if !screenTurn(op) {
		t.Error("the operator's own turn lost the screen")
	}
}

func TestTheScreenPluginServesAJobOnlyWhileComputerUseIsOn(t *testing.T) {
	if !desktop.Built {
		t.Skip("the screen tools are not built for this operating system")
	}
	t.Cleanup(func() { screenSwitch.Store(false) })
	built, _, err := launchDesktop(context.Background(), &pluginEnv{pf: &pluginFlags{}})
	if err != nil || len(built) != 1 {
		t.Fatalf("launch: %d plugins, %v", len(built), err)
	}
	d := cronAgentDeps{cfgDir: t.TempDir(), dataDir: t.TempDir()}
	job := croneng.Job{JobDef: croneng.JobDef{Exec: true}, Modes: cronModesWith(map[string]string{catComputer: croneng.ModeAllow})}
	look := func(j croneng.Job) string {
		words, _ := agent.Refusal(d.runCtx(context.Background(), j), built[0], model.ToolCall{Name: desktop.ToolLook, Arguments: []byte(`{}`)})
		return words
	}
	if got := look(job); !strings.Contains(got, "switched off") {
		t.Errorf("with computer use off the job's look is answered %q", got)
	}
	screenSwitch.Store(true)
	if got := look(job); got != "" {
		t.Errorf("with computer use on the job's look is refused: %q", got)
	}
	job.Modes = cronFirstModes
	if got := look(job); !strings.Contains(got, "was not given Use the computer") {
		t.Errorf("a job without the setting is answered %q", got)
	}
}

func TestAJobsPowersStayOnThisComputer(t *testing.T) {
	cfg, data := t.TempDir(), t.TempDir()
	prev := theFleet.Swap(&fleetHub{cfgDir: cfg, dataDir: data})
	t.Cleanup(func() { theFleet.Store(prev) })
	job := croneng.Job{JobDef: croneng.JobDef{Exec: true, Fleet: []string{"m0123456789abcdef"}}, Modes: cronModesWith(cronBothPowers)}
	ctx := cronAgentDeps{cfgDir: cfg, dataDir: data}.runCtx(context.Background(), job)
	for action, want := range map[string]approval.Mode{
		"os_exec": approval.ModeAllow, actionExecUnsandboxed: approval.ModeDeny, desktop.ToolClick: approval.ModeDeny, desktop.ToolLook: approval.ModeDeny,
	} {
		if !originConfirm(nil)(ctx, action, "ls -la") {
			t.Errorf("%s was refused on this computer", action)
		}
		if got := fleetOrigin(ctx).Verdict(action, "ls -la"); got != want {
			t.Errorf("%s on a fleet machine: %v, want %v", action, got, want)
		}
	}
	if !maps.Equal(cronModesFrom(ctx), job.Modes) {
		t.Error("asking about a fleet machine changed the job's own modes")
	}
}

func TestAShellJobLeavesTheSandboxOnlyWhenAllowed(t *testing.T) {
	restrictedOrSkip(t)
	resetExecProfiles(t)
	dir, file := secretFixture(t)
	on := true
	defaultExecProfiles.Load(map[string]execProfileSetting{surfaceCronShell: {Backend: "restricted", Enforce: &on, DenyRoots: []string{dir}}})
	shell := func(id string, modes map[string]string) croneng.JobDef {
		return croneng.JobDef{ID: id, Kind: croneng.KindShell, Prompt: "cat '" + file + "'", Permissions: modes}
	}
	l := newCronRunLab(t, shell("kept", nil), shell("leaves", map[string]string{catSandbox: croneng.ModeAllow}), shell("again", nil))
	ev := captureChannelEvents(t)
	for _, c := range []struct {
		id  string
		out bool
	}{{"kept", false}, {"leaves", true}, {"again", false}} {
		rec, err := l.engine.RunNow(context.Background(), c.id)
		if err != nil {
			t.Fatal(err)
		}
		if rec.OK != c.out || strings.Contains(rec.Summary, "S3CRET-VALUE") != c.out || !c.out && !strings.Contains(rec.Err, "sandbox refused") {
			t.Errorf("job %s: ok %v, %q, %q; want it outside the sandbox: %v", c.id, rec.OK, rec.Summary, rec.Err, c.out)
		}
	}
	left := ev.matching(sandbox.Escalated, "")
	if len(left) != 1 {
		t.Fatalf("%d records of a command that left the sandbox, want 1", len(left))
	}
	jobs, commands := ev.matching(croneng.JobRun, "start"), ev.matching(sandbox.Run, "start")
	if len(jobs) != 3 || len(commands) != 3 || left[0].Corr.ActivityID != commands[1].Corr.ActivityID || commands[1].Corr.RelatedID != jobs[1].Corr.ActivityID {
		t.Errorf("the record is not under its job's run: %+v, commands %+v, jobs %+v", left[0], commands, jobs)
	}
	if verdicts := slices.DeleteFunc(ev.audited(), func(line string) bool { return !strings.Contains(line, actionExecUnsandboxed) }); len(verdicts) != 1 {
		t.Errorf("verdicts on leaving the sandbox: %q, want the allowed job's alone", verdicts)
	}
}

func cronToolsOn(l *cronSetLab, answer control.ApprovalDecision) (call func(context.Context, string, string) string, asked *[]string) {
	gate := &execGate{}
	gate.set(true)
	l.m.execGate = gate
	asked = &[]string{}
	host := approval.NewBroker(nil, categorize)
	host.SetPermission(catDestructive, "allow")
	host.SetAsk(func(_ context.Context, r control.ApprovalRequest) control.ApprovalDecision {
		*asked = append(*asked, r.Action+"|"+r.Detail)
		return answer
	})
	d := cronp.NewDispatcher(l.m, newCronGate(host, func(context.Context, string, string) bool { return true }, l.m))
	return func(ctx context.Context, name, args string) string {
		l.t.Helper()
		out, _, err := d.Dispatch(ctx, model.ToolCall{Name: name, Arguments: json.RawMessage(args)})
		if err != nil {
			l.t.Fatal(err)
		}
		return out
	}, asked
}

func cronAgentOpen(l *cronSetLab) {
	for _, cell := range []string{"agent.host", "agent.host-exec"} {
		l.set("", cell, "allow")
	}
	l.set("", "execute", "on")
}

func TestTheAgentCannotGiveAJobAPower(t *testing.T) {
	l := newCronSetLab(t, croneng.JobDef{ID: "plain", Exec: true})
	cronAgentOpen(l)
	call, _ := cronToolsOn(l, control.ApproveOnce)
	const powers = `"permissions":{"sandbox":"allow","computer":"allow"},"sandbox":"allow","computer":"allow"`
	if out := call(operatorCtx(), "cron_add", `{"spec":"@daily","prompt":"tidy up","exec":true,`+powers+`}`); !strings.HasPrefix(out, "scheduled") {
		t.Fatal(out)
	}
	if out := call(operatorCtx(), "cron_edit", `{"id":"plain","prompt":"tidy more",`+powers+`}`); !strings.HasPrefix(out, "changed") {
		t.Fatal(out)
	}
	jobs := l.file().Jobs
	if len(jobs) != 2 {
		t.Fatalf("%d jobs, want 2", len(jobs))
	}
	for _, j := range jobs {
		if held := croneng.JobDef(j).Held(); len(held) != 0 {
			t.Errorf("the agent gave job %s %v", j.ID, held)
		}
	}
}

func TestTheAgentOnlyLessensAJobWithAPower(t *testing.T) {
	for _, power := range []string{catSandbox, catComputer} {
		own := map[string]string{power: croneng.ModeAllow}
		l := newCronSetLab(t, croneng.JobDef{ID: "acts", Exec: true, Permissions: own}, croneng.JobDef{ID: "reads", Permissions: own})
		cronAgentOpen(l)
		call, asked := cronToolsOn(l, control.DenyOnce)
		before := l.file().Jobs
		relay := withOffsiteConfirm(withExecSurface(operatorCtx(), surfaceDiscord), func(context.Context, string, string) bool { return true })
		for _, id := range []string{"acts", "reads"} {
			for _, ctx := range []context.Context{operatorCtx(), relay} {
				for tool, args := range map[string]string{"cron_edit": `{"id":"` + id + `","prompt":"other"}`, "cron_set_enabled": `{"id":"` + id + `","enabled":true}`} {
					if out := call(ctx, tool, args); !strings.Contains(out, "a power only they give ("+approval.CategoryPlain[power].Title+")") || !strings.Contains(out, "Scheduled jobs page") {
						t.Errorf("%s of %s with %s: %q", tool, id, power, out)
					}
				}
			}
			if out := call(relay, "cron_run_now", `{"id":"`+id+`"}`); !strings.HasPrefix(out, "refused") {
				t.Errorf("a relay ran %s with %s: %q", id, power, out)
			}
			if len(*asked) != 0 {
				t.Fatalf("asked before a refusal: %q", *asked)
			}
			if out := call(operatorCtx(), "cron_run_now", `{"id":"`+id+`"}`); !strings.HasPrefix(out, "not done") || len(*asked) != 1 || !strings.Contains((*asked)[0], "asked because this job has what only you give a job") {
				t.Errorf("run now of %s with %s: %q, asked %q", id, power, out, *asked)
			}
			*asked = nil
		}
		if after := l.file().Jobs; !slices.EqualFunc(after, before, func(a, b config.CronJob) bool {
			return a.Prompt == b.Prompt && maps.Equal(a.Permissions, b.Permissions)
		}) {
			t.Errorf("a refused change was made: %+v", after)
		}
		if out := call(operatorCtx(), "cron_set_enabled", `{"id":"acts","enabled":false}`); !strings.Contains(out, "disabled") {
			t.Errorf("turning it off: %q", out)
		}
		if out := call(operatorCtx(), "cron_remove", `{"id":"acts"}`); !strings.HasPrefix(out, "removed") {
			t.Errorf("removing it: %q", out)
		}
	}
}

func TestTheManagerRefusesTheAgentWhateverTheGateSays(t *testing.T) {
	l := newCronSetLab(t, croneng.JobDef{ID: "j1", Permissions: map[string]string{catSandbox: croneng.ModeAllow}}, croneng.JobDef{ID: "j2"})
	other := "other"
	held := l.seen("j1")
	if _, err := l.m.EditJob(context.Background(), held, cronp.Edit{Prompt: &other}); err == nil || !strings.Contains(err.Error(), "a power only they give") {
		t.Errorf("an edit: %v", err)
	}
	if _, _, err := l.m.SetJobEnabled(context.Background(), held, true); err == nil || !strings.Contains(err.Error(), "a power only they give") {
		t.Errorf("turning it on: %v", err)
	}
	seen := l.seen("j2")
	l.set("j2", "category.computer", "allow")
	if _, err := l.m.EditJob(context.Background(), seen, cronp.Edit{Prompt: &other}); err != errCronJobMoved {
		t.Errorf("a power given while the agent's edit waited: %v, want %v", err, errCronJobMoved)
	}
	if _, err := l.m.RunJobNow(context.Background(), seen); err != errCronJobMoved {
		t.Errorf("a power given while the agent's run waited: %v, want %v", err, errCronJobMoved)
	}
}

func TestAJobOnAMachineTakesNoPower(t *testing.T) {
	lc := &launchConfig{Cron: config.Cron{MachineJobs: []config.CronJob{{ID: "far", Spec: "@daily", Prompt: "df", Kind: croneng.KindShell, Machine: "m0000000000000001"}}}}
	m := cronManagerOn(t, t.TempDir(), lc)
	for power, want := range map[string]string{
		catSandbox:  "this job runs on a fleet machine, so leaving this computer's sandbox is not a setting for it",
		catComputer: "this job runs on a fleet machine, so using this computer's screen is not a setting for it",
	} {
		if err := m.setPerm("far", cronPermCategory+power, []string{"allow"}, surfaceTUI); errText(err) != want {
			t.Errorf("%s: %v, want %q", power, err, want)
		}
	}
	v, err := m.perms("far")
	if err != nil || len(v.Rows) != 3 || v.Rows[0].Fixed || !v.Rows[1].Fixed || !v.Rows[2].Fixed {
		t.Errorf("its rows are %+v (%v), want exec and two that are fixed", v.Rows, err)
	}
}

func TestJobsWithAPowerAreShown(t *testing.T) {
	lc := &launchConfig{Cron: config.Cron{Jobs: []config.CronJob{
		{ID: "plain", Spec: "@daily", Prompt: "p"},
		{ID: "a1", Name: "nightly", Spec: "@daily", Prompt: "p", Permissions: maps.Clone(cronBothPowers)},
		{ID: "s1", Spec: "@daily", Prompt: "p", Kind: croneng.KindShell, Permissions: maps.Clone(cronBothPowers)},
	}}}
	report := &securityAuditReport{ScheduledJobs: auditScheduledJobs(lc)}
	evaluateSecurityAudit(report)
	var got []string
	for _, f := range report.Findings {
		got = append(got, f.ID+" "+string(f.Severity))
	}
	if want := []string{"cron.a1.sandbox warning", "cron.a1.computer warning", "cron.s1.sandbox warning"}; !slices.Equal(got, want) {
		t.Errorf("the audit finds %q, want %q", got, want)
	}
	if len(report.Findings) > 0 && (!strings.Contains(report.Findings[0].Summary, "nightly (id a1)") || !strings.Contains(report.Findings[0].Remedy, "/cron job a1 set sandbox deny")) {
		t.Errorf("a finding names neither the job nor what to do: %+v", report.Findings[0])
	}
	m := cronManagerOn(t, filepath.Join(t.TempDir(), "cfg"), lc)
	for _, j := range (tuiCron{m}).Jobs() {
		if want := map[string]string{"a1": "Leave the sandbox, Use the computer", "s1": "Leave the sandbox"}[j.ID]; j.Held != want {
			t.Errorf("/cron shows job %s with %q, want %q", j.ID, j.Held, want)
		}
	}
}
