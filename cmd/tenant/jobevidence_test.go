package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"tenant/internal/config"
	croneng "tenant/internal/cron"
	"tenant/internal/dashboard"
	"tenant/internal/improve"
	"tenant/internal/memory/skills"
	"tenant/internal/model"
	cronp "tenant/internal/plugins/cron"
)

func (l *suggestLab) prompt(job, text string) {
	l.t.Helper()
	if _, _, err := l.m.changeJob(context.Background(), job, cronp.Edit{Prompt: &text}, surfaceTUI); err != nil {
		l.t.Fatal(err)
	}
}

func (l *suggestLab) has(what, job string, want ...string) {
	l.t.Helper()
	set, err := l.m.setups.load(job)
	if err != nil {
		l.t.Fatal(err)
	}
	sl, err := agentSoul(l.cfgDir, "main")
	if err != nil {
		l.t.Fatal(err)
	}
	if got := set.list(sl.Instructions.Items); !slices.Equal(got, want) {
		l.t.Errorf("%s: %s has %q, want %q", what, job, got, want)
	}
}

func TestAnEditedPromptClosesTheChangeBeingWatched(t *testing.T) {
	l := newSuggestLab(t, croneng.JobDef{ID: "j", Improve: "ask"})
	when := l.applied("j", same("OLD", 10))
	l.past("j", same("NEW", 10)[:2]...)
	l.prompt("j", "write a haiku")
	l.prefers("OLD", "clear")
	l.past("j", pastRun{answer: "HAIKU", seconds: 10})
	calls := len(l.setupLab.llm.Generated)
	l.night()
	rec := l.record(when)
	if rec.Outcome != "closed: the job's prompt was edited" || rec.Verdict != jobSuggested || len(l.setupLab.llm.Generated) != calls {
		t.Fatalf("%s", rec.line())
	}
	l.has("after the edit", "j", "Be brief.", loopRule)
	l.reply = `{"instructions":["Be brief.","Count the syllables."],"skills":[],"why":"x"}`
	l.past("j", same("HAIKU", 10)[:2]...)
	l.night()
	recs := l.records()
	if len(recs) != 2 || recs[0].Outcome != loopWaiting || len(recs[0].Read) != 3 || recs[0].Read[2].Answer != "HAIKU" {
		t.Fatalf("the runs of the new prompt were not read: %d records, %+v", len(recs), recs[0])
	}
	if asked := l.setupLab.llm.Generated[calls].Messages[1].Content; !strings.Contains(asked, "write a haiku") || strings.Contains(asked, "NEW") {
		t.Errorf("the reader got %s", asked)
	}
}

func TestAnEditedPromptClosesTheSuggestionThatWaits(t *testing.T) {
	l := newSuggestLab(t, croneng.JobDef{ID: "j", Improve: "ask"})
	l.past("j", same("OLD", 10)...)
	l.night()
	when := l.records()[0].Time
	l.prompt("j", "write a haiku")
	if err := l.applyWaiting(context.Background(), when); err == nil || l.m.setups.has("j") {
		t.Errorf("a suggestion for the old prompt was applied: %v", err)
	}
	if got := l.row("j").Improving; got != "" {
		t.Errorf("the row says %q", got)
	}
	l.night()
	if rec := l.record(when); rec.Outcome != "closed: the job's prompt was edited" || len(l.records()) != 1 {
		t.Errorf("%d records, %s", len(l.records()), rec.line())
	}
}

func TestARevertThatWaitsOutlivesAnEditedPrompt(t *testing.T) {
	l := newSuggestLab(t, croneng.JobDef{ID: "j", Improve: "ask"})
	saveImprove(t, l.cfgDir, func(ic *improveConfig) { ic.Approval = "ask" })
	when := l.applied("j", same("OLD", 10))
	l.prefers("OLD", "clear")
	l.past("j", same("NEW", 10)...)
	l.night()
	l.prompt("j", "write a haiku")
	l.night()
	if err := l.revertWaiting(context.Background(), when); err != nil || l.m.setups.has("j") {
		t.Errorf("%v, %s", err, l.record(when).line())
	}
}

func TestARunThatTenantOrTheModelStoppedIsNotEvidence(t *testing.T) {
	l := newSuggestLab(t, croneng.JobDef{ID: "j", Improve: "ask"})
	stops := []pastRun{
		{failed: "interrupted: Tenant stopped", seconds: 90},
		{failed: "agent: planner generate iter=1: model: endpoint down: connection refused", seconds: 90},
		{failed: "agent: planner generate iter=1: model: rate limited: slow down", seconds: 90},
		{failed: "agent: planner generate iter=1: model: insufficient balance / quota exhausted (recharge or check plan)", seconds: 90},
	}
	l.past("j", stops...)
	if l.night(); len(l.records()) != 0 {
		t.Fatalf("outages were read as runs of the job: %+v", l.records()[0].Read)
	}
	when := l.applied("j", same("OLD", 10))
	l.prefers("NEW", "clear")
	l.past("j", stops...)
	if l.night(); l.record(when).Outcome != jobWatched || l.row("j").Improving != "Change watched: 0 of 3 runs" {
		t.Fatalf("outages were counted against the change: %s", l.record(when).line())
	}
	l.past("j", same("NEW", 10)...)
	l.night()
	if rec := l.record(when); rec.Verdict != loopKept || rec.Compared.Shown.Won != 3 {
		t.Errorf("%s", rec.line())
	}
}

func (l *suggestLab) beforeItGoesLive(do func()) (undo func()) {
	accept := l.accept
	l.accept = func(ctx context.Context) bool {
		do()
		return accept(ctx)
	}
	return func() { l.accept = accept }
}

func TestARevertThatFailedIsTriedAgain(t *testing.T) {
	l := newSuggestLab(t, croneng.JobDef{ID: "j", Improve: "ask"})
	when := l.applied("j", same("OLD", 10))
	l.prefers("OLD", "clear")
	l.past("j", same("NEW", 10)...)
	file := l.m.setups.path("j")
	good, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	mend := l.beforeItGoesLive(func() { writeTestFile(t, file, "{") })
	if _, err := l.pass.Run(context.Background()); err == nil {
		t.Fatal("the failed revert was not reported")
	}
	if rec := l.record(when); rec.Outcome != jobRevertWaiting || !strings.HasPrefix(rec.Error, "not reverted: ") {
		t.Fatalf("%s %q", rec.line(), rec.Error)
	}
	mend()
	writeTestFile(t, file, string(good))
	l.night()
	if rec := l.record(when); rec.Outcome != jobReverted || rec.Error != "" || l.m.setups.has("j") {
		t.Errorf("%s %q", rec.line(), rec.Error)
	}
}

func TestAnApplyThatFailedIsTriedAgain(t *testing.T) {
	ctx := context.Background()
	l := newSuggestLab(t, croneng.JobDef{ID: "j", Improve: "allow"})
	l.past("j", same("OLD", 10)...)
	l.emb, l.embProfile.ProviderKind, l.embProfile.Endpoint = noEmbedder{}, "ollama", "http://localhost:11434"
	if _, err := l.pass.Run(ctx); err == nil {
		t.Fatal("the failed apply was not reported")
	}
	if rec := l.records()[0]; rec.Outcome != loopWaiting || !strings.HasPrefix(rec.Error, "not applied: ") {
		t.Fatalf("%s %q", rec.line(), rec.Error)
	}
	l.emb = &countedEmbedder{}
	l.night()
	if recs := l.records(); len(recs) != 1 || recs[0].Outcome != jobWatched || recs[0].Error != "" {
		t.Errorf("%d records, %s %q", len(recs), recs[0].line(), recs[0].Error)
	}
}

type noEmbedder struct{}

func (noEmbedder) Embed(context.Context, []string) ([][]float32, error) {
	return nil, errors.New("embedder down")
}

func TestASuggestionThatCannotBeAppliedMakesRoomForAnother(t *testing.T) {
	ctx := context.Background()
	l := newSuggestLab(t, croneng.JobDef{ID: "j", Improve: "allow"})
	l.past("j", same("OLD", 10)...)
	mend := l.beforeItGoesLive(func() {
		if err := l.skills.AddSkill("base", "when base fits", "Mine."); err != nil {
			t.Fatal(err)
		}
	})
	fails := func(what string) {
		t.Helper()
		if _, err := l.pass.Run(ctx); err == nil || !strings.Contains(err.Error(), `the skill "base" has changed`) {
			t.Errorf("%s: %v", what, err)
		}
	}
	fails("the first time")
	mend()
	when := l.records()[0].Time
	l.past("j", same("OLD", 10)[:2]...)
	fails("the next night")
	if rec := l.record(when); len(l.records()) != 1 || rec.Outcome != loopWaiting || !strings.Contains(rec.Error, "has changed") {
		t.Fatalf("%d records, %s %q", len(l.records()), rec.line(), rec.Error)
	}
	l.past("j", pastRun{answer: "OLD", seconds: 10})
	fails("with three new runs")
	recs := l.records()
	if len(recs) != 2 || recs[0].Outcome != jobWatched || l.record(when).Outcome != "closed: it could not be applied" || l.record(when).Error == "" {
		t.Errorf("%d records, %s; %s", len(recs), recs[0].line(), l.record(when).line())
	}
}

func TestASuggestionIsAppliedOnlyOnce(t *testing.T) {
	ctx := context.Background()
	l := newSuggestLab(t, croneng.JobDef{ID: "j", Improve: "ask"})
	saveImprove(t, l.cfgDir, func(ic *improveConfig) { ic.Approval = "ask" })
	l.past("j", same("OLD", 10)...)
	l.night()
	when := l.records()[0].Time
	one, err := waitingLoop(l.dir(), when)
	if err != nil {
		t.Fatal(err)
	}
	two, err := waitingLoop(l.dir(), when)
	if err != nil {
		t.Fatal(err)
	}
	if err := l.apply(ctx, one); err != nil {
		t.Fatal(err)
	}
	if err := l.apply(ctx, two); err == nil {
		t.Error("it was applied twice")
	}
	if rec := l.record(when); rec.Outcome != jobWatched || rec.Undo.Setup != nil || rec.Error != "" {
		t.Fatalf("%s, undo %+v, %q", rec.line(), rec.Undo.Setup, rec.Error)
	}
	l.prefers("OLD", "clear")
	l.past("j", same("NEW", 10)...)
	l.night()
	if err := l.revertWaiting(ctx, when); err != nil || l.m.setups.has("j") {
		t.Errorf("the revert did not put the job back: %v", err)
	}
}

func TestJobsPass_RunsOnceADayUnlessSetOtherwise(t *testing.T) {
	c := &commonFlags{agent: "main", dataDir: t.TempDir(), cfgDir: t.TempDir()}
	for every, want := range map[string]bool{"": true, "12h": true, "off": false, "soon": false} {
		sched := improve.NewScheduler()
		router := model.NewRouter(model.NewEmptyRegistry(), slog.Default())
		evidenceJobs{c: c, pf: &pluginFlags{}, stores: &stores{}, skills: effectStore(t), router: router, log: slog.Default(), cfg: config.Improve{JobsEvery: every}}.register(sched)
		var ran []string
		for _, r := range sched.RunAll(context.Background()) {
			ran = append(ran, r.JobName)
		}
		if slices.Contains(ran, "improve-jobs") != want {
			t.Errorf("jobs_every %q ran %v", every, ran)
		}
	}
}

func TestAskAndAllowCannotBeChosenWhileThePassIsOff(t *testing.T) {
	l := newSuggestLab(t, croneng.JobDef{ID: "j", Improve: "ask"})
	if (dashCron{l.m}).Permissions().JobsOff {
		t.Error("the pass is off by default")
	}
	saveImprove(t, l.cfgDir, func(ic *improveConfig) { ic.JobsEvery = "off" })
	if !(dashCron{l.m}).Permissions().JobsOff {
		t.Error("the page is not told that the pass is off")
	}
	if err := l.m.setPerm("j", cronPermImprove, []string{"allow"}, surfaceTUI); !errors.Is(err, errCronJobsOff) {
		t.Errorf("%v", err)
	}
	l.mode("j", cronPermData, "external")
}

func TestFreezingAJobTakesAnUnprovenChangeOut(t *testing.T) {
	ctx := context.Background()
	for name, freeze := range map[string]func(*suggestLab){
		"switched off":  func(l *suggestLab) { l.mode("j", "improve", "off") },
		"given a power": func(l *suggestLab) { l.mode("j", cronPermStarts, cronOutside) },
	} {
		for _, revertWaits := range []bool{false, true} {
			l := newSuggestLab(t, croneng.JobDef{ID: "j", Improve: "ask"})
			saveImprove(t, l.cfgDir, func(ic *improveConfig) { ic.Approval = "ask" })
			when := l.applied("j", same("OLD", 10))
			want := "closed: the job was frozen, and the change was taken back"
			if revertWaits {
				l.prefers("OLD", "clear")
				l.past("j", same("NEW", 10)...)
				l.night()
				want = jobReverted
			}
			freeze(l)
			if err := l.write(ctx, agentWideChange("Cite the source.", "Be brief.")); err != nil {
				t.Fatal(err)
			}
			if got := l.record(when).Outcome; got != want {
				t.Errorf("%s, revert waits %v: %q", name, revertWaits, got)
			}
			l.has(name, "j", "Be brief.")
			if _, base := l.turn("j", "base"); !strings.Contains(base, oldBase) {
				t.Errorf("%s: the job reads %s", name, base)
			}
		}
	}
}

func TestPruneLoops_KeepsWhatWaitsForTheOwner(t *testing.T) {
	dir := t.TempDir()
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	waits := []*loopRecord{{Job: "j", Outcome: loopWaiting}, {Outcome: loopWaiting}, {Job: "j", Outcome: jobRevertWaiting}, {Job: "j", Outcome: jobWatched}}
	for i := range loopsKept + len(waits) + 1 {
		rec := &loopRecord{Outcome: loopApplied}
		if i < len(waits) {
			rec = waits[i]
		}
		rec.Time, rec.State = at.Add(time.Duration(i)*time.Hour).Format(loopTimeFormat), loopDone
		if err := rec.save(dir); err != nil {
			t.Fatal(err)
		}
	}
	if err := pruneLoops(dir); err != nil {
		t.Fatal(err)
	}
	for _, rec := range waits {
		if _, err := findLoop(dir, rec.Time); err != nil {
			t.Errorf("%s %s: %v", rec.Job, rec.Outcome, err)
		}
	}
	if names, err := loopFiles(dir); err != nil || len(names) != loopsKept+len(waits) {
		t.Errorf("%d records, %v", len(names), err)
	}
}

func TestAJobThatLeavesOffFollowsTheAgentAgain(t *testing.T) {
	ctx := context.Background()
	l := newSuggestLab(t, croneng.JobDef{ID: "j"}, croneng.JobDef{ID: "own", Improve: "allow"}, croneng.JobDef{ID: "power", Outside: true})
	l.past("own", same("OLD", 10)...)
	l.night()
	l.prefers("NEW", "clear")
	l.past("own", same("NEW", 10)...)
	l.night()
	l.mode("own", "improve", "off")
	if err := l.write(ctx, agentWideChange("Cite the source.", "Be brief.")); err != nil {
		t.Fatal(err)
	}
	for _, job := range []string{"j", "power"} {
		l.has("frozen", job, "Be brief.")
	}
	l.has("frozen", "own", "Be brief.", loopRule)
	l.edit(dashboard.SoulEditOp{Action: dashboard.SoulActionAdd, Text: "Sign every report."})
	if err := l.skills.AddSkill("plain", "when plain", "Do plain."); err != nil {
		t.Fatal(err)
	}
	for _, job := range []string{"j", "own", "power"} {
		l.mode(job, "improve", "ask")
	}
	l.has("switched to ask", "j", "Be brief.", "Cite the source.", "Sign every report.")
	if l.m.setups.has("j") {
		t.Error("the frozen copy is still there")
	}
	l.has("a job with a power", "power", "Be brief.", "Sign every report.")
	l.has("with a change of its own", "own", "Be brief.", loopRule, "Sign every report.", "Cite the source.")
	set, err := l.m.setups.load("own")
	if err != nil || set.Replaces {
		t.Fatalf("%+v, %v", set, err)
	}
	rows, err := l.st.List(ctx, skills.ListFilter{AgentID: "job:own", IncludeDisabled: true})
	if err != nil || len(rows) != 2 {
		t.Errorf("%d skills of its own, %v", len(rows), err)
	}
	l.mode("j", "improve", "off")
	if err := l.write(ctx, agentWideChange("Use metric units.", "Be brief.", "Cite the source.", "Sign every report.")); err != nil {
		t.Fatal(err)
	}
	l.has("switched off again", "j", "Be brief.", "Cite the source.", "Sign every report.")
	l.has("in ask", "own", "Be brief.", loopRule, "Sign every report.", "Cite the source.", "Use metric units.")
}

func TestARevertAfterThePowerIsGoneLeavesTheJobWithTheAgent(t *testing.T) {
	ctx := context.Background()
	l := newSuggestLab(t, croneng.JobDef{ID: "j", Improve: "ask", Outside: true})
	if err := l.write(ctx, agentWideChange("Cite the source.", "Be brief.")); err != nil {
		t.Fatal(err)
	}
	when := l.applied("j", same("OLD", 10))
	l.has("with a power", "j", "Be brief.", loopRule)
	if err := l.skills.AddSkill("base", "when base fits", "Do base my way."); err != nil {
		t.Fatal(err)
	}
	l.mode("j", cronPermStarts, cronInside)
	l.has("without it", "j", "Be brief.", loopRule, "Cite the source.")
	rows, err := l.st.List(ctx, skills.ListFilter{AgentID: "job:j", IncludeDisabled: true})
	if err != nil || len(rows) != 1 || rows[0].Name != "state-findings" {
		t.Errorf("skills of its own: %d, %v", len(rows), err)
	}
	l.prefers("OLD", "clear")
	l.past("j", same("NEW", 10)...)
	l.night()
	if rec := l.record(when); rec.Outcome != jobReverted || l.m.setups.has("j") {
		t.Errorf("%s, own setup %v", rec.line(), l.m.setups.has("j"))
	}
	l.has("after the revert", "j", "Be brief.", "Cite the source.")
}

func TestTheDataSettingIsReadWhenTheRunsAreHandedOver(t *testing.T) {
	l := newSuggestLab(t, croneng.JobDef{ID: "a", Improve: "ask", Data: "external"}, croneng.JobDef{ID: "b", Improve: "ask", Data: "external"})
	l.outside = true
	works := l.setupLab.llm.GenerateFn
	l.setupLab.llm.GenerateFn = func(ctx context.Context, req model.GenerateRequest) (*model.GenerateResponse, error) {
		if len(l.setupLab.llm.Generated) <= 1 {
			l.mode("a", "data", "internal")
			l.mode("b", "data", "internal")
		}
		return works(ctx, req)
	}
	l.past("a", same("SECRET", 10)...)
	l.past("b", same("SECRET", 10)...)
	said := l.night()
	if n := len(l.setupLab.llm.Generated); n != 1 || len(l.records()) != 0 {
		t.Errorf("%d requests went to the external model, %d records: %s", n, len(l.records()), said)
	}
}
