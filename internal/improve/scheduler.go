package improve

import (
	"context"
	"errors"
	"sync"
	"time"

	"tenant/internal/logs/event"
)

const (
	DefaultConsolidateInterval = 6 * time.Hour
	DefaultSchedulerTick       = 1 * time.Minute
)

type Job interface {
	Name() string
	Run(ctx context.Context) (JobResult, error)
}

type JobResult struct {
	Summary    string
	Changed    bool
	Details    map[string]any
	SourceRuns []string
}

type JobRunRecord struct {
	JobName   string
	StartedAt time.Time
	Duration  time.Duration
	Result    JobResult
	Err       error
}

type scheduledJob struct {
	job      Job
	interval time.Duration
	lastRun  time.Time
	due      DueFunc
}

type DueFunc func(lastRun, now time.Time) bool

type Scheduler struct {
	mu   sync.Mutex
	jobs []*scheduledJob

	stop    chan struct{}
	doneWG  sync.WaitGroup
	running bool

	OnRun func(JobRunRecord)

	OnStart func(jobName string)

	Paused func() bool

	Off func(jobName string) bool
}

func (s *Scheduler) paused() bool { return s.Paused != nil && s.Paused() }

func (s *Scheduler) off(job Job) bool { return s.Off != nil && s.Off(job.Name()) }

func NewScheduler() *Scheduler { return &Scheduler{} }

func (s *Scheduler) Register(job Job, interval time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.jobs = append(s.jobs, &scheduledJob{job: job, interval: interval})
}

func (s *Scheduler) RegisterDue(job Job, due DueFunc, seed time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.jobs = append(s.jobs, &scheduledJob{job: job, due: due, lastRun: seed})
}

func (s *Scheduler) RunDue(ctx context.Context) []JobRunRecord {
	if s.paused() {
		return nil
	}
	now := time.Now()
	s.mu.Lock()
	due := make([]*scheduledJob, 0, len(s.jobs))
	for _, sj := range s.jobs {
		if sj.due != nil {
			if sj.due(sj.lastRun, now) {
				due = append(due, sj)
			}
			continue
		}
		if sj.interval <= 0 {
			continue
		}
		if sj.lastRun.IsZero() || now.Sub(sj.lastRun) >= sj.interval {
			due = append(due, sj)
		}
	}
	s.mu.Unlock()

	var out []JobRunRecord
	for _, sj := range due {
		if ctx.Err() != nil {
			break
		}
		if s.off(sj.job) {
			continue
		}
		rec := s.runOne(ctx, sj.job)
		s.mu.Lock()
		sj.lastRun = time.Now()
		s.mu.Unlock()
		out = append(out, rec)
	}
	return out
}

func (s *Scheduler) RunAll(ctx context.Context) []JobRunRecord {
	if s.paused() {
		return nil
	}
	s.mu.Lock()
	jobs := make([]*scheduledJob, len(s.jobs))
	copy(jobs, s.jobs)
	s.mu.Unlock()

	var out []JobRunRecord
	for _, sj := range jobs {
		if ctx.Err() != nil {
			break
		}
		if s.off(sj.job) {
			continue
		}
		rec := s.runOne(ctx, sj.job)
		s.mu.Lock()
		sj.lastRun = time.Now()
		s.mu.Unlock()
		out = append(out, rec)
	}
	return out
}

func (s *Scheduler) Start(ctx context.Context, tick time.Duration) error {
	if tick <= 0 {
		return errors.New("improve: Start tick must be > 0")
	}
	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		return errors.New("improve: scheduler already running")
	}
	s.running = true
	s.stop = make(chan struct{})
	s.mu.Unlock()

	s.doneWG.Add(1)
	go func() {
		defer s.doneWG.Done()
		t := time.NewTicker(tick)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-s.stop:
				return
			case <-t.C:
				s.RunDue(ctx)
			}
		}
	}()
	return nil
}

func (s *Scheduler) Stop() {
	s.mu.Lock()
	if !s.running {
		s.mu.Unlock()
		return
	}
	close(s.stop)
	s.running = false
	s.mu.Unlock()
	s.doneWG.Wait()
}

func (s *Scheduler) runOne(ctx context.Context, job Job) JobRunRecord {
	if s.OnStart != nil {
		s.OnStart(job.Name())
	}
	start := time.Now()
	ctx, act := event.Start(ctx, JobRun, "job", job.Name())
	res, err := job.Run(ctx)
	rec := JobRunRecord{
		JobName:   job.Name(),
		StartedAt: start,
		Duration:  time.Since(start),
		Result:    res,
		Err:       err,
	}
	if err == nil {
		kv := []any{"job", job.Name(), "summary", res.Summary, "changed", res.Changed}
		if len(res.SourceRuns) > 0 {
			kv = append(kv, "source_runs", res.SourceRuns)
		}
		JobOutcome.Log(ctx, kv...)
	}
	act.End(&err)
	if s.OnRun != nil {
		s.OnRun(rec)
	}
	return rec
}
