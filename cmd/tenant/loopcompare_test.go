package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tenant/internal/eval"
	"tenant/internal/improve"
	"tenant/internal/memory/skills"
	"tenant/internal/memory/soul"
	"tenant/internal/model"
)

type compareRig struct {
	*loopRig
	outcome func(check string, run int) string
	judged  int
	atRun   func(side string, run int)
}

func newCompareRig(t *testing.T, outcomes map[string]string) *compareRig {
	t.Helper()
	r := &compareRig{loopRig: newLoopRig(t)}
	r.outcome = func(check string, run int) string {
		return map[byte]string{'w': improve.PairAfter, 'l': improve.PairBefore, 't': improve.PairTie}[outcomes[check][run]]
	}
	for id := range outcomes {
		r.check(id, fmt.Sprintf("work: {}\nheld_back: %t\n", strings.HasPrefix(id, "own-held")))
	}
	base := r.improveLoop.run
	r.improveLoop.run = func(sl *soul.Soul) skillEffectRun { return r.runAll(base(sl)) }
	answer := r.llm.GenerateFn
	r.llm.GenerateFn = func(ctx context.Context, req model.GenerateRequest) (*model.GenerateResponse, error) {
		if !strings.Contains(req.Messages[1].Content, "DELIVERY X") {
			return answer(ctx, req)
		}
		r.judged++
		return &model.GenerateResponse{Text: r.verdict(req.Messages[1].Content), FinishReason: "stop"}, nil
	}
	return r
}

func (r *compareRig) check(id, extra string) {
	r.t.Helper()
	writeTestFile(r.t, checkFile(r.dataDir, checksOwn, id), "id: "+id+"\ncategory: own\nsubset: own\nmode: live\nprompt: BRIEF "+id+".\n"+extra)
}

func (r *compareRig) withoutPoints() {
	r.t.Helper()
	if err := os.Remove(checkFile(r.dataDir, checksOwn, "own-w")); err != nil {
		r.t.Fatal(err)
	}
}

func (r *compareRig) runAll(base skillEffectRun) skillEffectRun {
	return func(ctx context.Context, set *skills.Store, only map[string]bool) (*eval.Report, error) {
		rep, err := base(ctx, set, only)
		if err != nil {
			return nil, err
		}
		if !only["own-w"] {
			rep.Results = nil
		}
		side, n := r.sides[len(r.sides)-1], -1
		for _, s := range r.sides {
			if s == side {
				n++
			}
		}
		if r.atRun != nil {
			r.atRun(side, n)
		}
		for id := range only {
			if id == "own-w" {
				continue
			}
			kept := r.t.TempDir()
			writeTestFile(r.t, filepath.Join(kept, "files", "memo.md"), fmt.Sprintf("WORK %s %s %d", id, side, n))
			rep.Results = append(rep.Results, eval.TaskResult{TaskID: id, Passed: true, Score: 100, Compared: true, Kept: kept})
		}
		return rep, nil
	}
}

func (r *compareRig) verdict(prompt string) string {
	r.t.Helper()
	brief, rest, _ := strings.Cut(prompt, "===== DELIVERY X =====")
	x, y, _ := strings.Cut(rest, "===== DELIVERY Y =====")
	id := strings.TrimSuffix(strings.Fields(brief)[3], ".")
	afterIsX := strings.Contains(x, " after ")
	run := 0
	for n := range 3 {
		if strings.Contains(x, fmt.Sprintf("WORK %s %s %d", id, map[bool]string{true: "after", false: "before"}[afterIsX], n)) {
			run = n
		}
	}
	if strings.Contains(y, " after ") == afterIsX || !strings.Contains(y, fmt.Sprintf(" %d", run)) {
		r.t.Errorf("a pair is not one run of each side:\n%s", prompt)
	}
	better, margin := "tie", "none"
	if o := r.outcome(id, run); o != improve.PairTie {
		better, margin = "Y", "clear"
		if (o == improve.PairAfter) == afterIsX {
			better = "X"
		}
	}
	lacks := map[bool]string{true: "NEW-LACK " + id, false: "OLD-LACK " + id}
	return fmt.Sprintf(`{"better":%q,"margin":%q,"why":"REASON %s","x_lacks":[%q],"y_lacks":[%q]}`, better, margin, id, lacks[afterIsX], lacks[!afterIsX])
}

func (r *compareRig) improver(n int) string {
	r.t.Helper()
	for _, req := range r.llm.Generated {
		if text := req.Messages[1].Content; strings.HasPrefix(text, `{"work"`) {
			if n--; n < 0 {
				return text
			}
		}
	}
	r.t.Fatal("the improver was not asked")
	return ""
}

func TestImproveLoop_ByComparisonAlone(t *testing.T) {
	for _, tc := range []struct {
		pairs, verdict, tally string
		runs, calls           int
	}{
		{"www", loopKept, "3 won, 0 lost, 0 tied", 6, 6},
		{"wtw", loopKept, "2 won, 0 lost, 1 tied", 6, 6},
		{"wtt", loopNoGain, "1 won, 0 lost, 2 tied", 6, 6},
		{"wwl", loopNoGain, "2 won, 1 lost, 0 tied", 6, 6},
		{"tll", loopWorse, "0 won, 2 lost, 1 tied", 6, 6},
		{"lww", loopDropped, "0 won, 1 lost, 0 tied", 4, 2},
	} {
		r := newCompareRig(t, map[string]string{"own-c": tc.pairs})
		r.withoutPoints()
		rec := r.loop()
		if rec.Verdict != tc.verdict || len(r.sides) != tc.runs || r.judged != tc.calls || len(rec.Pairs) != tc.calls/2 {
			t.Errorf("%s: %q after %d runs and %d comparisons, %d pairs\n%s", tc.pairs, rec.Verdict, len(r.sides), r.judged, len(rec.Pairs), r.log.String())
		}
		var out bytes.Buffer
		if err := loopRecords(&out, r.dir(), "list", ""); err != nil || !strings.Contains(out.String(), "  "+tc.tally+"  state-findings") || strings.Contains(out.String(), "+0.0") {
			t.Errorf("%s: list: %v, %q", tc.pairs, err, out.String())
		}
		if err := loopRecords(&out, r.dir(), "show", rec.Time); err != nil || !strings.Contains(out.String(), "X = with the change: REASON own-c") {
			t.Errorf("%s: show: %v\n%s", tc.pairs, err, out.String())
		}
		if strings.Count(r.log.String(), "comparing: judge-model judges each pair") != 1 {
			t.Errorf("%s: the judge is not named once:\n%s", tc.pairs, r.log.String())
		}
	}
}

func TestImproveLoop_PointsAndComparisonMustBothSayKept(t *testing.T) {
	for _, tc := range []struct {
		pairs   string
		shown   int
		verdict string
		result  string
	}{
		{"wtw", 5, loopKept, "+3.0 shown, +0.0 held back; 2 won, 0 lost, 1 tied"},
		{"wtw", 3, loopNoGain, "+1.0 shown, +0.0 held back; 2 won, 0 lost, 1 tied"},
		{"ttt", 5, loopNoGain, "+3.0 shown, +0.0 held back; 0 won, 0 lost, 3 tied"},
		{"tll", 5, loopWorse, "+3.0 shown, +0.0 held back; 0 won, 2 lost, 1 tied"},
		{"lww", 5, loopDropped, "+3.0 shown, +0.0 held back; 0 won, 1 lost, 0 tied"},
		{"www", 2, loopDropped, "+0.0 shown, +0.0 held back"},
	} {
		r := newCompareRig(t, map[string]string{"own-c": tc.pairs})
		r.score = func(changed bool, _ int) (int, int) {
			if changed {
				return tc.shown, 1
			}
			return 2, 1
		}
		if rec := r.loop(); rec.Verdict != tc.verdict || rec.results(true) != tc.result {
			t.Errorf("%s with %d points: %q, %q", tc.pairs, tc.shown, rec.Verdict, rec.results(true))
		}
	}
}

func TestImproveLoop_AHeldBackCheckGuardsAndStaysHidden(t *testing.T) {
	for held, want := range map[string]string{"wlt": loopKept, "ttt": loopKept, "ltt": loopNoGain, "llw": loopNoGain} {
		r := newCompareRig(t, map[string]string{"own-c": "wwt", "own-held": held})
		r.withoutPoints()
		first := r.loop()
		if first.Verdict != want || len(first.Pairs) != 6 || first.Compared.Shown != (loopTally{Won: 2, Tied: 1}) {
			t.Fatalf("held back %s: %q, %+v", held, first.Verdict, first.Compared)
		}
		time.Sleep(2 * time.Millisecond)
		r.loop()
		for n := range 2 {
			if shown := r.improver(n); strings.Contains(shown, "own-held") || !strings.Contains(shown, "BRIEF own-c.") || !strings.Contains(shown, "1. No ranking.") {
				t.Errorf("loop %d: the improver was shown a held-back check, or not the shown one:\n%s", n+1, shown)
			}
		}
		again := r.improver(1)
		if !strings.Contains(again, "(2 won, 0 lost, 1 tied)") || !strings.Contains(again, "still lacked: NEW-LACK own-c") || strings.Contains(again, "OLD-LACK") || strings.Contains(again, "held back:") {
			t.Errorf("the improver is not told what the earlier change lacked:\n%s", again)
		}
		for _, req := range r.llm.Generated {
			if text := req.Messages[1].Content; strings.Contains(text, "THE SOURCE FILES") && strings.Contains(text, "own-held") {
				t.Error("the reader was given a held-back check")
			}
		}
		var out bytes.Buffer
		if err := loopRecords(&out, r.dir(), "show", first.Time); err != nil || strings.Contains(out.String(), "REASON own-held") || !strings.Contains(out.String(), "held back: ") {
			t.Errorf("show: %v\n%s", err, out.String())
		}
	}
}

func TestImproveLoop_OnlyHeldBackChecksIsNothingToLearnFrom(t *testing.T) {
	r := newCompareRig(t, map[string]string{"own-held": "www"})
	r.withoutPoints()
	if _, err := r.once(context.Background()); err == nil || !strings.Contains(err.Error(), "held back") || len(r.sides) != 0 {
		t.Errorf("%v after %d runs", err, len(r.sides))
	}
}

func TestImproveLoop_AHeldBackPointsCheckOnlyGuards(t *testing.T) {
	for held, want := range map[int]string{2: loopKept, 1: loopKept, 0: loopWorse} {
		r := newCompareRig(t, map[string]string{"own-c": "www"})
		base := r.improveLoop.run
		r.improveLoop.run = func(sl *soul.Soul) skillEffectRun {
			return func(ctx context.Context, set *skills.Store, only map[string]bool) (*eval.Report, error) {
				rep, err := base(sl)(ctx, set, only)
				if err == nil {
					rep.Results[0].Points = rep.Results[0].Points[5:]
				}
				return rep, err
			}
		}
		r.score = func(changed bool, _ int) (int, int) {
			if changed {
				return 0, held
			}
			return 0, 2
		}
		if rec := r.loop(); rec.Verdict != want {
			t.Errorf("%d of 2 held-back points with the change: %q\n%s", held, rec.Verdict, r.log.String())
		}
	}
}

func TestImproveLoop_DeliveriesThatWerePrunedAway(t *testing.T) {
	r := newCompareRig(t, map[string]string{"own-c": "www"})
	r.withoutPoints()
	drop := func(digest string) {
		t.Helper()
		for _, rep := range readEffectRuns(r.dir(), "", digest) {
			if err := os.RemoveAll(rep.Results[0].Kept); err != nil {
				t.Fatal(err)
			}
		}
	}
	digest := ""
	r.atRun = func(side string, _ int) {
		if side == "after" {
			loops, _ := readLoops(r.dir())
			digest = loops[0].Baseline
			drop(digest)
		}
	}
	if rec := r.loop(); rec.Verdict != loopKept || len(r.sides) != 6 {
		t.Fatalf("baseline work pruned while the change was measured: %q after %d runs", rec.Verdict, len(r.sides))
	}
	r.atRun, r.reply = nil, `{"instructions":[],"skills":[],"why":"no"}`
	time.Sleep(2 * time.Millisecond)
	if r.loop(); len(r.sides) != 9 {
		t.Errorf("a baseline whose work is gone was used again: %d runs", len(r.sides))
	}
}

func TestImproveLoop_ComparisonGoesOnWhereItStopped(t *testing.T) {
	r := newCompareRig(t, map[string]string{"own-c": "www"})
	r.withoutPoints()
	good, broken := r.llm.GenerateFn, true
	r.llm.GenerateFn = func(ctx context.Context, req model.GenerateRequest) (*model.GenerateResponse, error) {
		if broken && r.judged == 3 {
			return &model.GenerateResponse{Text: "Both are fine.", FinishReason: "stop"}, nil
		}
		return good(ctx, req)
	}
	rec, err := r.once(context.Background())
	if err == nil || rec.State != loopMeasuring || len(rec.Pairs) != 1 {
		t.Fatalf("%v, %+v", err, rec)
	}
	broken = false
	if done := r.loop(); done.Time != rec.Time || done.Verdict != loopKept || len(done.Pairs) != 3 || len(r.sides) != 6 || r.judged != 7 {
		t.Errorf("%+v after %d runs and %d comparisons", done, len(r.sides), r.judged)
	}
}

func TestDashLoops_ShowsTheTally(t *testing.T) {
	r := newCompareRig(t, map[string]string{"own-c": "wtw", "own-held": "wtt"})
	r.withoutPoints()
	r.loop()
	row := dashEval{loops: &dashLoops{l: r.improveLoop, base: context.Background()}}.Loops().Loops[0]
	if row.Gains != "2 won · 0 lost · 1 tied · held back: 1 won · 0 lost · 2 tied" || len(row.Runs) != 0 || len(row.Pairs) != 3 || row.Pairs[1].Result != "tied" {
		t.Errorf("row = %+v", row)
	}
	if text := fmt.Sprintf("%+v", row); strings.Contains(text, "REASON own-held") || !strings.Contains(text, "X = before: REASON own-c") {
		t.Errorf("row = %s", text)
	}
}

func TestCompared_IsNoPartOfAPointsTotal(t *testing.T) {
	side := func(passed bool) []*eval.Report {
		return []*eval.Report{effectReport(eval.TaskResult{TaskID: "own-c", Passed: passed, Compared: true}, eval.TaskResult{TaskID: "f", Passed: passed})}
	}
	if e := compareSkillRuns(side(false), side(true)); e.Compared != 1 || e.Gain != 1 {
		t.Errorf("effect = %+v", e)
	}
	r := newCompareRig(t, map[string]string{"own-c": "www"})
	for _, id := range skillEffectTasks(context.Background(), r.dataDir, nil, nil, 0) {
		if id == "own-c" {
			t.Error("a skill is measured on a check that has no points")
		}
	}
}

func TestAnswerKeeper_KeepsTheAnswerAsAFile(t *testing.T) {
	c := &commonFlags{dataDir: t.TempDir()}
	kept := answerKeeper(c)(context.Background(), &eval.Task{ID: "own-a"}, "The seal is worn.")
	files, err := deliveredBy(effectReport(eval.TaskResult{TaskID: "own-a", Passed: true, Kept: kept}), "own-a")
	if err != nil || len(files) != 1 || files[0].Name != "answer.txt" || !strings.Contains(files[0].Text, "The seal is worn.") {
		t.Fatalf("kept in %q: %+v, %v", kept, files, err)
	}
	if want := filepath.Join(c.dataDir, "eval-artifacts", "work", "own-a"); filepath.Dir(kept) != want {
		t.Errorf("kept in %s, want a folder in %s", kept, want)
	}
}

func TestOwnChecks_ACheckWithoutPointsSaysHowItIsJudged(t *testing.T) {
	r := newCompareRig(t, map[string]string{"own-c": "www", "own-held": "www"})
	var out bytes.Buffer
	listChecks(&out, r.dataDir)
	if err := showCheck(&out, r.dataDir, "own-held"); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"own-c                     judged by comparison  work", " 7 points", "judged by comparison, held back\n"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("%q is missing:\n%s", want, out.String())
		}
	}
	if err := (checkGrading{dataDir: r.dataDir, files: t.TempDir()}).run(context.Background(), &out, "own-c"); err == nil || !strings.Contains(err.Error(), "no points to grade") {
		t.Errorf("grading a check without points: %v", err)
	}
}
