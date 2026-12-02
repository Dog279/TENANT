package main

import (
	"errors"
	"strings"
	"testing"

	"tenant/internal/dashboard"
)

// The R340, 2026-11-27: the Quality model was set to a name its provider did
// not serve, and five nightly runs graded nothing. A model that does not
// answer one test call is refused, with the reason on the page, and what was
// saved before stays.
func TestQualityModel_SetTriesTheModelBeforeSaving(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "sk-test")
	d := dashEval{quality: qualityModelCtl{cfgDir: t.TempDir(), planner: "local"}}
	if _, err := d.SetQualityModel("anthropic", "good-model", ""); err != nil {
		t.Fatal(err)
	}

	was := tryQualityModel
	t.Cleanup(func() { tryQualityModel = was })
	var tried []string
	tryQualityModel = func(kind, mdl, endpoint, key string) error {
		tried = append(tried, kind+" "+mdl+" "+key)
		return errors.New("There's an issue with the selected model (mythos-5-2)")
	}
	_, err := d.SetQualityModel("anthropic", "mythos-5-2", "")
	var pe dashboard.PlainError
	if !errors.As(err, &pe) || !strings.Contains(err.Error(), "issue with the selected model") || !strings.Contains(err.Error(), "nothing was saved") {
		t.Fatalf("a model that does not answer: %v, want a PlainError with the reason", err)
	}
	if len(tried) != 1 || tried[0] != "anthropic mythos-5-2 sk-test" {
		t.Errorf("tried %q", tried)
	}
	if got := d.QualityModel(); !strings.HasPrefix(got, "good-model from anthropic") {
		t.Errorf("after the refusal the Quality model is %q, want the one saved before", got)
	}

	// With no key yet there is nothing to try with: saved, with the warning.
	t.Setenv("ANTHROPIC_API_KEY", "")
	tried = nil
	if msg, err := d.quality.Set("anthropic", "later-model", ""); err != nil || !strings.Contains(msg, "ANTHROPIC_API_KEY") || len(tried) != 0 {
		t.Errorf("no key: (%q, %v), tried %q; want saved with a warning and no call", msg, err, tried)
	}
}

// A run that graded 10 tasks and lost 54 to its grader is not a score of 50:
// the trend table, the terminal's status and the Quality page say not scored,
// and the chart leaves the run out.
func TestEvalTrend_AGuttedRunIsNotAScore(t *testing.T) {
	good := evalTrendEntry{TS: "2026-11-27T07:42:29Z", Subset: "full", Overall: 87.1, Passed: 54, Total: 64, Skipped: 13}
	also := evalTrendEntry{TS: "2026-11-26T06:06:18Z", Subset: "full", Overall: 84.8, Passed: 51, Total: 64, Skipped: 13}
	gutted := evalTrendEntry{TS: "2026-11-27T12:22:31Z", Subset: "full", Overall: 50, Passed: 5, Total: 10,
		Ungraded: 54, Skipped: 13, InfraUngraded: map[string]int{"judge-provider": 54}}
	oneLost := evalTrendEntry{TS: "2026-11-25T04:47:25Z", Subset: "full", Overall: 83.4, Passed: 20, Total: 25, Ungraded: 1}
	if good.Unscored() || oneLost.Unscored() || !gutted.Unscored() {
		t.Fatalf("Unscored: good %v, one ungraded %v, gutted %v", good.Unscored(), oneLost.Unscored(), gutted.Unscored())
	}
	if table := renderEvalTrend([]evalTrendEntry{good, gutted}, 0); !strings.Contains(table, "NOT SCORED (54 ungraded)") {
		t.Errorf("trend table:\n%s", table)
	}

	data := t.TempDir()
	dir := data + "/eval-artifacts"
	for _, e := range []evalTrendEntry{also, good, gutted} {
		if err := writeEvalTrend(dir, evalTrendPath(dir), e); err != nil {
			t.Fatal(err)
		}
	}
	ctl := evalTUIControl{cfgDir: t.TempDir(), dataDir: data}
	if s := ctl.Status(); !strings.Contains(s, "NOT SCORED: 54 tasks were not graded, 10 were") || strings.Contains(s, "50.0") {
		t.Errorf("terminal status: %s", s)
	}
	d := dashEval{ev: ctl}
	if v := d.Schedule(); !v.Unscored || v.Ungraded != 54 {
		t.Errorf("Quality page: %+v, want Unscored", v)
	}
	if pts := d.Trend(); len(pts) != 2 || pts[1].Score != 87.1 {
		t.Errorf("chart points %+v, want the two scored runs", pts)
	}
}
