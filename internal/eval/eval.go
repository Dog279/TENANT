package eval

import (
	"cmp"
	"context"
	"fmt"
	"io/fs"
	"log/slog"
	"slices"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"tenant/internal/logs/event"
	"tenant/internal/route"
)

const SchemaVersion = 1

type Harness struct {
	Tasks []*Task
	Only  map[string]bool
	Log   *slog.Logger

	AgentFactory AgentFactory

	WorkRunner WorkRunner

	KeepAnswer AnswerKeeper

	Grader Grader

	RouteClassifier route.Classifier

	AvailableTools map[string]struct{}

	Concurrency int

	TaskTimeout time.Duration

	runMu    sync.Mutex
	workMu   sync.Mutex
	Progress func(done, total int, taskID string)

	Partial func(*Report)
}

type Report struct {
	SchemaVersion int          `json:"schema_version"`
	RanAt         time.Time    `json:"ran_at"`
	Subset        Subset       `json:"subset"`
	Results       []TaskResult `json:"results"`
	Aggregates    Aggregates   `json:"aggregates"`
}

type Aggregates struct {
	Overall         float64            `json:"overall"`
	PerCategory     map[string]float64 `json:"per_category"`
	PerSubset       map[string]float64 `json:"per_subset"`
	PassCount       int                `json:"pass_count"`
	FailCount       int                `json:"fail_count"`
	TotalElapsed    int64              `json:"total_elapsed_ms"`
	UngradedCount   int                `json:"ungraded_count,omitempty"`
	UngradedByClass map[string]int     `json:"ungraded_by_class,omitempty"`
	SkippedCount    int                `json:"skipped_count,omitempty"`
}

func LoadHarness(fsys fs.FS, log *slog.Logger) (*Harness, error) {
	if log == nil {
		log = slog.Default()
	}
	tasks, err := LoadTasksFromFS(fsys, "tasks")
	if err != nil {
		return nil, fmt.Errorf("eval: load tasks: %w", err)
	}
	sort.Slice(tasks, func(i, j int) bool { return tasks[i].ID < tasks[j].ID })
	return &Harness{Tasks: tasks, Log: log}, nil
}

func (h *Harness) FilterSubset(sub Subset) []*Task {
	full := sub == "" || sub == SubsetFull
	out := make([]*Task, 0, len(h.Tasks))
	for _, t := range h.Tasks {
		in := t.Subset == sub || (full && t.Subset != SubsetVision && t.Subset != SubsetToolLoop && t.Subset != SubsetOwn)
		if h.Only != nil {
			in = h.Only[t.ID]
		}
		if in {
			out = append(out, t)
		}
	}
	return out
}

func (h *Harness) Run(ctx context.Context, sub Subset) (*Report, error) {
	return h.RunWith(ctx, sub, h.AgentFactory, h.Grader)
}

func (h *Harness) RunWith(ctx context.Context, sub Subset, factory AgentFactory, judge Grader) (*Report, error) {
	h.runMu.Lock()
	defer h.runMu.Unlock()

	prevFactory, prevGrader := h.AgentFactory, h.Grader
	h.AgentFactory = factory
	h.Grader = judge
	defer func() {
		h.AgentFactory = prevFactory
		h.Grader = prevGrader
	}()

	return h.runLocked(ctx, sub)
}

func (h *Harness) runLocked(ctx context.Context, sub Subset) (*Report, error) {
	start := time.Now()
	tasks := h.FilterSubset(sub)
	ctx, act := event.Start(ctx, Run, "subset", sub, "tasks", len(tasks))
	rep := &Report{
		SchemaVersion: SchemaVersion,
		RanAt:         start,
		Subset:        sub,
		Results:       make([]TaskResult, 0, len(tasks)),
		Aggregates: Aggregates{
			PerCategory: make(map[string]float64),
			PerSubset:   make(map[string]float64),
		},
	}

	part := &partialRun{fn: h.Partial, rep: Report{SchemaVersion: SchemaVersion, RanAt: start, Subset: sub}}
	part.add(nil, start)
	if h.Concurrency > 1 {
		var finished atomic.Int64
		results := make([]TaskResult, len(tasks))
		done := make([]bool, len(tasks))
		sem := make(chan struct{}, h.Concurrency)
		var wg sync.WaitGroup
		for i, t := range tasks {
			if ctx.Err() != nil {
				break
			}
			wg.Add(1)
			sem <- struct{}{}
			go func(i int, t *Task) {
				defer wg.Done()
				defer func() { <-sem }()
				if ctx.Err() != nil {
					return
				}
				results[i] = h.runTask(ctx, t)
				done[i] = true
				part.add(&results[i], start)
				if h.Progress != nil {
					h.Progress(int(finished.Add(1)), len(tasks), t.ID)
				}
			}(i, t)
		}
		wg.Wait()
		for i := range tasks {
			if done[i] {
				rep.Results = append(rep.Results, results[i])
			}
		}
	} else {
		for _, t := range tasks {
			if ctx.Err() != nil {
				break
			}
			rep.Results = append(rep.Results, h.runTask(ctx, t))
			part.add(&rep.Results[len(rep.Results)-1], start)
			if h.Progress != nil {
				h.Progress(len(rep.Results), len(tasks), t.ID)
			}
		}
	}

	rep.Aggregates = aggregate(rep.Results, time.Since(start).Milliseconds())
	ag := rep.Aggregates
	err := ctx.Err()
	act.End(&err, "overall", ag.Overall, "passed", ag.PassCount, "failed", ag.FailCount, "ungraded", ag.UngradedCount, "skipped", ag.SkippedCount)
	return rep, nil
}

type partialRun struct {
	mu  sync.Mutex
	fn  func(*Report)
	rep Report
}

func (p *partialRun) add(r *TaskResult, start time.Time) {
	if p.fn == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if r != nil {
		p.rep.Results = append(p.rep.Results, *r)
	}
	snap := p.rep
	snap.Results = slices.Clone(p.rep.Results)
	snap.Aggregates = aggregate(snap.Results, time.Since(start).Milliseconds())
	p.fn(&snap)
}

func (h *Harness) runOne(ctx context.Context, t *Task) TaskResult {
	start := time.Now()

	var res TaskResult
	switch t.Mode {
	case ModeFixture:
		res = ScoreFixture(t)
	case ModeLive:
		if why := h.SkipReason(t); why != "" {
			res = TaskResult{TaskID: t.ID, Category: t.Category, Skipped: true, SkipReason: why}
			break
		}
		if t.Work != nil {
			res = h.runWork(ctx, t)
			break
		}
		lctx := ctx
		if h.TaskTimeout > 0 {
			var cancel context.CancelFunc
			lctx, cancel = context.WithTimeout(ctx, h.TaskTimeout)
			defer cancel()
		}
		res = h.runLive(lctx, t)
		if h.TaskTimeout > 0 && lctx.Err() == context.DeadlineExceeded && ctx.Err() == nil {
			res.Passed = false
			res.Ungraded = false
			res.Skipped = false
			res.Failures = append(res.Failures, fmt.Sprintf("task timed out after %s", h.TaskTimeout))
		}
	case ModeRouteClassifier:
		lctx := ctx
		if h.TaskTimeout > 0 {
			var cancel context.CancelFunc
			lctx, cancel = context.WithTimeout(ctx, h.TaskTimeout)
			defer cancel()
		}
		res = h.runRouteClassifier(lctx, t)
		if h.TaskTimeout > 0 && lctx.Err() == context.DeadlineExceeded && ctx.Err() == nil {
			res.Passed = false
			res.Score = 0
			res.Failures = append(res.Failures, fmt.Sprintf("task timed out after %s", h.TaskTimeout))
		}
	default:
		res = TaskResult{
			TaskID:   t.ID,
			Category: t.Category,
			Passed:   false,
			Failures: []string{fmt.Sprintf("unknown mode: %q", t.Mode)},
		}
	}
	res.ElapsedMS = time.Since(start).Milliseconds()
	res.failAllPoints(t)
	res.markCompared(t)
	return res
}

func (h *Harness) runTask(ctx context.Context, t *Task) (res TaskResult) {
	ctx, act := event.Start(ctx, TaskRun, "task", t.ID, "category", t.Category, "mode", t.Mode)
	defer func() {
		if res.Ungraded {
			reason := ""
			if len(res.Failures) > 0 {
				reason = res.Failures[0]
			}
			TaskUngraded.Log(ctx, "task", t.ID, "class", cmp.Or(res.ErrorClass, "judge"), "reason", reason)
		}
		act.End(nil, "result", res.outcome(), "score", res.Score)
	}()
	k := t.Rollouts
	if k <= 1 {
		return h.runOne(ctx, t)
	}
	rollouts := make([]TaskResult, 0, k)
	for i := 0; i < k; i++ {
		if ctx.Err() != nil {
			break
		}
		rollouts = append(rollouts, h.runOne(ctx, t))
	}
	return aggregateRollouts(t, rollouts)
}

func (r TaskResult) outcome() string {
	switch {
	case r.Skipped:
		return "skipped"
	case r.Ungraded:
		return "ungraded"
	case r.Passed:
		return "pass"
	}
	return "fail"
}

func aggregateRollouts(t *Task, rollouts []TaskResult) TaskResult {
	if len(rollouts) == 0 {
		return TaskResult{TaskID: t.ID, Category: t.Category, Skipped: true, SkipReason: "no rollouts executed"}
	}
	var graded []TaskResult
	var elapsed int64
	for _, r := range rollouts {
		elapsed += r.ElapsedMS
		if r.Skipped || r.Ungraded {
			continue
		}
		graded = append(graded, r)
	}
	if len(graded) == 0 {
		rep := rollouts[0]
		rep.ElapsedMS = elapsed
		return rep
	}
	passed, total := passK(graded)
	var scoreSum float64
	for _, r := range graded {
		scoreSum += r.Score
	}
	rep := graded[0]
	rep.Passed = passed == total
	rep.Score = scoreSum / float64(total)
	rep.Rollouts = total
	rep.RolloutsPassed = passed
	rep.ElapsedMS = elapsed
	rep.Skipped = false
	rep.Ungraded = false
	return rep
}

func (h *Harness) SkipReason(t *Task) string {
	if t.Work != nil && h.WorkRunner == nil {
		return "work checks are switched off"
	}
	if h.AvailableTools == nil {
		return ""
	}
	for _, want := range t.Expected.MustCall {
		if _, ok := h.AvailableTools[want.Tool]; !ok {
			return "tool unavailable: " + want.Tool
		}
	}
	return ""
}

func aggregate(results []TaskResult, totalElapsedMS int64) Aggregates {
	ag := Aggregates{
		PerCategory:  make(map[string]float64),
		PerSubset:    make(map[string]float64),
		TotalElapsed: totalElapsedMS,
	}
	if len(results) == 0 {
		return ag
	}

	type bucket struct{ sum, n float64 }
	cat := make(map[string]*bucket)

	var totalSum, totalN float64
	for _, r := range results {
		if r.Skipped {
			ag.SkippedCount++
			continue
		}
		if r.Ungraded {
			ag.UngradedCount++
			class := r.ErrorClass
			if class == "" {
				class = "judge"
			}
			if ag.UngradedByClass == nil {
				ag.UngradedByClass = map[string]int{}
			}
			ag.UngradedByClass[class]++
			continue
		}
		if r.Passed {
			ag.PassCount++
		} else {
			ag.FailCount++
		}
		totalSum += r.Score
		totalN++
		b, ok := cat[r.Category]
		if !ok {
			b = &bucket{}
			cat[r.Category] = b
		}
		b.sum += r.Score
		b.n++
	}
	if totalN > 0 {
		ag.Overall = totalSum / totalN
	}
	for name, b := range cat {
		ag.PerCategory[name] = b.sum / b.n
	}
	return ag
}
