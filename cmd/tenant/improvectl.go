package main

import (
	"cmp"
	"context"
	"flag"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"tenant/internal/improve"
	"tenant/internal/memory/skills"
	"tenant/internal/memory/soul"
	"tenant/internal/model"
	"tenant/internal/runtrace"
)

func cmdImprove(ctx context.Context, args []string) error {
	if len(args) > 0 && args[0] == "check" {
		return cmdImproveCheck(ctx, args[1:])
	}
	if len(args) > 0 && args[0] == "intake" {
		return cmdImproveIntake(ctx, args[1:])
	}
	if len(args) > 0 && args[0] == "loop" {
		return cmdImproveLoop(ctx, args[1:])
	}
	if len(args) == 0 || !slices.Contains([]string{"evidence", "grade", "effect"}, args[0]) {
		return fmt.Errorf("usage: tenant improve evidence [--cases N] | tenant improve grade [--max N] | tenant improve effect <skill> [--max N] [--runs N] | tenant improve check draft|import|list|show|accept|dismiss|grade | tenant improve intake [--since 24h] [--max N] [--accept] | tenant improve loop [list|show|apply|dismiss|revert|keep|widen]")
	}
	rest, skill := args[1:], ""
	if args[0] == "effect" && len(rest) > 0 && !strings.HasPrefix(rest[0], "-") {
		skill, rest = rest[0], rest[1:]
	}
	fs := flag.NewFlagSet("improve "+args[0], flag.ContinueOnError)
	c := bindCommon(fs)
	pf := bindPluginFlags(fs)
	cases := fs.Int("cases", 12, "evidence: how many cases to show")
	limit := fs.Int("max", 0, "grade: how many turns at most; effect: how many checks (0: the usual number)")
	runs := fs.Int("runs", skillEffectRuns, "effect: how many times the checks run with the skill and without it")
	if err := fs.Parse(rest); err != nil {
		return err
	}
	if err := c.resolve(); err != nil {
		return err
	}
	if args[0] == "effect" {
		return improveEffect(ctx, c, pf, cmp.Or(skill, fs.Arg(0)), cmp.Or(*limit, skillEffectChecks), *runs)
	}
	st, closeStores, err := openStores(c)
	if err != nil {
		return err
	}
	defer closeStores()
	if args[0] == "grade" {
		return improveGrade(ctx, c, st, *limit)
	}
	return improveEvidence(ctx, c, st, *cases)
}

func improveEffect(ctx context.Context, c *commonFlags, pf *pluginFlags, name string, limit, runs int) error {
	if name == "" {
		return fmt.Errorf("usage: tenant improve effect <skill> [--max N] [--runs N]")
	}
	st, err := skills.Open(filepath.Join(c.dataDir, "skills.db"))
	if err != nil {
		return err
	}
	defer st.Close()
	dir := filepath.Join(c.dataDir, "eval-artifacts")
	e, err := measureSkillEffect(ctx, dir, st, c.agent, name, runs, skillEffectPicker(ctx, c, limit), skillEffectRunner(c, pf, nil, nil))
	if err != nil {
		return err
	}
	if err := appendSkillEffect(dir, e); err != nil {
		return err
	}
	fmt.Println(e.Line())
	return nil
}

func improveEvidence(ctx context.Context, c *commonFlags, st *stores, n int) error {
	bodies := c.lc == nil || c.lc.Improve.Profile == ""
	cases, err := improve.Evidence{Episodic: st.episodic, Runs: st.runs, AgentID: c.agent, Max: n, Bodies: bodies}.Collect(ctx)
	if err != nil {
		return err
	}
	if !bodies {
		fmt.Printf("improve.profile is %q, not the agent's own model: its steps are shown without their inputs and outputs\n\n", c.lc.Improve.Profile)
	}
	if len(cases) == 0 {
		fmt.Printf("no recent turns for agent %q\n", c.agent)
		return nil
	}
	fmt.Print(improve.RenderCases(cases, 1<<20))
	return nil
}

func improveGrade(ctx context.Context, c *commonFlags, st *stores, limit int) error {
	log := newLogger()
	own, err := buildRouter(c, log)
	if err != nil {
		return err
	}
	meta, err := improve.OpenMeta(filepath.Join(c.dataDir, "tenant_meta.db"))
	if err != nil {
		return err
	}
	defer meta.Close()
	job := &improve.GradeJob{
		Episodic: st.episodic, Runs: st.runs, Meta: meta, AgentID: c.agent, Max: limit,
		Model: func() (*model.Router, model.Role, string) { return gradeModel(c, own, log) }, Withhold: toldByInternalJob(c.cfgDir),
		OnGrade: func(prompt string, v runtrace.Verdict) { fmt.Println(gradeLine(prompt, v)) },
	}
	res, err := job.Run(ctx)
	fmt.Println(res.Summary)
	return err
}

func gradeLine(prompt string, v runtrace.Verdict) string {
	prompt = cut(prompt, 70)
	switch {
	case !v.Task:
		return "not a task  " + prompt
	case v.Done:
		return "done        " + prompt
	}
	return "NOT DONE    " + prompt + "\n            " + v.Summary
}

type evidenceJobs struct {
	c        *commonFlags
	pf       *pluginFlags
	stores   *stores
	skills   *skills.Store
	meta     *improve.Meta
	router   *model.Router
	soulLive *soul.Live
	proposer *model.Router
	cfg      improveConfig
	log      *slog.Logger
}

func (e evidenceJobs) register(sched *improve.Scheduler) time.Duration {
	grade := resolveEvalCadence(false, 0, e.cfg.GradeEvery, e.log)
	if grade > 0 {
		sched.Register(&improve.GradeJob{
			Episodic: e.stores.episodic, Runs: e.stores.runs, Meta: e.meta, AgentID: e.c.agent,
			Model: func() (*model.Router, model.Role, string) { return gradeModel(e.c, e.router, e.log) }, Withhold: toldByInternalJob(e.c.cfgDir),
		}, grade)
	}
	if every := resolveEvalCadence(false, 0, e.cfg.IntakeEvery, e.log); every > 0 {
		sched.Register(e.intake(every), every)
	}
	budget := &improveBudget{cfgDir: e.c.cfgDir}
	if every := resolveEvalCadence(false, 0, e.cfg.CandidateEvery, e.log); every > 0 && e.skills != nil {
		sched.Register(budgetedJob{e.candidates(budget), budget}, every)
	}
	if every := resolveEvalCadence(false, 0, e.cfg.LoopEvery, e.log); every > 0 && e.skills != nil {
		sched.Register(budgetedJob{loopJob{e.loop(budget)}, budget}, every)
	}
	if every := resolveEvalCadence(false, 0, e.cfg.JobsEvery, e.log); every > 0 && e.skills != nil {
		sched.Register(budgetedJob{e.jobs(budget), budget}, every)
	}
	nudge := resolveEvalCadence(false, 0, e.cfg.SoulNudgeEvery, e.log)
	if nudge > 0 {
		sched.Register(&improve.SoulNudgeJob{
			Episodic: e.stores.episodic, Runs: e.stores.runs, Bodies: e.proposer == e.router, AgentID: e.c.agent, BaseDir: e.c.cfgDir,
			Proposer: improve.NewLLMSoulProposer(e.proposer),
			Scorer:   evalSoulScorer{c: e.c, pf: e.pf, baselinePath: resolveBaselinePath(filepath.Join(e.c.dataDir, "eval-artifacts"), "fitness"), log: e.log},
		}, nudge)
	}
	if nudge == 0 || (grade > 0 && grade < nudge) {
		return grade
	}
	return nudge
}

func gradeModel(c *commonFlags, own *model.Router, log *slog.Logger) (*model.Router, model.Role, string) {
	lc, err := loadLaunchConfig(c.cfgDir)
	if err != nil {
		return own, model.RolePlanner, ""
	}
	jOpts := applyQualityConfig(qualityOpts{}, lc)
	if jOpts.model == "" {
		return own, model.RolePlanner, ""
	}
	if !savedEgressAllowed(c.cfgDir, c.agent) {
		return own, model.RolePlanner, "the agent's own model graded: sending real turns to the quality model needs the saved egress permission set to allow"
	}
	router, err := buildRouter(c, log)
	if err == nil {
		err = attachQualityModel(router, jOpts)
	}
	if err != nil {
		return own, model.RolePlanner, "the agent's own model graded: the quality model could not be set up: " + err.Error()
	}
	return router, model.RoleJudge, ""
}

func savedEgressAllowed(cfgDir, agentID string) bool {
	stg, err := loadSettings(cfgDir, agentID)
	return err == nil && stg != nil && savedModes(stg.Permissions)[catEgress] == modeAllow
}
