package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"tenant/internal/config"
	croneng "tenant/internal/cron"
	"tenant/internal/datalock"
	"tenant/internal/improve"
	"tenant/internal/memory/episodic"
	"tenant/internal/memory/skills"
	"tenant/internal/model"
	"tenant/internal/runtrace"
)

const (
	jobRunsNeeded = 3
	jobRunsRead   = 10
)

var errModelOutside = errors.New("skipped, its data is internal and the model is external")

type jobRun struct {
	Trace      string    `json:"trace,omitempty"`
	Started    time.Time `json:"started"`
	Seconds    float64   `json:"seconds"`
	Failed     string    `json:"failed,omitempty"`
	Traced     bool      `json:"traced"`
	Tokens     int       `json:"tokens"`
	ToolCalls  int       `json:"tool_calls"`
	ToolErrors int       `json:"tool_errors"`
	Asked      string    `json:"-"`
	Answer     string    `json:"answer,omitempty"`
}

func (r jobRun) facts() string {
	parts := []string{r.Started.Local().Format("2006-01-02 15:04"), "ok", fmt.Sprintf("%.0f s", r.Seconds)}
	if r.Failed != "" {
		parts[1] = "failed: " + r.Failed
	}
	if r.Traced {
		parts = append(parts, fmt.Sprintf("%d tokens", r.Tokens), fmt.Sprintf("%d tool calls", r.ToolCalls), fmt.Sprintf("%d tool errors", r.ToolErrors))
	}
	return strings.Join(parts, " · ")
}

func stoppedFromOutside(why string) bool {
	return why == croneng.Interrupted || slices.ContainsFunc([]error{model.ErrEndpointDown, model.ErrRateLimited, model.ErrInsufficientBalance},
		func(outage error) bool { return strings.Contains(why, outage.Error()) })
}

func jobRuns(ctx context.Context, hist []croneng.RunRecord, traces *runtrace.Store, job croneng.JobDef) ([]jobRun, error) {
	var out []jobRun
	for _, rec := range slices.Backward(hist) {
		if len(out) == jobRunsRead {
			break
		}
		if rec.JobID != job.ID || rec.Missed > 0 || rec.Webhook || rec.Prompt != job.PromptDigest() || stoppedFromOutside(rec.Err) {
			continue
		}
		run := jobRun{Trace: rec.TraceID, Started: rec.StartedAt, Seconds: float64(rec.Duration) / 1000, Asked: job.Prompt, Answer: rec.Summary}
		if !rec.OK {
			run.Failed = cmp.Or(rec.Err, "no reason was kept")
		}
		t, err := traces.Get(ctx, rec.TraceID)
		if err != nil && !errors.Is(err, runtrace.ErrNotFound) {
			return nil, err
		}
		if err != nil && run.Answer == "" {
			continue
		}
		run.Traced, run.Tokens, run.ToolCalls = err == nil, t.PromptTokens+t.CompletionTokens, len(t.ToolCalls)
		for _, call := range t.ToolCalls {
			if call.Outcome != "success" {
				run.ToolErrors++
			}
		}
		out = append(out, run)
	}
	return out, nil
}

func internalModel(lc *launchConfig) model.ProfileFilter {
	return func(p model.Profile) bool { return lc.ScopeOf(p.ProviderKind, p.Endpoint) == config.ScopeInternal }
}

func (l *improveLoop) embedsOutside() bool {
	if l.emb == nil {
		return false
	}
	lc, err := loadLaunchConfig(l.cfgDir)
	return err != nil || !internalModel(lc)(l.embProfile)
}

func (l *improveLoop) keepsInside(rec *loopRecord) error {
	if len(rec.Change.Skills) == 0 || !l.embedsOutside() {
		return nil
	}
	job, err := l.setups().find(rec.Job)
	var gone jobEnded
	if errors.As(err, &gone) || err == nil && job.Internal() {
		return errModelOutside
	}
	return err
}

func improvesOutside(c *commonFlags, own *model.Router) bool {
	lc, err := loadLaunchConfig(c.cfgDir)
	if err != nil {
		return true
	}
	if p, err := own.ForRole(model.RoleEmbedder); err == nil && !internalModel(lc)(p) {
		return true
	}
	if q := applyQualityConfig(qualityOpts{}, lc); q.model != "" && savedEgressAllowed(c.cfgDir, c.agent) {
		kind := cmp.Or(strings.TrimSpace(q.kind), "anthropic")
		if _, err := resolveJudgeKey(kind, q.keyEnv); err == nil {
			return lc.ScopeOf(kind, cmp.Or(q.endpoint, providerKinds[kind].DefaultEndpoint)) != config.ScopeInternal
		}
	}
	p, err := own.ForRole(model.RolePlanner)
	return err != nil || !internalModel(lc)(p)
}

func toldByInternalJob(cfgDir string) func(*episodic.Episode, model.Profile) bool {
	return func(ep *episodic.Episode, to model.Profile) bool {
		return slices.ContainsFunc(ep.ToolCalls, func(call episodic.ToolCallRef) bool {
			if call.Name != "cron_run_now" {
				return false
			}
			var a struct {
				ID string `json:"id"`
			}
			lc, err := loadLaunchConfig(cfgDir)
			if err != nil || json.Unmarshal([]byte(call.Arguments), &a) != nil {
				return true
			}
			if internalModel(lc)(to) {
				return false
			}
			i := slices.IndexFunc(lc.Cron.Jobs, func(j cronJobConfig) bool { return j.ID == a.ID })
			return i < 0 || croneng.JobDef(lc.Cron.Jobs[i]).Internal()
		})
	}
}

func (e evidenceJobs) jobs(b *improveBudget) jobsPass {
	return jobsPass{improveLoop: e.loop(b), traces: e.stores.runs, model: e.jobModel}
}

func (e evidenceJobs) jobModel(ctx context.Context, internal bool) (model.LLM, error) {
	router, role, _ := gradeModel(e.c, e.router, e.log)
	role = cmp.Or(role, model.RolePlanner)
	if !internal {
		llm, _, err := router.LLMForRole(ctx, role)
		return llm, err
	}
	lc, err := loadLaunchConfig(e.c.cfgDir)
	if err != nil {
		return nil, err
	}
	p, err := router.ForRole(role)
	if err != nil {
		return nil, err
	}
	if !internalModel(lc)(p) {
		return nil, errModelOutside
	}
	llm, _, err := router.LLMForRoleFiltered(ctx, role, internalModel(lc))
	return llm, err
}

type jobsPass struct {
	*improveLoop
	traces *runtrace.Store
	model  func(ctx context.Context, internal bool) (model.LLM, error)
}

func (jobsPass) Name() string { return "improve-jobs" }

func (p jobsPass) Run(ctx context.Context) (improve.JobResult, error) {
	lock, err := datalock.ExclusiveFile(filepath.Join(p.dir(), "jobs.lock"))
	if errors.Is(err, datalock.ErrBusy) {
		return improve.JobResult{Summary: "another Tenant is working on the scheduled jobs of this data folder"}, nil
	}
	if err != nil {
		return improve.JobResult{}, err
	}
	defer func() { _ = lock.Release() }()
	lc, err := loadLaunchConfig(p.cfgDir)
	if err != nil {
		return improve.JobResult{}, err
	}
	loops, bad := readLoops(p.dir())
	if bad != nil {
		p.say("%v", bad)
	}
	var res improve.JobResult
	var said []string
	var stopped error
	var errs []error
	for _, step := range p.steps(ctx, lc, loops) {
		if stopped = cmp.Or(ctx.Err(), p.mayGoOn()); stopped != nil {
			break
		}
		rec, err := step.do()
		if rec != nil {
			said, res.Changed = append(said, rec.line()), res.Changed || rec.Outcome != ""
		}
		if errors.Is(err, errImproveStopped) {
			stopped = err
			break
		}
		if errors.Is(err, errModelOutside) {
			said = append(said, "job "+step.job+": "+err.Error())
		} else if err != nil {
			errs = append(errs, fmt.Errorf("job %s: %w", step.job, err))
		}
	}
	if stopped != nil && len(said)+len(errs) == 0 {
		return res, stopped
	}
	if stopped != nil {
		said = append(said, stopped.Error())
	}
	res.Summary = cmp.Or(strings.Join(said, "; "), fmt.Sprintf("no scheduled job has %d new runs to read", jobRunsNeeded))
	return res, errors.Join(errs...)
}

type jobStep struct {
	job string
	do  func() (*loopRecord, error)
}

func (p jobsPass) steps(ctx context.Context, lc *launchConfig, loops []*loopRecord) []jobStep {
	var out []jobStep
	hist := loadCronHistory(p.dataDir)
	for _, rec := range loops {
		if rec.Agent == p.agentID && rec.Job != "" && rec.open() {
			out = append(out, jobStep{rec.jobLabel(), func() (*loopRecord, error) { return p.watch(ctx, rec, hist) }})
		}
	}
	for _, j := range lc.Cron.Jobs {
		if job := croneng.JobDef(j); job.Improves() {
			out = append(out, jobStep{job.Label(), func() (*loopRecord, error) { return p.suggest(ctx, job.ID, loops, hist) }})
		}
	}
	return out
}

func (p jobsPass) modelFor(ctx context.Context, id string) (model.LLM, error) {
	job, err := p.setups().find(id)
	if err != nil {
		return nil, err
	}
	return p.model(ctx, job.Internal())
}

func (p jobsPass) suggest(ctx context.Context, id string, loops []*loopRecord, hist []croneng.RunRecord) (*loopRecord, error) {
	job, err := p.setups().improving(id)
	var ended jobEnded
	if errors.As(err, &ended) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	time.Sleep(time.Millisecond)
	rec := &loopRecord{Time: time.Now().UTC().Format(loopTimeFormat), Agent: p.agentID, Job: job.ID, JobName: job.Name, Prompt: job.PromptDigest(), State: loopDone, Skills: map[string]string{}}
	set, err := p.setups().load(job.ID)
	if err != nil {
		return nil, err
	}
	since, waiting := lastLook(loops, p.agentID, job.ID, set)
	if waiting {
		return nil, nil
	}
	rec.Read, err = runsSince(ctx, hist, p.traces, job, since)
	rec.Runs = len(rec.Read)
	if err != nil || rec.Runs < jobRunsNeeded {
		return nil, err
	}
	if job.Internal() && p.embedsOutside() {
		return nil, errModelOutside
	}
	why, err := p.compose(ctx, rec, set, triedChanges(loops, p.agentID, job.ID, nil))
	if err != nil {
		return nil, err
	}
	rec.Verdict, rec.Outcome = jobSuggested, loopWaiting
	keep := jobRunsNeeded
	if why != "" {
		rec.Verdict, rec.Outcome, rec.Error, keep = jobNothing, "", strings.TrimPrefix(why, loopNothing), 0
	}
	for i := range rec.Read[keep:] {
		rec.Read[keep+i].Answer = ""
	}
	if err := errors.Join(rec.save(p.dir()), pruneLoops(p.dir())); err != nil || why != "" {
		return rec, err
	}
	now, err := p.setups().improving(job.ID)
	if err != nil || now.ImproveMode() != croneng.ImproveAllow || !p.accept(ctx) {
		return rec, err
	}
	return rec, p.apply(ctx, rec)
}

func lastLook(loops []*loopRecord, agentID, job string, set *cronSetup) (since time.Time, waiting bool) {
	if set != nil {
		since = set.Since
	}
	for _, r := range loops {
		if r.Agent != agentID || r.Job != job {
			continue
		}
		if at, err := time.Parse(loopTimeFormat, r.Time); err == nil && at.After(since) {
			since = at
		}
		if r.Ended.After(since) {
			since = r.Ended
		}
		waiting = waiting || r.open()
	}
	return since, waiting
}

func (p jobsPass) compose(ctx context.Context, rec *loopRecord, set *cronSetup, tried []improve.TriedChange) (refused string, err error) {
	sl, err := agentSoul(p.cfgDir, p.agentID)
	if err != nil {
		return "", err
	}
	live, err := p.setups().skillsOf(rec.Job, set).live(ctx)
	if err != nil {
		return "", err
	}
	rec.Instructions = set.list(sl.Instructions.Items)
	in := improve.ChangeInput{Instructions: rec.Instructions, Tried: tried}
	for _, sk := range live {
		rec.Skills[sk.Name] = skillDigest(sk)
		in.Skills = append(in.Skills, improve.ChangedSkill{Name: sk.Name, Description: sk.Description, Recipe: sk.Recipe})
	}
	var delivered []improve.ReaderFile
	var facts []string
	for i, run := range rec.Read {
		facts = append(facts, run.facts())
		delivered = append(delivered, improve.ReaderFile{Name: fmt.Sprintf("run %d of %d, newest first", i+1, rec.Runs), Text: run.facts() + "\n\n" + cmp.Or(run.Answer, "(no answer)")})
	}
	asked := rec.Read[0].Asked
	llm, err := p.modelFor(ctx, rec.Job)
	if err != nil {
		return "", err
	}
	notes, fine, err := improve.ReadRuns(ctx, llm, asked, delivered)
	if errors.Is(err, improve.ErrNotesUnreadable) {
		return err.Error(), nil
	}
	if err != nil {
		return "", err
	}
	rec.Notes = []loopNote{{Check: rec.jobLabel(), Text: notes}}
	if fine {
		return loopNothing, nil
	}
	in.Work = []improve.CheckEvidence{{Brief: asked, Notes: "The runs read:\n" + strings.Join(facts, "\n") + "\n\n" + notes}}
	if llm, err = p.modelFor(ctx, rec.Job); err != nil {
		return "", err
	}
	change, err := improve.ProposeChange(ctx, llm, in)
	if errors.Is(err, improve.ErrChangeUnreadable) {
		return err.Error(), nil
	}
	if err != nil {
		return "", err
	}
	rec.Change = &change
	return p.refuse(ctx, rec), nil
}

type jobUndo struct {
	Setup        *cronSetup               `json:"setup"`
	Skills       map[string]*skills.Skill `json:"skills"`
	Instructions []string                 `json:"instructions"`
	Written      []string                 `json:"written_instructions"`
}

func (l *improveLoop) decide(rec *loopRecord, was, failed string, do func() error) error {
	lock, err := datalock.File(l.setups().dir(), true)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Release() }()
	now, err := readLoop(l.dir(), rec.Time)
	if err != nil {
		return err
	}
	*rec = *now
	if rec.Outcome != was {
		return fmt.Errorf("the loop %s is not %s: %s", rec.Time, was, rec.line())
	}
	if err := do(); err != nil {
		rec.Error = failed + err.Error()
		return errors.Join(err, rec.save(l.dir()))
	}
	rec.Error = ""
	return rec.save(l.dir())
}

func (l *improveLoop) applyToJob(ctx context.Context, rec *loopRecord) error {
	list, refused := l.skillsForJob(ctx, rec)
	err := l.decide(rec, loopWaiting, "not applied: ", func() error {
		if refused != nil {
			return refused
		}
		if err := l.writeJob(ctx, rec, list); err != nil {
			return err
		}
		rec.Outcome = jobWatched
		return nil
	})
	if err == nil {
		l.say("applied: %s", rec.changedNames())
	}
	return err
}

func (l *improveLoop) skillsForJob(ctx context.Context, rec *loopRecord) ([]*skills.Skill, error) {
	if err := rec.madeFor(l.agentID); err != nil {
		return nil, err
	}
	if _, err := l.setups().suggestedFor(rec); err != nil {
		return nil, err
	}
	if err := l.keepsInside(rec); err != nil {
		return nil, err
	}
	return l.changedSkills(ctx, rec)
}

func (l *improveLoop) writeJob(ctx context.Context, rec *loopRecord, list []*skills.Skill) error {
	setups := l.setups()
	job, err := setups.suggestedFor(rec)
	if err != nil {
		return err
	}
	if err := l.conflict(ctx, rec); err != nil {
		return err
	}
	set, err := setups.load(rec.Job)
	if err != nil {
		return err
	}
	sl, err := agentSoul(l.cfgDir, l.agentID)
	if err != nil {
		return err
	}
	now := sl.Instructions.Items
	if job.PersonOnly() && (set == nil || !set.Replaces) {
		if err := setups.freezeJob(ctx, rec.Job, now, now); err != nil {
			return err
		}
		if set, err = setups.load(rec.Job); err != nil {
			return err
		}
	}
	next := cronSetup{Instructions: set.list(now), Agent: now, Since: time.Now().UTC()}
	if set != nil && set.Replaces {
		next.Replaces, next.Base, next.Own = true, set.base(now), maps.Clone(set.Own)
		if next.Own == nil {
			next.Own = map[string]string{}
		}
		for _, sk := range list {
			next.Own[sk.Name] = skillDigest(sk)
		}
	}
	if want := rec.Change.Instructions; want != nil {
		next.Instructions = cronSetup{Instructions: want, Agent: rec.Instructions}.with(next.Instructions)
	}
	if err := l.jobSkills(ctx, rec, set, next, list); err != nil {
		return err
	}
	return setups.save(rec.Job, next)
}

func (l *improveLoop) jobSkills(ctx context.Context, rec *loopRecord, set *cronSetup, next cronSetup, list []*skills.Skill) error {
	own := cronSetupAgent + rec.Job
	if set == nil {
		if err := l.st.DropAgent(ctx, own, ""); err != nil {
			return err
		}
	}
	undo := &jobUndo{Setup: set, Skills: map[string]*skills.Skill{}, Instructions: set.list(next.Agent)}
	for _, sk := range list {
		sk.AgentID = own
		was, err := l.st.GetByName(ctx, own, sk.Name)
		if err != nil {
			return err
		}
		if rec.Undo != nil && was != nil && skillDigest(was) == skillDigest(sk) {
			was = rec.Undo.Skills[sk.Name]
		}
		undo.Skills[sk.Name] = was
	}
	undo.Written = next.Instructions
	rec.Undo, rec.Live = undo, next.Since
	if err := rec.save(l.dir()); err != nil {
		return err
	}
	for name, was := range undo.Skills {
		if was != nil || set != nil && set.Replaces {
			continue
		}
		if err := l.st.CopyAgent(ctx, l.agentID, own, name); err != nil {
			return err
		}
	}
	return l.putSkills(ctx, list)
}

type cronImproveState struct {
	said    map[string]string
	outside bool
}

func (m *cronManager) useImprove(c *commonFlags, st *skills.Store, traces *runtrace.Store, router *model.Router) {
	m.setups, m.traces = newCronSetups(c, st), traces
	m.outside = func() bool { return improvesOutside(c, router) }
}

func (m *cronManager) improveState(jobs []croneng.Job) cronImproveState {
	s := cronImproveState{said: map[string]string{}}
	if !slices.ContainsFunc(jobs, func(j croneng.Job) bool { return j.Improves() || m.setups.has(j.ID) }) {
		return s
	}
	loops, _ := readLoops(filepath.Join(m.setups.dataDir, "eval-artifacts"))
	for _, r := range loops {
		if r.Agent == m.setups.agentID && r.open() && slices.ContainsFunc(jobs, func(j croneng.Job) bool { return j.ID == r.Job }) {
			s.said[r.Job] = m.improveSaid(context.Background(), r)
		}
	}
	s.outside = m.outside != nil && m.outside()
	return s
}

func (s cronImproveState) skipped(j croneng.Job) string {
	if s.outside && j.Improves() && j.Internal() {
		return "Skipped: the model is external"
	}
	return ""
}

func (m *cronManager) improveNote(j croneng.Job) string {
	var notes []string
	if m.setups.has(j.ID) {
		notes = append(notes, "own setup")
	}
	s := m.improveState([]croneng.Job{j})
	if said := s.said[j.ID]; said != "" {
		notes = append(notes, strings.ToLower(said))
	}
	if why := s.skipped(j); why != "" {
		notes = append(notes, strings.ToLower(why))
	}
	return strings.Join(notes, ", ")
}
