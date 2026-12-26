package main

import (
	"path/filepath"
	"time"

	"tenant/internal/dashboard"
)

type dashEval struct {
	ev      evalTUIControl
	prog    *evalProgress
	quality qualityModelCtl
	effects *skillEffects
	checks  *ownChecks
	loops   *dashLoops
}

func (d dashEval) SkillEffects() map[string]dashboard.SkillEffectView { return d.effects.views() }
func (d dashEval) MeasureSkill(name string) (string, error)           { return d.effects.measure(name) }

func (d dashEval) artifactDir() string { return filepath.Join(d.ev.dataDir, "eval-artifacts") }

func (d dashEval) QualityModel() string {
	js, ok := d.quality.resolved()
	if !ok {
		return "Your main model grades the checks."
	}
	s := js.model + " from " + js.kind + " grades the checks."
	if js.keyMissing {
		s += " Its API key (" + js.keyEnv + ") isn't set on the computer running Tenant, so grading fails until it is."
	}
	return s
}
func (d dashEval) SetQualityModel(kind, model, endpoint string) (string, error) {
	msg, err := d.quality.Set(kind, model, endpoint)
	if err != nil {
		return "", dashboard.PlainError(err.Error())
	}
	return msg, nil
}
func (d dashEval) ClearQualityModel() error { return d.quality.Clear() }

func (d dashEval) Schedule() dashboard.EvalScheduleView {
	var v dashboard.EvalScheduleView
	if running, done, total, task, mins := d.prog.view(); running {
		v.Running, v.RunDone, v.RunTotal, v.RunTask, v.RunMins = true, done, total, task, mins
		if total > 0 {
			v.RunPercent = done * 100 / total
		}
	}
	if d.ev.sched != nil {
		v.Desc = d.ev.sched.Desc()
		v.Live = true
	} else if lc, err := loadLaunchConfig(d.ev.cfgDir); err == nil {
		_, _, v.Desc = resolveEvalDue(false, 0, lc.Improve.EvalEvery, lc.Improve.EvalAt, nil)
	}
	if v.Desc == "" {
		v.Desc = "off"
	}
	entries, err := readEvalTrend(d.artifactDir())
	if err == nil && len(entries) > 0 {
		last := entries[len(entries)-1]
		v.HasRun = true
		v.LastScore = last.Overall
		v.LastPass = last.Passed
		v.LastTotal = last.Total
		v.Skipped = last.Skipped
		v.Ungraded = last.Ungraded
		v.Unscored = last.Unscored()
		if ts, perr := time.Parse(time.RFC3339, last.TS); perr == nil {
			v.LastWhen = ts.Local().Format("2006-01-02 15:04")
		} else {
			v.LastWhen = last.TS
		}
		switch {
		case last.HasBaseline && last.Regressed:
			v.Trend = "down"
		case last.HasBaseline && last.Delta > 0:
			v.Trend = "up"
		default:
			v.Trend = "steady"
		}
	}
	return v
}

func (d dashEval) Trend() []dashboard.EvalTrendPoint {
	entries, err := readEvalTrend(d.artifactDir())
	if err != nil {
		return nil
	}
	out := make([]dashboard.EvalTrendPoint, 0, len(entries))
	for _, e := range entries {
		if e.Unscored() {
			continue
		}
		when := e.TS
		if ts, perr := time.Parse(time.RFC3339, e.TS); perr == nil {
			when = ts.Local().Format("01-02 15:04")
		}
		out = append(out, dashboard.EvalTrendPoint{
			When:      when,
			Score:     e.Overall,
			Regressed: e.Regressed,
			HasBase:   e.HasBaseline,
		})
	}
	return out
}

func (d dashEval) Diff() (string, error)             { return renderBaselineDiff("", d.artifactDir()) }
func (d dashEval) SetEvery(s string) (string, error) { return d.ev.SetEvery(s) }
func (d dashEval) SetAt(s string) (string, error)    { return d.ev.SetAt(s) }
func (d dashEval) Off() (string, error)              { return d.ev.Off() }

func (d dashEval) RunNow() (string, error) {
	queued := d.ev.sched != nil && d.ev.sched.Pending()
	if _, err := d.ev.RunNow(); err != nil {
		return "", dashboard.PlainError("Quality checks are off on this Tenant, so one can't start from here.")
	}
	if queued {
		return "A quality check is already queued. It starts within a minute; the result appears here.", nil
	}
	return "Quality check queued. It starts within a minute; the result appears here.", nil
}
