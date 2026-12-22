package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"sync"
	"time"

	"tenant/internal/logs/event"
)

type Stage int

const (
	Unblock Stage = iota
	Intake
	Drain
	Release
	Record
	numStages
)

func (s Stage) String() string {
	switch s {
	case Unblock:
		return "unblock"
	case Intake:
		return "intake"
	case Drain:
		return "drain"
	case Release:
		return "release"
	case Record:
		return "record"
	}
	return fmt.Sprintf("stage(%d)", int(s))
}

type step struct {
	name string
	stop func() error
}

type Group struct {
	mu      sync.Mutex
	stages  [numStages][]step
	stopped bool
	done    chan struct{}
	log     *slog.Logger
}

func New(log *slog.Logger) *Group { return &Group{log: log, done: make(chan struct{})} }

func (g *Group) Add(stage Stage, name string, stop func() error) {
	if stop == nil {
		return
	}
	if stage < 0 || stage >= numStages {
		panic(fmt.Sprintf("lifecycle: unknown stage %d for %q", int(stage), name))
	}
	g.mu.Lock()
	if g.stopped {
		g.mu.Unlock()
		g.stop(context.Background(), stage, step{name, stop})
		return
	}
	g.stages[stage] = append(g.stages[stage], step{name, stop})
	g.mu.Unlock()
}

func (g *Group) AddFunc(stage Stage, name string, stop func()) {
	if stop == nil {
		return
	}
	g.Add(stage, name, func() error { stop(); return nil })
}

var ErrStopBudget = errors.New("the stop budget ran out")

func (g *Group) Shutdown() error { return g.ShutdownWithin(0) }

func (g *Group) ShutdownWithin(budget time.Duration) (err error) {
	g.mu.Lock()
	if g.stopped {
		g.mu.Unlock()
		<-g.done
		return nil
	}
	g.stopped = true
	stages := g.stages
	g.stages = [numStages][]step{}
	g.mu.Unlock()
	defer close(g.done)

	n := 0
	for _, steps := range stages {
		n += len(steps)
	}
	var deadline, recordBy time.Time
	if budget > 0 {
		recordBy = time.Now().Add(budget)
		deadline = recordBy.Add(-min(budget/5, time.Second))
	}
	ctx, act := event.Start(context.Background(), shutdownRun, "steps", n)
	defer act.End(&err)
	var errs []error
	for stage := Stage(0); stage < numStages; stage++ {
		if stage == Record {
			deadline = recordBy
		}
		if steps := stages[stage]; len(steps) > 0 {
			errs = append(errs, g.runStage(ctx, stage, steps, deadline))
		}
	}
	err = errors.Join(errs...)
	if errors.Is(err, ErrStopBudget) {
		err = fmt.Errorf("shutdown did not finish in its budget of %s: %w", budget, err)
	}
	return err
}

func (g *Group) runStage(ctx context.Context, stage Stage, steps []step, deadline time.Time) (err error) {
	ctx, act := event.Start(ctx, stageRun, "stage", stage.String(), "steps", len(steps))
	defer act.End(&err)
	var errs []error
	for i := len(steps) - 1; i >= 0; i-- {
		errs = append(errs, g.run(ctx, stage, steps[i], deadline))
	}
	return errors.Join(errs...)
}

func (g *Group) run(ctx context.Context, stage Stage, s step, deadline time.Time) error {
	if deadline.IsZero() {
		return g.stop(ctx, stage, s)
	}
	left := time.Until(deadline)
	if left <= 0 {
		stepSkipped.Log(ctx, "stage", stage.String(), "step", s.name)
		return fmt.Errorf("%s/%s: skipped: %w", stage, s.name, ErrStopBudget)
	}
	done := make(chan error, 1)
	go func() { done <- g.stop(ctx, stage, s) }()
	select {
	case err := <-done:
		return err
	case <-time.After(left):
		left = left.Round(time.Millisecond)
		stepTimedOut.Log(ctx, "stage", stage.String(), "step", s.name, "after", left)
		return fmt.Errorf("%s/%s: timed out after %s: %w", stage, s.name, left, ErrStopBudget)
	}
}

func (g *Group) Steps() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	var out []string
	for stage := Stage(0); stage < numStages; stage++ {
		steps := g.stages[stage]
		for i := len(steps) - 1; i >= 0; i-- {
			out = append(out, stage.String()+"/"+steps[i].name)
		}
	}
	return out
}

func (g *Group) stop(ctx context.Context, stage Stage, s step) (err error) {
	start := time.Now()
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("%s/%s: panic: %v", stage, s.name, r)
			stepPanicked.Log(ctx, "stage", stage.String(), "step", s.name, "panic", r, "stack", string(debug.Stack()),
				"took", time.Since(start).Round(time.Millisecond))
		}
	}()
	e := s.stop()
	took := time.Since(start).Round(time.Millisecond)
	if e != nil {
		stepFailed.Log(ctx, "stage", stage.String(), "step", s.name, "err", e, "took", took)
		return fmt.Errorf("%s/%s: %w", stage, s.name, e)
	}
	if g.log != nil {
		g.log.Debug("shutdown step done", "stage", stage.String(), "step", s.name, "took", took)
	}
	return nil
}
