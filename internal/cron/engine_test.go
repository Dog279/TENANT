package cron

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}
func (c *fakeClock) set(t time.Time) {
	c.mu.Lock()
	c.t = t
	c.mu.Unlock()
}

func newTestEngine(runner Runner, persist func([]JobDef) error) (*Engine, *fakeClock) {
	clk := &fakeClock{t: time.Date(2026, 6, 7, 10, 0, 0, 0, time.Local)}
	e := NewEngine(nil, runner, persist)
	e.now = clk.now
	return e, clk
}

func addJob(e *Engine, name, spec, prompt string) (Job, error) {
	return e.Add(AddSpec{Name: name, Spec: spec, Prompt: prompt, Enabled: true})
}

func TestEngineAddValidatesAndPersists(t *testing.T) {
	var saved [][]JobDef
	e, _ := newTestEngine(
		func(ctx context.Context, j Job) (string, string, error) { return "ok", "", nil },
		func(defs []JobDef) error { saved = append(saved, defs); return nil },
	)

	if _, err := addJob(e, "nightly", "0 9 * * *", "run tests"); err != nil {
		t.Fatalf("Add: %v", err)
	}
	if got := e.List(); len(got) != 1 || got[0].Name != "nightly" || got[0].NextRun.IsZero() {
		t.Fatalf("List after Add = %+v", got)
	}
	if len(saved) != 1 || len(saved[0]) != 1 {
		t.Fatalf("persist not called correctly: %v", saved)
	}

	if _, err := addJob(e, "bad", "nonsense", "x"); err == nil {
		t.Error("Add with bad spec should error")
	}
	if _, err := addJob(e, "bad", "0 9 * * *", "  "); err == nil {
		t.Error("Add with empty prompt should error")
	}
	if _, err := e.Add(AddSpec{Spec: "0 9 * * *", Prompt: "x", TZ: "Mars/Phobos", Enabled: true}); err == nil {
		t.Error("Add with bad timezone should error")
	}
	if _, err := e.Add(AddSpec{Spec: "@every 5m", Prompt: "x", Kind: "wat", Enabled: true}); err == nil {
		t.Error("Add with unknown kind should error")
	}
}

func TestEngineJobCap(t *testing.T) {
	e, _ := newTestEngine(func(ctx context.Context, j Job) (string, string, error) { return "", "", nil }, nil)
	e.maxJobs = 2
	if _, err := addJob(e, "a", "@every 5m", "p"); err != nil {
		t.Fatal(err)
	}
	if _, err := addJob(e, "b", "@every 5m", "p"); err != nil {
		t.Fatal(err)
	}
	if _, err := addJob(e, "c", "@every 5m", "p"); err == nil {
		t.Error("third Add should hit the cap")
	}
}

func TestEngineAddRollbackOnPersistFailure(t *testing.T) {
	e, _ := newTestEngine(
		func(ctx context.Context, j Job) (string, string, error) { return "", "", nil },
		func(defs []JobDef) error { return context.DeadlineExceeded },
	)
	if _, err := addJob(e, "a", "@every 5m", "p"); err == nil {
		t.Fatal("Add should surface persist error")
	}
	if got := e.List(); len(got) != 0 {
		t.Errorf("failed Add must roll back; List = %+v", got)
	}
}

func TestEngineRemoveAndSetEnabled(t *testing.T) {
	e, _ := newTestEngine(func(ctx context.Context, j Job) (string, string, error) { return "", "", nil }, nil)
	j, _ := addJob(e, "a", "0 9 * * *", "p")

	got, changed, err := e.SetEnabled(j.ID, false)
	if err != nil || !changed || got.Enabled || !got.NextRun.IsZero() {
		t.Fatalf("SetEnabled(false) = %+v changed=%v err=%v", got, changed, err)
	}
	if _, changed, _ := e.SetEnabled(j.ID, false); changed {
		t.Error("redundant SetEnabled should report changed=false")
	}
	got, _, _ = e.SetEnabled(j.ID, true)
	if got.NextRun.IsZero() {
		t.Error("re-enable should recompute NextRun")
	}

	if removed, _ := e.Remove(j.ID); !removed {
		t.Error("Remove should report removed")
	}
	if removed, _ := e.Remove(j.ID); removed {
		t.Error("removing a gone job should report removed=false")
	}
}

func TestEngineRunDueFiresOnce(t *testing.T) {
	var runs int32
	e, clk := newTestEngine(
		func(ctx context.Context, j Job) (string, string, error) {
			atomic.AddInt32(&runs, 1)
			return "done", "", nil
		},
		nil,
	)
	j, _ := addJob(e, "a", "@every 5m", "p")
	e.runDue(context.Background(), clk.now())
	if atomic.LoadInt32(&runs) != 0 {
		t.Fatal("job fired before due")
	}
	clk.set(j.NextRun.Add(time.Second))
	e.runDue(context.Background(), clk.now())
	if atomic.LoadInt32(&runs) != 1 {
		t.Fatalf("expected 1 run, got %d", runs)
	}
	if got := e.List(); got[0].LastStatus != "ok" || got[0].Runs != 1 || got[0].LastSummary != "done" {
		t.Errorf("job state after run = %+v", got[0])
	}
	e.runDue(context.Background(), clk.now())
	if atomic.LoadInt32(&runs) != 1 {
		t.Errorf("job re-fired; runs=%d", runs)
	}
}

func TestEngineNoDoubleFireWhileRunning(t *testing.T) {
	release := make(chan struct{})
	var runs int32
	e, clk := newTestEngine(
		func(ctx context.Context, j Job) (string, string, error) {
			atomic.AddInt32(&runs, 1)
			<-release
			return "", "", nil
		},
		nil,
	)
	j, _ := addJob(e, "a", "@every 5m", "p")
	clk.set(j.NextRun.Add(time.Second))

	done := make(chan struct{})
	go func() { e.runDue(context.Background(), clk.now()); close(done) }()
	time.Sleep(20 * time.Millisecond)
	e.runDue(context.Background(), clk.now())

	if got := atomic.LoadInt32(&runs); got != 1 {
		close(release)
		<-done
		t.Fatalf("double-fire: runs=%d, want 1", got)
	}
	close(release)
	<-done
}

func TestEngineStartStopCancelsInFlight(t *testing.T) {
	started := make(chan struct{})
	e, clk := newTestEngine(
		func(ctx context.Context, j Job) (string, string, error) {
			close(started)
			<-ctx.Done()
			return "", "", ctx.Err()
		},
		nil,
	)
	e.tick = 5 * time.Millisecond
	j, _ := addJob(e, "a", "@every 5m", "p")
	clk.set(j.NextRun.Add(time.Second))

	if err := e.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := e.Start(context.Background()); err == nil {
		t.Error("second Start should error")
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("job never started")
	}
	done := make(chan struct{})
	go func() { e.Stop(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Stop hung on in-flight job")
	}
}

func TestEngineStopSafeWithoutStart(t *testing.T) {
	e, _ := newTestEngine(func(ctx context.Context, j Job) (string, string, error) { return "", "", nil }, nil)
	e.Stop()
}

func TestEngineNilRunnerNoPanic(t *testing.T) {
	e, _ := newTestEngine(nil, nil)
	j, _ := addJob(e, "a", "@every 5m", "p")
	rec, err := e.RunNow(context.Background(), j.ID)
	if err != nil {
		t.Fatalf("RunNow err: %v", err)
	}
	if rec.OK || rec.Err == "" {
		t.Errorf("nil runner should record an error, got %+v", rec)
	}
}

func TestEngineRunNowAndHistory(t *testing.T) {
	e, _ := newTestEngine(func(ctx context.Context, j Job) (string, string, error) { return "hi", "", nil }, nil)
	j, _ := addJob(e, "a", "0 9 * * *", "p")
	rec, err := e.RunNow(context.Background(), j.ID)
	if err != nil || !rec.OK || rec.Summary != "hi" {
		t.Fatalf("RunNow = %+v err=%v", rec, err)
	}
	if h := e.History(); len(h) != 1 || !h[0].OK {
		t.Errorf("history = %+v", h)
	}
	if _, err := e.RunNow(context.Background(), "nope"); err == nil {
		t.Error("RunNow with unknown id should error")
	}
}

func TestEngineRunOnce(t *testing.T) {
	var got Job
	e, _ := newTestEngine(func(ctx context.Context, j Job) (string, string, error) { got = j; return "done", "", nil }, nil)
	rec := e.RunOnce(context.Background(), JobDef{Name: "alert critical", Prompt: "look"})
	if !rec.OK || got.Prompt != "look" || got.ID == "" || len(e.List()) != 0 || len(e.History()) != 1 {
		t.Fatalf("RunOnce = %+v, ran %+v, jobs %d", rec, got, len(e.List()))
	}
}

func TestEngineSeedFromDefs(t *testing.T) {
	defs := []JobDef{
		{ID: "1", Name: "good", Spec: "0 9 * * *", Prompt: "p", Enabled: true},
		{ID: "2", Name: "broken", Spec: "nonsense", Prompt: "p", Enabled: true},
		{ID: "3", Name: "badtz", Spec: "0 9 * * *", Prompt: "p", Enabled: true, TZ: "Mars/Phobos"},
	}
	e := NewEngine(defs, func(ctx context.Context, j Job) (string, string, error) { return "", "", nil }, nil)
	for _, j := range e.List() {
		switch j.Name {
		case "good":
			if j.NextRun.IsZero() || !j.Enabled {
				t.Errorf("good job not scheduled: %+v", j)
			}
		case "broken", "badtz":
			if j.Enabled || j.LastStatus != "error" {
				t.Errorf("%s should be inert+error: %+v", j.Name, j)
			}
		}
	}
}

func TestEnginePrimeCatchupAndHistorySeed(t *testing.T) {
	now := time.Date(2026, 6, 7, 10, 0, 0, 0, time.Local)
	defs := []JobDef{
		{ID: "safe", Spec: "@every 1h", Prompt: "p", Enabled: true},
		{ID: "execj", Spec: "@every 1h", Prompt: "p", Enabled: true, Exec: true},
	}
	e := NewEngine(defs, func(ctx context.Context, j Job) (string, string, error) { return "", "", nil }, nil)
	e.now = func() time.Time { return now }
	hist := []RunRecord{
		{JobID: "safe", StartedAt: now.Add(-2 * time.Hour), OK: true},
		{JobID: "execj", StartedAt: now.Add(-2 * time.Hour), OK: true},
	}
	e.Prime(PrimeOptions{Catchup: true, History: hist})

	jobs := map[string]Job{}
	for _, j := range e.List() {
		jobs[j.ID] = j
	}
	if jobs["safe"].LastRun.IsZero() {
		t.Error("LastRun should be backfilled from history")
	}
	if !jobs["safe"].NextRun.Equal(now) {
		t.Errorf("safe overdue job should catch up (NextRun=now); got %v", jobs["safe"].NextRun)
	}
	if !jobs["execj"].NextRun.After(now) {
		t.Errorf("exec job must NOT catch up; NextRun should be in the future, got %v", jobs["execj"].NextRun)
	}
}

func TestEnginePrimeNeverRunNoCatchup(t *testing.T) {
	now := time.Date(2026, 6, 7, 10, 0, 0, 0, time.Local)
	e := NewEngine([]JobDef{{ID: "x", Spec: "@every 1h", Prompt: "p", Enabled: true}},
		func(ctx context.Context, j Job) (string, string, error) { return "", "", nil }, nil)
	e.now = func() time.Time { return now }
	e.Prime(PrimeOptions{Catchup: true})
	if got := e.List()[0].NextRun; !got.After(now) {
		t.Errorf("never-run job must schedule forward, got %v", got)
	}
}

func TestEngineHistoryPersist(t *testing.T) {
	var saved []RunRecord
	e, _ := newTestEngine(func(ctx context.Context, j Job) (string, string, error) { return "ok", "trace-1", nil }, nil)
	e.Prime(PrimeOptions{HistoryPersist: func(r RunRecord) error {
		saved = append(saved, r)
		return nil
	}})
	j, _ := addJob(e, "a", "0 9 * * *", "p")
	if _, err := e.RunNow(context.Background(), j.ID); err != nil {
		t.Fatal(err)
	}
	if len(saved) != 1 || saved[0].JobID != j.ID || saved[0].TraceID != "trace-1" {
		t.Errorf("history not persisted: %+v", saved)
	}
}

func TestEnginePausedDefers(t *testing.T) {
	var runs int32
	e, clk := newTestEngine(func(ctx context.Context, j Job) (string, string, error) {
		atomic.AddInt32(&runs, 1)
		return "", "", nil
	}, nil)
	paused := true
	e.SetPaused(func() bool { return paused })
	j, _ := addJob(e, "a", "@every 5m", "p")
	clk.set(j.NextRun.Add(time.Second))

	e.runDue(context.Background(), clk.now())
	if atomic.LoadInt32(&runs) != 0 {
		t.Fatal("paused engine must defer due jobs")
	}
	if got := e.List()[0].NextRun; !got.Equal(j.NextRun) {
		t.Errorf("paused runDue must NOT advance NextRun: %v vs %v", got, j.NextRun)
	}
	paused = false
	e.runDue(context.Background(), clk.now())
	if atomic.LoadInt32(&runs) != 1 {
		t.Fatalf("unpaused should run; runs=%d", runs)
	}
}

func TestEnginePrimeCatchupOffWhilePaused(t *testing.T) {
	now := time.Date(2026, 6, 7, 10, 0, 0, 0, time.Local)
	e := NewEngine([]JobDef{{ID: "x", Spec: "@every 1h", Prompt: "p", Enabled: true}},
		func(ctx context.Context, j Job) (string, string, error) { return "", "", nil }, nil)
	e.now = func() time.Time { return now }
	e.SetPaused(func() bool { return true })
	hist := []RunRecord{{JobID: "x", StartedAt: now.Add(-2 * time.Hour), OK: true}}
	e.Prime(PrimeOptions{Catchup: true, History: hist})
	if got := e.List()[0].NextRun; !got.After(now) {
		t.Errorf("paused Prime must force catch-up off; NextRun=%v, want future", got)
	}
}

func TestEngineTimezone(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skipf("tzdata unavailable: %v", err)
	}
	e := NewEngine(nil, func(ctx context.Context, j Job) (string, string, error) { return "", "", nil }, nil)
	base := time.Date(2026, 6, 7, 0, 0, 0, 0, ny)
	e.now = func() time.Time { return base }
	job, err := e.Add(AddSpec{Spec: "0 9 * * *", Prompt: "p", TZ: "America/New_York", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	got := job.NextRun.In(ny)
	if got.Hour() != 9 || got.Minute() != 0 {
		t.Errorf("NextRun in NY = %v, want 09:00", got)
	}
}

func TestEnginePerRunOverride(t *testing.T) {
	got := make(chan time.Duration, 1)
	runner := func(ctx context.Context, j Job) (string, string, error) {
		dl, ok := ctx.Deadline()
		if !ok {
			got <- 0
		} else {
			got <- time.Until(dl)
		}
		return "ok", "", nil
	}
	e := NewEngine(nil, runner, func([]JobDef) error { return nil })
	e.Prime(PrimeOptions{PerRun: 15 * time.Minute})
	j, err := e.Add(AddSpec{Name: "t", Spec: "0 0 1 1 *", Prompt: "p", Enabled: true})
	if err != nil {
		t.Fatalf("add: %v", err)
	}
	id := j.ID
	if _, err := e.RunNow(context.Background(), id); err != nil {
		t.Fatalf("run: %v", err)
	}
	select {
	case d := <-got:
		if d < 10*time.Minute {
			t.Fatalf("run context deadline is %v away, want ~15m — the override never reached the run", d)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("runner never fired")
	}
}

func TestEnginePerRunZeroKeepsDefault(t *testing.T) {
	e := NewEngine(nil, func(context.Context, Job) (string, string, error) { return "", "", nil }, nil)
	e.Prime(PrimeOptions{})
	if e.perRun != defaultPerRun {
		t.Fatalf("perRun = %v, want default %v", e.perRun, defaultPerRun)
	}
}

func TestCronInterruptedLabel(t *testing.T) {
	e := cutByStop(t, func(ctx context.Context) error { return ctx.Err() })
	hist := e.History()
	if len(hist) != 1 || hist[0].OK || hist[0].Err != "interrupted: Tenant stopped" {
		t.Fatalf("history = %+v, want one run marked interrupted", hist)
	}
	if got := e.List(); len(got) != 1 || got[0].LastError != "interrupted: Tenant stopped" {
		t.Errorf("jobs = %+v, want the job's LastError marked interrupted", got)
	}

	e2, _ := newTestEngine(func(ctx context.Context, j Job) (string, string, error) {
		<-ctx.Done()
		return "", "", ctx.Err()
	}, nil)
	e2.perRun = 5 * time.Millisecond
	if rec := e2.RunOnce(context.Background(), JobDef{ID: "b", Spec: "@every 5m", Prompt: "p", Enabled: true}); rec.Err != "context deadline exceeded" {
		t.Errorf("a timed-out run reads %q, want its deadline error", rec.Err)
	}
}

func cutByStop(t *testing.T, result func(ctx context.Context) error) *Engine {
	t.Helper()
	started := make(chan struct{})
	e, clk := newTestEngine(
		func(ctx context.Context, j Job) (string, string, error) {
			close(started)
			<-ctx.Done()
			return "", "", result(ctx)
		},
		nil,
	)
	e.tick = 5 * time.Millisecond
	j, _ := addJob(e, "a", "@every 5m", "p")
	clk.set(j.NextRun.Add(time.Second))
	if err := e.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	<-started
	e.Stop()
	return e
}

func TestCronInterruptedLabelForAKilledCommand(t *testing.T) {
	failed := errors.New("command failed: exit status 1")
	e := cutByStop(t, func(context.Context) error { return failed })
	if hist := e.History(); len(hist) != 1 || hist[0].OK || hist[0].Err != "interrupted: Tenant stopped" {
		t.Fatalf("history = %+v, want one run marked interrupted", hist)
	}

	e2, _ := newTestEngine(func(context.Context, Job) (string, string, error) { return "", "", failed }, nil)
	if rec := e2.RunOnce(context.Background(), JobDef{ID: "b", Spec: "@every 5m", Prompt: "p", Enabled: true}); rec.Err != failed.Error() {
		t.Errorf("a failed command reads %q, want its own error", rec.Err)
	}
}

func TestEngineSetFleet(t *testing.T) {
	var saved []JobDef
	var ran Job
	e, _ := newTestEngine(func(_ context.Context, job Job) (string, string, error) {
		ran = job
		return "ok", "", nil
	}, func(defs []JobDef) error {
		saved = append([]JobDef{}, defs...)
		return nil
	})
	j, err := e.Add(AddSpec{Spec: "@every 1h", Prompt: "look", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(j.Fleet) != 0 || len(saved[0].Fleet) != 0 {
		t.Fatalf("a new job reaches fleet machines: %v", j.Fleet)
	}
	got, err := e.SetFleet(j.ID, []string{"m2", "m1", "m2"})
	if err != nil || len(got.Fleet) != 2 || got.Fleet[0] != "m1" || got.Fleet[1] != "m2" {
		t.Fatalf("SetFleet: %v %v", got.Fleet, err)
	}
	if len(saved) != 1 || len(saved[0].Fleet) != 2 {
		t.Fatalf("the list was not persisted: %+v", saved)
	}
	if _, err := e.RunNow(context.Background(), j.ID); err != nil || len(ran.Fleet) != 2 {
		t.Fatalf("the runner got %v (%v)", ran.Fleet, err)
	}
	for _, bad := range [][]string{{"m1", ""}, make([]string, maxJobFleet+1)} {
		for i := range bad {
			if len(bad) > 2 {
				bad[i] = "m" + string(rune(0x61+i%26)) + string(rune(0x61+i/26))
			}
		}
		if _, err := e.SetFleet(j.ID, bad); err == nil {
			t.Errorf("SetFleet took %d ids, one of them %q", len(bad), bad[len(bad)-1])
		}
	}
	if _, err := e.SetFleet("nope", []string{"m1"}); err == nil {
		t.Error("SetFleet took a job that is not there")
	}
	if got, err := e.SetFleet(j.ID, nil); err != nil || len(got.Fleet) != 0 || len(saved[0].Fleet) != 0 {
		t.Fatalf("clearing the list: %v %v", got.Fleet, err)
	}
	e.persist = func([]JobDef) error { return errors.New("disk full") }
	if _, err := e.SetFleet(j.ID, []string{"m9"}); err == nil || len(e.List()[0].Fleet) != 0 {
		t.Fatalf("a list that was not saved was kept: %v %v", e.List()[0].Fleet, err)
	}
}

func TestNewEngineGivesADuplicateIDItsOwn(t *testing.T) {
	e := NewEngine([]JobDef{
		{ID: "a1", Name: "safe", Spec: "@daily", Prompt: "p"},
		{ID: "a1", Name: "shell", Spec: "@daily", Prompt: "ls", Kind: KindShell},
	}, nil, nil)
	jobs := e.List()
	if len(jobs) != 2 || jobs[0].ID == jobs[1].ID {
		t.Fatalf("jobs = %+v", jobs)
	}
}

func TestEngineNeverRunsAJobOnAMachine(t *testing.T) {
	calls := 0
	e, clk := newTestEngine(func(context.Context, Job) (string, string, error) { calls++; return "", "", nil }, nil)
	for _, kind := range []string{"", KindPrompt} {
		if _, err := e.Add(AddSpec{Spec: "@every 5m", Prompt: "p", Kind: kind, Machine: "m1"}); err == nil ||
			err.Error() != "cron: a job on a fleet machine runs a command there: its kind is shell" {
			t.Errorf("kind %q on a machine: %v", kind, err)
		}
	}
	j, err := e.Add(AddSpec{Spec: "@every 5m", Prompt: "echo hi", Kind: KindShell, Enabled: true, Machine: " m1 "})
	if err != nil || j.Machine != "m1" || !j.NextRun.IsZero() {
		t.Fatalf("Add = %+v, %v; want a job on m1 with no next run here", j, err)
	}
	if _, err := e.Add(AddSpec{Spec: "@every 5m", Prompt: "echo here", Kind: KindShell, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	for _, on := range []bool{false, true} {
		if got, _, err := e.SetEnabled(j.ID, on); err != nil || got.Enabled != on || !got.NextRun.IsZero() {
			t.Errorf("switched to %v: %+v, %v", on, got, err)
		}
	}
	due := clk.now().Add(time.Hour)
	clk.set(due)
	if recs := e.runDue(context.Background(), due); len(recs) != 1 || recs[0].JobID == j.ID || calls != 1 {
		t.Errorf("runDue ran %+v in %d calls, want only the job of this computer", recs, calls)
	}
	for _, ctx := range []context.Context{context.Background(), WithPayload(context.Background(), "x")} {
		if _, err := e.RunNow(ctx, j.ID); !errors.Is(err, ErrOnMachine) || calls != 1 {
			t.Errorf("RunNow = %v after %d calls, want ErrOnMachine and no run", err, calls)
		}
	}
}

func TestEngineRecordSaysWhenItWasNotStored(t *testing.T) {
	e, _ := newTestEngine(nil, nil)
	full := errors.New("no space left")
	var answer error
	e.Prime(PrimeOptions{HistoryPersist: func(RunRecord) error { return answer }})
	j, err := e.Add(AddSpec{Spec: "@every 5m", Prompt: "echo hi", Kind: KindShell, Enabled: true, Machine: "m1"})
	if err != nil {
		t.Fatal(err)
	}
	for i, c := range []struct {
		answer, want error
		runs         int
	}{{full, full, 0}, {fmt.Errorf("%w, compaction failed: %w", ErrRecordKept, full), nil, 1}, {nil, nil, 2}} {
		answer = c.answer
		if err := e.Record(RunRecord{JobID: j.ID, OK: true}); !errors.Is(err, c.want) {
			t.Errorf("record %d: %v, want %v", i, err, c.want)
		}
		if got := e.List()[0].Runs; got != c.runs || len(e.History()) != c.runs {
			t.Errorf("after record %d: %d runs, %d in the ring, want %d", i, got, len(e.History()), c.runs)
		}
	}
}

func TestEngineDoesNotTurnOnAPromptJobOnAMachine(t *testing.T) {
	e := NewEngine([]JobDef{{ID: "x", Spec: "@daily", Prompt: "say hi", Enabled: true, Machine: "m1"}}, nil, nil)
	if _, changed, err := e.SetEnabled("x", true); err == nil || changed || e.List()[0].Enabled {
		t.Errorf("turned on: %v, %v", changed, err)
	}
}

func TestEngineRecordTakesAResult(t *testing.T) {
	e, clk := newTestEngine(nil, nil)
	var saved []RunRecord
	told := 0
	e.Prime(PrimeOptions{HistoryPersist: func(r RunRecord) error { saved = append(saved, r); return nil }})
	e.SetNotify(func(string, RunRecord) { told++ })
	j, err := e.Add(AddSpec{Name: "far", Spec: "@every 5m", Prompt: "echo hi", Kind: KindShell, Enabled: true, Machine: "m1"})
	if err != nil {
		t.Fatal(err)
	}
	three := 3
	at := clk.now().Add(-time.Hour)
	for i, c := range []struct {
		rec    RunRecord
		status string
		runs   int
	}{
		{RunRecord{JobID: j.ID, StartedAt: at, Summary: "fine", OK: true}, "ok", 1},
		{RunRecord{JobID: j.ID, StartedAt: at.Add(time.Minute), Err: "exit 3", Exit: &three}, "error", 2},
		{RunRecord{JobID: j.ID, StartedAt: at.Add(2 * time.Minute), Err: "the machine was asleep", Missed: 4}, "missed", 2},
		{RunRecord{JobID: j.ID, StartedAt: at.Add(3 * time.Minute), Summary: "fine again", OK: true}, "ok", 3},
	} {
		if err := e.Record(c.rec); err != nil {
			t.Fatal(err)
		}
		got := e.List()[0]
		if got.LastStatus != c.status || got.LastError != c.rec.Err || got.LastSummary != c.rec.Summary || !got.LastRun.Equal(c.rec.StartedAt) || got.Runs != c.runs {
			t.Errorf("after record %d the job is %+v, want %s and %d runs", i, got, c.status, c.runs)
		}
		if len(saved) != i+1 || saved[i].JobID != j.ID || len(e.History()) != i+1 {
			t.Errorf("after record %d: %d saved, %d in the ring", i, len(saved), len(e.History()))
		}
	}
	before := e.List()[0]
	if err := e.Record(RunRecord{JobID: "gone", OK: true}); err != nil {
		t.Fatal(err)
	}
	if got := e.List(); len(got) != 1 || got[0].Runs != before.Runs || !got[0].LastRun.Equal(before.LastRun) {
		t.Errorf("a record of an unknown job changed the jobs: %+v", got)
	}
	if h := e.History(); len(h) != 5 || h[4].JobID != "gone" || len(saved) != 5 {
		t.Errorf("a record of an unknown job: ring %+v, %d saved", h, len(saved))
	}
	if told != 0 {
		t.Errorf("Record told the operator %d times; that is its caller's work", told)
	}
}

func TestEnginePrimeKeepsEachJobsLastRun(t *testing.T) {
	at := time.Date(2026, 6, 7, 9, 0, 0, 0, time.UTC)
	h := []RunRecord{{JobID: "rare", StartedAt: at, Summary: "done", OK: true}}
	for i := range 99 {
		h = append(h, RunRecord{JobID: "often", StartedAt: at.Add(time.Duration(i+1) * time.Minute), Err: "asleep", Missed: i % 2})
	}
	e := NewEngine([]JobDef{{ID: "rare", Spec: "@daily", Prompt: "p"}, {ID: "often", Spec: "@daily", Prompt: "p"}}, nil, nil)
	e.Prime(PrimeOptions{History: h})
	if got := e.History(); len(got) != defaultHistory || !got[0].StartedAt.Equal(h[36].StartedAt) {
		t.Errorf("the ring holds %d records from %v, want the newest %d", len(got), got[0].StartedAt, defaultHistory)
	}
	for _, j := range e.List() {
		switch j.ID {
		case "rare":
			if j.Runs != 1 || j.LastStatus != "ok" || j.LastSummary != "done" || !j.LastRun.Equal(at) {
				t.Errorf("the job that ran once, long ago, shows %+v", j)
			}
		case "often":
			if j.Runs != 50 || j.LastStatus != "error" || j.LastError != "asleep" {
				t.Errorf("the other job shows %+v, want 50 runs and an error", j)
			}
		}
	}
	e.Prime(PrimeOptions{History: append(h, RunRecord{JobID: "rare", StartedAt: at, Err: "down", Missed: 2})})
	for _, j := range e.List() {
		if j.ID == "rare" && (j.LastStatus != "missed" || j.LastError != "down" || j.Runs != 1) {
			t.Errorf("a missed run is read back as %+v", j)
		}
	}
}

func TestRunRecord_KeepsTheDigestOfThePromptThatRan(t *testing.T) {
	var e *Engine
	first := true
	e = NewEngine([]JobDef{{ID: "a", Spec: "@daily", Prompt: "one", Enabled: true}, {ID: "b", Spec: "@daily", Prompt: "two", Enabled: true}}, func(_ context.Context, job Job) (string, string, error) {
		if first {
			first = false
			if _, err := e.Update("b", func(d *JobDef) error { d.Prompt = "three"; return nil }); err != nil {
				t.Error(err)
			}
		}
		return job.Prompt, "", nil
	}, nil)
	now := time.Now().Add(48 * time.Hour)
	got := e.runDue(context.Background(), now)
	if len(got) != 2 {
		t.Fatalf("%+v", got)
	}
	for _, rec := range got {
		if want := (JobDef{Prompt: rec.Summary}).PromptDigest(); rec.Prompt != want {
			t.Errorf("%s ran %q with the digest %s, want %s", rec.JobID, rec.Summary, rec.Prompt, want)
		}
	}
	if got[1].Summary != "three" {
		t.Errorf("the second job ran %q", got[1].Summary)
	}
}
