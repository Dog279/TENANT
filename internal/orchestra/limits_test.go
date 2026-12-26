package orchestra

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestBudgetsWith(t *testing.T) {
	full := Budgets{
		MaxConcurrentSubagents: 2, MaxAgentsPerRun: 3, MaxToolCallsPerTurn: 4, MaxToolCallsPerRun: 5, MaxTokensPerRun: 6,
		MaxCostUSD: 7, MaxWallTime: 8 * time.Minute, MaxBrowserInstances: 9, BusHistoryCap: 10,
		InputCostPerMillionUSD: 11, OutputCostPerMillionUSD: 12,
	}
	long := strings.Repeat("1", 10_000)
	bad := []string{"-1", "-0", "abc", "null", "true", `"5"`, `5,"max_cost_usd":1`, "$5", "1e999", "5 6", long}
	counts := map[string]func(*Budgets) *int{
		"max_tokens_per_run":       func(b *Budgets) *int { return &b.MaxTokensPerRun },
		"max_tool_calls_per_run":   func(b *Budgets) *int { return &b.MaxToolCallsPerRun },
		"max_tool_calls_per_turn":  func(b *Budgets) *int { return &b.MaxToolCallsPerTurn },
		"max_agents_per_run":       func(b *Budgets) *int { return &b.MaxAgentsPerRun },
		"max_concurrent_subagents": func(b *Budgets) *int { return &b.MaxConcurrentSubagents },
		"max_browser_instances":    func(b *Budgets) *int { return &b.MaxBrowserInstances },
		"bus_history_cap":          func(b *Budgets) *int { return &b.BusHistoryCap },
	}
	dollars := map[string]func(*Budgets) *float64{
		"max_cost_usd":                func(b *Budgets) *float64 { return &b.MaxCostUSD },
		"input_cost_per_million_usd":  func(b *Budgets) *float64 { return &b.InputCostPerMillionUSD },
		"output_cost_per_million_usd": func(b *Budgets) *float64 { return &b.OutputCostPerMillionUSD },
	}
	check := func(key, value string, want Budgets) {
		t.Helper()
		if got, err := full.With(key, value); err != nil || got != want {
			t.Errorf("%s=%q: %+v, %v; want %+v", key, value, got, err, want)
		}
	}
	refuse := func(key string, values ...string) {
		t.Helper()
		row, _ := full.LimitRow(key)
		for _, v := range values {
			if got, err := full.With(key, v); err == nil || err.Error() != row.Want || got != full {
				t.Errorf("%s=%.40q: %+v, %v; want it refused with %q", key, v, got, err, row.Want)
			}
		}
	}
	for key, field := range counts {
		for value, n := range map[string]int{"50": 50, " 50 ": 50, "0": 0, "": 0} {
			want := full
			*field(&want) = n
			check(key, value, want)
		}
		refuse(key, append([]string{"1.5", "30m", "99999999999999999999"}, bad...)...)
	}
	for key, field := range dollars {
		for value, v := range map[string]float64{"2.50": 2.5, "0.075": 0.075, "5": 5, "0": 0, "": 0} {
			want := full
			*field(&want) = v
			check(key, value, want)
		}
		refuse(key, append([]string{"30m", "NaN"}, bad...)...)
	}
	for value, d := range map[string]time.Duration{"30m": 30 * time.Minute, "2h": 2 * time.Hour, "0": 0, "": 0} {
		want := full
		want.MaxWallTime = d
		check("max_wall_time", value, want)
	}
	refuse("max_wall_time", append([]string{"30", "-5m", "half an hour"}, bad...)...)
	if n := len(counts) + len(dollars) + 1; n != len(full.LimitRows()) {
		t.Errorf("%d keys tested, %d rows", n, len(full.LimitRows()))
	}
	if got, err := full.With("schema_version", "1"); err == nil || got != full {
		t.Errorf("a key that is no limit: %+v, %v", got, err)
	}
}

func TestLimitRowsShowSmallPrices(t *testing.T) {
	for v, want := range map[float64]string{3: "$3.00", 2.5: "$2.50", 0.075: "$0.075"} {
		row, _ := Budgets{MaxCostUSD: v}.LimitRow("max_cost_usd")
		if row.Value != want {
			t.Errorf("%v shows as %q, want %q", v, row.Value, want)
		}
	}
}

func TestLimitRowsShowTimesAsTyped(t *testing.T) {
	for typed, want := range map[string]string{
		"30m": "30m", "2h": "2h", "1h30m": "1h30m", "45s": "45s", "10s": "10s", "90s": "1m30s", "24h": "24h", "1h0m5s": "1h0m5s",
		"10m": "10m", "1h10m": "1h10m", "20h": "20h", "0": "off",
	} {
		b, err := Budgets{}.With("max_wall_time", typed)
		if err != nil {
			t.Fatal(err)
		}
		row, _ := b.LimitRow("max_wall_time")
		if row.Value != want || row.Input != strings.TrimSuffix(want, "off") {
			t.Errorf("%s shows as %q, with %q in the box; want %q", typed, row.Value, row.Input, want)
		}
		if back, err := b.With("max_wall_time", row.Input); err != nil || back != b {
			t.Errorf("%s: saving the prefilled %q gives %s, %v", typed, row.Input, back.MaxWallTime, err)
		}
	}
}

func TestGovernorFollowsLimitsFromTheNextRun(t *testing.T) {
	now, readErr := Budgets{MaxTokensPerRun: 100, MaxBrowserInstances: 1}, error(nil)
	g := NewGovernor(Budgets{}, nil)
	g.Follow(func() (Budgets, error) { return now, readErr })
	defer g.End()

	g.Begin(context.Background())
	now = Budgets{MaxTokensPerRun: 10, MaxBrowserInstances: 2}
	if _, release, err := g.EnsureAgent(context.Background()); err != nil {
		t.Fatal(err)
	} else {
		release()
	}
	closeOne, err := g.AcquireBrowser()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.AcquireBrowser(); err == nil {
		t.Error("a run already going took the new browser limit")
	}
	if err := g.RecordUsage(50, 0); err != nil {
		t.Errorf("a run already going took the new token limit: %v", err)
	}
	g.End()
	closeTwo, err := g.AcquireBrowser()
	if err != nil {
		t.Errorf("between runs the browser limit is still the old one: %v", err)
	} else {
		closeTwo()
	}
	closeOne()

	if _, release, err := g.EnsureAgent(context.Background()); err != nil {
		t.Fatal(err)
	} else {
		release()
	}
	if err := g.RecordUsage(50, 0); err == nil {
		t.Error("the next run kept the old token limit")
	}

	readErr = errors.New("corrupt")
	now = Budgets{}
	g.Begin(context.Background())
	if got := g.Limits().MaxTokensPerRun; got != 10 {
		t.Errorf("an unreadable config.json set the token limit to %d, want the last one, 10", got)
	}
}

func TestGovernorWallTimeOfARunStays(t *testing.T) {
	now := Budgets{MaxWallTime: 30 * time.Millisecond}
	g := NewGovernor(Budgets{}, nil)
	g.Follow(func() (Budgets, error) { return now, nil })
	defer g.End()
	ctx := g.Begin(context.Background())
	now = Budgets{MaxWallTime: time.Hour}
	select {
	case <-ctx.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("the running run lost its time limit")
	}
	if got := g.Status().TerminationReason; !strings.Contains(got, "30ms") {
		t.Errorf("stopped with %q, want its own limit named", got)
	}
	g.Begin(context.Background())
	if got := g.Limits().MaxWallTime; got != time.Hour {
		t.Errorf("the next run's time limit = %s", got)
	}
}

func TestBusSetHistoryCap(t *testing.T) {
	b := NewBusWithHistoryCap(4)
	b.Register("bob")
	send := func(n int) {
		for range n {
			if err := b.Send(Message{From: "alice", To: "bob", Content: "x"}); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, c := range []struct{ cap, send, want int }{{0, 6, 4}, {2, 1, 2}, {5, 6, 5}} {
		b.SetHistoryCap(c.cap)
		send(c.send)
		if in, hist := b.Pending("bob"), len(b.History("bob")); in != c.want || hist != c.want {
			t.Errorf("cap %d: %d in the mailbox, %d kept; want %d", c.cap, in, hist, c.want)
		}
	}
}
