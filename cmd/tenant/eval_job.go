package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"tenant/internal/agent"
	"tenant/internal/eval"
	"tenant/internal/fsperm"
	"tenant/internal/improve"
)

func resolveEvalCadence(flagSet bool, flagVal time.Duration, cfgVal string, log *slog.Logger) time.Duration {
	if flagSet {
		return flagVal
	}
	s := strings.TrimSpace(cfgVal)
	if s == "" {
		return 0
	}
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 {
		if log != nil {
			eval.ScheduleIgnored.Log(context.Background(), "value", s, "effect", "the job stays off", "err", err)
		}
		return 0
	}
	return d
}

type evalNightlyJob struct {
	c            *commonFlags
	pf           *pluginFlags
	subset       eval.Subset
	jOpts        qualityOpts
	artifactDir  string
	baselinePath string
	events       func(agent.Event)
	progress     *evalProgress
}

func newEvalNightlyJob(c *commonFlags, pf *pluginFlags, events func(agent.Event), progress *evalProgress) *evalNightlyJob {
	return &evalNightlyJob{
		c:            c,
		pf:           pf,
		subset:       eval.SubsetFull,
		events:       events,
		progress:     progress,
		artifactDir:  filepath.Join(c.dataDir, "eval-artifacts"),
		baselinePath: resolveBaselinePath(filepath.Join(c.dataDir, "eval-artifacts"), "full"),
	}
}

func (j *evalNightlyJob) Name() string { return "eval-nightly" }

func (j *evalNightlyJob) Run(ctx context.Context) (improve.JobResult, error) {
	rep, err := runEvalToReport(ctx, j.c, j.pf, j.subset, j.jOpts, j.events, j.progress)
	if err != nil {
		return improve.JobResult{Summary: "eval-nightly: run failed: " + err.Error()}, err
	}
	total := rep.Aggregates.PassCount + rep.Aggregates.FailCount

	artifact := writeEvalArtifact(ctx, j.artifactDir, rep)
	e := trendEntryFor(ctx, rep, j.baselinePath, artifact)

	summary := fmt.Sprintf("eval-nightly %s: overall %.1f, passed %d/%d",
		rep.Subset, rep.Aggregates.Overall, rep.Aggregates.PassCount, total)
	for class, n := range e.InfraUngraded {
		if class != "judge" {
			summary += fmt.Sprintf(", %d ungraded:%s", n, class)
		}
	}
	if e.Ungraded > 0 {
		summary += fmt.Sprintf(", %d ungraded", e.Ungraded)
	}
	if e.Skipped > 0 {
		summary += fmt.Sprintf(", %d skipped", e.Skipped)
	}
	if e.Unscored() {
		summary += " — NOT SCORED: too few tasks were graded for the overall to mean anything"
	} else if e.HasBaseline {
		if e.Regressed {
			summary += fmt.Sprintf(" — REGRESSION (Δ %.1f, CI hi %.1f)", e.Delta, e.CIHigh)
		} else {
			summary += fmt.Sprintf(" — no regression (Δ %.1f)", e.Delta)
		}
	}

	appendEvalTrend(ctx, j.artifactDir, e)

	return improve.JobResult{
		Summary: summary,
		Changed: false,
		Details: map[string]any{
			"overall":   rep.Aggregates.Overall,
			"passed":    rep.Aggregates.PassCount,
			"total":     total,
			"artifact":  artifact,
			"regressed": e.Regressed,
		},
	}, nil
}

func writeEvalArtifact(ctx context.Context, dir string, rep *eval.Report) string {
	if err := fsperm.MkdirAll(dir); err != nil {
		eval.NotSaved.Log(ctx, "record", "report", "path", dir, "err", err)
		return ""
	}
	path := filepath.Join(dir, "eval-"+time.Now().UTC().Format("20060102-150405")+".json")
	f, err := fsperm.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_TRUNC)
	if err != nil {
		eval.NotSaved.Log(ctx, "record", "report", "path", path, "err", err)
		return ""
	}
	err = eval.WriteJSON(f, rep)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		eval.NotSaved.Log(ctx, "record", "report", "path", path, "err", err)
		_ = os.Remove(path)
		return ""
	}
	return path
}

func trendEntryFor(ctx context.Context, rep *eval.Report, baselinePath, artifact string) evalTrendEntry {
	e := evalTrendEntry{
		TS:            time.Now().UTC().Format(time.RFC3339),
		Subset:        string(rep.Subset),
		Overall:       rep.Aggregates.Overall,
		Passed:        rep.Aggregates.PassCount,
		Total:         rep.Aggregates.PassCount + rep.Aggregates.FailCount,
		Ungraded:      rep.Aggregates.UngradedCount,
		InfraUngraded: rep.Aggregates.UngradedByClass,
		Skipped:       rep.Aggregates.SkippedCount,
	}
	if artifact != "" {
		e.Artifact = filepath.Base(artifact)
	}
	if e.Unscored() {
		classes := make([]string, 0, len(e.InfraUngraded))
		for class, n := range e.InfraUngraded {
			classes = append(classes, fmt.Sprintf("%s: %d", class, n))
		}
		slices.Sort(classes)
		eval.NotScored.Log(ctx, "subset", rep.Subset, "ungraded", e.Ungraded, "graded", e.Total, "classes", strings.Join(classes, ", "), "artifact", e.Artifact)
	}
	data, rerr := os.ReadFile(baselinePath)
	if rerr != nil {
		eval.BaselineMissing.Log(ctx, "path", baselinePath)
	}
	if rerr == nil {
		if base, berr := eval.ReadBaseline(data); berr == nil {
			rr := eval.CompareToBaseline(base, rep, eval.CompareOptions{})
			e.HasBaseline, e.Regressed, e.Delta, e.CIHigh = true, rr.Regressed, rr.Delta, rr.CIHigh
			if rr.Regressed {
				eval.Regression.Log(ctx, "subset", rep.Subset, "delta", rr.Delta, "ci_high", rr.CIHigh, "overall", rep.Aggregates.Overall, "artifact", e.Artifact)
			}
		} else {
			eval.BaselineUnreadable.Log(ctx, "path", baselinePath, "err", berr)
		}
	}
	return e
}

func resolveBaselinePath(artifactDir, subset string) string {
	canonical := filepath.Join(artifactDir, "baseline."+subset+".json")
	if _, err := os.Stat(canonical); err == nil {
		return canonical
	}
	legacy := filepath.Join("baselines", subset+".json")
	if _, err := os.Stat(legacy); err == nil {
		return legacy
	}
	return canonical
}
