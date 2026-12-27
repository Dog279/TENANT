package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"tenant/internal/config"
	croneng "tenant/internal/cron"
	"tenant/internal/dashboard"
	"tenant/internal/improve"
	"tenant/internal/memory/skills"
	"tenant/internal/model"
	"tenant/internal/runtrace"
)

type suggestLab struct {
	*setupLab
	pass     budgetedJob
	budget   *improveBudget
	internal []bool
	outside  bool
}

func newSuggestLab(t *testing.T, jobs ...croneng.JobDef) *suggestLab {
	t.Helper()
	l := &suggestLab{setupLab: newSetupLab(t, jobs...)}
	l.m.engine.Prime(croneng.PrimeOptions{HistoryPersist: func(r croneng.RunRecord) error { return appendCronHistory(l.dataDir, r) }})
	l.budget = &improveBudget{cfgDir: l.cfgDir}
	l.accept, l.stop = keptGoesLive(l.cfgDir), l.budget.stop
	l.m.outside = func() bool { return l.outside }
	l.pass = budgetedJob{jobsPass{improveLoop: l.improveLoop, traces: l.traces, model: func(_ context.Context, internal bool) (model.LLM, error) {
		l.internal = append(l.internal, internal)
		if l.outside && internal {
			return nil, errModelOutside
		}
		return l.setupLab.llm, nil
	}}, l.budget}
	return l
}

func (l *suggestLab) runs(job string, n int) {
	l.t.Helper()
	for range n {
		l.turn(job, "base")
	}
}

func (l *suggestLab) night() string {
	l.t.Helper()
	res, err := l.pass.Run(context.Background())
	if err != nil {
		l.t.Fatal(err)
	}
	return res.Summary
}

func (l *suggestLab) records() []*loopRecord {
	l.t.Helper()
	loops, err := readLoops(l.dir())
	if err != nil {
		l.t.Fatal(err)
	}
	return loops
}

func (l *suggestLab) mode(job, setting, word string) {
	l.t.Helper()
	if err := l.m.setPerm(job, setting, []string{word}, surfaceTUI); err != nil {
		l.t.Fatal(err)
	}
}

func (l *suggestLab) row(job string) dashboard.CronJobView {
	l.t.Helper()
	for _, j := range (dashCron{l.m}).Jobs() {
		if j.ID == job {
			return j
		}
	}
	l.t.Fatalf("no job %s", job)
	return dashboard.CronJobView{}
}

func TestJobRuns_AreReadFromTheHistoryAndTheTraces(t *testing.T) {
	ctx := context.Background()
	traces, err := runtrace.Open(":memory:", runtrace.Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer traces.Close()
	trace := func(id string, prompt, completion int, outcomes ...string) {
		r := runtrace.Run{TraceID: id, Source: "cron", PromptTokens: prompt, CompletionTokens: completion, Outcome: "success"}
		for _, o := range outcomes {
			r.ToolCalls = append(r.ToolCalls, runtrace.ToolCall{Name: "x", Outcome: o})
		}
		if err := errors.Join(traces.Start(ctx, r), traces.Finish(ctx, r)); err != nil {
			t.Fatal(err)
		}
	}
	trace("t1", 100, 20, "success", "error", "denied")
	trace("t2", 5, 5)
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.Local)
	asked := croneng.JobDef{ID: "a", Prompt: "check it"}
	hist := []croneng.RunRecord{
		{JobID: "a", TraceID: "t1", StartedAt: at, Duration: 12_000, Summary: "All fine.", OK: true},
		{JobID: "b", TraceID: "tb", StartedAt: at, Summary: "other", OK: true},
		{JobID: "a", StartedAt: at, Missed: 2},
		{JobID: "a", TraceID: "gone", StartedAt: at, Err: "not run: scheduled jobs may not make changes"},
		{JobID: "a", TraceID: "pruned", StartedAt: at.Add(time.Hour), Duration: 1_000, Summary: "Old.", OK: true},
		{JobID: "a", TraceID: "t2", StartedAt: at.Add(2 * time.Hour), Err: "timed out"},
		{JobID: "a", TraceID: "t2", StartedAt: at.Add(3 * time.Hour), Summary: "What the payload said.", OK: true, Webhook: true},
		{JobID: "a", TraceID: "t2", StartedAt: at.Add(3 * time.Hour), Err: croneng.Interrupted},
		{JobID: "a", TraceID: "t2", StartedAt: at.Add(3 * time.Hour), Err: "agent: " + model.ErrEndpointDown.Error() + ": refused"},
	}
	for i := range hist {
		hist[i].Prompt = asked.PromptDigest()
	}
	hist = append(hist, croneng.RunRecord{JobID: "a", Summary: "From before digests.", OK: true},
		croneng.RunRecord{JobID: "a", Summary: "Of another prompt.", OK: true, Prompt: croneng.JobDef{Prompt: "x"}.PromptDigest()})
	runs, err := jobRuns(ctx, hist, traces, asked)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range runs {
		got = append(got, r.Asked+" | "+r.facts()+" | "+r.Answer)
	}
	wantLines(t, got,
		"check it | 2026-12-01 11:00 · failed: timed out · 0 s · 10 tokens · 0 tool calls · 0 tool errors | ",
		"check it | 2026-12-01 10:00 · ok · 1 s | Old.",
		"check it | 2026-12-01 09:00 · ok · 12 s · 120 tokens · 3 tool calls · 2 tool errors | All fine.")
	for i := range 2 * jobRunsRead {
		hist = append(hist, croneng.RunRecord{JobID: "a", Summary: fmt.Sprint(i), OK: true, Prompt: asked.PromptDigest()})
	}
	if runs, err = jobRuns(ctx, hist, traces, asked); err != nil || len(runs) != jobRunsRead || runs[0].Answer != "19" {
		t.Errorf("%d runs, %v, newest %+v", len(runs), err, runs[0])
	}
}

func TestJobsPass_SuggestsOnceForAJobThatAsks(t *testing.T) {
	l := newSuggestLab(t, croneng.JobDef{ID: "ask", Name: "nightly", Improve: "ask"}, croneng.JobDef{ID: "off"}, croneng.JobDef{ID: "few", Improve: "allow"})
	l.runs("ask", 2)
	l.runs("off", 3)
	l.runs("few", 2)
	if said := l.night(); len(l.records()) != 0 || said != "no scheduled job has 3 new runs to read" {
		t.Fatalf("with two runs: %q", said)
	}
	l.runs("ask", 1)
	said := l.night()
	loops := l.records()
	if len(loops) != 1 {
		t.Fatalf("%d records: %s", len(loops), said)
	}
	rec := loops[0]
	if rec.Job != "ask" || rec.Verdict != jobSuggested || rec.Outcome != loopWaiting || rec.State != loopDone || len(rec.Read) != 3 || rec.Undo != nil ||
		said != rec.Time+"  job nightly  suggested, not tested, waiting for you  state-findings, base, standing instructions" {
		t.Errorf("%s\n%+v", said, rec)
	}
	reader, improver := l.setupLab.llm.Generated[0].Messages[1].Content, l.setupLab.llm.Generated[1].Messages[1].Content
	l.wants("the reader's text", reader, []string{"THE JOB:\nwrite the report", "## run 1 of 3, newest first", "## run 3 of 3", " · ok · ", "1 tool calls · 0 tool errors\n\ndone"})
	l.wants("the improver's text", improver, []string{"write the report", "1. No ranking.", "0 tool errors", `"current_instructions":["Be brief."]`, "1. Do base."})
	if l.live() != liveBefore || l.m.setups.has("ask") {
		t.Error("a suggestion that waits changed something")
	}
	l.runs("ask", 3)
	if l.night(); len(l.records()) != 1 {
		t.Error("a second suggestion was made while the first waits")
	}
	if len(l.internal) != 2 || !l.internal[0] || !l.internal[1] {
		t.Errorf("the model was asked for with internal = %v", l.internal)
	}
}

func TestJobsPass_NothingToSuggestIsNotReadAgainAndTriesAreTold(t *testing.T) {
	l := newSuggestLab(t, croneng.JobDef{ID: "ask", Improve: "ask"})
	calls := func() int { return len(l.setupLab.llm.Generated) }
	for i, reply := range []string{`{"instructions":[],"skills":[],"why":"It is fine."}`, `{"instructions":["Pass own-w."],"skills":[],"why":"why-refused"}`, "no json"} {
		l.reply = reply
		l.runs("ask", 3)
		l.night()
		if got := l.records(); len(got) != i+1 || got[0].Verdict != jobNothing || got[0].Outcome != "" || (got[0].Error != "") != (i > 0) {
			t.Fatalf("%s: %+v", reply, got[0])
		}
		before := calls()
		if l.night(); calls() != before {
			t.Fatalf("%s: the same runs were read again", reply)
		}
	}
	l.reply = loopChange
	l.runs("ask", 3)
	l.night()
	if _, err := dismissLoop(l.dir(), l.records()[0].Time); err != nil {
		t.Fatal(err)
	}
	l.runs("ask", 3)
	l.night()
	improver := l.setupLab.llm.Generated[calls()-1].Messages[1].Content
	l.wants("the improver's text", improver, []string{"suggested, not tested, dismissed: skills state-findings, base; 2 standing instructions: Findings were not said in words.",
		"refused: 1 standing instructions: why-refused"}, "It is fine.")
}

func TestJobsPass_SwitchedOffOrOutOfTimeReadsNothing(t *testing.T) {
	no := false
	l := newSuggestLab(t, croneng.JobDef{ID: "ask", Improve: "ask"})
	l.runs("ask", 3)
	saveImprove(t, l.cfgDir, func(ic *improveConfig) { ic.Improvement = &no })
	if said := l.night(); !strings.Contains(said, "switched off") {
		t.Errorf("switched off: %q", said)
	}
	saveImprove(t, l.cfgDir, func(ic *improveConfig) { ic.Improvement, ic.TimeLimit = nil, "1h" })
	l.budget.used = time.Hour
	if said := l.night(); !strings.Contains(said, "used up") || len(l.setupLab.llm.Generated) != 0 || len(l.records()) != 0 {
		t.Errorf("out of time: %q, %d model calls", said, len(l.setupLab.llm.Generated))
	}
}

func TestJobsPass_AnOutageLeavesTheRunsForTheNextNight(t *testing.T) {
	l := newSuggestLab(t, croneng.JobDef{ID: "ask", Improve: "ask"}, croneng.JobDef{ID: "allow", Improve: "allow"})
	l.runs("ask", 3)
	l.runs("allow", 3)
	works := l.setupLab.llm.GenerateFn
	l.setupLab.llm.GenerateFn = func(ctx context.Context, req model.GenerateRequest) (*model.GenerateResponse, error) {
		if len(l.setupLab.llm.Generated) == 1 {
			return nil, errors.New("model down")
		}
		return works(ctx, req)
	}
	res, err := l.pass.Run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "job ask: read the work: model: model down") || !res.Changed || !strings.Contains(res.Summary, "job allow") {
		t.Fatalf("%+v, %v", res, err)
	}
	if l.night(); len(l.records()) != 2 {
		t.Errorf("%d records after the model came back", len(l.records()))
	}
}

func TestJobsPass_AllowAppliesByItselfUnlessEverythingWaits(t *testing.T) {
	l := newSuggestLab(t, croneng.JobDef{ID: "allow", Improve: "allow"})
	saveImprove(t, l.cfgDir, func(ic *improveConfig) { ic.Approval = "ask" })
	l.runs("allow", 3)
	l.night()
	if rec := l.records()[0]; rec.Outcome != loopWaiting || l.m.setups.has("allow") {
		t.Fatalf("with approval on ask: %+v", rec)
	}
	if _, err := dismissLoop(l.dir(), l.records()[0].Time); err != nil {
		t.Fatal(err)
	}
	saveImprove(t, l.cfgDir, func(ic *improveConfig) { ic.Approval = "" })
	l.runs("allow", 3)
	l.night()
	rec := l.records()[0]
	if rec.Outcome != jobWatched || !l.m.setups.has("allow") || rec.Undo == nil || rec.Undo.Setup != nil || len(rec.Undo.Skills) != 2 || rec.Undo.Skills["base"] != nil {
		t.Fatalf("%+v", rec)
	}
	if l.runs("allow", 2); len(l.records()) != 2 {
		t.Fatal("unexpected record")
	}
	if l.night(); len(l.records()) != 2 {
		t.Error("runs from before the change were counted again")
	}
}

func TestAnAppliedSuggestionReachesItsJobOnlyAndTheAgentsLaterChangesReachIt(t *testing.T) {
	ctx := context.Background()
	l := newSuggestLab(t, croneng.JobDef{ID: "ask", Improve: "ask"}, croneng.JobDef{ID: "other", Improve: "ask"})
	putSkill(t, l.st, "main", "plain", skills.StatusLive, skills.TrustTrusted, true)
	l.runs("ask", 3)
	l.night()
	when := l.records()[0].Time
	l.edit(dashboard.SoulEditOp{Action: dashboard.SoulActionAdd, Text: "Sign every report."})
	if err := l.applyWaiting(ctx, when); err != nil {
		t.Fatal(err)
	}
	system, base := l.turn("ask", "base")
	_, added := l.turn("ask", "state-findings")
	_, plain := l.turn("ask", "plain")
	l.wants("the job", system, []string{"Be brief.", loopRule, "Sign every report.", "state-findings"})
	l.wants("the job reads", base+added+plain, []string{newBase, "Say who is highest", "Do plain."})
	system, base = l.turn("other", "base")
	_, added = l.turn("other", "state-findings")
	l.wants("another job", system, []string{"Be brief.", "Sign every report."}, loopRule, "state-findings")
	l.wants("another job reads", base+added, []string{oldBase, "There is no skill named"}, "twice")
	if l.live() == liveAfter {
		t.Error("the change went to the agent")
	}

	l.edit(dashboard.SoulEditOp{Action: dashboard.SoulActionAdd, Text: "Use metric units."})
	if err := l.skills.AddSkill("plain", "when plain", "Do plain by hand."); err != nil {
		t.Fatal(err)
	}
	system, _ = l.turn("ask", "base")
	_, plain = l.turn("ask", "plain")
	l.wants("after a hand edit", system+plain, []string{loopRule, "Use metric units.", "Do plain by hand."})

	agent := &loopRecord{Agent: "main", Skills: map[string]string{}, Instructions: []string{"Be brief.", "Sign every report.", "Use metric units."}}
	agent.Change = &improve.Change{Instructions: []string{"Be brief.", "Sign every report.", "Cite the source."}, Skills: []improve.ChangedSkill{{Name: "cite", Description: "when citing", Recipe: "Name the page."}}}
	if err := l.write(ctx, agent); err != nil {
		t.Fatal(err)
	}
	system, _ = l.turn("ask", "base")
	_, cite := l.turn("ask", "cite")
	l.wants("after a change by improvement", system+cite, []string{loopRule, "Cite the source.", "Name the page."}, "metric units")

	if err := l.skills.AddSkill("base", "when base fits", "Do base my way."); err != nil {
		t.Fatal(err)
	}
	if _, base = l.turn("ask", "base"); !strings.Contains(base, "Do base my way.") {
		t.Errorf("a skill the owner rewrote did not reach the job: %s", base)
	}
	if err := (dashCron{l.m}).ResetSetup("ask"); err != nil {
		t.Fatal(err)
	}
	system, _ = l.turn("ask", "base")
	l.wants("after Reset", system, []string{"Cite the source."}, loopRule)
}

func TestSwitchingImprovementOffOnFreezesWhatTheJobHas(t *testing.T) {
	ctx := context.Background()
	l := newSuggestLab(t, croneng.JobDef{ID: "job", Improve: "allow"})
	putSkill(t, l.st, "main", "plain", skills.StatusLive, skills.TrustTrusted, true)
	l.runs("job", 3)
	l.night()
	l.prefers("none", "none")
	saveImprove(t, l.cfgDir, func(ic *improveConfig) { ic.Approval = "ask" })
	l.runs("job", 3)
	l.night()
	if _, err := keepLoop(l.dir(), l.records()[0].Time); err != nil {
		t.Fatal(err)
	}
	before, _ := l.turn("job", "base")
	l.wants("the job", before, []string{loopRule})
	l.mode("job", "improve", "off")
	agent := &loopRecord{Agent: "main", Instructions: []string{"Be brief."}, Skills: map[string]string{}}
	agent.Change = &improve.Change{Instructions: []string{"Be long."}, Skills: []improve.ChangedSkill{{Name: "cite", Description: "when citing", Recipe: "Name the page."}}}
	if err := l.write(ctx, agent); err != nil {
		t.Fatal(err)
	}
	after, base := l.turn("job", "base")
	_, plain := l.turn("job", "plain")
	_, cite := l.turn("job", "cite")
	if after != before {
		t.Errorf("the frozen job's prompt changed:\n%s\nwas\n%s", after, before)
	}
	l.wants("the frozen job reads", base+plain+cite, []string{newBase, "Do plain.", "There is no skill named"})

	l.mode("job", "improve", "ask")
	system, _ := l.turn("job", "base")
	_, base = l.turn("job", "base")
	_, cite = l.turn("job", "cite")
	l.wants("switched to ask", system+base+cite, []string{loopRule, "Be long.", newBase, "Name the page."}, "Be brief.")
}

func TestASuggestionIsRefusedOnceTheJobIsOffGoneOrItsSkillChanged(t *testing.T) {
	ctx := context.Background()
	l := newSuggestLab(t, croneng.JobDef{ID: "ask", Name: "nightly", Improve: "ask"})
	l.runs("ask", 3)
	l.night()
	d := dashEval{loops: &dashLoops{l: l.improveLoop, base: ctx}}
	row := d.Loops().Loops[0]
	if row.Job != "nightly" || !row.Waiting || row.State != "suggested, not tested · Waiting for your OK" || len(row.Runs) != 3 || l.row("ask").Improving != "Suggestion waiting" {
		t.Errorf("row = %+v", row)
	}
	if text, err := (tuiCron{l.m}).CronPerms([]string{"job", "ask"}); err != nil || !strings.Contains(text, "improve      ask     suggestion waiting\n  data         internal\n") {
		t.Errorf("%v\n%s", err, text)
	}
	refused := func(want string) {
		t.Helper()
		if err := d.ApplyLoop(row.ID); err == nil || !strings.Contains(d.Loops().Loops[0].Failed, want) || l.m.setups.has("ask") {
			t.Errorf("%v, row %+v", err, d.Loops().Loops[0])
		}
	}
	l.mode("ask", "improve", "off")
	refused("improvement is off for this scheduled job")
	l.mode("ask", "improve", "ask")
	if err := l.skills.AddSkill("base", "when base fits", "Mine."); err != nil {
		t.Fatal(err)
	}
	refused(`the skill "base" has changed`)
	var shown strings.Builder
	if err := loopRecords(&shown, l.dir(), "show", row.ID); err != nil {
		t.Fatal(err)
	}
	l.wants("loop show", shown.String(), []string{"job nightly  suggested, not tested, waiting for you", "\njob: ask\n", "read the run of ", "READER'S NOTES ON nightly"}, "baseline setup")
	if _, err := l.m.removeJob(ctx, "ask", actorOperator, surfaceTUI); err != nil {
		t.Fatal(err)
	}
	refused("not there any more")
	if err := d.DismissLoop(row.ID); err != nil || d.Loops().Loops[0].State != "suggested, not tested · Dismissed" {
		t.Errorf("%v, %+v", err, d.Loops().Loops[0])
	}
}

func TestAnInternalJobIsKeptFromAnExternalModel(t *testing.T) {
	l := newSuggestLab(t, croneng.JobDef{ID: "ask", Improve: "ask"})
	l.outside = true
	l.runs("ask", 3)
	if said := l.night(); said != "job ask: skipped, its data is internal and the model is external" || len(l.setupLab.llm.Generated) != 0 {
		t.Errorf("%q, %d model calls", said, len(l.setupLab.llm.Generated))
	}
	if got := l.row("ask").Skipped; got != "Skipped: the model is external" {
		t.Errorf("the row says %q", got)
	}
	l.mode("ask", "data", "external")
	if l.night(); len(l.records()) != 1 || l.row("ask").Skipped != "" || l.row("ask").Data != "external" {
		t.Errorf("an external job was not read: %+v", l.row("ask"))
	}
}

func TestJobModel_FollowsTheScopeOfTheModelAndItsFallbacks(t *testing.T) {
	ctx := context.Background()
	c := &commonFlags{agent: "main", cfgDir: t.TempDir(), dataDir: t.TempDir()}
	router := func(kinds ...string) *model.Router {
		reg := model.NewEmptyRegistry()
		var ids []string
		for i, kind := range kinds {
			ids = append(ids, fmt.Sprintf("p%d", i))
			p := model.Profile{ID: ids[i], Role: model.RolePlanner, Backend: "fake", ProviderKind: kind, Endpoint: "http://" + kind, ContextLength: 64000}
			if i > 0 {
				p.Role = "spare"
			}
			if err := reg.Add(p); err != nil {
				t.Fatal(err)
			}
		}
		r := model.NewRouter(reg, slog.Default())
		r.RegisterBackend("fake", func(_ context.Context, p model.Profile, _ *slog.Logger) (any, error) {
			return namedLLM{name: p.ID}, nil
		})
		r.SetFallbackChain(model.RolePlanner, ids[1:])
		return r
	}
	saveConfig := func(set func(*launchConfig)) {
		if err := persistLaunchConfig(c.cfgDir, &launchConfig{}, set); err != nil {
			t.Fatal(err)
		}
	}
	saveConfig(func(*launchConfig) {})
	for _, tc := range []struct {
		name    string
		kinds   []string
		outside bool
		answers string
	}{
		{"inside", []string{"vllm"}, false, "p0"},
		{"outside", []string{"openai"}, true, ""},
		{"inside with a fallback outside", []string{"vllm", "openai"}, false, "p0"},
	} {
		r := router(tc.kinds...)
		e := evidenceJobs{c: c, router: r, log: slog.Default()}
		if improvesOutside(c, r) != tc.outside {
			t.Errorf("%s: the page says outside is %v", tc.name, !tc.outside)
		}
		llm, err := e.jobModel(ctx, true)
		if errors.Is(err, errModelOutside) != tc.outside {
			t.Errorf("%s: internal: %v", tc.name, err)
		} else if err == nil {
			if _, err := llm.Generate(ctx, model.GenerateRequest{}); err == nil || strings.Contains(err.Error(), "p1") {
				t.Errorf("%s: a fallback outside was asked: %v", tc.name, err)
			}
		}
		if _, err := e.jobModel(ctx, false); err != nil {
			t.Errorf("%s: external: %v", tc.name, err)
		}
	}
	saveConfig(func(lc *launchConfig) {
		lc.Providers = map[string]*config.Provider{"rented": {Kind: "vllm", Endpoint: "http://vllm", Scope: config.ScopeExternal}}
	})
	if !improvesOutside(c, router("vllm")) {
		t.Error("a server the owner marked external counts as inside")
	}
}

type namedLLM struct {
	model.LLM
	name string
}

func (n namedLLM) Generate(context.Context, model.GenerateRequest) (*model.GenerateResponse, error) {
	return nil, errors.New("asked " + n.name)
}

func TestCronDataSettingFromBothEditPaths(t *testing.T) {
	l := newCronSetLab(t, croneng.JobDef{ID: "j1", Name: "nightly"}, croneng.JobDef{ID: "s1", Kind: croneng.KindShell})
	l.m.setups.cfgDir = l.dir
	ctl, dash := tuiCron{l.m}, dashCron{l.m}
	for word, saved := range map[string]string{"External": "external", "internal": ""} {
		if said, err := ctl.CronPerms([]string{"job", "j1", "data", word}); err != nil || said != "cron: j1 data "+strings.ToLower(word) || l.file().Jobs[0].Data != saved {
			t.Errorf("%s: %q %v, saved %q", word, said, err, l.file().Jobs[0].Data)
		}
	}
	if err := dash.SetPermission("j1", dashboard.CronKeyData, "external", l.shown("j1")); err != nil || l.file().Jobs[0].Data != "external" {
		t.Errorf("from the page: %v, %+v", err, l.file().Jobs[0])
	}
	again := cronManagerOn(t, l.dir, &launchConfig{Cron: l.file()})
	if v, err := again.perms("j1"); err != nil || v.Data != "external" {
		t.Errorf("after a reload %q %v", v.Data, err)
	}
	l.refused("s1", "data", errCronImproveShell.Error(), "external")
	l.refused("", "data", "data is set for one job: /cron job <id> data internal|external", "external")
	l.refused("j1", "data", "data is internal or external", "public")
	off := false
	if err := persistLaunchConfig(l.dir, l.lc, func(lc *launchConfig) { lc.Improve.Improvement = &off }); err != nil {
		t.Fatal(err)
	}
	l.refused("j1", "data", errCronImproveOff.Error(), "internal")
}
