package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"time"

	croneng "tenant/internal/cron"
	"tenant/internal/improve"
	"tenant/internal/memory/skills"
	"tenant/internal/runtrace"
)

const (
	jobWatched       = "being watched"
	jobRevertWaiting = "revert waiting for you"
	jobReverted      = "reverted"
	jobKeptByOwner   = "kept by you"
	jobWidened       = "applied to the agent too"
	jobClosed        = "closed: "
	jobTakenBack     = ", and the change was taken back"

	jobWinCostMax   = 1.5
	jobSavingMax    = 0.8
	jobSavingAllows = 1.2
	jobSecondsMin   = 2
	jobTokensMin    = 200

	jobPromptEdited = jobEnded("the job's prompt was edited")
	jobImproveOff   = jobEnded("improvement is off for this scheduled job")
)

type jobEnded string

func (e jobEnded) Error() string { return string(e) }

func (r *loopRecord) underWatch() bool {
	return r.Job != "" && (r.Outcome == jobWatched || r.Outcome == jobRevertWaiting)
}

func (r *loopRecord) open() bool { return r.Outcome == loopWaiting || r.underWatch() }

func (r *loopRecord) canWiden() bool {
	return r.Job != "" && r.Verdict == loopKept && r.Outcome == loopApplied
}

func (r *loopRecord) madeFor(agentID string) error {
	if r.Agent != agentID {
		return fmt.Errorf("the suggestion %s was made for the agent %q, not %q", r.Time, r.Agent, agentID)
	}
	return nil
}

func (s cronSetups) find(id string) (croneng.JobDef, error) {
	lc, err := loadLaunchConfig(s.cfgDir)
	if err != nil {
		return croneng.JobDef{}, err
	}
	for _, j := range lc.Cron.Jobs {
		if j.ID == id {
			return croneng.JobDef(j).With(cronDefaultsFrom(lc)), nil
		}
	}
	return croneng.JobDef{}, jobEnded("the scheduled job is not there any more")
}

func (s cronSetups) improving(id string) (croneng.JobDef, error) {
	job, err := s.find(id)
	if err == nil && !job.Improves() {
		err = jobImproveOff
	}
	return job, err
}

func (s cronSetups) suggestedFor(rec *loopRecord) (croneng.JobDef, error) {
	job, err := s.improving(rec.Job)
	if err == nil && rec.Prompt != job.PromptDigest() {
		err = jobPromptEdited
	}
	return job, err
}

func (s cronSetups) changedBy(rec *loopRecord) (croneng.JobDef, *cronSetup, error) {
	job, err := s.find(rec.Job)
	if err != nil {
		return job, nil, err
	}
	set, err := s.load(rec.Job)
	if err == nil && (set == nil || !set.Since.Equal(rec.Live)) {
		err = jobEnded("the job's own setup was reset or replaced")
	}
	return job, set, err
}

func (s cronSetups) watching(rec *loopRecord) (croneng.JobDef, error) {
	job, err := s.find(rec.Job)
	if err == nil && rec.Outcome != loopWaiting {
		job, _, err = s.changedBy(rec)
	}
	switch {
	case err != nil || rec.Outcome == jobRevertWaiting:
	case rec.Prompt != job.PromptDigest():
		err = jobPromptEdited
	case rec.Outcome == loopWaiting:
	case !job.Improves():
		err = jobImproveOff
	case !job.Enabled:
		err = jobEnded("the scheduled job is switched off")
	}
	return job, err
}

func runsSince(ctx context.Context, hist []croneng.RunRecord, traces *runtrace.Store, job croneng.JobDef, since time.Time) ([]jobRun, error) {
	runs, err := jobRuns(ctx, hist, traces, job)
	return slices.DeleteFunc(runs, func(r jobRun) bool { return !r.Started.After(since) }), err
}

func (p jobsPass) watch(ctx context.Context, rec *loopRecord, hist []croneng.RunRecord) (*loopRecord, error) {
	job, err := p.setups().watching(rec)
	if err == nil && rec.Outcome == jobWatched {
		var ready bool
		if ready, err = p.compareRuns(ctx, rec, job, hist); err == nil && !ready {
			return nil, nil
		}
		if err == nil {
			_, err = p.setups().watching(rec)
		}
	}
	var ended jobEnded
	if errors.As(err, &ended) {
		return rec, p.close(ctx, rec, ended)
	}
	if err != nil {
		return nil, err
	}
	if rec.Outcome == loopWaiting {
		return p.applyAgain(ctx, rec, job, hist)
	}
	var decided *loopRecord
	if rec.Outcome == jobWatched {
		if err := p.judgeWatched(rec); err != nil || rec.Outcome == loopApplied {
			return rec, err
		}
		decided = rec
	}
	if !p.accept(ctx) {
		return decided, nil
	}
	return rec, p.revert(ctx, rec)
}

func (p jobsPass) judgeWatched(rec *loopRecord) error {
	failed := 0
	for _, run := range rec.Later {
		if run.Failed != "" {
			failed++
		}
	}
	rec.Verdict, rec.Outcome = watchVerdict(rec.Compared.Shown, rec.ratio(runSeconds, jobSecondsMin), rec.ratio(runTokens, jobTokensMin), failed), loopApplied
	if rec.Verdict != loopKept {
		rec.Outcome = jobRevertWaiting
	}
	return rec.save(p.dir())
}

func (p jobsPass) close(ctx context.Context, rec *loopRecord, why jobEnded) error {
	if why == jobImproveOff {
		return p.decide(rec, jobWatched, "not reverted: ", func() error {
			if err := p.setups().undo(ctx, rec); err != nil {
				return err
			}
			rec.end(jobClosed + why.Error() + jobTakenBack)
			return nil
		})
	}
	return p.decide(rec, rec.Outcome, "", func() error {
		if rec.Outcome = jobClosed + why.Error(); why != jobPromptEdited {
			rec.Ended = time.Now().UTC()
		}
		return nil
	})
}

func (r *loopRecord) end(outcome string) { r.Outcome, r.Error, r.Ended = outcome, "", time.Now().UTC() }

func (p jobsPass) applyAgain(ctx context.Context, rec *loopRecord, job croneng.JobDef, hist []croneng.RunRecord) (*loopRecord, error) {
	if job.ImproveMode() != croneng.ImproveAllow || !p.accept(ctx) {
		return nil, nil
	}
	failed := p.apply(ctx, rec)
	if failed == nil || rec.Outcome != loopWaiting {
		return rec, failed
	}
	made, err := time.Parse(loopTimeFormat, rec.Time)
	if err != nil {
		return rec, errors.Join(failed, err)
	}
	runs, err := runsSince(ctx, hist, p.traces, job, made)
	if err == nil && len(runs) >= jobRunsNeeded {
		rec.Outcome = jobClosed + "it could not be applied"
		err = rec.save(p.dir())
	}
	return rec, errors.Join(failed, err)
}

func (p jobsPass) compareRuns(ctx context.Context, rec *loopRecord, job croneng.JobDef, hist []croneng.RunRecord) (ready bool, err error) {
	if len(rec.Later) == 0 {
		runs, err := runsSince(ctx, hist, p.traces, job, rec.Live)
		if err != nil || len(runs) < jobRunsNeeded {
			return false, err
		}
		rec.Later, rec.Runs = runs[len(runs)-jobRunsNeeded:], jobRunsNeeded
		if err := rec.save(p.dir()); err != nil {
			return false, err
		}
	}
	rec.Unjudged = false
	for i, after := range rec.Later {
		if slices.ContainsFunc(rec.Pairs, func(p loopPair) bool { return p.Run == i+1 }) || rec.Read[i].Failed != "" && after.Failed != "" {
			continue
		}
		pair, err := p.comparePair(ctx, job, rec.Read[i], after)
		if errors.Is(err, errModelOutside) {
			rec.Unjudged = true
			continue
		}
		if err != nil {
			return false, fmt.Errorf("pair %d: %w", i+1, err)
		}
		pair.Check, pair.Run = rec.jobLabel(), i+1
		rec.Pairs = append(rec.Pairs, pair)
		if err := rec.save(p.dir()); err != nil {
			return false, err
		}
	}
	rec.Compared = cmp.Or(rec.tallyPairs(), &loopTallies{})
	return true, nil
}

func (p jobsPass) comparePair(ctx context.Context, job croneng.JobDef, before, after jobRun) (loopPair, error) {
	switch {
	case before.Failed != "":
		return loopPair{Outcome: improve.PairAfter}, nil
	case after.Failed != "":
		return loopPair{Outcome: improve.PairBefore}, nil
	}
	if err := p.mayGoOn(); err != nil {
		return loopPair{}, err
	}
	llm, err := p.modelFor(ctx, job.ID)
	if err != nil {
		return loopPair{}, err
	}
	res, err := improve.CompareBothWays(ctx, llm, job.Prompt, before.delivery(), after.delivery())
	return loopPair{Outcome: res.Outcome, Leaned: res.Leaned, Reasons: res.Reasons, Lacks: res.AfterLacks}, err
}

func (r jobRun) delivery() []improve.ReaderFile {
	return []improve.ReaderFile{{Name: "answer", Text: cmp.Or(r.Answer, "(no answer)")}}
}

func watchVerdict(t loopTally, seconds, tokens float64, failed int) string {
	most, least := max(seconds, tokens), min(seconds, tokens)
	switch {
	case t.Lost > t.Won, failed == jobRunsNeeded:
		return loopWorse
	case t.Lost > 0:
		return loopNoGain
	case t.Won >= comparisonWinsMin && most <= jobWinCostMax, failed == 0 && least <= jobSavingMax && most <= jobSavingAllows:
		return loopKept
	}
	return loopNoGain
}

func runSeconds(r jobRun) float64 { return r.Seconds }
func runTokens(r jobRun) float64  { return float64(r.Tokens) }

func medianRun(runs []jobRun, of func(jobRun) float64) float64 {
	var known []float64
	for _, r := range runs {
		if v := of(r); v > 0 && r.Failed == "" {
			known = append(known, v)
		}
	}
	if len(known) == 0 {
		return 0
	}
	slices.Sort(known)
	return (known[(len(known)-1)/2] + known[len(known)/2]) / 2
}

func (r *loopRecord) medians(of func(jobRun) float64) (before, after float64) {
	return medianRun(r.Read[:min(len(r.Read), jobRunsNeeded)], of), medianRun(r.Later, of)
}

func (r *loopRecord) ratio(of func(jobRun) float64, least float64) float64 {
	before, after := r.medians(of)
	if before == 0 || after == 0 || math.Abs(after-before) < least {
		return 1
	}
	return after / before
}

func (r *loopRecord) figures(sep string) string {
	parts := []string{r.Compared.Shown.text(sep)}
	for _, side := range []struct{ leaned, text string }{{improve.PairAfter, "leaning to the change"}, {improve.PairBefore, "leaning against it"}} {
		n := 0
		for _, p := range r.Pairs {
			if p.Outcome == improve.PairTie && p.Leaned == side.leaned {
				n++
			}
		}
		if n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, side.text))
		}
	}
	if r.Unjudged {
		parts = append(parts, "answers not compared (internal data, external model)")
	}
	if before, after := r.medians(runSeconds); before > 0 && after > 0 {
		parts = append(parts, fmt.Sprintf("%.1f to %.1f s", before, after))
	}
	if before, after := r.medians(runTokens); before > 0 && after > 0 {
		parts = append(parts, fmt.Sprintf("%.0f to %.0f tokens", before, after))
	}
	return strings.Join(parts, sep)
}

func (l *improveLoop) revert(ctx context.Context, rec *loopRecord) error {
	return l.decide(rec, jobRevertWaiting, "not reverted: ", func() error {
		if err := rec.madeFor(l.agentID); err != nil {
			return err
		}
		if err := l.setups().undo(ctx, rec); err != nil {
			return err
		}
		rec.end(jobReverted)
		return nil
	})
}

func (s cronSetups) undo(ctx context.Context, rec *loopRecord) error {
	_, set, err := s.changedBy(rec)
	if err != nil {
		return err
	}
	was := rec.Undo
	if was.Setup == nil {
		return s.remove(ctx, rec.Job)
	}
	for _, ch := range rec.Change.Skills {
		old := was.Skills[ch.Name]
		if old != nil && was.Setup.Replaces && !set.Replaces && was.Setup.Own[ch.Name] != skillDigest(old) {
			old = nil
		}
		if err := s.undoSkill(ctx, cronSetupAgent+rec.Job, ch, old); err != nil {
			return err
		}
	}
	edited := cronSetup{Instructions: was.Instructions, Agent: was.Written}.with(set.Instructions)
	return s.settle(ctx, rec.Job, cronSetup{Replaces: set.Replaces, Instructions: edited, Agent: set.Agent, Base: set.Base, Own: was.Setup.Own, Since: time.Now().UTC()})
}

func (s cronSetups) undoSkill(ctx context.Context, own string, ch improve.ChangedSkill, was *skills.Skill) error {
	cur, err := s.st.GetByName(ctx, own, ch.Name)
	if err != nil || cur == nil || skillDigest(cur) != skillDigest(&skills.Skill{Name: ch.Name, Description: ch.Description, Recipe: ch.Recipe}) {
		return err
	}
	if was == nil {
		return s.st.DropAgent(ctx, own, ch.Name)
	}
	back := *was
	if cur.Trust != skills.TrustTrusted {
		back.Trust = cur.Trust
	}
	_, err = s.st.UpsertWithSource(ctx, &back, "revert")
	return err
}

func (s cronSetups) takeOut(ctx context.Context, job string) error {
	dir := filepath.Join(s.dataDir, "eval-artifacts")
	loops, _ := readLoops(dir)
	for _, rec := range loops {
		if rec.Agent != s.agentID || rec.Job != job || !rec.underWatch() {
			continue
		}
		now, _, err := s.changedBy(rec)
		var gone jobEnded
		if errors.As(err, &gone) {
			continue
		}
		switch {
		case err != nil:
		case rec.Outcome == jobWatched && rec.Prompt != now.PromptDigest():
			rec.Outcome = jobClosed + jobPromptEdited.Error()
		default:
			if err = s.undo(ctx, rec); err == nil && rec.Outcome == jobWatched {
				rec.end(jobClosed + "the job was frozen" + jobTakenBack)
			} else if err == nil {
				rec.end(jobReverted)
			}
		}
		if err == nil {
			err = rec.save(dir)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (l *improveLoop) revertWaiting(ctx context.Context, when string) error {
	rec, err := loopThat(l.dir(), when, "waiting for a revert", func(r *loopRecord) bool { return r.Outcome == jobRevertWaiting })
	if err != nil {
		return err
	}
	return l.revert(ctx, rec)
}

func keepLoop(dir, when string) (*loopRecord, error) {
	return endLoop(dir, when, "waiting for a revert", jobRevertWaiting, jobKeptByOwner)
}

func (l *improveLoop) widen(ctx context.Context, when string) error {
	rec, err := loopThat(l.dir(), when, "a change kept for one scheduled job only", (*loopRecord).canWiden)
	if err != nil {
		return err
	}
	err = l.keepsInside(rec)
	var wide *loopRecord
	if err == nil {
		wide, err = l.forAgent(ctx, rec)
	}
	if err == nil {
		err = l.write(ctx, wide)
	}
	if err != nil {
		rec.Error = "not applied to the agent: " + err.Error()
		return errors.Join(err, rec.save(l.dir()))
	}
	rec.Outcome, rec.Error = jobWidened, ""
	return rec.save(l.dir())
}

func (l *improveLoop) forAgent(ctx context.Context, rec *loopRecord) (*loopRecord, error) {
	sl, err := agentSoul(l.cfgDir, l.agentID)
	if err != nil {
		return nil, err
	}
	now := sl.Instructions.Items
	wide := &loopRecord{Time: rec.Time, Agent: rec.Agent, Instructions: now, Skills: maps.Clone(rec.Skills), Change: &improve.Change{Skills: rec.Change.Skills}}
	if want := rec.Change.Instructions; want != nil {
		wide.Change.Instructions = cronSetup{Instructions: want, Agent: rec.Instructions}.with(now)
	}
	for _, ch := range rec.Change.Skills {
		sk, err := l.st.GetByName(ctx, l.agentID, ch.Name)
		if err != nil {
			return nil, err
		}
		if sk == nil {
			delete(wide.Skills, ch.Name)
		}
	}
	return wide, nil
}

func (m *cronManager) improveSaid(ctx context.Context, rec *loopRecord) string {
	job, err := m.setups.watching(rec)
	if err != nil {
		return ""
	}
	if rec.Outcome == loopWaiting {
		return "Suggestion waiting"
	}
	if rec.Outcome == jobRevertWaiting {
		return "Revert waiting"
	}
	runs, err := runsSince(ctx, loadCronHistory(m.setups.dataDir), m.traces, job, rec.Live)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("Change watched: %d of %d runs", min(len(runs), jobRunsNeeded), jobRunsNeeded)
}
