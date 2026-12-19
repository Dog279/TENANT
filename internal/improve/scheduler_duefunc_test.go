package improve

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

func TestRegisterDue_PredicateControlsFiring(t *testing.T) {
	var n int32
	s := NewScheduler()
	day := 24 * time.Hour
	s.RegisterDue(countJob{&n}, func(lastRun, now time.Time) bool {
		return lastRun.IsZero() || now.Sub(lastRun) >= day
	}, time.Time{})

	s.RunDue(context.Background())
	if got := atomic.LoadInt32(&n); got != 1 {
		t.Fatalf("first RunDue: ran %d times, want 1 (zero seed ⇒ due)", got)
	}
	s.RunDue(context.Background())
	if got := atomic.LoadInt32(&n); got != 1 {
		t.Fatalf("second RunDue: ran %d times, want 1 (fresh lastRun ⇒ not due)", got)
	}
}

func TestRegisterDue_SeedSurvivesRelaunch(t *testing.T) {
	day := 24 * time.Hour
	due := func(lastRun, now time.Time) bool {
		return lastRun.IsZero() || now.Sub(lastRun) >= day
	}

	var fresh int32
	s := NewScheduler()
	s.RegisterDue(countJob{&fresh}, due, time.Now().Add(-time.Hour))
	s.RunDue(context.Background())
	s.RunDue(context.Background())
	if got := atomic.LoadInt32(&fresh); got != 0 {
		t.Fatalf("fresh seed: ran %d times, want 0", got)
	}

	var stale int32
	s2 := NewScheduler()
	s2.RegisterDue(countJob{&stale}, due, time.Now().Add(-25*time.Hour))
	s2.RunDue(context.Background())
	s2.RunDue(context.Background())
	if got := atomic.LoadInt32(&stale); got != 1 {
		t.Fatalf("stale seed: ran %d times, want exactly 1", got)
	}
}

func TestRegisterDue_RunAllForcesRun(t *testing.T) {
	var n int32
	s := NewScheduler()
	s.RegisterDue(countJob{&n}, func(time.Time, time.Time) bool { return false }, time.Now())
	s.RunAll(context.Background())
	if got := atomic.LoadInt32(&n); got != 1 {
		t.Fatalf("RunAll: ran %d times, want 1 (force-run ignores predicate)", got)
	}
}

func TestOnStart_FiresBeforeRun(t *testing.T) {
	var n int32
	var order []string
	s := NewScheduler()
	s.OnStart = func(name string) { order = append(order, "start:"+name) }
	s.OnRun = func(rec JobRunRecord) { order = append(order, "done:"+rec.JobName) }
	s.Register(countJob{&n}, time.Hour)
	s.RunDue(context.Background())
	if len(order) != 2 || order[0] != "start:count" || order[1] != "done:count" {
		t.Fatalf("hook order = %v, want [start:count done:count]", order)
	}
}

func TestRegister_IntervalSemanticsUnchanged(t *testing.T) {
	var n int32
	s := NewScheduler()
	s.Register(countJob{&n}, time.Hour)
	s.RunDue(context.Background())
	s.RunDue(context.Background())
	if got := atomic.LoadInt32(&n); got != 1 {
		t.Fatalf("interval job: ran %d times, want 1 (due at first check, then waits)", got)
	}
}
