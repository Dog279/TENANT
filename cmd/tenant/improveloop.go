package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"tenant/internal/datalock"
	"tenant/internal/eval"
	"tenant/internal/improve"
	"tenant/internal/memory/skills"
	"tenant/internal/memory/soul"
	"tenant/internal/model"
)

type improveLoop struct {
	dataDir    string
	cfgDir     string
	agentID    string
	only       []string
	runs       int
	atOnce     int
	models     func([]*eval.Task) (string, error)
	ready      func(ctx context.Context, only map[string]bool) error
	st         *skills.Store
	live       *soul.Live
	run        func(*soul.Soul) skillEffectRun
	llm        func(context.Context) (model.LLM, string, error)
	emb        model.Embedder
	embProfile model.Profile
	accept     func(context.Context) bool
	stop       func() error
	out        io.Writer
}

type loopSetup struct {
	skills []*skills.Skill
	soul   *soul.Soul
	digest string
}

func (l *improveLoop) dir() string { return filepath.Join(l.dataDir, "eval-artifacts") }

func (l *improveLoop) say(format string, a ...any) {
	fmt.Fprintf(l.out, time.Now().Format("15:04:05")+"  "+format+"\n", a...)
}

func (l *improveLoop) lockFile() string { return filepath.Join(l.dir(), "loop.lock") }

func (l *improveLoop) busy() bool {
	lock, err := datalock.ExclusiveFileIfThere(l.lockFile())
	if err == nil {
		_ = lock.Release()
	}
	return errors.Is(err, datalock.ErrBusy)
}

func (l *improveLoop) once(ctx context.Context) (*loopRecord, error) {
	lock, err := datalock.ExclusiveFile(l.lockFile())
	if errors.Is(err, datalock.ErrBusy) {
		return nil, errors.New("another improvement loop is running in this data folder")
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = lock.Release() }()
	tasks, err := l.checks()
	if err != nil || len(tasks) == 0 {
		return nil, err
	}
	if l.ready != nil {
		if err := l.ready(ctx, taskIDs(tasks)); err != nil {
			return nil, err
		}
	}
	now, err := l.current(ctx, tasks)
	if err != nil {
		return nil, err
	}
	rec, err := l.open(tasks, now)
	if err != nil {
		return nil, err
	}
	err = l.steps(ctx, rec, tasks, now)
	if errors.Is(err, errSetupChanged) {
		return rec, l.finish(rec, loopStale)
	}
	if err != nil {
		if !errors.Is(err, errImproveStopped) {
			rec.Error = err.Error()
		}
		return rec, errors.Join(err, rec.save(l.dir()))
	}
	return rec, nil
}

func taskIDs(tasks []*eval.Task) map[string]bool {
	out := map[string]bool{}
	for _, t := range tasks {
		out[t.ID] = true
	}
	return out
}

func (l *improveLoop) mayGoOn() error {
	if l.stop == nil {
		return nil
	}
	return l.stop()
}

func (l *improveLoop) agents() int {
	if l.atOnce > 0 {
		return l.atOnce
	}
	ic, _ := savedImprove(l.cfgDir)
	return ic.RunsAtOnce()
}

func (l *improveLoop) checks() ([]*eval.Task, error) {
	tasks, bad := eval.LoadOwnTasks(checksDir(l.dataDir, checksOwn))
	for _, b := range bad {
		evalNote("skipped a check of your own: %v", b)
	}
	if len(l.only) > 0 {
		for _, id := range l.only {
			if !slices.ContainsFunc(tasks, func(t *eval.Task) bool { return t.ID == id }) {
				return nil, fmt.Errorf("there is no live check %q: tenant improve check list shows them", id)
			}
		}
		tasks = slices.DeleteFunc(tasks, func(t *eval.Task) bool { return !slices.Contains(l.only, t.ID) })
	}
	if len(tasks) > 0 && !slices.ContainsFunc(tasks, shown) {
		return nil, errors.New("all of these checks are held back, so there is nothing to learn from: give one an expected.hidden list, or held_back: false when it has no points, or add another check")
	}
	slices.SortFunc(tasks, func(a, b *eval.Task) int { return strings.Compare(a.ID, b.ID) })
	return tasks, nil
}

func shown(t *eval.Task) bool {
	for i := range t.Expected.Points {
		if !t.PointHidden(i + 1) {
			return true
		}
	}
	return len(t.Expected.Points) == 0 && !t.WholeHeldBack()
}

func (l *improveLoop) current(ctx context.Context, tasks []*eval.Task) (loopSetup, error) {
	sl, err := agentSoul(l.cfgDir, l.agentID)
	if err != nil {
		return loopSetup{}, err
	}
	list, err := trustedSkills(ctx, l.st, l.agentID)
	if err != nil {
		return loopSetup{}, err
	}
	return l.setup(tasks, list, sl)
}

func (l *improveLoop) setup(tasks []*eval.Task, list []*skills.Skill, sl *soul.Soul) (loopSetup, error) {
	with, err := l.models(tasks)
	if err != nil {
		return loopSetup{}, err
	}
	digest, err := setupDigest(with, tasks, list, sl.Instructions.Items)
	return loopSetup{skills: list, soul: sl, digest: digest}, err
}

func (l *improveLoop) changed(ctx context.Context, tasks []*eval.Task, from loopSetup, c *improve.Change) (loopSetup, error) {
	list, sl := slices.Clone(from.skills), from.soul
	for _, ch := range c.Skills {
		sk, err := l.skill(ctx, ch)
		if err != nil {
			return loopSetup{}, err
		}
		list = slices.DeleteFunc(list, func(old *skills.Skill) bool { return old.Name == ch.Name })
		list = append(list, sk)
	}
	if c.Instructions != nil {
		sl = soulWith(sl, c.Instructions)
	}
	return l.setup(tasks, list, sl)
}

func (l *improveLoop) skill(ctx context.Context, ch improve.ChangedSkill) (*skills.Skill, error) {
	sk := &skills.Skill{
		AgentID: l.agentID, Name: ch.Name, Description: ch.Description, Recipe: ch.Recipe,
		Status: skills.StatusLive, Enabled: true, Trust: skills.TrustTrusted, Origin: skills.OriginInduction,
		Embedding: embedSkill(ctx, l.emb, ch.Name, ch.Description),
	}
	if l.emb != nil && len(sk.Embedding) == 0 {
		return nil, fmt.Errorf("the embedder gave nothing for the skill %q, so no agent would be offered it", ch.Name)
	}
	return sk, nil
}

func (l *improveLoop) open(tasks []*eval.Task, now loopSetup) (*loopRecord, error) {
	var ids []string
	for _, t := range tasks {
		ids = append(ids, t.ID)
	}
	loops, bad := readLoops(l.dir())
	if bad != nil {
		l.say("%v", bad)
	}
	for _, r := range loops {
		if r.State == loopDone || r.Agent != l.agentID || !slices.Equal(r.Checks, ids) {
			continue
		}
		if r.Baseline == now.digest {
			l.say("loop %s goes on where it stopped (%s)", r.Time, r.State)
			r.Error = ""
			return r, nil
		}
		r.State, r.Verdict = loopDone, loopStale
		if err := r.save(l.dir()); err != nil {
			return nil, err
		}
	}
	r := &loopRecord{
		Began: time.Now().UTC(), Agent: l.agentID, State: loopBaseline, Checks: ids, Runs: l.runs,
		Baseline: now.digest, Skills: map[string]string{}, Instructions: now.soul.Instructions.Items, Seconds: map[string]float64{},
	}
	for _, sk := range now.skills {
		r.Skills[sk.Name] = skillDigest(sk)
	}
	if err := r.saveNew(l.dir()); err != nil {
		return nil, err
	}
	l.say("loop %s on %s, %d runs a side", r.Time, strings.Join(ids, ", "), r.Runs)
	return r, pruneLoops(l.dir())
}

func (l *improveLoop) stage(rec *loopRecord, state string, do func() error) error {
	if slices.Index(loopStates, rec.State) > slices.Index(loopStates, state) {
		return do()
	}
	if err := l.mayGoOn(); err != nil {
		return err
	}
	rec.State = state
	if err := rec.save(l.dir()); err != nil {
		return err
	}
	l.say("%s: started", state)
	began := time.Now()
	err := do()
	took := time.Since(began)
	rec.Seconds[state] += took.Seconds()
	if err != nil {
		l.say("%s: stopped after %s: %v", state, took.Round(time.Second), err)
		return err
	}
	l.say("%s: done in %s", state, took.Round(time.Second))
	return rec.save(l.dir())
}

func (l *improveLoop) steps(ctx context.Context, rec *loopRecord, tasks []*eval.Task, now loopSetup) error {
	var before []*eval.Report
	err := l.stage(rec, loopBaseline, func() (err error) {
		before, err = l.side(ctx, "baseline", tasks, now, rec.Runs, nil)
		rec.Before = countRuns(before)
		return err
	})
	if err != nil {
		return err
	}
	if err := l.stage(rec, loopReading, func() error { return l.read(ctx, rec, tasks, before) }); err != nil {
		return err
	}
	if err := l.stage(rec, loopProposing, func() error { return l.propose(ctx, rec, tasks, before, now) }); err != nil {
		return err
	}
	if why := l.refuse(ctx, rec); why != "" {
		return l.finish(rec, why)
	}
	next, err := l.changed(ctx, tasks, now, rec.Change)
	if err != nil {
		return err
	}
	var after []*eval.Report
	had := len(rec.After) + len(rec.Pairs)
	err = l.stage(rec, loopMeasuring, func() (err error) {
		after, err = l.measure(ctx, rec, tasks, before, next)
		return err
	})
	if err != nil {
		return l.unmeasured(ctx, rec, had, err)
	}
	return l.judge(ctx, rec, before, after)
}

type runFailed struct{ error }

func (e runFailed) Unwrap() error { return e.error }

func (l *improveLoop) unmeasured(ctx context.Context, rec *loopRecord, had int, err error) error {
	var failed runFailed
	if ctx.Err() != nil || errors.Is(err, errSetupChanged) || !errors.As(err, &failed) && !errors.Is(err, improve.ErrComparisonUnreadable) {
		return err
	}
	if len(rec.After)+len(rec.Pairs) > had {
		rec.FailedPasses = 0
	}
	if rec.FailedPasses++; rec.FailedPasses < loopPassesMax {
		return err
	}
	return l.finish(rec, loopUnmeasured+": "+cut(oneLineStr(err.Error()), effectWhyChars))
}

func (l *improveLoop) judge(ctx context.Context, rec *loopRecord, before, after []*eval.Report) error {
	e := compareSkillRuns(before, after)
	rec.Gain, rec.GainHidden, rec.Compared = e.Gain, e.GainHidden, rec.tallyPairs()
	if !rec.firstRunHolds(after[0], before) {
		return l.finish(rec, loopDropped)
	}
	if verdict := bothVerdicts(pointsVerdict(e), rec.Compared.verdict()); verdict != loopKept {
		return l.finish(rec, verdict)
	}
	rec.Outcome = loopWaiting
	if err := l.finish(rec, loopKept); err != nil || !l.accept(ctx) {
		return err
	}
	return l.apply(ctx, rec)
}

func (l *improveLoop) finish(rec *loopRecord, verdict string) error {
	rec.State, rec.Verdict = loopDone, verdict
	l.say("%s", rec.line())
	return rec.save(l.dir())
}

func (l *improveLoop) side(ctx context.Context, name string, tasks []*eval.Task, s loopSetup, runs int, goOn func(first *eval.Report) (bool, error)) ([]*eval.Report, error) {
	only := taskIDs(tasks)
	set, err := skills.Open(":memory:")
	if err != nil {
		return nil, err
	}
	defer set.Close()
	for _, sk := range s.skills {
		if err := copySkill(ctx, sk, evalSkillAgent, set); err != nil {
			return nil, err
		}
	}
	sr := &sideRuns{l: l, name: name, tasks: tasks, s: s, set: set, only: only, done: readEffectRuns(l.dir(), "", s.digest), out: make([]*eval.Report, runs)}
	from := 0
	if goOn != nil {
		if err := sr.one(ctx, 0); err != nil {
			return nil, err
		}
		from = 1
		if more, err := goOn(sr.out[0]); err != nil || !more {
			return sr.out[:1], err
		}
	}
	gate := make(chan struct{}, l.agents())
	errs := make([]error, runs)
	var wg sync.WaitGroup
	var stop atomic.Bool
	for n := from; n < runs; n++ {
		gate <- struct{}{}
		if stop.Load() {
			<-gate
			break
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-gate }()
			if errs[n] = sr.one(ctx, n); errs[n] != nil {
				stop.Store(true)
			}
		}()
	}
	wg.Wait()
	if err := failedRuns(errs); err != nil {
		return slices.DeleteFunc(sr.out, func(r *eval.Report) bool { return r == nil }), err
	}
	return sr.out, nil
}

func failedRuns(errs []error) error {
	failed := slices.DeleteFunc(slices.Clone(errs), func(err error) bool { return errors.Is(err, errImproveStopped) })
	return cmp.Or(errors.Join(failed...), errors.Join(errs...))
}

type sideRuns struct {
	l     *improveLoop
	name  string
	tasks []*eval.Task
	s     loopSetup
	set   *skills.Store
	only  map[string]bool
	done  map[string]*eval.Report
	out   []*eval.Report
	mu    sync.Mutex
}

func (sr *sideRuns) one(ctx context.Context, n int) error {
	rep, note := sr.done[effectRunKey("", n)], "already done"
	if rep != nil {
		lost, err := lostWork(rep, sr.tasks)
		if err != nil {
			return err
		}
		if lost != "" {
			rep = nil
		}
	}
	if rep == nil {
		err := sr.l.mayGoOn()
		if err != nil {
			return err
		}
		began := time.Now()
		if rep, err = runUnchanged(sr.unchanged, func() (*eval.Report, error) { return sr.graded(ctx) }); err != nil {
			return fmt.Errorf("%s, run %d: %w", sr.name, n+1, err)
		}
		sr.mu.Lock()
		err = saveEffectRun(sr.l.dir(), effectRunLine{Digest: sr.s.digest, N: n}, rep)
		sr.mu.Unlock()
		if err != nil {
			return err
		}
		note = time.Since(began).Round(time.Second).String()
	}
	sr.mu.Lock()
	defer sr.mu.Unlock()
	sr.out[n] = rep
	sr.l.say("%s, run %d of %d: %s (%s)", sr.name, n+1, len(sr.out), countRuns([]*eval.Report{rep})[0], note)
	return nil
}

func (sr *sideRuns) graded(ctx context.Context) (*eval.Report, error) {
	rep, err := runEffectOnce(ctx, sr.l.run(sr.s.soul), sr.set, sr.only)
	if err == nil {
		err = everyCheckGraded(rep, sr.tasks)
	}
	if err != nil {
		return nil, runFailed{err}
	}
	lost, err := lostWork(rep, sr.tasks)
	if lost != "" {
		err = fmt.Errorf("what the check %s delivered could not be kept", lost)
	}
	return rep, err
}

func (sr *sideRuns) unchanged() error {
	live, _ := eval.LoadOwnTasks(checksDir(sr.l.dataDir, checksOwn))
	now, err := sr.l.setup(onlyTasks(live, sr.only), sr.s.skills, sr.s.soul)
	if err == nil && now.digest != sr.s.digest {
		err = errSetupChanged
	}
	return err
}

func everyCheckGraded(rep *eval.Report, tasks []*eval.Task) error {
	for _, t := range tasks {
		i := slices.IndexFunc(rep.Results, func(r eval.TaskResult) bool { return r.TaskID == t.ID })
		switch {
		case i < 0:
			return fmt.Errorf("the check %s did not run", t.ID)
		case rep.Results[i].Skipped:
			return fmt.Errorf("the check %s was skipped: %s", t.ID, rep.Results[i].SkipReason)
		case rep.Results[i].Ungraded:
			return fmt.Errorf("the check %s could not be graded, twice: %s", t.ID, cut(strings.Join(rep.Results[i].Failures, "; "), 600))
		}
	}
	return nil
}

func countRuns(runs []*eval.Report) []loopCount {
	var out []loopCount
	for _, rep := range runs {
		var c loopCount
		for _, t := range tallyChecks([]*eval.Report{rep}) {
			if t.hidden {
				c.HeldBack, c.HeldBackOf = c.HeldBack+t.passed, c.HeldBackOf+t.runs
			} else {
				c.Shown, c.ShownOf = c.Shown+t.passed, c.ShownOf+t.runs
			}
		}
		out = append(out, c)
	}
	return out
}

func beatsAverage(first *eval.Report, before []*eval.Report) bool {
	sum := 0
	for _, c := range countRuns(before) {
		sum += c.Shown + c.HeldBack
	}
	c := countRuns([]*eval.Report{first})[0]
	return c.ShownOf == 0 || (c.Shown+c.HeldBack)*len(before) > sum
}

func (l *improveLoop) read(ctx context.Context, rec *loopRecord, tasks []*eval.Task, before []*eval.Report) error {
	for _, t := range tasks {
		if t.Work == nil && !t.ByComparison() || !shown(t) || slices.ContainsFunc(rec.Notes, func(n loopNote) bool { return n.Check == t.ID }) {
			continue
		}
		delivered, err := newestDelivered(t.ID, before)
		if err != nil {
			return err
		}
		if len(delivered) == 0 {
			l.say("%s: no run has delivered files to read", t.ID)
			continue
		}
		var sources []improve.ReaderFile
		if t.WorkDir() != "" {
			if sources, err = readerFiles(t.WorkDir()); err != nil {
				return err
			}
		}
		llm, _, err := l.llm(ctx)
		if err != nil {
			return err
		}
		text, err := improve.ReadWork(ctx, llm, t.Prompt, sources, delivered)
		if err != nil {
			return fmt.Errorf("%s: %w", t.ID, err)
		}
		rec.Notes = append(rec.Notes, loopNote{Check: t.ID, Text: text})
		if err := rec.save(l.dir()); err != nil {
			return err
		}
	}
	return nil
}

func newestDelivered(id string, runs []*eval.Report) ([]improve.ReaderFile, error) {
	for _, rep := range slices.Backward(runs) {
		for _, r := range rep.Results {
			if r.TaskID != id || r.Kept == "" {
				continue
			}
			if files, err := readerFiles(filepath.Join(r.Kept, "files")); err != nil || len(files) > 0 {
				return files, err
			}
		}
	}
	return nil, nil
}

func readerFiles(folder string) ([]improve.ReaderFile, error) {
	files, left, err := deliveredFiles(folder, "", nil)
	if err != nil {
		return nil, err
	}
	rendered, err := renderDelivered(folder, files, left)
	if err != nil {
		return nil, err
	}
	var out []improve.ReaderFile
	for _, f := range rendered {
		if f.Note != "" {
			f.Text = "[" + f.Note + "]\n" + f.Text
		}
		out = append(out, improve.ReaderFile{Name: f.Name, Text: f.Text, More: f.More})
	}
	return out, nil
}

func (l *improveLoop) propose(ctx context.Context, rec *loopRecord, tasks []*eval.Task, before []*eval.Report, now loopSetup) error {
	if rec.Change != nil {
		return nil
	}
	in := improve.ChangeInput{Work: loopEvidence(rec, tasks, before), Instructions: now.soul.Instructions.Items}
	if !slices.ContainsFunc(in.Work, func(w improve.CheckEvidence) bool { return len(w.Failed) > 0 || w.Notes != "" }) {
		rec.Change = &improve.Change{Why: "no shown point failed and there are no reader's notes"}
		return nil
	}
	for _, sk := range now.skills {
		in.Skills = append(in.Skills, improve.ChangedSkill{Name: sk.Name, Description: sk.Description, Recipe: sk.Recipe})
	}
	loops, bad := readLoops(l.dir())
	if bad != nil {
		l.say("%v", bad)
	}
	in.Tried = triedChanges(loops, l.agentID, "", rec.Checks)
	llm, _, err := l.llm(ctx)
	if err != nil {
		return err
	}
	change, err := improve.ProposeChange(ctx, llm, in)
	if err != nil {
		return err
	}
	rec.Change = &change
	l.say("change: %s: %s", rec.changedNames(), change.Why)
	return nil
}

func loopEvidence(rec *loopRecord, tasks []*eval.Task, before []*eval.Report) []improve.CheckEvidence {
	var out []improve.CheckEvidence
	for _, t := range tasks {
		if !shown(t) {
			continue
		}
		ev := improve.CheckEvidence{Brief: t.Prompt}
		for i, point := range t.Expected.Points {
			f := improve.FailedPoint{Point: point}
			for _, rep := range before {
				for _, r := range rep.Results {
					if r.TaskID != t.ID || i >= len(r.Points) || r.Points[i].Hidden || t.PointHidden(i+1) {
						continue
					}
					f.Runs++
					if !r.Points[i].Passed {
						f.Failed++
						f.Why = r.Points[i].Why
					}
				}
			}
			if f.Failed > 0 {
				ev.Failed = append(ev.Failed, f)
			}
		}
		for _, n := range rec.Notes {
			if n.Check == t.ID {
				ev.Notes = n.Text
			}
		}
		out = append(out, ev)
	}
	return out
}

func (l *improveLoop) refuse(ctx context.Context, rec *loopRecord) string {
	if rec.Change.Empty() {
		return loopNothing
	}
	texts := [][]string{}
	for _, sk := range rec.Change.Skills {
		texts = append(texts, []string{sk.Name, sk.Description, sk.Recipe})
	}
	for _, it := range rec.Change.Instructions {
		if !slices.Contains(rec.Instructions, it) {
			texts = append(texts, []string{it})
		}
	}
	for _, text := range texts {
		if id := namesACheck(l.dataDir, text...); id != "" {
			return loopRefused + ": it repeats the check " + id
		}
	}
	if err := l.conflict(ctx, rec); err != nil {
		return loopRefused + ": " + err.Error()
	}
	return ""
}

func (l *improveLoop) setups() cronSetups {
	return cronSetups{cfgDir: l.cfgDir, dataDir: l.dataDir, agentID: l.agentID, st: l.st}
}

func (l *improveLoop) skillsFor(rec *loopRecord) (skillRetriever, error) {
	if rec.Job == "" {
		return skillRetriever{st: l.st, agentID: l.agentID}, nil
	}
	set, err := l.setups().load(rec.Job)
	return l.setups().skillsOf(rec.Job, set), err
}

func (l *improveLoop) conflict(ctx context.Context, rec *loopRecord) error {
	from, err := l.skillsFor(rec)
	if err != nil {
		return err
	}
	for _, ch := range rec.Change.Skills {
		cur, err := from.byName(ctx, ch.Name)
		if err != nil {
			return err
		}
		was, known := rec.Skills[ch.Name]
		inUse := false
		if cur != nil {
			inUse, _ = cur.Eligible(nil)
		}
		switch {
		case inUse && skillDigest(cur) == skillDigest(&skills.Skill{Name: ch.Name, Description: ch.Description, Recipe: ch.Recipe}):
		case known && (!inUse || skillDigest(cur) != was):
			return fmt.Errorf("the skill %q has changed since this change was written", ch.Name)
		case !known && cur != nil && cur.Status != skills.StatusTombstoned:
			return fmt.Errorf("there is already another skill %q", ch.Name)
		}
	}
	return nil
}

func (l *improveLoop) apply(ctx context.Context, rec *loopRecord) error {
	if rec.Job != "" {
		return l.applyToJob(ctx, rec)
	}
	if err := l.write(ctx, rec); err != nil {
		rec.Error = "not applied: " + err.Error()
		l.say("%s", rec.Error)
		return errors.Join(err, rec.save(l.dir()))
	}
	rec.Outcome, rec.Error = loopApplied, ""
	l.say("applied: %s", rec.changedNames())
	return rec.save(l.dir())
}

func (l *improveLoop) write(ctx context.Context, rec *loopRecord) error {
	if rec.Agent != l.agentID {
		return fmt.Errorf("the loop %s was run for the agent %q, not %q", rec.Time, rec.Agent, l.agentID)
	}
	if err := l.conflict(ctx, rec); err != nil {
		return err
	}
	sl, err := agentSoul(l.cfgDir, l.agentID)
	if err != nil {
		return err
	}
	want := rec.Change.Instructions
	if now := sl.Instructions.Items; want != nil && !slices.Equal(now, rec.Instructions) && !slices.Equal(now, want) {
		return errors.New("the standing instructions have changed since the loop measured them")
	}
	list, err := l.changedSkills(ctx, rec)
	if err != nil {
		return err
	}
	if err := l.setups().freeze(ctx, want); err != nil {
		return err
	}
	if err := l.putSkills(ctx, list); err != nil {
		return err
	}
	if want == nil || slices.Equal(sl.Instructions.Items, want) {
		return nil
	}
	next := soulWith(sl, want)
	if err := next.Save(l.cfgDir); err != nil {
		return err
	}
	l.live.Store(next)
	return nil
}

func (l *improveLoop) changedSkills(ctx context.Context, rec *loopRecord) ([]*skills.Skill, error) {
	var list []*skills.Skill
	for _, ch := range rec.Change.Skills {
		sk, err := l.skill(ctx, ch)
		if err != nil {
			return nil, err
		}
		list = append(list, sk)
	}
	return list, nil
}

func (l *improveLoop) putSkills(ctx context.Context, list []*skills.Skill) error {
	for _, sk := range list {
		id, err := l.st.UpsertWithSource(ctx, sk, skills.OriginInduction)
		if err != nil {
			return err
		}
		if cur, err := l.st.Get(ctx, id); err != nil {
			return err
		} else if cur.Enabled {
			continue
		}
		if err := l.st.SetEnabled(ctx, id, true); err != nil {
			return err
		}
	}
	return nil
}
