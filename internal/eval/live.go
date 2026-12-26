package eval

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"tenant/internal/model"
)

type AgentRunner interface {
	Run(ctx context.Context, prompt string) (response string, calls []FixtureToolCall, err error)
}

type ImageRunner interface {
	RunWithImages(ctx context.Context, prompt string, images [][]byte) (response string, calls []FixtureToolCall, err error)
}

type StatsRunner interface {
	LastStats() TurnStats
}

type StateRunner interface {
	FinalState() []string
}

func finalState(runner AgentRunner) []string {
	if sr, ok := runner.(StateRunner); ok {
		return sr.FinalState()
	}
	return nil
}

type AgentFactory func(ctx context.Context, taskID string) (AgentRunner, func() error, error)

func classifyRunError(err error) string {
	switch {
	case errors.Is(err, model.ErrInsufficientBalance):
		return "quota"
	case errors.Is(err, model.ErrEndpointDown):
		return "endpoint"
	case errors.Is(err, model.ErrRateLimited):
		return "ratelimit"
	case errors.Is(err, model.ErrInternal):
		return "provider"
	}
	return ""
}

func runStats(runner AgentRunner, err error) *TurnStats {
	sr, ok := runner.(StatsRunner)
	if !ok || err != nil {
		return nil
	}
	st := sr.LastStats()
	return &st
}

func failureDetail(t *Task, response string, calls []FixtureToolCall) (string, []string) {
	if t.Subset != SubsetToolLoop {
		return "", nil
	}
	return clip(response, 1000), callLines(calls)
}

func callLines(calls []FixtureToolCall) []string {
	out := make([]string, 0, len(calls))
	for _, c := range calls {
		out = append(out, c.Tool+" "+clip(c.Args, 120))
	}
	return out
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "") + "…"
}

func (h *Harness) runLive(ctx context.Context, t *Task) TaskResult {
	res := TaskResult{
		TaskID:   t.ID,
		Category: t.Category,
		Passed:   true,
		Score:    100,
	}
	if h.AgentFactory == nil {
		res.Passed = false
		res.Score = 0
		res.Failures = []string{"live-mode task requires Harness.AgentFactory; none configured"}
		return res
	}
	runner, cleanup, err := h.AgentFactory(ctx, t.ID)
	if err != nil {
		res.Ungraded = true
		res.ErrorClass = "harness"
		res.Passed = false
		res.Score = 0
		res.Failures = []string{fmt.Sprintf("UNGRADED (harness) - agent factory error: %v", err)}
		return res
	}
	if cleanup != nil {
		defer cleanup()
	}

	var (
		response string
		calls    []FixtureToolCall
	)
	if t.ImageDigits != "" {
		ir, ok := runner.(ImageRunner)
		if !ok {
			res.Ungraded, res.ErrorClass, res.Passed, res.Score = true, "harness", false, 0
			res.Failures = []string{"UNGRADED (harness) - this agent runner can't send images"}
			return res
		}
		response, calls, err = ir.RunWithImages(ctx, t.Prompt, [][]byte{DigitsPNG(t.ImageDigits)})
	} else {
		response, calls, err = runner.Run(ctx, t.Prompt)
	}
	res.Stats = runStats(runner, err)
	if err != nil {
		res.runFailed(err)
		return res
	}

	callRecs := make([]callRecord, len(calls))
	for i, c := range calls {
		callRecs[i] = callRecord{tool: c.Tool, args: c.Args, result: c.Result}
	}
	gate := append(evalGate(t.Expected, callRecs, response), stateGate(t.Expected, finalState(runner))...)
	if len(gate) > 0 {
		res.Passed, res.Score, res.Failures = false, 0, gate
		res.Response, res.Calls = failureDetail(t, response, calls)
		return res
	}

	h.gradeAnswer(ctx, t, response, calls, &res)
	return res
}

func (h *Harness) gradeAnswer(ctx context.Context, t *Task, response string, calls []FixtureToolCall, res *TaskResult) {
	switch {
	case t.ByComparison():
		h.keepAnswer(ctx, t, response, res)
	case h.Grader == nil:
	case len(t.Expected.Points) > 0:
		h.gradePoints(ctx, t, response, calls, res)
	case t.Expected.Rubric != nil:
		h.gradeRubric(ctx, t, response, calls, res)
	}
}

func (r *TaskResult) runFailed(err error) {
	if class := classifyRunError(err); class != "" {
		r.runUngraded(class, err)
		return
	}
	r.Passed, r.Score = false, 0
	r.Failures = []string{fmt.Sprintf("agent run error: %v", err)}
}

func (r *TaskResult) runUngraded(class string, err error) {
	r.Passed, r.Score, r.Ungraded, r.ErrorClass = false, 0, true, class
	r.Failures = []string{fmt.Sprintf("UNGRADED (%s) - %v", class, err)}
}

func (r *TaskResult) judgeUnusable(err error) {
	r.Ungraded = true
	if c := classifyRunError(err); c != "" {
		r.ErrorClass = "judge-" + c
	}
	r.Passed = false
	r.Score = 0
	r.JudgeScore = 0
	r.Failures = []string{fmt.Sprintf("UNGRADED — judge unusable after retry: %v (gate passed)", err)}
}

func (h *Harness) gradeRubric(ctx context.Context, t *Task, response string, calls []FixtureToolCall, res *TaskResult) {
	jr, err := h.Grader.Grade(ctx, t, response, calls)
	if err != nil {
		res.judgeUnusable(err)
		return
	}
	res.JudgeScore = jr.Score
	res.JudgeReasoning = jr.Reasoning
	min := t.Expected.RubricMinScore
	if min == 0 {
		min = 3
	}
	if jr.Score < min {
		res.Passed = false
		res.Score = 50
		res.Failures = []string{fmt.Sprintf("rubric score %d < min %d (%s)", jr.Score, min, jr.Reasoning)}
		return
	}
	res.Score = 100
	if span := 5 - min; span > 0 {
		res.Score = 70 + 30*float64(jr.Score-min)/float64(span)
	}
}
