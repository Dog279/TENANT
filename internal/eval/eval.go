package eval

import (
	"cmp"
	"context"
	"fmt"
	"io/fs"
	"log/slog"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"tenant/internal/logs/event"
	"tenant/internal/route"
)

// SchemaVersion is the current report schema. Bumped on breaking changes
// to Report's JSON shape so external consumers (web UI, GEPA fitness
// adapter, dashboards) can detect mismatches at parse time.
const SchemaVersion = 1

// Harness holds the loaded task catalog plus the wiring the runner
// needs. Fixture-mode tasks need only Tasks + Log; live-mode tasks
// additionally require AgentFactory + Grader (set on the Harness as
// defaults, or passed per-call via RunWith).
//
// Concurrency: Harness is safe for concurrent Run / RunWith calls —
// the runMu serializes mutation-prone state and the Tasks slice is
// treated as read-only after LoadHarness.
type Harness struct {
	Tasks []*Task
	Log   *slog.Logger

	// AgentFactory is the default consulted for live-mode tasks. nil →
	// live tasks fail with a clear "factory not configured" message;
	// smoke tasks are unaffected. RunWith overrides this per-call.
	AgentFactory AgentFactory

	// Grader is the default that grades responses against anchored
	// rubrics for live-mode tasks. nil → live tasks pass the
	// deterministic gate only; judge score is recorded as 0 but the
	// task still passes if the gate is satisfied (gate-only mode is
	// useful for operators who want a quick live check without burning
	// judge tokens). RunWith overrides this per-call.
	Grader Grader

	// RouteClassifier is the live auxiliary classifier used only by
	// route_classifier tasks. Keeping it separate from AgentFactory ensures the
	// agreement gate measures Supra directly, not a planner turn influenced by
	// routing policy or an LLM judge.
	RouteClassifier route.Classifier

	// AvailableTools, when non-nil, is the set of tool names live in this
	// run's agent toolset (TEN-198). A LIVE task whose must_call names a
	// tool absent from the set is SKIPPED — recorded with a reason but
	// excluded from pass/fail aggregates and baselines, because a task
	// the environment cannot run measures the environment, not the
	// agent (~20 of 57 catalog tasks need plugins that eval never
	// auto-enables: interactive auth would hang a non-interactive run).
	// nil ⇒ no skipping: fixture-only runs, tests, and older callers
	// behave exactly as before.
	AvailableTools map[string]struct{}

	// Concurrency bounds how many tasks execute at once. <=1 (the default) is
	// the original strictly-sequential loop. >1 runs a bounded worker pool,
	// cutting wall-time on large subsets (TEN-221). Safe because per-task state
	// is isolated — fresh :memory: stores per task, per-task injected wiki — and
	// the live factory serializes the one shared non-concurrency-safe resource
	// (the single Chrome tab) itself. Report ordering stays deterministic
	// regardless of completion order.
	Concurrency int

	// TaskTimeout caps a single task's wall-clock time. 0 = unlimited. A flaky
	// endpoint plus the planner's transient retry made one live task run ~43
	// min; this bounds it — on the deadline the agent bails (it honors ctx
	// cancellation) and the task is recorded as a timeout failure (TEN-222).
	TaskTimeout time.Duration

	// runMu serializes whole Run / RunWith CALLS so two concurrent callers can't
	// mutate Tasks-affecting state mid-run. (Within a run, tasks may execute
	// concurrently per Concurrency.) v1 plan §Architecture finding 1E.
	runMu sync.Mutex
	// Progress, when set, is called after each task completes with the count
	// of finished tasks, the run's total, and the finished task's id — the
	// hook behind the Quality page's progress bar. Nil-safe; called from
	// worker goroutines under Concurrency > 1, so implementations must be
	// safe for concurrent use.
	Progress func(done, total int, taskID string)
}

// Report is the full output of one eval run. Schema-versioned for
// stable external consumption.
type Report struct {
	SchemaVersion int          `json:"schema_version"`
	RanAt         time.Time    `json:"ran_at"`
	Subset        Subset       `json:"subset"`
	Results       []TaskResult `json:"results"`
	Aggregates    Aggregates   `json:"aggregates"`
}

// Aggregates summarizes Results across categories. Per-task scores are
// kept in Results so Phase 4's paired bootstrap has the raw data.
type Aggregates struct {
	Overall      float64            `json:"overall"`
	PerCategory  map[string]float64 `json:"per_category"`
	PerSubset    map[string]float64 `json:"per_subset"`
	PassCount    int                `json:"pass_count"`
	FailCount    int                `json:"fail_count"`
	TotalElapsed int64              `json:"total_elapsed_ms"`
	// UngradedCount is how many tasks were excluded from the counts and
	// scores above because the judge was unusable after its retry
	// (TEN-197) — surfaced so a run with grader trouble is visibly
	// different from a clean one.
	UngradedCount int `json:"ungraded_count,omitempty"`
	// UngradedByClass splits UngradedCount by TaskResult.ErrorClass
	// ("judge" for TEN-197 grader failures) so one glance separates "the
	// judge broke" from "the provider quota ran out mid-run".
	UngradedByClass map[string]int `json:"ungraded_by_class,omitempty"`
	// SkippedCount is how many tasks were excluded because the run's
	// environment lacks a tool they require (TEN-198) — the denominator
	// only counts tasks this machine can actually attempt.
	SkippedCount int `json:"skipped_count,omitempty"`
}

// LoadHarness loads every embedded task. Caller provides the FS so
// tests can supply a synthetic catalog.
func LoadHarness(fsys fs.FS, log *slog.Logger) (*Harness, error) {
	if log == nil {
		log = slog.Default()
	}
	tasks, err := LoadTasksFromFS(fsys, "tasks")
	if err != nil {
		return nil, fmt.Errorf("eval: load tasks: %w", err)
	}
	// Deterministic order for reproducible reports.
	sort.Slice(tasks, func(i, j int) bool { return tasks[i].ID < tasks[j].ID })
	return &Harness{Tasks: tasks, Log: log}, nil
}

// FilterSubset returns the tasks belonging to sub, in load order. full (and
// the empty subset) means the whole catalog but the vision tasks — it's the
// comprehensive nightly suite, so it includes the smoke + fitness tasks rather
// than a separate "full"-tagged slice (which would otherwise be empty). The
// vision tasks need a model that can see, and the tool-loop tasks need their
// fixtures (TEN-684), so both only run when asked for. smoke, fitness, vision
// and tool-loop are curated exact-match slices.
func (h *Harness) FilterSubset(sub Subset) []*Task {
	full := sub == "" || sub == SubsetFull
	out := make([]*Task, 0, len(h.Tasks))
	for _, t := range h.Tasks {
		if t.Subset == sub || (full && t.Subset != SubsetVision && t.Subset != SubsetToolLoop) {
			out = append(out, t)
		}
	}
	return out
}

// Run executes the named subset against the Harness's configured
// AgentFactory + Grader defaults. Equivalent to RunWith with those
// defaults plugged in.
func (h *Harness) Run(ctx context.Context, sub Subset) (*Report, error) {
	return h.RunWith(ctx, sub, h.AgentFactory, h.Grader)
}

// RunWith is the Job-callable fitness API. Downstream consumers
// (SoulNudgeJob, SkillInductionJob, distill.Supersede, future GEPA)
// supply per-call factory + judge so they can inject candidate state
// (e.g. a proposed Soul edit) without mutating shared Harness fields
// and racing other consumers.
//
// Concurrency: RunWith serializes via runMu. Concurrent callers queue
// rather than racing; each gets its own *Report. Per-task work inside
// one RunWith stays sequential — rollouts share judge/factory state.
//
// Phase 5 deliverable: this signature is the stable Job-callable
// surface. Future GEPA-style optimizers use exactly this entrypoint.
func (h *Harness) RunWith(ctx context.Context, sub Subset, factory AgentFactory, judge Grader) (*Report, error) {
	h.runMu.Lock()
	defer h.runMu.Unlock()

	// Temporarily swap in the per-call factory/judge. Restored at end
	// so the Harness's own defaults stay intact for the next caller.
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

	if h.Concurrency > 1 {
		// Bounded worker pool. Results are stored by task index and appended in
		// task order afterward, so the report is byte-identical to a sequential
		// run regardless of which task finishes first (TEN-221).
		var finished atomic.Int64
		results := make([]TaskResult, len(tasks))
		done := make([]bool, len(tasks))
		sem := make(chan struct{}, h.Concurrency)
		var wg sync.WaitGroup
		for i, t := range tasks {
			if ctx.Err() != nil {
				break // stop launching; mirrors the sequential break-on-cancel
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
			if h.Progress != nil {
				h.Progress(len(rep.Results), len(tasks), t.ID)
			}
		}
	}

	rep.Aggregates = aggregate(rep.Results, time.Since(start).Milliseconds())
	ag := rep.Aggregates
	err := ctx.Err() // a cancelled run is cut short: the caller still gets what ran
	act.End(&err, "overall", ag.Overall, "passed", ag.PassCount, "failed", ag.FailCount, "ungraded", ag.UngradedCount, "skipped", ag.SkippedCount)
	return rep, nil
}

func (h *Harness) runOne(ctx context.Context, t *Task) TaskResult {
	start := time.Now()

	var res TaskResult
	switch t.Mode {
	case ModeFixture:
		res = ScoreFixture(t)
	case ModeLive:
		if missing := h.missingTool(t); missing != "" {
			// SKIPPED (TEN-198): the environment lacks a tool this task
			// requires, so the agent cannot pass by construction. Recorded
			// (never silently dropped) but excluded from aggregates and
			// baselines — same discipline as Ungraded.
			res = TaskResult{
				TaskID:     t.ID,
				Category:   t.Category,
				Skipped:    true,
				SkipReason: "tool unavailable: " + missing,
			}
			break
		}
		// Per-task wall-clock cap (TEN-222): a degraded endpoint must not let a
		// task run unbounded. 0 = no cap. The agent honors ctx cancellation, so
		// it bails at the deadline; we then record a bounded timeout failure
		// rather than whatever partial state runLive returned.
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
	return res
}

// runTask runs a task t.Rollouts times (default 1) and returns a single
// TaskResult. For the default single rollout it is exactly runOne. For k>1 it
// aggregates the graded rollouts into a pass^k result (TEN-286): the headline
// Passed is strict (every graded rollout passed) and Rollouts/RolloutsPassed
// carry the fraction. This is the τ-Bench reliability signal — a flaky task
// that passes 4/5 is meaningfully different from a clean 5/5.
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
		// A task that didn't pass is a result, not a failure of the activity.
		act.End(nil, "result", res.outcome(), "score", res.Score)
	}()
	k := t.Rollouts
	if k <= 1 {
		return h.runOne(ctx, t) // default path: byte-identical to before TEN-286
	}
	rollouts := make([]TaskResult, 0, k)
	for i := 0; i < k; i++ {
		if ctx.Err() != nil {
			break // honor cancellation mid-rollout; aggregate what ran
		}
		rollouts = append(rollouts, h.runOne(ctx, t))
	}
	return aggregateRollouts(t, rollouts)
}

// outcome is the result's verdict in one word, for the task's stop event.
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

// aggregateRollouts folds k rollouts of one task into a single pass^k result.
// Skipped/Ungraded rollouts are excluded from the denominator (same discipline
// as aggregate()); if EVERY rollout was excluded, the task's own Skipped/
// Ungraded verdict is surfaced rather than a fabricated pass/fail.
func aggregateRollouts(t *Task, rollouts []TaskResult) TaskResult {
	if len(rollouts) == 0 {
		// Cancelled before any rollout ran: record, don't grade.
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
		// Tool gap / judge failure on every rollout: surface that verdict.
		rep := rollouts[0]
		rep.ElapsedMS = elapsed
		return rep
	}
	passed, total := passK(graded)
	var scoreSum float64
	for _, r := range graded {
		scoreSum += r.Score
	}
	rep := graded[0]             // representative metadata (TaskID, Category, Grader*)
	rep.Passed = passed == total // a flaky task is not a clean pass
	rep.Score = scoreSum / float64(total)
	rep.Rollouts = total
	rep.RolloutsPassed = passed
	rep.ElapsedMS = elapsed
	rep.Skipped = false
	rep.Ungraded = false
	return rep
}

// missingTool returns the first must_call tool name absent from the
// run's AvailableTools set, or "" when the task is runnable. A nil set
// disables skipping entirely (TEN-198).
func (h *Harness) missingTool(t *Task) string {
	if h.AvailableTools == nil {
		return ""
	}
	for _, want := range t.Expected.MustCall {
		if _, ok := h.AvailableTools[want.Tool]; !ok {
			return want.Tool
		}
	}
	return ""
}

// aggregate reduces a Results slice into Aggregates. Weights are
// task-level; defaults to 1.0 (Phase 4 lifts adversarial to 2.0×).
// totalElapsedMS folds in the wall-clock measurement from the caller so
// every Aggregates field is populated by this function — no fragile
// post-assignment.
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
			// Environment gap, not agent failure (TEN-198): counted apart,
			// never in pass/fail or any score average.
			ag.SkippedCount++
			continue
		}
		if r.Ungraded {
			// Grader or infrastructure failure, not agent failure (TEN-197 +
			// error classes): counted apart, never in pass/fail or any score
			// average.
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
