package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"tenant/internal/eval"
	"tenant/internal/fsperm"
)

type evalTrendEntry struct {
	TS            string         `json:"ts"`
	Subset        string         `json:"subset"`
	Overall       float64        `json:"overall"`
	Passed        int            `json:"passed"`
	Total         int            `json:"total"`
	HasBaseline   bool           `json:"has_baseline"`
	Regressed     bool           `json:"regressed"`
	Delta         float64        `json:"delta"`
	CIHigh        float64        `json:"ci_high"`
	Artifact      string         `json:"artifact,omitempty"`
	Ungraded      int            `json:"ungraded,omitempty"`
	Skipped       int            `json:"skipped,omitempty"`
	InfraUngraded map[string]int `json:"infra_ungraded,omitempty"`
}

func evalGutted(infra, graded int) bool { return infra*3 > graded }

func (e evalTrendEntry) Unscored() bool { return evalGutted(e.Ungraded, e.Total) }

func evalTrendPath(artifactDir string) string {
	return filepath.Join(artifactDir, "trend.jsonl")
}

func appendEvalTrend(ctx context.Context, artifactDir string, e evalTrendEntry) {
	path := evalTrendPath(artifactDir)
	err := writeEvalTrend(artifactDir, path, e)
	if err != nil {
		eval.NotSaved.Log(ctx, "record", "trend line", "path", path, "err", err)
		return
	}
	eval.TrendUpdated.Log(ctx, "subset", e.Subset, "overall", e.Overall, "passed", e.Passed, "total", e.Total,
		"regressed", e.Regressed, "delta", e.Delta, "artifact", e.Artifact)
}

func writeEvalTrend(artifactDir, path string, e evalTrendEntry) error {
	if err := fsperm.MkdirAll(artifactDir); err != nil {
		return err
	}
	line, err := json.Marshal(e)
	if err != nil {
		return err
	}
	f, err := fsperm.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY)
	if err != nil {
		return err
	}
	_, err = f.Write(append(line, '\n'))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

func latestTrendTime(artifactDir string) time.Time {
	entries, err := readEvalTrend(artifactDir)
	if err != nil {
		return time.Time{}
	}
	var latest time.Time
	for _, e := range entries {
		if ts, perr := time.Parse(time.RFC3339, e.TS); perr == nil && ts.After(latest) {
			latest = ts
		}
	}
	return latest
}

func readEvalTrend(artifactDir string) ([]evalTrendEntry, error) {
	f, err := os.Open(evalTrendPath(artifactDir))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()
	var out []evalTrendEntry
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for sc.Scan() {
		b := strings.TrimSpace(sc.Text())
		if b == "" {
			continue
		}
		var e evalTrendEntry
		if json.Unmarshal([]byte(b), &e) == nil {
			out = append(out, e)
		}
	}
	return out, sc.Err()
}

func renderEvalTrend(entries []evalTrendEntry, n int) string {
	if len(entries) == 0 {
		return "no eval trend yet — arm nightly eval (--eval-every or improve.eval_every) to start the series"
	}
	if n <= 0 {
		n = 20
	}
	if len(entries) > n {
		entries = entries[len(entries)-n:]
	}
	var b strings.Builder
	fmt.Fprintf(&b, "eval trend (last %d):\n", len(entries))
	fmt.Fprintf(&b, "  %-20s %-8s %-7s %-7s %-9s %s\n", "WHEN (UTC)", "SUBSET", "OVERALL", "PASS", "Δ", "STATUS")
	for i := len(entries) - 1; i >= 0; i-- {
		e := entries[i]
		status := "—"
		if e.HasBaseline {
			if e.Regressed {
				status = "REGRESSION"
			} else {
				status = "ok"
			}
		}
		if e.Unscored() {
			status = "NOT SCORED"
		}
		if e.Ungraded > 0 {
			status += fmt.Sprintf(" (%d ungraded)", e.Ungraded)
		}
		if e.Skipped > 0 {
			status += fmt.Sprintf(" (%d skipped)", e.Skipped)
		}
		delta := "—"
		if e.HasBaseline {
			delta = fmt.Sprintf("%+.1f", e.Delta)
		}
		fmt.Fprintf(&b, "  %-20s %-8s %-7.1f %d/%-5d %-9s %s\n",
			clip(e.TS, 20), clip(e.Subset, 8), e.Overall, e.Passed, e.Total, delta, status)
	}
	return strings.TrimRight(b.String(), "\n")
}

func runEvalTrend(c *commonFlags, n int) error {
	if err := c.resolveDirs(); err != nil {
		return err
	}
	entries, err := readEvalTrend(filepath.Join(c.dataDir, "eval-artifacts"))
	if err != nil {
		return fmt.Errorf("read eval trend: %w", err)
	}
	fmt.Fprintln(os.Stdout, renderEvalTrend(entries, n))
	return nil
}
