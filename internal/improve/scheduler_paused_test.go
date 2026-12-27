package improve

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

type countJob struct{ n *int32 }

func (j countJob) Name() string { return "count" }
func (j countJob) Run(ctx context.Context) (JobResult, error) {
	atomic.AddInt32(j.n, 1)
	return JobResult{}, nil
}

func TestSchedulerPausedSuppresses(t *testing.T) {
	var n int32
	s := NewScheduler()
	s.Register(countJob{&n}, time.Millisecond)

	paused := true
	s.Paused = func() bool { return paused }

	s.RunDue(context.Background())
	if got := atomic.LoadInt32(&n); got != 0 {
		t.Fatalf("paused RunDue ran jobs: n=%d", got)
	}
	s.RunAll(context.Background())
	if got := atomic.LoadInt32(&n); got != 0 {
		t.Fatalf("paused RunAll ran jobs: n=%d", got)
	}

	paused = false
	s.RunDue(context.Background())
	if got := atomic.LoadInt32(&n); got != 1 {
		t.Fatalf("unpaused RunDue should run once: n=%d", got)
	}
}

func TestSchedulerSkipsAJobThatIsOffUntilItIsOnAgain(t *testing.T) {
	var n int32
	s := NewScheduler()
	s.Register(countJob{&n}, time.Hour)
	off := true
	s.Off = func(job string) bool { return off && job == "count" }
	s.RunDue(context.Background())
	s.RunAll(context.Background())
	if got := atomic.LoadInt32(&n); got != 0 {
		t.Fatalf("a job that is off ran %d times", got)
	}
	off = false
	s.RunDue(context.Background())
	if got := atomic.LoadInt32(&n); got != 1 {
		t.Fatalf("switched on again, the job should be due at once: n=%d", got)
	}
}
