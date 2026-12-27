package eval

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"
)

func WriteTerminal(w io.Writer, rep *Report) {
	fmt.Fprintf(w, "Eval run · subset=%s · %d tasks · %s\n\n", rep.Subset, len(rep.Results), rep.RanAt.Format("2006-01-02 15:04:05"))

	fmt.Fprintln(w, "  ID                                       CATEGORY                   SCORE   ELAPSED")
	fmt.Fprintln(w, "  ---------------------------------------- -------------------------- ------- -------")
	for _, r := range rep.Results {
		mark := "✓"
		if !r.Passed {
			mark = "✗"
		}
		fmt.Fprintf(w, "%s %-40s %-26s %5.1f  %4dms\n",
			mark, truncate(r.TaskID, 40), truncate(r.Category, 26), r.Score, r.ElapsedMS)
		if r.Rollouts > 1 {
			fmt.Fprintf(w, "    └─ pass^%d = %.2f (%d/%d rollouts passed)\n",
				r.Rollouts, PassFraction(r.RolloutsPassed, r.Rollouts), r.RolloutsPassed, r.Rollouts)
		}
		if len(r.Points) > 0 {
			fmt.Fprintf(w, "    └─ %s\n", PointsSummary(r.Points))
		}
		if r.Compared {
			fmt.Fprintln(w, "    └─ judged by comparison")
		}
		if len(r.Delivered) > 0 {
			fmt.Fprintf(w, "    └─ delivered %d files\n", len(r.Delivered))
		}
		if r.SkipReason != "" {
			fmt.Fprintf(w, "    └─ skipped: %s\n", r.SkipReason)
		}
		for _, f := range r.Failures {
			fmt.Fprintf(w, "    └─ %s\n", f)
		}
		if m := r.RouteMetrics; m != nil {
			fmt.Fprintf(w, "    route: parse %.1f%% (%d/%d) | agreement %.1f%% (%d/%d) | p95 %.1fms\n",
				100*m.ParseSuccessRate, m.ParseSuccesses, m.Samples,
				100*m.LabelAgreementRate, m.LabelAgreements, m.Samples, m.P95LatencyMS)
		}
	}

	fmt.Fprintln(w)
	fmt.Fprintln(w, "Per-category:")
	cats := make([]string, 0, len(rep.Aggregates.PerCategory))
	for k := range rep.Aggregates.PerCategory {
		cats = append(cats, k)
	}
	sort.Strings(cats)
	for _, c := range cats {
		fmt.Fprintf(w, "  %-30s %5.1f\n", c, rep.Aggregates.PerCategory[c])
	}

	fmt.Fprintln(w)
	fmt.Fprintf(w, "Overall: %.1f   Passed: %d/%d   Wall: %dms",
		rep.Aggregates.Overall,
		rep.Aggregates.PassCount,
		rep.Aggregates.PassCount+rep.Aggregates.FailCount,
		rep.Aggregates.TotalElapsed)
	if n := rep.Aggregates.UngradedCount; n > 0 {
		fmt.Fprintf(w, "   Ungraded: %d (judge unusable — excluded)", n)
	}
	if n := rep.Aggregates.SkippedCount; n > 0 {
		fmt.Fprintf(w, "   Skipped: %d (excluded)", n)
	}
	fmt.Fprintln(w)
}

func WriteJSON(w io.Writer, rep *Report) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(rep)
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	if n < 4 {
		return s[:n]
	}
	return s[:n-1] + "…"
}

func AllPassed(rep *Report) bool {
	return rep.Aggregates.FailCount == 0
}
