package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	stdreflect "reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"tenant/internal/agent"
	"tenant/internal/approval"
	"tenant/internal/config"
	"tenant/internal/control"
	croneng "tenant/internal/cron"
	"tenant/internal/dashboard"
	"tenant/internal/model"
	cronp "tenant/internal/plugins/cron"
	"tenant/internal/plugins/desktop"
	"tenant/internal/plugins/osys"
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
	const powers = `"permissions":{"sandbox":"allow","computer":"allow"},"sandbox":"allow","computer":"allow","outside":true,"starts":"outside"`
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
	for _, power := range []string{catSandbox, catComputer, croneng.StartOutside} {
		own, outside := map[string]string{power: croneng.ModeAllow}, power == croneng.StartOutside
		if outside {
			own = nil
		}
		l := newCronSetLab(t, croneng.JobDef{ID: "acts", Exec: true, Permissions: own, Outside: outside}, croneng.JobDef{ID: "reads", Permissions: own, Outside: outside})
		cronAgentOpen(l)
		call, asked := cronToolsOn(l, control.DenyOnce)
		before := l.file().Jobs
		relay := withOffsiteConfirm(withExecSurface(operatorCtx(), surfaceDiscord), func(context.Context, string, string) bool { return true })
		for _, id := range []string{"acts", "reads"} {
			for _, ctx := range []context.Context{operatorCtx(), relay} {
				for tool, args := range map[string]string{"cron_edit": `{"id":"` + id + `","prompt":"other"}`, "cron_set_enabled": `{"id":"` + id + `","enabled":true}`} {
					if out := call(ctx, tool, args); !strings.Contains(out, "a power only they give ("+cronHeldTitles([]string{power})+")") || !strings.Contains(out, "Scheduled jobs page") {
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
			return a.Prompt == b.Prompt && a.Outside == b.Outside && maps.Equal(a.Permissions, b.Permissions)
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
	if err := m.setPerm("far", cronPermStarts, []string{"outside"}, surfaceTUI); errText(err) != "this job runs on a fleet machine, so where it starts on this computer is not a setting for it" {
		t.Errorf("starting outside: %v", err)
	}
	v, err := m.perms("far")
	if err != nil || len(v.Rows) != 4 || v.Rows[0].Fixed || !v.Rows[1].Fixed || !v.Rows[2].Fixed || !v.Rows[3].Fixed {
		t.Errorf("its rows are %+v (%v), want exec and three that are fixed", v.Rows, err)
	}
}

func TestJobsWithAPowerAreShown(t *testing.T) {
	lc := &launchConfig{Cron: config.Cron{Jobs: []config.CronJob{
		{ID: "plain", Spec: "@daily", Prompt: "p"},
		{ID: "a1", Name: "nightly", Spec: "@daily", Prompt: "p", Permissions: maps.Clone(cronBothPowers)},
		{ID: "s1", Spec: "@daily", Prompt: "p", Kind: croneng.KindShell, Outside: true, Permissions: maps.Clone(cronBothPowers)},
	}}}
	report := &securityAuditReport{ScheduledJobs: auditScheduledJobs(lc)}
	evaluateSecurityAudit(report)
	var got []string
	for _, f := range report.Findings {
		got = append(got, f.ID+" "+string(f.Severity))
	}
	if want := []string{"cron.a1.sandbox warning", "cron.a1.computer warning", "cron.s1.sandbox warning", "cron.s1.outside warning"}; !slices.Equal(got, want) {
		t.Errorf("the audit finds %q, want %q", got, want)
	}
	if len(report.Findings) > 0 && (!strings.Contains(report.Findings[0].Summary, "nightly (id a1)") || !strings.Contains(report.Findings[0].Remedy, "/cron job a1 set sandbox deny")) {
		t.Errorf("a finding names neither the job nor what to do: %+v", report.Findings[0])
	}
	m := cronManagerOn(t, filepath.Join(t.TempDir(), "cfg"), lc)
	for _, j := range (tuiCron{m}).Jobs() {
		if want := map[string]string{"a1": "Leave the sandbox, Use the computer", "s1": "Leave the sandbox, Start outside the sandbox"}[j.ID]; j.Held != want {
			t.Errorf("/cron shows job %s with %q, want %q", j.ID, j.Held, want)
		}
	}
}

func TestAJobStartsOutsideTheSandboxAlone(t *testing.T) {
	restrictedOrSkip(t)
	resetExecProfiles(t)
	dir, file := secretFixture(t)
	on := true
	confined := execProfileSetting{Backend: "restricted", Enforce: &on, DenyRoots: []string{dir}}
	defaultExecProfiles.Load(map[string]execProfileSetting{surfaceCronShell: confined, surfaceCronExec: confined})
	command := "cat '" + file + "'"
	l := newCronRunLab(t,
		croneng.JobDef{ID: "shell-in", Kind: croneng.KindShell, Prompt: command}, croneng.JobDef{ID: "shell-out", Kind: croneng.KindShell, Prompt: command, Outside: true},
		croneng.JobDef{ID: "agent-in", Exec: true}, croneng.JobDef{ID: "agent-out", Exec: true, Outside: true},
		croneng.JobDef{ID: "reads", Outside: true})
	cfg, data := t.TempDir(), t.TempDir()
	var direct, helper, python, runDir string
	l.called = func(ctx context.Context) {
		run := sandboxRunner(cfg, data, nil)
		direct, _ = run(ctx, command, 10*time.Second)
		helper, _ = run(inheritExecSurface(context.Background(), ctx), command, 10*time.Second)
		python = pythonProfile(cfg, data)(ctx)
		runDir, _ = surfaceRunDir(cfg, data)(ctx)
	}
	ev := captureChannelEvents(t)
	lastRun := func() string {
		runs := ev.matching(croneng.JobRun, "start")
		return fields(runs[len(runs)-1])
	}
	profiles := map[string]bool{}
	for _, id := range []string{"shell-in", "shell-out", "agent-in", "agent-out", "agent-in", "shell-in"} {
		out, starts := strings.HasSuffix(id, "-out"), "inside"
		if out {
			starts = "outside"
		}
		rec, err := l.engine.RunNow(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(id, "shell") {
			if rec.OK != out || strings.Contains(rec.Summary, "S3CRET-VALUE") != out {
				t.Errorf("%s: %+v", id, rec)
			}
		} else {
			if rec.OK != out || strings.Contains(rec.Err, refusedBySandbox) == out || strings.Contains(direct, "S3CRET-VALUE") != out || strings.Contains(helper, "S3CRET-VALUE") != out || (runDir == "") != out {
				t.Errorf("%s: %+v, its command %q, its helper's %q, run folder %q", id, rec, direct, helper, runDir)
			}
			profiles[python] = true
		}
		if line := lastRun(); !strings.Contains(line, " starts="+starts) {
			t.Errorf("the run of %s is recorded as %q, want starts=%s", id, line, starts)
		}
	}
	if len(profiles) != 2 {
		t.Errorf("%d Python profiles for a job inside and one outside, want 2: a runner started outside must not serve the other", len(profiles))
	}
	if rec, err := l.engine.RunNow(context.Background(), "reads"); err != nil {
		t.Fatalf("a job without commands: %+v %v", rec, err)
	}
	if line := lastRun(); strings.Contains(line, "starts=") {
		t.Errorf("a job that runs no command says where they start: %q", line)
	}
}

func TestAJobOutsideKeepsItsOtherLimits(t *testing.T) {
	resetExecProfiles(t)
	l := newCronRunLab(t,
		croneng.JobDef{ID: "denied", Kind: croneng.KindShell, Prompt: "echo hi", Outside: true, Permissions: map[string]string{catExec: croneng.ModeDeny}},
		croneng.JobDef{ID: "flagged", Kind: croneng.KindShell, Prompt: "echo mkfs", Outside: true},
		croneng.JobDef{ID: "agent", Exec: true, Outside: true, Permissions: map[string]string{catWrite: croneng.ModeDeny}})
	withBuiltinExec(t, "restricted", "")
	cfg, data := t.TempDir(), t.TempDir()
	conf := osExecConfig(cfg, data, originConfirm(nil))
	var ran []string
	conf.Starter = nil
	conf.Runner = func(ctx context.Context, command string, _ time.Duration) (string, error) {
		p, _ := turnExecProfile(ctx, cfg, data)
		ran = append(ran, p.Backend+": "+command)
		return "", nil
	}
	svc, err := osys.Open(conf)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.Close)
	commands := osys.NewDispatcher(svc, osys.Policy{Confirm: originConfirm(nil)})
	var flagged string
	l.called = func(ctx context.Context) {
		if out, isErr, err := commands.Dispatch(ctx, fleetCall("c1", "os_exec", map[string]any{"command": "echo hi"})); isErr || err != nil {
			t.Errorf("a plain command: %q %v", out, err)
		}
		flagged, _, _ = commands.Dispatch(ctx, fleetCall("c2", "os_exec", map[string]any{"command": "mkfs /dev/sdz9"}))
	}
	for id, want := range map[string]string{"denied": errCronShellDenied.Error(), "flagged": "looks destructive", "agent": "refused"} {
		if got := l.run(id); !strings.Contains(got, want) {
			t.Errorf("%s: %q, want %q", id, got, want)
		}
	}
	if !slices.Equal(ran, []string{"host: echo hi"}) || !strings.Contains(flagged, "looks destructive") {
		t.Errorf("the agent job that starts outside ran %q; its destructive command got %q", ran, flagged)
	}
	l.gate.set(false)
	if got := l.run("flagged"); got != errCronSwitchOff.Error() {
		t.Errorf("with the switch off: %q", got)
	}
}

func TestStartingOutsideIsTheHostProfileOfThatSurface(t *testing.T) {
	resetExecProfiles(t)
	set := execProfileSetting{EnvPass: []string{"PATH"}, Network: "full", CPUSeconds: 5}
	defaultExecProfiles.Load(map[string]execProfileSetting{surfaceCronShell: set})
	outside := runExecProfile(withStartsOutside(context.Background()), surfaceCronShell, "", "")
	set.Backend = "host"
	defaultExecProfiles.Load(map[string]execProfileSetting{surfaceCronShell: set})
	if want := resolveExecProfile(surfaceCronShell, "", "", ""); !stdreflect.DeepEqual(outside, want) {
		t.Errorf("starting outside is\n%+v\nwant what \"backend\": \"host\" gives\n%+v", outside, want)
	}
}

func TestWhereAJobStartsIsSaved(t *testing.T) {
	l := newCronSetLab(t, croneng.JobDef{ID: "j1"}, croneng.JobDef{ID: "j2"})
	l.set("j1", cronPermStarts, "outside")
	raw, err := os.ReadFile(launchConfigPath(l.dir))
	if n := strings.Count(string(raw), `"outside"`); err != nil || n != 1 {
		t.Errorf("config.json (%v) names outside %d times, want once, for the job that has it", err, n)
	}
	again, err := loadLaunchConfig(l.dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, j := range cronManagerOn(t, l.dir, again).engine.List() {
		if j.Outside != (j.ID == "j1") {
			t.Errorf("after a restart job %s starts outside: %v", j.ID, j.Outside)
		}
	}
	if err := l.m.resetPerms("j1", surfaceTUI); err != nil || l.file().Jobs[0].Outside {
		t.Errorf("a reset (%v) left the job starting outside", err)
	}
}

func TestCronShellEscalatorNeedsTheJobsOwnSetting(t *testing.T) {
	var asked []string
	approver := func(_ context.Context, action, _ string) bool {
		asked = append(asked, action)
		return action == actionExecUnsandboxed
	}
	approved := withOffsiteConfirm(context.Background(), approver)
	for _, c := range []struct {
		name string
		ctx  context.Context
		want bool
	}{
		{"nothing on the context", context.Background(), false},
		{"an approver and no modes", approved, false},
		{"modes without the setting", withCronModes(approved, cronFirstModes), false},
		{"the setting at deny", withCronModes(approved, map[string]string{catSandbox: croneng.ModeDeny}), false},
		{"another power", withCronModes(approved, map[string]string{catComputer: croneng.ModeAllow}), false},
		{"the setting and no approver", withCronModes(context.Background(), cronBothPowers), false},
		{"the setting at allow", withCronModes(approved, map[string]string{catSandbox: croneng.ModeAllow}), true},
	} {
		asked = nil
		esc := cronShellEscalator(c.ctx, sandbox.Policy{}, fakeBackend{})
		if (esc != nil) != c.want {
			t.Errorf("%s: an escalator %v, want %v", c.name, esc != nil, c.want)
		}
		if esc == nil {
			continue
		}
		if ok := esc(c.ctx, sandbox.Command{Shell: "true", Surface: surfaceCronShell}, sandbox.Result{}); !ok || !slices.Equal(asked, []string{actionExecUnsandboxed}) {
			t.Errorf("%s: answered %v after asking the job's approver %q, want yes to %s", c.name, ok, asked, actionExecUnsandboxed)
		}
	}
}

func TestARunSaysWhereItsCommandsStart(t *testing.T) {
	resetExecProfiles(t)
	inside, outside := context.Background(), withStartsOutside(context.Background())
	shell := croneng.Job{JobDef: croneng.JobDef{ID: "s", Kind: croneng.KindShell}}
	agentJob := croneng.Job{JobDef: croneng.JobDef{ID: "a", Exec: true}}
	reads := croneng.Job{JobDef: croneng.JobDef{ID: "r"}}
	for _, c := range []struct {
		name                 string
		shellOn, execOn      string
		ctx                  context.Context
		shell, agent, reader any
	}{
		{"a sandbox on both", "restricted", "restricted", inside, "inside", "inside", nil},
		{"set to start outside", "restricted", "restricted", outside, "outside", "outside", nil},
		{"the shell surface on the host", "host", "restricted", inside, "outside", "inside", nil},
		{"the agent surface on the host", "restricted", "host", inside, "inside", "outside", nil},
	} {
		defaultExecProfiles.Load(map[string]execProfileSetting{surfaceCronShell: {Backend: c.shellOn}, surfaceCronExec: {Backend: c.execOn}})
		for _, j := range []struct {
			job  croneng.Job
			want any
		}{{shell, c.shell}, {agentJob, c.agent}, {reads, c.reader}} {
			kv := cronAgentDeps{}.runFields(c.ctx, j.job)
			var got any
			if i := slices.Index(kv, any("starts")); i >= 0 {
				got = kv[i+1]
			}
			if got != j.want {
				t.Errorf("%s, job %s: starts %v, want %v", c.name, j.job.ID, got, j.want)
			}
		}
	}
}

func TestAJobWithAPowerSharesNoConversation(t *testing.T) {
	powers := map[string]croneng.JobDef{
		"leaves the sandbox":           {Exec: true, Permissions: map[string]string{catSandbox: croneng.ModeAllow}},
		"uses the computer":            {Exec: true, Permissions: map[string]string{catComputer: croneng.ModeAllow}},
		"starts outside":               {Exec: true, Outside: true},
		"starts outside, only reading": {Outside: true},
	}
	for name, held := range powers {
		t.Run(name, func(t *testing.T) {
			held.ID, held.Prompt = "held", "HELD-PROMPT tidy up"
			l := newCronRunLab(t, held, croneng.JobDef{ID: "plain", Exec: held.Exec, Prompt: "PLAIN-PROMPT read the page"})
			first := func(id, result string) (text string, turns int) {
				t.Helper()
				l.asked, l.result = nil, " "+result
				if rec, err := l.engine.RunNow(context.Background(), id); err != nil || !rec.OK || len(l.asked) == 0 {
					t.Fatalf("%s: %+v %v", id, rec, err)
				}
				for _, m := range l.asked[0] {
					text += m.Role + ": " + m.Content + "\n"
					if m.Role != "system" {
						turns++
					}
				}
				return text, turns
			}
			first("plain", "PLAIN-RESULT")
			for range 2 {
				if text, turns := first("held", "HELD-RESULT"); turns != 1 || strings.Contains(text, "PLAIN-") || strings.Contains(text, "HELD-RESULT") {
					t.Errorf("the job with a power starts from %d messages:\n%s", turns, text)
				}
			}
			text, turns := first("plain", "PLAIN-RESULT")
			if strings.Contains(text, "HELD-") {
				t.Errorf("the job with a power left something for the next job:\n%s", text)
			}
			if turns != 1 || strings.Contains(text, "PLAIN-RESULT") {
				t.Errorf("the job without a power starts from %d messages:\n%s", turns, text)
			}
		})
	}
}

func outsideAndInside(t *testing.T) (cfg, data string, outside, inside context.Context) {
	t.Helper()
	resetExecProfiles(t)
	withBuiltinExec(t, "restricted", "")
	cfg, data = t.TempDir(), t.TempDir()
	d := cronAgentDeps{cfgDir: cfg, dataDir: data}
	job := func(id string) croneng.Job {
		return croneng.Job{JobDef: croneng.JobDef{ID: id, Exec: true}, Modes: cronModesWith(nil)}
	}
	return cfg, data, d.runCtx(withStartsOutside(context.Background()), job("held")), d.runCtx(context.Background(), job("plain"))
}

func TestAProcessStartedOutsideIsNotReachedFromInside(t *testing.T) {
	cfg, data, outside, inside := outsideAndInside(t)
	d, stop, err := launchOS(context.Background(), &pluginEnv{c: &commonFlags{cfgDir: cfg, dataDir: data, agent: "main"}, pf: &pluginFlags{}, confirm: originConfirm(nil)})
	if err != nil || len(d) != 1 {
		t.Fatal(d, err)
	}
	t.Cleanup(stop)
	call := func(ctx context.Context, conversation, tool string, args map[string]any) (string, bool) {
		out, isErr, err := d[0].Dispatch(agent.WithConversation(ctx, conversation), fleetCall("t", tool, args))
		if err != nil {
			t.Fatal(err)
		}
		return out, isErr
	}
	command := "cat"
	if runtime.GOOS == "windows" {
		command = "Start-Sleep 60"
	}
	said, _ := call(outside, "one", "os_exec", map[string]any{"command": command, "background": true})
	id := strings.Fields(said)[1]
	sec := installSecSink(t)
	write := map[string]any{"action": "write", "id": id, "input": "TYPED-TEXT"}
	if out, isErr := call(inside, "two", "os_process", write); !isErr || !strings.Contains(out, "started outside the sandbox by another conversation") {
		t.Errorf("a job inside wrote to it: %q", out)
	}
	wantLines(t, sec.lines(), "4202 agent@cron-exec command=os_process write "+id+
		" backend=restricted violations=process: "+id+" was started outside the sandbox by another conversation")
	for who, ctx := range map[string]context.Context{"one": inside, "three": outside} {
		if out, isErr := call(ctx, who, "os_process", write); isErr {
			t.Errorf("conversation %s lost its reach: %q", who, out)
		}
	}
}

func TestAStartedProcessSaysWhetherItIsConfined(t *testing.T) {
	start := func(backend string) osys.Proc {
		t.Helper()
		p := execProfile{Backend: backend, Policy: sandbox.Policy{WorkDir: t.TempDir()}}
		proc, err := profileStarter(func(context.Context) (execProfile, string, error) { return p, surfaceLocal, nil })(
			osys.AsBackground(context.Background()), "echo hi", io.Discard)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, proc.Stdout())
		_ = proc.Wait()
		return proc
	}
	if start("host").(interface{ Confined() bool }).Confined() {
		t.Error("a process on the host says it is confined")
	}
	restrictedOrSkip(t)
	if !start("restricted").(interface{ Confined() bool }).Confined() {
		t.Error("a process in the sandbox says it is not confined")
	}
}

type fakePython struct {
	*idleProc
	stdin io.WriteCloser
}

func (p fakePython) Stdin() io.WriteCloser { return p.stdin }

func startFakePython(name string) osys.Proc {
	out, in := io.Pipe()
	requests, stdin := io.Pipe()
	go func() {
		const mark = "\x1eTENANT-PY "
		_, _ = fmt.Fprintln(in, mark+`{"ready":true}`)
		var req struct{ ID int }
		for dec := json.NewDecoder(requests); dec.Decode(&req) == nil; {
			_, _ = fmt.Fprintf(in, "%s{\"id\":%d,\"value\":%q}\n", mark, req.ID, name)
		}
	}()
	return fakePython{&idleProc{out: out, in: in, done: make(chan struct{})}, stdin}
}

func TestAPythonRunnerStartedOutsideServesNoJobInside(t *testing.T) {
	cfg, data, outside, inside := outsideAndInside(t)
	conf := osExecConfig(cfg, data, originConfirm(nil))
	starts := 0
	conf.Python = func(ctx context.Context, _ io.Writer) (osys.Proc, error) {
		starts++
		p, _ := turnExecProfile(ctx, cfg, data)
		return startFakePython(fmt.Sprintf("%s runner %d", p.Backend, starts)), nil
	}
	svc, err := osys.Open(conf)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.Close)
	d := osys.NewDispatcher(svc, osys.Policy{Confirm: originConfirm(nil)})
	for _, c := range []struct {
		ctx  context.Context
		want string
	}{{outside, "host runner 1"}, {outside, "host runner 1"}, {inside, "restricted runner 2"}, {outside, "host runner 3"}} {
		out, isErr, err := d.Dispatch(agent.WithConversation(c.ctx, "same"), fleetCall("t", "os_python", map[string]any{"code": "x"}))
		if err != nil || isErr || !strings.HasSuffix(out, c.want) {
			t.Errorf("served by %q (%v), want %q", out, err, c.want)
		}
	}
}
