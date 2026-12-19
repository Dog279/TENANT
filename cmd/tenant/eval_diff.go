package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"tenant/internal/eval"
)

func newestArtifact(dir string) (string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", fmt.Errorf("eval-diff: read artifact dir: %w", err)
	}
	newest := ""
	for _, e := range entries {
		n := e.Name()
		if strings.HasPrefix(n, "eval-") && strings.HasSuffix(n, ".json") && n > newest {
			newest = n
		}
	}
	if newest == "" {
		return "", fmt.Errorf("eval-diff: no eval-*.json artifacts in %s — run an eval first", dir)
	}
	return filepath.Join(dir, newest), nil
}

func renderBaselineDiff(baselinePath, artifactDir string) (string, error) {
	artPath, err := newestArtifact(artifactDir)
	if err != nil {
		return "", err
	}
	artData, err := os.ReadFile(artPath)
	if err != nil {
		return "", fmt.Errorf("eval-diff: read artifact: %w", err)
	}
	var rep eval.Report
	if err := json.Unmarshal(artData, &rep); err != nil {
		return "", fmt.Errorf("eval-diff: parse artifact %s: %w", filepath.Base(artPath), err)
	}

	if baselinePath == "" {
		baselinePath = resolveBaselinePath(artifactDir, string(rep.Subset))
	}
	baseData, err := os.ReadFile(baselinePath)
	if err != nil {
		return "", fmt.Errorf("eval-diff: read baseline %s: %w (capture one with --baseline-write)", baselinePath, err)
	}
	base, err := eval.ReadBaseline(baseData)
	if err != nil {
		return "", fmt.Errorf("eval-diff: parse baseline: %w", err)
	}

	type mover struct {
		delta, from, to float64
		res             eval.TaskResult
	}
	var movers []mover
	paired, unchanged, stuckZero, ungraded, skipped := 0, 0, 0, 0, 0
	for _, r := range rep.Results {
		if r.Skipped {
			skipped++
			continue
		}
		if r.Ungraded {
			ungraded++
			continue
		}
		baseScore, ok := base.TaskScores[r.TaskID]
		if !ok {
			continue
		}
		paired++
		if r.Score == baseScore {
			unchanged++
			if r.Score == 0 {
				stuckZero++
			}
			continue
		}
		movers = append(movers, mover{delta: r.Score - baseScore, from: baseScore, to: r.Score, res: r})
	}
	sort.Slice(movers, func(i, j int) bool { return movers[i].delta > movers[j].delta })

	var b strings.Builder
	fmt.Fprintf(&b, "baseline: %s (overall %.1f, captured %s)\n", baselinePath, base.Overall, base.CapturedAt)
	fmt.Fprintf(&b, "artifact: %s (%s, overall %.1f)\n", filepath.Base(artPath), rep.Subset, rep.Aggregates.Overall)
	fmt.Fprintf(&b, "paired: %d · moved: %d · unchanged: %d (%d stuck at 0 in both)", paired, len(movers), unchanged, stuckZero)
	if ungraded > 0 {
		fmt.Fprintf(&b, " · ungraded now: %d (not paired)", ungraded)
	}
	if skipped > 0 {
		fmt.Fprintf(&b, " · skipped now: %d (not paired)", skipped)
	}
	b.WriteString("\n\nIMPROVED:\n")
	up := 0
	for _, m := range movers {
		if m.delta <= 0 {
			continue
		}
		up++
		fmt.Fprintf(&b, "  %+7.1f  %5.1f → %5.1f  %s  [%s]\n", m.delta, m.from, m.to, m.res.TaskID, m.res.Category)
	}
	if up == 0 {
		b.WriteString("  (none)\n")
	}
	b.WriteString("DECLINED:\n")
	down := 0
	for i := len(movers) - 1; i >= 0; i-- {
		m := movers[i]
		if m.delta >= 0 {
			continue
		}
		down++
		fmt.Fprintf(&b, "  %+7.1f  %5.1f → %5.1f  %s  [%s]\n", m.delta, m.from, m.to, m.res.TaskID, m.res.Category)
		if len(m.res.Failures) > 0 {
			fmt.Fprintf(&b, "          ↳ %s\n", clip(m.res.Failures[0], 110))
		}
		if jr := strings.TrimSpace(m.res.JudgeReasoning); jr != "" {
			fmt.Fprintf(&b, "          ↳ judge: %s\n", clip(jr, 110))
		}
	}
	if down == 0 {
		b.WriteString("  (none)\n")
	}
	return strings.TrimRight(b.String(), "\n"), nil
}
