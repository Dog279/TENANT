package eval

import (
	"context"
	"sync"
	"testing"
)

func TestHarness_ProgressHook(t *testing.T) {
	for _, conc := range []int{1, 3} {
		h, err := LoadHarness(EmbeddedTasks, nil)
		if err != nil {
			t.Fatalf("load: %v", err)
		}
		h.Concurrency = conc
		var mu sync.Mutex
		var counts []int
		total := 0
		h.Progress = func(done, tot int, taskID string) {
			mu.Lock()
			counts = append(counts, done)
			total = tot
			if taskID == "" {
				t.Error("progress fired with empty task id")
			}
			mu.Unlock()
		}
		rep, err := h.Run(context.Background(), SubsetSmoke)
		if err != nil {
			t.Fatalf("conc=%d run: %v", conc, err)
		}
		mu.Lock()
		if len(counts) != len(rep.Results) {
			t.Errorf("conc=%d: %d progress calls for %d results", conc, len(counts), len(rep.Results))
		}
		if total != len(rep.Results) {
			t.Errorf("conc=%d: reported total %d, want %d", conc, total, len(rep.Results))
		}
		max := 0
		for _, c := range counts {
			if c > max {
				max = c
			}
		}
		if max != len(rep.Results) {
			t.Errorf("conc=%d: max done %d never reached total %d", conc, max, len(rep.Results))
		}
		mu.Unlock()
	}
}

func TestHarness_PartialReports(t *testing.T) {
	for _, conc := range []int{1, 3} {
		h, err := LoadHarness(EmbeddedTasks, nil)
		if err != nil {
			t.Fatalf("load: %v", err)
		}
		h.Concurrency = conc
		var mu sync.Mutex
		var snaps []*Report
		h.Partial = func(r *Report) {
			mu.Lock()
			snaps = append(snaps, r)
			mu.Unlock()
		}
		rep, err := h.Run(context.Background(), SubsetSmoke)
		if err != nil {
			t.Fatalf("conc=%d run: %v", conc, err)
		}
		if len(snaps) != len(rep.Results)+1 || len(rep.Results) == 0 {
			t.Fatalf("conc=%d: %d partial reports for %d results, want one more for the start", conc, len(snaps), len(rep.Results))
		}
		if first := snaps[0]; len(first.Results) != 0 || first.Subset != SubsetSmoke {
			t.Fatalf("conc=%d: first partial = %d results, subset %q; want an empty report written at the start", conc, len(first.Results), first.Subset)
		}
		for i, s := range snaps[1:] {
			if len(s.Results) != i+1 || s.Subset != SubsetSmoke || s.Aggregates.PassCount+s.Aggregates.FailCount+s.Aggregates.SkippedCount+s.Aggregates.UngradedCount == 0 {
				t.Fatalf("conc=%d: partial %d has %d results, subset %q, aggregates %+v", conc, i, len(s.Results), s.Subset, s.Aggregates)
			}
		}
		if last := snaps[len(snaps)-1]; last.Aggregates.PassCount != rep.Aggregates.PassCount {
			t.Fatalf("conc=%d: last partial passed %d, final %d", conc, last.Aggregates.PassCount, rep.Aggregates.PassCount)
		}
	}
}
