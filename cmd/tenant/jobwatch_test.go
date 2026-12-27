package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	croneng "tenant/internal/cron"
	"tenant/internal/dashboard"
	"tenant/internal/improve"
	"tenant/internal/memory/skills"
	"tenant/internal/model"
	"tenant/internal/runtrace"
)

func TestWatchVerdict(t *testing.T) {
	for _, tc := range []struct {
		won, lost       int
		seconds, tokens float64
		failed          int
		want            string
	}{
		{2, 0, 1, 1, 0, loopKept},
		{3, 0, 1.5, 1.5, 0, loopKept},
		{3, 0, 1.51, 1, 0, loopNoGain},
		{3, 0, 1, 2, 0, loopNoGain},
		{1, 0, 1, 1, 0, loopNoGain},
		{0, 0, 1, 1, 0, loopNoGain},
		{0, 0, 0.8, 1.2, 0, loopKept},
		{1, 0, 1.2, 0.5, 0, loopKept},
		{0, 0, 0.81, 0.9, 0, loopNoGain},
		{0, 0, 0.5, 1.21, 0, loopNoGain},
		{2, 0, 0.5, 1.4, 0, loopKept},
		{2, 1, 0.5, 0.5, 0, loopNoGain},
		{1, 1, 0.5, 0.5, 0, loopNoGain},
		{0, 1, 0.5, 0.5, 0, loopWorse},
		{1, 2, 0.5, 0.5, 0, loopWorse},
		{0, 0, 0.5, 0.5, 1, loopNoGain},
		{0, 0, 0.5, 0.5, 2, loopNoGain},
		{2, 0, 1, 1, 1, loopKept},
		{0, 0, 1, 1, 3, loopWorse},
		{0, 0, 0.5, 0.5, 3, loopWorse},
	} {
		if got := watchVerdict(loopTally{Won: tc.won, Lost: tc.lost, Tied: 3 - tc.won - tc.lost - tc.failed}, tc.seconds, tc.tokens, tc.failed); got != tc.want {
			t.Errorf("%+v: %s", tc, got)
		}
	}
}

func TestMedianRun_LeavesOutWhatIsNotKnown(t *testing.T) {
	runs := func(tokens ...int) (out []jobRun) {
		for _, n := range tokens {
			out = append(out, jobRun{Tokens: n})
		}
		return out
	}
	for _, tc := range []struct {
		tokens []int
		want   float64
	}{{[]int{9, 1, 5}, 5}, {[]int{0, 4, 8}, 6}, {[]int{0, 7, 0}, 7}, {[]int{0, 0, 0}, 0}} {
		if got := medianRun(runs(tc.tokens...), runTokens); got != tc.want {
			t.Errorf("%v: %v", tc.tokens, got)
		}
	}
	rec := &loopRecord{Read: runs(500, 500, 500, 9000, 9000)}
	for _, tc := range []struct {
		later []jobRun
		want  float64
	}{{runs(0, 0, 0), 1}, {runs(1000, 1000, 1000), 2}, {runs(300, 300, 300), 0.6}, {runs(301, 301, 301), 1}, {runs(699, 699, 699), 1},
		{[]jobRun{{Tokens: 9000, Failed: "x"}, {Tokens: 9000, Failed: "x"}, {Tokens: 1000}}, 2}} {
		rec.Later = tc.later
		if got := rec.ratio(runTokens, jobTokensMin); got != tc.want {
			t.Errorf("%+v: %v, want %v", tc.later, got, tc.want)
		}
	}
}

type pastRun struct {
	answer  string
	seconds int
	failed  string
}

func laterThanNow() time.Time {
	for was := time.Now().UTC(); ; {
		if now := time.Now().UTC(); now.After(was) {
			return now
		}
	}
}

func (l *suggestLab) past(job string, runs ...pastRun) {
	l.t.Helper()
	def, err := l.m.setups.find(job)
	if err != nil {
		l.t.Fatal(err)
	}
	for _, r := range runs {
		rec := croneng.RunRecord{JobID: job, Prompt: def.PromptDigest(), StartedAt: laterThanNow(), Duration: int64(r.seconds) * 1000, Summary: r.answer, Err: r.failed, OK: r.failed == ""}
		if r.failed != "" {
			rec.TraceID = fmt.Sprint("failed-", rec.StartedAt.UnixNano())
			if err := l.traces.Start(context.Background(), runtrace.Run{TraceID: rec.TraceID, Source: "cron"}); err != nil {
				l.t.Fatal(err)
			}
		}
		if err := appendCronHistory(l.dataDir, rec); err != nil {
			l.t.Fatal(err)
		}
	}
}

func same(answer string, seconds int) []pastRun {
	return []pastRun{{answer: answer, seconds: seconds}, {answer: answer, seconds: seconds}, {answer: answer, seconds: seconds}}
}

func (l *suggestLab) prefers(word, margin string) {
	works := l.setupLab.llm.GenerateFn
	l.setupLab.llm.GenerateFn = func(ctx context.Context, req model.GenerateRequest) (*model.GenerateResponse, error) {
		_, x, compares := strings.Cut(req.Messages[len(req.Messages)-1].Content, "===== DELIVERY X =====")
		if !compares {
			return works(ctx, req)
		}
		x, y, _ := strings.Cut(x, "===== DELIVERY Y =====")
		better := improve.BetterTie
		if in, other := strings.Contains(x, word), strings.Contains(y, word); in && !other {
			better = improve.BetterX
		} else if other && !in {
			better = improve.BetterY
		}
		return &model.GenerateResponse{FinishReason: "stop", Text: fmt.Sprintf(`{"better":%q,"margin":%q,"why":"because","x_lacks":[],"y_lacks":[]}`, better, margin)}, nil
	}
}

func (l *suggestLab) applied(job string, before []pastRun) string {
	l.t.Helper()
	l.past(job, before...)
	l.night()
	when := l.records()[0].Time
	if l.records()[0].Outcome == loopWaiting {
		if err := l.applyWaiting(context.Background(), when); err != nil {
			l.t.Fatal(err)
		}
	}
	if rec := l.records()[0]; rec.Job != job || rec.Outcome != jobWatched || rec.Live.IsZero() {
		l.t.Fatalf("not being watched: %+v", rec)
	}
	return when
}

func (l *suggestLab) record(when string) *loopRecord {
	l.t.Helper()
	rec, err := findLoop(l.dir(), when)
	if err != nil {
		l.t.Fatal(err)
	}
	return rec
}

func TestAWatchedChangeIsJudgedOnTheJobsNextThreeRuns(t *testing.T) {
	broke := pastRun{failed: "timed out", seconds: 10}
	old, better := pastRun{answer: "OLD", seconds: 10}, pastRun{answer: "NEW", seconds: 10}
	for _, tc := range []struct {
		name          string
		before, after []pastRun
		word, margin  string
		outside       bool
		line          string
	}{
		{"better", same("OLD", 10), same("NEW", 15), "NEW", "clear", false, "kept, applied  3 won, 0 lost, 0 tied, 10.0 to 15.0 s"},
		{"better at twice the time", same("OLD", 10), same("NEW", 20), "NEW", "clear", false, "no clear gain, reverted  3 won, 0 lost, 0 tied, 10.0 to 20.0 s"},
		{"faster and as good", same("OLD", 10), same("NEW", 8), "none", "none", false, "kept, applied  0 won, 0 lost, 3 tied, 10.0 to 8.0 s"},
		{"a little better", same("OLD", 10), same("NEW", 10), "NEW", "slight", false, "no clear gain, reverted  0 won, 0 lost, 3 tied, 3 leaning to the change, 10.0 to 10.0 s"},
		{"worse though faster", same("OLD", 10), same("NEW", 5), "OLD", "clear", false, "worse, reverted  0 won, 3 lost, 0 tied, 10.0 to 5.0 s"},
		{"one new failure", same("OLD", 10), []pastRun{better, broke, better}, "NEW", "clear", false, "no clear gain, reverted  2 won, 1 lost, 0 tied, 10.0 to 10.0 s"},
		{"failures mended", []pastRun{broke, broke, old}, same("NEW", 10), "none", "none", false, "kept, applied  2 won, 0 lost, 1 tied, 10.0 to 10.0 s"},
		{"both fail", []pastRun{broke, broke, broke}, []pastRun{broke, broke, broke}, "none", "none", false, "worse, reverted  0 won, 0 lost, 0 tied"},
		{"both fail once, faster", []pastRun{broke, old, old}, []pastRun{better, better, broke}, "none", "none", false, "no clear gain, reverted  1 won, 1 lost, 1 tied, 10.0 to 10.0 s"},
		{"faster while one still fails", []pastRun{broke, broke, broke}, []pastRun{broke, {answer: "NEW", seconds: 5}, {answer: "NEW", seconds: 5}}, "none", "none", false, "kept, applied  2 won, 0 lost, 0 tied"},
		{"a fast job a little faster", same("OLD", 2), same("NEW", 1), "none", "none", false, "no clear gain, reverted  0 won, 0 lost, 3 tied, 2.0 to 1.0 s"},
		{"a fast job a little slower but better", same("OLD", 1), same("NEW", 2), "NEW", "clear", false, "kept, applied  3 won, 0 lost, 0 tied, 1.0 to 2.0 s"},
		{"internal data, faster", same("OLD", 10), same("NEW", 5), "OLD", "clear", true, "kept, applied  0 won, 0 lost, 0 tied, answers not compared (internal data, external model), 10.0 to 5.0 s"},
		{"internal data, no faster", same("OLD", 10), same("NEW", 10), "NEW", "clear", true, "no clear gain, reverted  0 won, 0 lost, 0 tied, answers not compared (internal data, external model), 10.0 to 10.0 s"},
		{"internal data, a new failure", same("OLD", 10), []pastRun{broke, better, better}, "NEW", "clear", true, "worse, reverted  0 won, 1 lost, 0 tied, answers not compared (internal data, external model), 10.0 to 10.0 s"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := newSuggestLab(t, croneng.JobDef{ID: "j", Improve: "ask"})
			when := l.applied("j", tc.before)
			l.prefers(tc.word, tc.margin)
			l.outside = tc.outside
			calls := len(l.setupLab.llm.Generated)
			l.past("j", tc.after[:2]...)
			if l.night(); len(l.records()) != 1 || l.record(when).Outcome != jobWatched || len(l.setupLab.llm.Generated) != calls {
				t.Fatalf("after two runs: %+v", l.records()[0])
			}
			if got := l.row("j").Improving; got != "Change watched: 2 of 3 runs" {
				t.Errorf("the row says %q", got)
			}
			l.past("j", tc.after[2])
			l.night()
			line := strings.TrimSuffix(l.record(when).line(), "  state-findings, base, standing instructions")
			if line != when+"  job j  "+tc.line {
				t.Errorf("got  %s\nwant %s", line, tc.line)
			}
			if tc.outside && len(l.setupLab.llm.Generated) != calls {
				t.Error("an internal job's answers went to an external model")
			}
			if kept := strings.HasPrefix(tc.line, "kept"); l.m.setups.has("j") != kept || (l.row("j").Improving != "") {
				t.Errorf("own setup %v, the row says %q", l.m.setups.has("j"), l.row("j").Improving)
			}
		})
	}
}

func TestARevertPutsTheJobBackAndKeepsWhatTheOwnerChanged(t *testing.T) {
	ctx := context.Background()
	for _, approval := range []string{"", "ask"} {
		for _, frozen := range []bool{false, true} {
			t.Run(fmt.Sprintf("approval %q, own setup %v", approval, frozen), func(t *testing.T) {
				l := newSuggestLab(t, croneng.JobDef{ID: "j", Improve: "ask", Outside: frozen})
				saveImprove(t, l.cfgDir, func(ic *improveConfig) { ic.Approval = approval })
				if err := l.m.setups.freeze(ctx, nil); err != nil {
					t.Fatal(err)
				}
				look := func() string {
					system, base := l.turn("j", "base")
					_, added := l.turn("j", "state-findings")
					return system + base + added
				}
				before := look()
				l.wants("before", before, []string{"Be brief.", oldBase, "There is no skill named"}, loopRule, "twice")
				when := l.applied("j", same("OLD", 10))
				l.prefers("OLD", "clear")
				l.wants("with the change", look(), []string{loopRule, newBase, "Say who is highest"})
				l.past("j", same("NEW", 10)...)
				l.night()
				if approval == "ask" {
					if rec := l.record(when); rec.Outcome != jobRevertWaiting || rec.Verdict != loopWorse || l.row("j").Improving != "Revert waiting" {
						t.Fatalf("%+v", rec)
					}
					l.wants("while the revert waits", look(), []string{loopRule, newBase})
					l.past("j", same("NEW", 10)...)
					if l.night(); len(l.records()) != 1 {
						t.Error("a suggestion was made while a revert waits")
					}
					if err := (dashEval{loops: &dashLoops{l: l.improveLoop, base: ctx}}).RevertLoop(when); err != nil {
						t.Fatal(err)
					}
				}
				if rec := l.record(when); rec.Outcome != jobReverted || l.m.setups.has("j") != frozen {
					t.Fatalf("%+v", rec)
				}
				if after := look(); after != before {
					t.Errorf("after the revert:\n%s\nbefore the change:\n%s", after, before)
				}
				if l.revertWaiting(ctx, when) == nil {
					t.Error("reverted twice")
				}
			})
		}
	}
}

func TestARevertLeavesWhatTheOwnerEditedMeanwhile(t *testing.T) {
	ctx := context.Background()
	for _, frozen := range []bool{false, true} {
		l := newSuggestLab(t, croneng.JobDef{ID: "j", Improve: "ask", Outside: frozen})
		saveImprove(t, l.cfgDir, func(ic *improveConfig) { ic.Approval = "ask" })
		if err := l.m.setups.freeze(ctx, nil); err != nil {
			t.Fatal(err)
		}
		when := l.applied("j", same("OLD", 10))
		l.edit(dashboard.SoulEditOp{Action: dashboard.SoulActionAdd, Text: "Sign every report."})
		if err := l.skills.AddSkill("base", "when base fits", "Do base my way."); err != nil {
			t.Fatal(err)
		}
		agent := &loopRecord{Agent: "main", Skills: map[string]string{}, Instructions: []string{"Be brief.", "Sign every report."}}
		agent.Change = &improve.Change{Instructions: []string{"Be brief.", "Sign every report.", "Cite the source."}}
		if err := l.write(ctx, agent); err != nil {
			t.Fatal(err)
		}
		l.prefers("OLD", "clear")
		l.past("j", same("NEW", 10)...)
		l.night()
		if err := l.revertWaiting(ctx, when); err != nil {
			t.Fatal(err)
		}
		system, base := l.turn("j", "base")
		l.wants("after the revert", system+base, []string{"Be brief.", "Sign every report.", "Do base my way."}, loopRule)
		if strings.Contains(system, "Cite the source.") == frozen {
			t.Errorf("own setup %v: the agent's change by improvement:\n%s", frozen, system)
		}
	}
}

func TestAChangeThatDidNotProveItselfCanBeKept(t *testing.T) {
	l := newSuggestLab(t, croneng.JobDef{ID: "j", Improve: "allow"})
	saveImprove(t, l.cfgDir, func(ic *improveConfig) { ic.Approval = "ask" })
	when := l.applied("j", same("OLD", 10))
	l.past("j", same("NEW", 10)...)
	l.prefers("none", "none")
	l.night()
	d := dashEval{loops: &dashLoops{l: l.improveLoop, base: context.Background()}}
	row := d.Loops().Loops[0]
	if !row.Revert || row.Waiting || row.Widen || row.State != "no clear gain · Revert waiting for your OK" || row.Gains != "0 won · 0 lost · 3 tied · 10.0 to 10.0 s" || len(row.Runs) != 6 || len(row.Pairs) != 3 {
		t.Errorf("%+v", row)
	}
	var out strings.Builder
	if err := loopRecords(&out, l.dir(), "keep", when); err != nil || !strings.Contains(out.String(), "no clear gain, kept by you") {
		t.Fatalf("%v %s", err, out.String())
	}
	if row = d.Loops().Loops[0]; row.Revert || row.Widen || row.State != "no clear gain · Kept by you" || !l.m.setups.has("j") {
		t.Errorf("%+v", row)
	}
	if d.KeepLoop(when) == nil || d.RevertLoop(when) == nil || d.WidenLoop(when) == nil {
		t.Error("a change that was decided on can be decided on again")
	}
	if l.night(); len(l.records()) != 2 {
		t.Error("the job gets no suggestion after its change was kept")
	}
}

func TestAKeptChangeIsOfferedToTheAgentOnce(t *testing.T) {
	l := newSuggestLab(t, croneng.JobDef{ID: "j", Improve: "allow"}, croneng.JobDef{ID: "other", Improve: "ask"}, croneng.JobDef{ID: "off"})
	putSkill(t, l.st, "main", "plain", skills.StatusLive, skills.TrustTrusted, true)
	when := l.applied("j", same("OLD", 10))
	d := dashEval{loops: &dashLoops{l: l.improveLoop, base: context.Background()}}
	if d.WidenLoop(when) == nil {
		t.Error("a change that is being watched was applied to the agent")
	}
	l.prefers("NEW", "clear")
	l.past("j", same("NEW", 10)...)
	l.night()
	if row := d.Loops().Loops[len(d.Loops().Loops)-1]; !row.Widen || row.State != "kept · Live" {
		t.Fatalf("%+v", row)
	}
	l.edit(dashboard.SoulEditOp{Action: dashboard.SoulActionAdd, Text: "Sign every report."})
	if err := d.WidenLoop(when); err != nil {
		t.Fatal(err)
	}
	for job, has := range map[string]bool{"j": true, "other": true, "off": false} {
		system, base := l.turn(job, "base")
		if strings.Contains(system, loopRule) != has || strings.Contains(base, newBase) != has || !strings.Contains(system, "Sign every report.") {
			t.Errorf("%s has the change: want %v\n%s%s", job, has, system, base)
		}
	}
	if !l.m.setups.has("off") || l.m.setups.has("other") {
		t.Error("the job that is off was not frozen, or another one was")
	}
	if row := d.Loops().Loops[len(d.Loops().Loops)-1]; row.Widen || row.State != "kept · Live for the agent too" || d.WidenLoop(when) == nil {
		t.Errorf("it is offered again: %+v", row)
	}
}

func TestAKeptChangeIsNotAppliedOverAnotherVersionOfTheAgentsSkill(t *testing.T) {
	l := newSuggestLab(t, croneng.JobDef{ID: "j", Improve: "allow"})
	when := l.applied("j", same("OLD", 10))
	l.prefers("NEW", "clear")
	l.past("j", same("NEW", 10)...)
	l.night()
	if err := l.skills.AddSkill("base", "when base fits", "Mine."); err != nil {
		t.Fatal(err)
	}
	was := l.live()
	if err := l.widen(context.Background(), when); err == nil || l.live() != was {
		t.Errorf("%v, live %q", err, l.live())
	}
	if rec := l.record(when); !rec.canWiden() || !strings.Contains(rec.Error, `not applied to the agent: the skill "base" has changed`) {
		t.Errorf("%+v", rec)
	}
}

func TestAWatchedChangeIsClosedWhenItsJobIsGoneOffOrReset(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		do        func(*suggestLab) error
		why       string
		whileWait bool
	}{
		"deleted":         {func(l *suggestLab) error { _, err := l.m.removeJob(ctx, "j", actorOperator, surfaceTUI); return err }, "the scheduled job is not there any more", true},
		"reset":           {func(l *suggestLab) error { return l.m.resetSetup("j", surfaceTUI) }, "the job's own setup was reset or replaced", true},
		"improvement off": {func(l *suggestLab) error { return l.m.setPerm("j", "improve", []string{"off"}, surfaceTUI) }, "improvement is off for this scheduled job, and the change was taken back", false},
		"switched off": {func(l *suggestLab) error {
			_, _, err := l.m.setJobEnabled(ctx, "j", false, actorOperator, surfaceTUI)
			return err
		}, "the scheduled job is switched off", false},
	} {
		for _, revertWaits := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, revert waits %v", name, revertWaits), func(t *testing.T) {
				l := newSuggestLab(t, croneng.JobDef{ID: "j", Improve: "ask"})
				saveImprove(t, l.cfgDir, func(ic *improveConfig) { ic.Approval = "ask" })
				when := l.applied("j", same("OLD", 10))
				l.prefers("OLD", "clear")
				l.past("j", same("NEW", 10)...)
				if revertWaits {
					l.night()
				}
				if err := tc.do(l); err != nil {
					t.Fatal(err)
				}
				l.night()
				rec := l.record(when)
				if revertWaits && !tc.whileWait {
					if rec.Outcome != jobRevertWaiting || l.revertWaiting(ctx, when) != nil {
						t.Errorf("the revert cannot be made any more: %+v", rec)
					}
					return
				}
				if rec.Outcome != jobClosed+tc.why || !revertWaits && rec.Verdict != jobSuggested || len(l.records()) != 1 {
					t.Errorf("%s", rec.line())
				}
				if l.revertWaiting(ctx, when) == nil {
					t.Error("a closed change was reverted")
				}
			})
		}
	}
}

func TestAComparisonThatStopsGoesOnTheNextNight(t *testing.T) {
	l := newSuggestLab(t, croneng.JobDef{ID: "j", Improve: "ask"})
	when := l.applied("j", same("OLD", 10))
	l.prefers("NEW", "clear")
	works, calls := l.setupLab.llm.GenerateFn, 0
	l.setupLab.llm.GenerateFn = func(ctx context.Context, req model.GenerateRequest) (*model.GenerateResponse, error) {
		if calls++; calls == 4 {
			return nil, errors.New("model down")
		}
		return works(ctx, req)
	}
	l.past("j", same("NEW", 10)...)
	if _, err := l.pass.Run(context.Background()); err == nil || !strings.Contains(err.Error(), "job j: pair 2: compare the work: model: model down") {
		t.Fatalf("%v", err)
	}
	if rec := l.record(when); rec.Outcome != jobWatched || len(rec.Pairs) != 1 {
		t.Fatalf("%+v", rec)
	}
	l.past("j", same("LATER", 90)...)
	l.night()
	if rec := l.record(when); rec.Verdict != loopKept || len(rec.Pairs) != 3 || rec.Later[0].Answer != "NEW" || calls < 8 {
		t.Errorf("%d calls, %+v", calls, rec)
	}
}

func TestAJobThatDoesWhatWasAskedGetsNoSuggestion(t *testing.T) {
	l := newSuggestLab(t, croneng.JobDef{ID: "j", Improve: "allow"})
	l.setupLab.llm.GenerateFn = func(context.Context, model.GenerateRequest) (*model.GenerateResponse, error) {
		return &model.GenerateResponse{Text: "The runs did what was asked.", FinishReason: "stop"}, nil
	}
	l.past("j", same("Restarted.", 2)...)
	l.night()
	rec := l.records()[0]
	if rec.Verdict != jobNothing || rec.Outcome != "" || rec.Error != "" || rec.Change != nil || len(rec.Notes) != 1 || rec.Read[0].Answer != "" || len(l.setupLab.llm.Generated) != 1 {
		t.Errorf("%d model calls, %+v", len(l.setupLab.llm.Generated), rec)
	}
	if l.night(); len(l.records()) != 1 {
		t.Error("the same runs were read again")
	}
}
