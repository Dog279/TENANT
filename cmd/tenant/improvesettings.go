package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"tenant/internal/config"
	"tenant/internal/dashboard"
	"tenant/internal/eval"
	"tenant/internal/improve"
	"tenant/internal/memory/skills"
)

const improveNight = 24 * time.Hour

var errImproveStopped = errors.New("improvement stopped")

var improveJobSwitch = map[string]func(improveConfig) bool{
	"eval-nightly":   improveConfig.QualityOn,
	"grade":          improveConfig.QualityOn,
	"improve-intake": improveConfig.QualityOn,

	"skill-induction": improveConfig.ImprovementOn,
	"reflect":         improveConfig.ImprovementOn,
	"soul-nudge":      improveConfig.ImprovementOn,
	"candidate-check": improveConfig.ImprovementOn,
	"improve-loop":    improveConfig.ImprovementOn,
	"improve-jobs":    improveConfig.ImprovementOn,
}

func jobsCadence(ic improveConfig, log *slog.Logger) time.Duration {
	switch strings.TrimSpace(ic.JobsEvery) {
	case "":
		return improveNight
	case "off":
		return 0
	}
	return resolveEvalCadence(false, 0, ic.JobsEvery, log)
}

func jobsPassOn(ic improveConfig) bool { return jobsCadence(ic, nil) > 0 }

func savedImprove(cfgDir string) (improveConfig, error) {
	lc, err := loadLaunchConfig(cfgDir)
	if err != nil {
		return improveConfig{}, err
	}
	return lc.Improve, nil
}

func switchedOff(cfgDir string, on func(improveConfig) bool) bool {
	ic, err := savedImprove(cfgDir)
	return err != nil || !on(ic)
}

func improveJobOff(cfgDir string) func(string) bool {
	return func(job string) bool {
		on := improveJobSwitch[job]
		return on != nil && switchedOff(cfgDir, on)
	}
}

func savedAutoAccept(cfgDir string) func() string {
	return func() string {
		ic, _ := savedImprove(cfgDir)
		return ic.AutoAccept
	}
}

func keptGoesLive(cfgDir string) func(context.Context) bool {
	return func(context.Context) bool {
		ic, err := mayImprove(cfgDir)
		return err == nil && ic.KeptGoesLive()
	}
}

func mayImprove(cfgDir string) (improveConfig, error) {
	ic, err := savedImprove(cfgDir)
	if err == nil && !ic.ImprovementOn() {
		err = fmt.Errorf("%w: it is switched off", errImproveStopped)
	}
	return ic, err
}

type improveBudget struct {
	cfgDir       string
	since, began time.Time
	used         time.Duration
}

func (b *improveBudget) begin() (end func()) {
	b.began = time.Now()
	if b.began.Sub(b.since) >= improveNight {
		b.since, b.used = b.began, 0
	}
	return func() { b.used += time.Since(b.began) }
}

func (b *improveBudget) stop() error {
	ic, err := mayImprove(b.cfgDir)
	if err != nil {
		return err
	}
	limit, err := ic.NightLimit()
	if err == nil && limit > 0 && b.used+time.Since(b.began) >= limit {
		err = fmt.Errorf("%w: the time limit of %s is used up", errImproveStopped, ic.TimeLimit)
	}
	return err
}

func (b *improveBudget) bound(run skillEffectRun) skillEffectRun {
	return func(ctx context.Context, set *skills.Store, only map[string]bool) (*eval.Report, error) {
		if err := b.stop(); err != nil {
			return nil, err
		}
		return run(ctx, set, only)
	}
}

type budgetedJob struct {
	improve.Job
	budget *improveBudget
}

func (j budgetedJob) Run(ctx context.Context) (improve.JobResult, error) {
	defer j.budget.begin()()
	err := j.budget.stop()
	var res improve.JobResult
	if err == nil {
		res, err = j.Job.Run(ctx)
	}
	if errors.Is(err, errImproveStopped) {
		return improve.JobResult{Summary: err.Error()}, nil
	}
	return res, err
}

func (d dashEval) ImproveSettings() dashboard.ImproveSettingsView {
	ic, err := savedImprove(d.ev.cfgDir)
	return dashboard.ImproveSettingsView{
		Quality: err == nil && ic.QualityOn(), Improvement: err == nil && ic.ImprovementOn(), Live: d.ev.sched != nil,
		AtOnce: ic.RunsAtOnce(), AtOnceMax: config.ImproveAtOnceMax, TimeLimit: ic.TimeLimit, Ask: err != nil || !ic.KeptGoesLive(),
	}
}

func (d dashEval) SetImproveSwitch(group string, on bool) error {
	saved := &on
	if on {
		saved = nil
	}
	return d.ev.persist(func(ic *improveConfig) {
		switch group {
		case dashboard.QualityGroup:
			ic.Quality = saved
		case dashboard.ImprovementGroup:
			ic.Improvement = saved
		}
	})
}

func (d dashEval) SetImproveLimits(atOnce int, timeLimit string, ask bool) error {
	timeLimit = strings.TrimSpace(timeLimit)
	if atOnce < 1 || atOnce > config.ImproveAtOnceMax {
		return dashboard.PlainError(fmt.Sprintf("At once goes from 1 to %d.", config.ImproveAtOnceMax))
	}
	if _, err := (improveConfig{TimeLimit: timeLimit}).NightLimit(); err != nil {
		return dashboard.PlainError("The time limit is a length like 6h or 90m, or empty for none.")
	}
	approval := ""
	if ask {
		approval = "ask"
	}
	return d.ev.persist(func(ic *improveConfig) { ic.AtOnce, ic.TimeLimit, ic.Approval = atOnce, timeLimit, approval })
}
