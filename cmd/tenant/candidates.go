package main

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"tenant/internal/improve"
	"tenant/internal/memory/skills"
)

type candidateJob struct {
	st      *skills.Store
	agentID string
	dir     string
	dataDir string
	runs    int
	pick    func(*skills.Skill) []string
	setup   effectSetup
	run     skillEffectRun
	accept  func(context.Context) bool
	setups  cronSetups
}

func (j *candidateJob) Name() string { return "candidate-check" }

func (j *candidateJob) next(ctx context.Context) (*skills.Skill, int, error) {
	all, err := j.st.List(ctx, skills.ListFilter{AgentID: j.agentID, IncludeDisabled: true})
	if err != nil {
		return nil, 0, err
	}
	effects := readSkillEffects(j.dir)
	var waiting []*skills.Skill
	for _, sk := range all {
		if sk.Status == skills.StatusProposed && effects[sk.Name].Digest != skillDigest(sk) {
			waiting = append(waiting, sk)
		}
	}
	if len(waiting) == 0 {
		return nil, 0, nil
	}
	slices.SortFunc(waiting, func(a, b *skills.Skill) int { return strings.Compare(a.Name, b.Name) })
	return waiting[0], len(waiting) - 1, nil
}

const (
	candidateGainMin     = 2
	candidateHiddenSlack = 1
)

func candidateWorse(e skillEffect) bool { return e.Delta < 0 && len(e.Worse) > len(e.Better) }

func candidateBetter(e skillEffect) bool {
	return e.Gain+e.GainHidden >= candidateGainMin && e.Gain >= -candidateHiddenSlack && e.GainHidden >= -candidateHiddenSlack
}

func namesACheck(dataDir string, texts ...string) string {
	pool, err := skillCheckPool(dataDir)
	if err != nil {
		return ""
	}
	text := strings.ToLower(strings.Join(texts, "\n"))
	for _, t := range pool {
		if strings.Contains(text, strings.ToLower(t.ID)) {
			return t.ID
		}
		for _, s := range append([]string{t.Prompt}, t.Expected.Points...) {
			if s = strings.ToLower(strings.TrimSpace(s)); len(s) >= 40 && strings.Contains(text, s) {
				return t.ID
			}
		}
	}
	return ""
}

func (j *candidateJob) Run(ctx context.Context) (improve.JobResult, error) {
	sk, waiting, err := j.next(ctx)
	if err != nil || sk == nil {
		return improve.JobResult{Summary: "no proposed skill is waiting to be checked"}, err
	}
	if id := namesACheck(j.dataDir, sk.Name, sk.Description, sk.Recipe); id != "" {
		e := skillEffect{Skill: sk.Name, Digest: skillDigest(sk), TS: time.Now().UTC().Format(time.RFC3339), Refused: "it names the quality check " + id}
		return improve.JobResult{Summary: e.Line(), Changed: true}, appendSkillEffect(j.dir, e)
	}
	e, err := measureSkillEffect(ctx, j.dir, j.st, j.agentID, sk.Name, j.runs, j.pick, j.setup, j.run)
	if err != nil {
		return improve.JobResult{}, fmt.Errorf("checking %q: %w", sk.Name, err)
	}
	if err := appendSkillEffect(j.dir, e); err != nil {
		return improve.JobResult{}, err
	}
	outcome := "it passed more checks; left for review"
	switch {
	case candidateWorse(e):
		outcome = "it made the checks worse, so it stays off"
	case e.Gain >= candidateGainMin && e.GainHidden < -candidateHiddenSlack:
		outcome = "it gained on the checks it could be taught from and lost on the ones held back, so it waits for you"
	case !candidateBetter(e):
		outcome = fmt.Sprintf("no clear gain (fewer than %d more checks passed a run), so it waits for you", candidateGainMin)
	case j.accept != nil && j.accept(ctx):
		if err := j.setups.beforeSkill(ctx); err != nil {
			return improve.JobResult{}, err
		}
		if err := j.st.Accept(ctx, sk.ID); err != nil {
			return improve.JobResult{}, err
		}
		outcome = "accepted, live now"
	}
	return improve.JobResult{
		Summary: fmt.Sprintf("checked 1 proposed skill (%d more waiting): %s; %s", waiting, e.Line(), outcome),
		Changed: true,
		Details: map[string]any{"skill": sk.Name, "delta": e.Delta, "gain": e.Gain, "gain_held_back": e.GainHidden, "better": len(e.Better), "worse": len(e.Worse), "outcome": outcome},
	}, nil
}

func candidatesOn(cfg improveConfig) bool {
	return resolveEvalCadence(false, 0, cfg.CandidateEvery, nil) > 0
}

func (e evidenceJobs) autoAccept(ctx context.Context) bool {
	policy := &improve.SkillInductionJob{
		Episodic: e.stores.episodic, AgentID: e.c.agent,
		AutoAccept:   savedAutoAccept(e.c.cfgDir),
		TrustMinAcks: e.cfg.TrustMinAcks, TrustWindow: e.cfg.TrustWindow,
	}
	return policy.AutoAcceptOK(ctx)
}

func (e evidenceJobs) candidates(b *improveBudget) *candidateJob {
	return &candidateJob{
		st: e.skills, agentID: e.c.agent, dir: filepath.Join(e.c.dataDir, "eval-artifacts"), dataDir: e.c.dataDir, runs: skillEffectRuns,
		pick:   skillEffectPicker(context.Background(), e.c, skillEffectChecks),
		setup:  skillEffectSetup(e.c),
		run:    b.bound(skillEffectRunner(e.c, e.pf, nil, nil)),
		accept: e.autoAccept,
		setups: newCronSetups(e.c, e.skills),
	}
}
