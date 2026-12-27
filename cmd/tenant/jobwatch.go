package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	croneng "tenant/internal/cron"
	"tenant/internal/datalock"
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

	jobWinCostMax   = 1.5
	jobSavingMax    = 0.8
	jobSavingAllows = 1.2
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
		err = jobEnded("improvement is off for this scheduled job")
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
	job, _, err := s.changedBy(rec)
	switch {
	case err != nil || rec.Outcome != jobWatched:
	case !job.Improves():
		err = jobEnded("improvement is off for this scheduled job")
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
	if err == nil && rec.Outcome == jobRevertWaiting {
		return nil, nil
	}
	if err == nil {
		ready, failed := p.compareRuns(ctx, rec, job, hist)
		if failed != nil || !ready {
			return nil, failed
		}
		_, err = p.setups().watching(rec)
	}
	var ended jobEnded
	if errors.As(err, &ended) {
		rec.Outcome, rec.Error, rec.Ended = jobClosed+ended.Error(), "", time.Now().UTC()
		return rec, rec.save(p.dir())
	}
	if err != nil {
		return nil, err
	}
	seconds, tokens := rec.ratios()
	rec.Verdict, rec.Outcome = watchVerdict(rec.Compared.Shown, seconds, tokens), loopApplied
	if rec.Verdict != loopKept {
		rec.Outcome = jobRevertWaiting
	}
	if err := rec.save(p.dir()); err != nil || rec.Verdict == loopKept || !p.accept(ctx) {
		return rec, err
	}
	return rec, p.revert(ctx, rec)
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
		if slices.ContainsFunc(rec.Pairs, func(p loopPair) bool { return p.Run == i+1 }) {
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
	case before.Failed != "" && after.Failed != "":
		return loopPair{Outcome: improve.PairTie}, nil
	case before.Failed != "":
		return loopPair{Outcome: improve.PairAfter}, nil
	case after.Failed != "":
		return loopPair{Outcome: improve.PairBefore}, nil
	}
	if err := p.mayGoOn(); err != nil {
		return loopPair{}, err
	}
	llm, err := p.model(ctx, job.Internal())
	if err != nil {
		return loopPair{}, err
	}
	res, err := improve.CompareBothWays(ctx, llm, job.Prompt, before.delivery(), after.delivery())
	return loopPair{Outcome: res.Outcome, Leaned: res.Leaned, Reasons: res.Reasons, Lacks: res.AfterLacks}, err
}

func (r jobRun) delivery() []improve.ReaderFile {
	return []improve.ReaderFile{{Name: "answer", Text: cmp.Or(r.Answer, "(no answer)")}}
}

func watchVerdict(t loopTally, seconds, tokens float64) string {
	most, least := max(seconds, tokens), min(seconds, tokens)
	switch {
	case t.Lost > t.Won:
		return loopWorse
	case t.Lost > 0:
		return loopNoGain
	case t.Won >= comparisonWinsMin && most <= jobWinCostMax, least <= jobSavingMax && most <= jobSavingAllows:
		return loopKept
	}
	return loopNoGain
}

func runSeconds(r jobRun) float64 { return r.Seconds }
func runTokens(r jobRun) float64  { return float64(r.Tokens) }

func medianRun(runs []jobRun, of func(jobRun) float64) float64 {
	var known []float64
	for _, r := range runs {
		if v := of(r); v > 0 {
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

func (r *loopRecord) ratios() (seconds, tokens float64) {
	ratio := func(before, after float64) float64 {
		if before == 0 || after == 0 {
			return 1
		}
		return after / before
	}
	return ratio(r.medians(runSeconds)), ratio(r.medians(runTokens))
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
	if err := l.undo(ctx, rec); err != nil {
		rec.Error = "not reverted: " + err.Error()
		return errors.Join(err, rec.save(l.dir()))
	}
	rec.Outcome, rec.Error, rec.Ended = jobReverted, "", time.Now().UTC()
	return rec.save(l.dir())
}

func (l *improveLoop) undo(ctx context.Context, rec *loopRecord) error {
	if err := rec.madeFor(l.agentID); err != nil {
		return err
	}
	setups := l.setups()
	lock, err := datalock.File(setups.dir(), true)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Release() }()
	_, set, err := setups.changedBy(rec)
	if err != nil {
		return err
	}
	was := rec.Undo
	if was.Setup == nil {
		return setups.remove(ctx, rec.Job)
	}
	for _, ch := range rec.Change.Skills {
		if err := l.undoSkill(ctx, cronSetupAgent+rec.Job, ch, was.Skills[ch.Name]); err != nil {
			return err
		}
	}
	edited := cronSetup{Instructions: was.Instructions, Agent: was.Written}.with(set.Instructions)
	return setups.save(rec.Job, cronSetup{Replaces: set.Replaces, Instructions: edited, Agent: set.Agent, Since: time.Now().UTC()})
}

func (l *improveLoop) undoSkill(ctx context.Context, own string, ch improve.ChangedSkill, was *skills.Skill) error {
	cur, err := l.st.GetByName(ctx, own, ch.Name)
	if err != nil || cur == nil || skillDigest(cur) != skillDigest(&skills.Skill{Name: ch.Name, Description: ch.Description, Recipe: ch.Recipe}) {
		return err
	}
	if was == nil {
		return l.st.DropAgent(ctx, own, ch.Name)
	}
	back := *was
	if cur.Trust != skills.TrustTrusted {
		back.Trust = cur.Trust
	}
	_, err = l.st.UpsertWithSource(ctx, &back, "revert")
	return err
}

func (l *improveLoop) revertWaiting(ctx context.Context, when string) error {
	rec, err := loopThat(l.dir(), when, "waiting for a revert", func(r *loopRecord) bool { return r.Outcome == jobRevertWaiting })
	if err != nil {
		return err
	}
	return l.revert(ctx, rec)
}

func keepLoop(dir, when string) (*loopRecord, error) {
	r, err := loopThat(dir, when, "waiting for a revert", func(r *loopRecord) bool { return r.Outcome == jobRevertWaiting })
	if err != nil {
		return nil, err
	}
	r.Outcome, r.Error = jobKeptByOwner, ""
	return r, r.save(dir)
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
	if rec.Outcome == loopWaiting {
		return "Suggestion waiting"
	}
	job, err := m.setups.watching(rec)
	if err != nil {
		return ""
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
