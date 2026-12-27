package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	croneng "tenant/internal/cron"
	"tenant/internal/dashboard"
	"tenant/internal/improve"
	"tenant/internal/memory/episodic"
	"tenant/internal/memory/skills"
	"tenant/internal/memory/soul"
	"tenant/internal/model"
	"tenant/internal/model/testllm"
	"tenant/internal/runtrace"
)

type setupLab struct {
	*loopRig
	m      *cronManager
	skills skillControl
	mem    dashMemory
	traces *runtrace.Store
	read   string
	system string
	steps  string
}

func newSetupLab(t *testing.T, jobs ...croneng.JobDef) *setupLab {
	t.Helper()
	l := &setupLab{loopRig: newLoopRig(t)}
	lc := &launchConfig{}
	for _, j := range jobs {
		j.Spec, j.Prompt, j.Enabled = "@daily", "write the report", true
		lc.Cron.Jobs = append(lc.Cron.Jobs, cronJobConfig(j))
	}
	if err := lc.Save(l.cfgDir); err != nil {
		t.Fatal(err)
	}
	sl, err := soul.Load(l.cfgDir, "main")
	if err != nil {
		t.Fatal(err)
	}
	live := soul.NewLive(sl)
	l.improveLoop.live, l.accept = live, func(context.Context) bool { return true }
	l.skills = skillControl{st: l.st, agentID: "main", cfgDir: l.cfgDir, dataDir: l.dataDir}
	l.mem = dashMemory{memControl{cfgDir: l.cfgDir, agentID: "main", soulLive: live}}
	runs, err := runtrace.Open(":memory:", runtrace.Config{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = runs.Close() })
	l.traces = runs
	planner := testllm.New()
	planner.GenerateFn = l.generate
	mux := newToolMux()
	mux.Add("skills", skillTool{st: l.st, agentID: "main"})
	runner, err := buildCronRunner(cronAgentDeps{router: fleetTestRouter(t, planner), soulLive: live, runs: runs, fullReg: mux, fullDisp: mux,
		skills: skillRetriever{st: l.st, agentID: "main"}, setups: l.skills.setups(), log: quietLog, cfgDir: l.cfgDir, dataDir: l.dataDir})
	if err != nil {
		t.Fatal(err)
	}
	l.m = &cronManager{base: context.Background(), engine: croneng.NewEngine(cronJobDefs(lc), runner, cronSaveJobs(l.cfgDir, lc)), setups: l.skills.setups(), traces: runs}
	l.m.usePerms(l.cfgDir, lc)
	return l
}

func (l *setupLab) generate(_ context.Context, req model.GenerateRequest) (*model.GenerateResponse, error) {
	last := req.Messages[len(req.Messages)-1]
	if last.Role == "tool" {
		l.steps = last.Content
		return &model.GenerateResponse{Text: "done", FinishReason: "stop"}, nil
	}
	for _, m := range req.Messages {
		if m.Role == "system" {
			l.system += m.Content
		}
	}
	args, _ := json.Marshal(map[string]string{"name": l.read})
	return &model.GenerateResponse{ToolCalls: []model.ToolCall{{ID: "c1", Name: "skill_read", Arguments: args}}}, nil
}

func (l *setupLab) turn(job, read string) (system, steps string) {
	l.t.Helper()
	l.read, l.system, l.steps = read, "", ""
	rec, err := l.m.engine.RunNow(context.Background(), job)
	if err != nil || !rec.OK {
		l.t.Fatalf("job %s: %+v %v", job, rec, err)
	}
	return l.system, l.steps
}

func (l *setupLab) wants(what, text string, has []string, hasNot ...string) {
	l.t.Helper()
	for _, w := range has {
		if !strings.Contains(text, w) {
			l.t.Errorf("%s is missing %q:\n%s", what, w, text)
		}
	}
	for _, w := range hasNot {
		if strings.Contains(text, w) {
			l.t.Errorf("%s holds %q:\n%s", what, w, text)
		}
	}
}

func (l *setupLab) edit(op dashboard.SoulEditOp) {
	l.t.Helper()
	op.Section = dashboard.SoulSectionInstruction
	if err := l.mem.SoulEdit(op); err != nil {
		l.t.Fatal(err)
	}
}

const (
	oldBase = "1. Do base."
	newBase = "1. Do base twice."
)

func TestFrozenJobKeepsItsInstructionsAndSkills(t *testing.T) {
	l := newSetupLab(t, croneng.JobDef{ID: "off"}, croneng.JobDef{ID: "held", Outside: true}, croneng.JobDef{ID: "exec", Exec: true}, croneng.JobDef{ID: "ask", Improve: "ask"}, croneng.JobDef{ID: "allow", Improve: "allow"})
	if l.loop(); l.live() != liveAfter {
		t.Fatalf("the change did not go live: %q", l.live())
	}
	for _, job := range []string{"off", "held", "ask", "allow"} {
		frozen := job == "off" || job == "held"
		system, steps := l.turn(job, "base")
		_, added := l.turn(job, "state-findings")
		if l.m.setups.has(job) != frozen {
			t.Errorf("%s has its own setup: %v", job, !frozen)
		}
		if frozen {
			l.wants(job, system, []string{"Be brief.", "base"}, loopRule, "state-findings", "twice")
			l.wants(job+" reads base", steps, []string{"base"}, "twice")
			l.wants(job+" reads the new skill", added, []string{"There is no skill named"})
			continue
		}
		l.wants(job, system, []string{"Be brief.", loopRule, "state-findings", newBase})
		l.wants(job+" reads base", steps, []string{newBase})
		l.wants(job+" reads the new skill", added, []string{"Say who is highest"})
	}
	if !l.m.setups.has("exec") {
		t.Error("a job that makes changes was not frozen")
	}
	own, err := l.st.List(context.Background(), skills.ListFilter{AgentID: "job:off", IncludeDisabled: true})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, sk := range own {
		names = append(names, sk.Name)
	}
	slices.Sort(names)
	if got := strings.Join(names, " "); got != "base switched-off unreviewed" {
		t.Errorf("the job kept %q", got)
	}
}

func TestEveryChangeByImprovementFreezesFirst(t *testing.T) {
	ctx := context.Background()
	for name, goLive := range map[string]func(*setupLab) error{
		"the loop keeps a change": func(l *setupLab) error { _, err := l.once(ctx); return err },
		"a waiting change is applied": func(l *setupLab) error {
			l.accept = func(context.Context) bool { return false }
			rec, err := l.once(ctx)
			if err != nil || l.m.setups.has("off") {
				return errors.Join(err, errors.New("frozen before anything went live"))
			}
			return l.applyWaiting(ctx, rec.Time)
		},
		"a checked skill is accepted": func(l *setupLab) error {
			calls := 0
			j := candidateJobFor(t, l.st, t.TempDir(), &calls, 100, true)
			j.setups = l.m.setups
			_, err := j.Run(ctx)
			return err
		},
		"the owner accepts a proposed skill": func(l *setupLab) error { _, err := l.skills.AcceptSkill("candidate"); return err },
		"an induced skill is auto-accepted":  func(l *setupLab) error { return induce(t, l) },
	} {
		t.Run(name, func(t *testing.T) {
			l := newSetupLab(t, croneng.JobDef{ID: "off"}, croneng.JobDef{ID: "ask", Improve: "ask"}, croneng.JobDef{ID: "sh", Kind: croneng.KindShell})
			before, _ := l.turn("off", "base")
			was := l.live()
			if err := goLive(l); err != nil {
				t.Fatal(err)
			}
			if l.live() == was {
				t.Fatal("nothing went live")
			}
			if s := l.m.setups; !s.has("off") || s.has("ask") || s.has("sh") {
				t.Errorf("own setups: off %v, ask %v, shell %v; want only off", s.has("off"), s.has("ask"), s.has("sh"))
			}
			if after, _ := l.turn("off", "base"); after != before {
				t.Errorf("the frozen job's prompt changed:\n%s\nwas\n%s", after, before)
			}
			if after, _ := l.turn("ask", "base"); after == before {
				t.Error("the job in Ask did not get the change")
			}
		})
	}
}

func induce(t *testing.T, l *setupLab) error {
	ctx := context.Background()
	es, err := episodic.Open(":memory:")
	if err != nil {
		return err
	}
	defer es.Close()
	for range 3 {
		if _, err := es.Insert(ctx, &episodic.Episode{AgentID: "main", SessionID: "s", Timestamp: time.Now().UTC(), Prompt: "report", Response: "done",
			ToolCalls: []episodic.ToolCallRef{{Name: "sql_query"}, {Name: "os_exec"}}, Outcome: episodic.OutcomeSuccess, EmbedderID: "e", Embedding: []float32{1, 0}}); err != nil {
			return err
		}
	}
	job := &improve.SkillInductionJob{Episodic: es, Skills: l.st, AgentID: "main", AutoAccept: func() string { return "on" }, BeforeLive: l.m.setups.beforeSkill}
	_, err = job.Run(ctx)
	return err
}

func TestNothingGoesLiveWhenTheJobsCannotBeFrozen(t *testing.T) {
	l := newSetupLab(t, croneng.JobDef{ID: "off"})
	writeTestFile(t, filepath.Join(l.cfgDir, "config.json"), "{")
	was := l.live()
	if _, err := l.once(context.Background()); err == nil {
		t.Error("the loop said nothing")
	}
	if _, err := l.skills.AcceptSkill("candidate"); err == nil {
		t.Error("the accept said nothing")
	}
	if err := induce(t, l); err == nil {
		t.Error("the induction said nothing")
	}
	if l.live() != was {
		t.Errorf("went live all the same: %q", l.live())
	}
}

func TestOwnersInstructionEditsReachAFrozenJobButNotALineImprovementHadRewritten(t *testing.T) {
	l := newSetupLab(t, croneng.JobDef{ID: "off"})
	l.loop()
	brief := soul.DeriveItemID(soul.SectionInstruction, "Be brief.")
	l.edit(dashboard.SoulEditOp{Action: dashboard.SoulActionAdd, Text: "Sign every report."})
	system, _ := l.turn("off", "base")
	l.wants("after an added line", system, []string{"Be brief.", "Sign every report."}, loopRule)
	l.edit(dashboard.SoulEditOp{Action: dashboard.SoulActionEdit, ID: brief, Text: "Be very brief."})
	system, _ = l.turn("off", "base")
	l.wants("after an edited line", system, []string{"Be very brief.", "Sign every report."}, "- Be brief.", loopRule)

	if err := l.m.setups.freeze(context.Background(), []string{"Improved again."}); err != nil {
		t.Fatal(err)
	}
	next := soulWith(l.improveLoop.live.Load(), []string{"Improved again."})
	if err := next.Save(l.cfgDir); err != nil {
		t.Fatal(err)
	}
	l.improveLoop.live.Store(next)
	system, _ = l.turn("off", "base")
	l.wants("after a second change by improvement", system, []string{"Be very brief.", "Sign every report."}, "Improved again.", loopRule)

	rules := filepath.Join(t.TempDir(), "RULES.md")
	writeTestFile(t, rules, "Sign every report.\n\nUse metric units.")
	if said := l.mem.c.SoulImport(rules); !strings.HasPrefix(said, "imported 2") {
		t.Fatal(said)
	}
	system, _ = l.turn("off", "base")
	l.wants("after an import", system, []string{"Sign every report.", "Use metric units."}, "Improved again.")

	if err := soulWith(next, []string{"Written in the file."}).Save(l.cfgDir); err != nil {
		t.Fatal(err)
	}
	system, _ = l.turn("off", "base")
	l.wants("after an edit of the soul file", system, []string{"Written in the file.", "Be very brief."}, "metric units")

	rewritten := func(rule string) {
		t.Helper()
		if err := l.m.setups.freeze(context.Background(), []string{rule}); err != nil {
			t.Fatal(err)
		}
		if err := soulWith(next, []string{rule}).Save(l.cfgDir); err != nil {
			t.Fatal(err)
		}
	}
	rewritten("Written in the file, better.")
	for _, owner := range [][]string{{"Reworded by the owner."}, nil} {
		if err := soulWith(next, owner).Save(l.cfgDir); err != nil {
			t.Fatal(err)
		}
		system, _ = l.turn("off", "base")
		l.wants("the line improvement had rewritten is reworded or removed: the job keeps the one it had", system, append([]string{"Written in the file."}, owner...), "better.")
	}
	if err := l.m.resetSetup("off", surfaceTUI); err != nil {
		t.Fatal(err)
	}
	system, _ = l.turn("off", "base")
	l.wants("after Reset", system, nil, "Written in the file.", "Be very brief.")
}

func TestOwnersSkillEditsReachAFrozenJob(t *testing.T) {
	ctx := context.Background()
	l := newSetupLab(t, croneng.JobDef{ID: "off"})
	l.loop()
	state := func(name string) string {
		t.Helper()
		sk, err := l.st.GetByName(ctx, "job:off", name)
		if err != nil {
			t.Fatal(err)
		}
		if sk == nil {
			return "none"
		}
		_, why := sk.Eligible(nil)
		return strings.TrimSpace(sk.Recipe + " " + why)
	}
	must := func(_ bool, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	want := func(name, has string) {
		t.Helper()
		if got := state(name); !strings.Contains(got, has) || strings.Contains(got, "twice") {
			t.Errorf("%s = %q, want %q", name, got, has)
		}
	}
	must(l.skills.SetSkillEnabled("base", false))
	want("base", "disabled")
	must(l.skills.SetSkillEnabled("base", true))
	if got := state("base"); strings.Contains(got, "disabled") || strings.Contains(got, "twice") {
		t.Errorf("base switched on again = %q", got)
	}
	must(l.skills.SetSkillTrust("base", false))
	want("base", "untrusted")
	must(l.skills.SetSkillTrust("state-findings", false))
	must(l.skills.SetSkillTrust("state-findings", true))
	want("state-findings", "none")

	must(false, l.skills.AddSkill("sign", "when signing", "Sign with initials."))
	want("sign", "Sign with initials.")
	must(false, l.skills.AddSkill("sign", "when signing", "Sign in full."))
	want("sign", "Sign in full.")
	must(false, l.skills.SkillRevert("sign", 1))
	want("sign", "Sign with initials.")
	must(l.skills.ForgetSkill("sign"))
	want("sign", "none")

	call := model.ToolCall{Name: "skill_save", Arguments: json.RawMessage(`{"name":"habit","description":"when habitual","recipe":"Do the habit."}`)}
	if _, isErr, err := (skillTool{st: l.st, agentID: "main"}).Dispatch(ctx, call); isErr || err != nil {
		t.Fatal(isErr, err)
	}
	want("habit", "none")
	must(l.skills.SetSkillTrust("habit", true))
	want("habit", "Do the habit.")
}

func TestAJobsOwnSetupIsResetAndGoesWithTheJob(t *testing.T) {
	ctx := context.Background()
	l := newSetupLab(t, croneng.JobDef{ID: "../a:b"}, croneng.JobDef{ID: "gone"})
	l.loop()
	d := dashCron{l.m}
	for _, j := range d.Jobs() {
		if !j.OwnSetup {
			t.Errorf("%s does not show its own setup", j.ID)
		}
	}
	if text, err := (tuiCron{l.m}).CronPerms([]string{"job", "gone"}); err != nil || !strings.Contains(text, "improve      off     own setup\n") {
		t.Errorf("%v\n%s", err, text)
	}
	if err := d.ResetSetup("../a:b"); err != nil {
		t.Fatal(err)
	}
	system, steps := l.turn("../a:b", "base")
	l.wants("after Reset", system+steps, []string{loopRule, newBase})
	if err := d.Remove("gone"); err != nil {
		t.Fatal(err)
	}
	left, err := os.ReadDir(l.m.setups.dir())
	if err != nil || len(left) != 0 {
		t.Errorf("left behind: %v %v", left, err)
	}
	all, err := l.st.ListAll(ctx)
	if err != nil || slices.ContainsFunc(all, func(sk *skills.Skill) bool { return strings.HasPrefix(sk.AgentID, cronSetupAgent) }) {
		t.Errorf("skills of a job are left: %v", err)
	}
	if err := d.ResetSetup("gone"); err == nil {
		t.Error("a job that is not there was reset")
	}
}

func TestAJobWhoseSetupCannotBeReadDoesNotRun(t *testing.T) {
	l := newSetupLab(t, croneng.JobDef{ID: "off"})
	for _, text := range []string{"{", `{"replaces":1}`} {
		writeTestFile(t, l.m.setups.path("off"), text)
		rec, err := l.m.engine.RunNow(context.Background(), "off")
		if err != nil || rec.OK || !strings.Contains(rec.Err, "own setup cannot be used") || l.system != "" {
			t.Errorf("%s: %+v %v", text, rec, err)
		}
	}
}

func TestCronImproveSettingFromBothEditPaths(t *testing.T) {
	l := newCronSetLab(t, croneng.JobDef{ID: "j1", Name: "nightly"}, croneng.JobDef{ID: "s1", Kind: croneng.KindShell})
	l.m.setups.cfgDir = l.dir
	ctl, dash := tuiCron{l.m}, dashCron{l.m}
	saved := func(want string) {
		t.Helper()
		if got := l.file().Jobs[0].Improve; got != want {
			t.Errorf("saved %q, want %q", got, want)
		}
		again := cronManagerOn(t, l.dir, &launchConfig{Cron: l.file()})
		if v, err := again.perms("j1"); err != nil || v.Improve != map[string]string{"": "off"}[want]+want {
			t.Errorf("after a reload %q %v, want %q", v.Improve, err, want)
		}
	}
	for _, mode := range []string{"ask", "Allow", "off"} {
		low := strings.ToLower(mode)
		if said, err := ctl.CronPerms([]string{"job", "j1", "improve", mode}); err != nil || said != "cron: j1 improve "+low {
			t.Errorf("%s: %q %v", mode, said, err)
		}
		saved(strings.TrimSuffix(low, "off"))
	}
	l.records("security/4702 job=nightly id=j1 state=improve ask actor=operator surface=tui",
		"security/4702 job=nightly id=j1 state=improve allow actor=operator surface=tui",
		"security/4702 job=nightly id=j1 state=improve off actor=operator surface=tui")
	if err := dash.SetPermission("j1", dashboard.CronKeyImprove, "allow", l.shown("j1")); err != nil {
		t.Fatal(err)
	}
	saved("allow")
	if got := dash.Jobs()[1].Improve; got != "allow" {
		t.Errorf("the page shows %q", got)
	}
	l.refused("s1", "improve", errCronImproveShell.Error(), "ask")
	l.refused("", "improve", "improve is set for one job: /cron job <id> improve off|ask|allow", "ask")
	l.refused("j1", "improve", "improve is off, ask or allow", "deny")
	off := false
	if err := persistLaunchConfig(l.dir, l.lc, func(lc *launchConfig) { lc.Improve.Improvement = &off }); err != nil {
		t.Fatal(err)
	}
	l.refused("j1", "improve", errCronImproveOff.Error(), "off")
	if !dash.Permissions().ImproveOff {
		t.Error("the page is not told that improvement is switched off")
	}
	saved("allow")
}

func TestSkillInductionIsWiredToFreeze(t *testing.T) {
	for file, want := range map[string]string{"serve_subsystems.go": "newCronSetups(c, d.skills).beforeSkill,", "commands.go": "newCronSetups(c, skillStore).beforeSkill,"} {
		src, err := os.ReadFile(file)
		if err != nil || !strings.Contains(string(src), want) {
			t.Errorf("%s: skill induction does not freeze the jobs (%v)", file, err)
		}
	}
}
