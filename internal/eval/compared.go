package eval

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"strings"
)

type AnswerKeeper func(ctx context.Context, t *Task, answer string) (kept string)

func (t *Task) ByComparison() bool {
	return t.Subset == SubsetOwn && t.Mode == ModeLive && t.Expected.Rubric == nil && len(t.Expected.Points) == 0
}

func (t *Task) WholeHeldBack() bool {
	if !t.ByComparison() {
		return false
	}
	if t.HeldBack != nil {
		return *t.HeldBack
	}
	return heldBackByID(t.ID)
}

func heldBackByID(id string) bool {
	h := fnv.New32a()
	_, _ = h.Write([]byte(id))
	return h.Sum32()%2 == 1
}

func (t *Task) validateComparison() error {
	switch {
	case t.HeldBack != nil && !t.ByComparison():
		return errors.New("task: held_back is only for a check of your own without points or a rubric; expected.hidden holds points back")
	case t.ByComparison() && t.Rollouts != 0 && t.Rollouts != 1:
		return fmt.Errorf("task: a check without points runs once, got rollouts %d", t.Rollouts)
	}
	return nil
}

func (h *Harness) keepAnswer(ctx context.Context, t *Task, answer string, res *TaskResult) {
	if strings.TrimSpace(answer) == "" {
		res.Passed, res.Failures = false, []string{"the run gave no answer"}
		return
	}
	if h.KeepAnswer != nil {
		res.Kept = h.KeepAnswer(ctx, t, answer)
	}
}

func (r *TaskResult) markCompared(t *Task) {
	if !t.ByComparison() || r.Skipped || r.Ungraded {
		return
	}
	r.Compared, r.Score = true, 0
	if r.Passed {
		r.Score = 100
	}
}
