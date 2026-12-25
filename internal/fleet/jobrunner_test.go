package fleet

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"tenant/internal/model"
)

func hourly() JobSpec {
	j := goodJob()
	j.Spec = "0 * * * *"
	return j
}

func (j *jobsRig) at(hour, minute int) {
	j.now = time.Date(2030, 1, 2, hour, minute, 0, 0, time.UTC)
}

func (j *jobsRig) tick() []JobRun {
	j.t.Helper()
	j.r.tick()
	j.r.work.Wait()
	return j.disk().Runs
}

func (j *jobsRig) link(state LinkState, detail string) {
	j.t.Helper()
	writeRaw(j.t, ChildStatusPath(j.dir), must(json.Marshal(ChildStatus{State: state, Detail: detail}))(j.t))
}

func (j *jobsRig) blocking() (started chan string, release chan struct{}) {
	started, release = make(chan string, 16), make(chan struct{})
	j.run = func(ctx context.Context, call string, _ JobSpec) JobOutcome {
		started <- call
		select {
		case <-ctx.Done():
			return JobOutcome{End: JobStopped, Exit: -1}
		case <-release:
			return JobOutcome{End: JobEnded, Exit: 3, Tail: "done"}
		}
	}
	return started, release
}

func isMissed(run JobRun, why string, n int, first, last time.Time) bool {
	return run.Check() == nil && run.Missed == n && run.Why == why && run.Due.Equal(first) && run.Last.Equal(last)
}

func clock(hour, minute int) time.Time { return time.Date(2030, 1, 2, hour, minute, 0, 0, time.UTC) }

func TestJobRunsWhenDue(t *testing.T) {
	j := newJobsRig(t)
	var ran []string
	var marked childJob
	j.run = func(ctx context.Context, call string, job JobSpec) JobOutcome {
		ran = append(ran, call+" "+job.Command)
		marked = j.disk().Jobs[0]
		if at, ok := ctx.Deadline(); !ok || time.Until(at) > 61*time.Second || time.Until(at) < 30*time.Second {
			t.Errorf("the run's deadline is %v, %v", at, ok)
		}
		return JobOutcome{End: JobEnded, Exit: 3, Tail: "out", Clipped: true}
	}
	j.ask(JobsRequest{Jobs: []JobSpec{hourly()}})
	j.at(3, 59)
	if runs := j.tick(); len(runs) != 0 {
		t.Fatalf("ran before it was due: %+v", runs)
	}
	j.at(4, 1)
	runs := j.tick()
	if len(runs) != 1 || runs[0].Check() != nil || !runs[0].Due.Equal(clock(4, 0)) || !runs[0].Started.Equal(j.now) || runs[0].End != JobEnded ||
		runs[0].Exit != 3 || runs[0].Tail != "out" || !runs[0].Clipped || runs[0].Manual || runs[0].Seq != 1 {
		t.Fatalf("results = %+v", runs)
	}
	if len(ran) != 1 || !strings.HasPrefix(ran[0], "job-backup-") || !strings.HasSuffix(ran[0], " echo ok") {
		t.Errorf("ran %q", ran)
	}
	if !marked.Started.Equal(j.now) || !marked.Due.Equal(clock(4, 0)) || !marked.Cursor.Equal(clock(4, 0)) {
		t.Errorf("while it ran the file said %+v", marked)
	}
	if runs = j.tick(); len(runs) != 1 || !j.disk().Jobs[0].Started.IsZero() || j.r.Running() != 0 {
		t.Errorf("one due time gave %+v", runs)
	}
}

func TestJobRunsInItsOwnZone(t *testing.T) {
	j := newJobsRig(t)
	job := goodJob()
	job.Spec, job.TZ = "30 9 * * *", "Asia/Kolkata"
	if res := j.ask(JobsRequest{Jobs: []JobSpec{job}}); !res.Jobs[0].Next.Equal(clock(4, 0)) {
		t.Errorf("next = %v", res.Jobs[0].Next)
	}
	j.at(4, 0)
	if runs := j.tick(); len(runs) != 1 || !runs[0].Due.Equal(clock(4, 0)) {
		t.Errorf("results = %+v", runs)
	}
}

func TestJobsLoopRunsAndEnds(t *testing.T) {
	j := newJobsRig(t)
	started, _ := j.blocking()
	job := goodJob()
	job.Spec = "@every 1m"
	j.ask(JobsRequest{Jobs: []JobSpec{job}})
	cfg := j.r.cfg
	base, from := j.now, time.Now()
	cfg.Tick, cfg.Now = time.Millisecond, func() time.Time { return base.Add(time.Minute + time.Since(from)) }
	ctx, end := context.WithCancel(context.Background())
	defer end()
	r := StartJobs(ctx, cfg)
	select {
	case <-started:
	case <-time.After(20 * time.Second):
		t.Fatal("the loop started nothing")
	}
	if r.Running() != 1 {
		t.Errorf("%d running", r.Running())
	}
	end()
	r.Wait()
	if d := j.disk(); r.Running() != 0 || len(d.Runs) != 1 || d.Runs[0].End != JobStopped {
		t.Errorf("after Wait %d run and the file has %+v", r.Running(), d.Runs)
	}
}

func TestJobThatPanicsIsAResult(t *testing.T) {
	j := newJobsRig(t)
	j.run = func(context.Context, string, JobSpec) JobOutcome { panic("boom") }
	j.ask(JobsRequest{Jobs: []JobSpec{hourly()}})
	j.at(4, 0)
	if runs := j.tick(); len(runs) != 1 || runs[0].End != JobNotStarted || !strings.Contains(runs[0].Tail, "boom") {
		t.Errorf("results = %+v", runs)
	}
}

func TestJobFoundLateIsMissedNotRun(t *testing.T) {
	j := newJobsRig(t)
	j.ask(JobsRequest{Jobs: []JobSpec{hourly()}})
	j.at(6, 6)
	if runs := j.tick(); len(runs) != 1 || !isMissed(runs[0], JobMissedDown, 3, clock(4, 0), clock(6, 0)) {
		t.Fatalf("results = %+v", runs)
	}
	j.at(9, 5)
	runs := j.tick()
	if len(runs) != 2 || !isMissed(runs[0], JobMissedDown, 5, clock(4, 0), clock(8, 0)) || !runs[1].Due.Equal(clock(9, 0)) || runs[1].End != JobEnded {
		t.Errorf("five minutes late: %+v, want the earlier two missed and the last one run", runs)
	}
}

func TestMissedRunsOfOneCauseAreOneRecord(t *testing.T) {
	j := newJobsRig(t)
	set := JobsRequest{Jobs: []JobSpec{hourly()}}
	j.ask(set)
	if err := SetPaused(j.dir, true); err != nil {
		t.Fatal(err)
	}
	for h := 4; h <= 6; h++ {
		j.at(h, 0)
		j.tick()
	}
	res := j.ask(set)
	if len(res.Runs) != 1 || !isMissed(res.Runs[0], JobMissedHeld, 3, clock(4, 0), clock(6, 0)) {
		t.Fatalf("results = %+v", res.Runs)
	}
	j.at(7, 0)
	if runs := j.tick(); len(runs) != 2 || !isMissed(runs[0], JobMissedHeld, 3, clock(4, 0), clock(6, 0)) || !isMissed(runs[1], JobMissedHeld, 1, clock(7, 0), clock(7, 0)) {
		t.Fatalf("after the record was in an answer: %+v", runs)
	}
	j.restart()
	j.at(8, 0)
	if runs := j.tick(); len(runs) != 3 {
		t.Fatalf("after a restart, which forgets what was in an answer: %+v", runs)
	}
	if err := SetPaused(j.dir, false); err != nil {
		t.Fatal(err)
	}
	j.at(9, 30)
	if runs := j.tick(); len(runs) != 4 || !isMissed(runs[3], JobMissedDown, 1, clock(9, 0), clock(9, 0)) {
		t.Errorf("another cause: %+v", runs)
	}
}

func TestJobDoesNotOverlapItself(t *testing.T) {
	j := newJobsRig(t)
	started, release := j.blocking()
	set := JobsRequest{Jobs: []JobSpec{hourly()}}
	j.ask(set)
	j.at(4, 0)
	j.r.tick()
	<-started
	j.at(5, 0)
	j.r.tick()
	if res := j.ask(JobsRequest{}); len(res.Jobs) != 0 || j.r.Running() != 1 {
		t.Errorf("a job taken off while it runs: %+v, %d running", res.Jobs, j.r.Running())
	}
	if res := j.ask(set); !res.Jobs[0].Running {
		t.Error("a job put back while it runs does not say it runs")
	}
	close(release)
	runs := j.tick()
	if len(started) != 0 || len(runs) != 2 || !isMissed(runs[0], JobMissedBusy, 1, clock(5, 0), clock(5, 0)) || runs[1].End != JobEnded || !runs[1].Due.Equal(clock(4, 0)) {
		t.Errorf("results = %+v", runs)
	}
	if !j.disk().Jobs[0].Started.IsZero() {
		t.Error("the file still says the job runs")
	}
}

func TestPausedMachineRunsNoJob(t *testing.T) {
	j := newJobsRig(t)
	started, _ := j.blocking()
	set := JobsRequest{Jobs: []JobSpec{hourly()}, Run: []string{"backup"}}
	j.ask(set)
	<-started
	if err := SetPaused(j.dir, true); err != nil {
		t.Fatal(err)
	}
	from := time.Now()
	runs := j.tick()
	if len(runs) != 1 || runs[0].End != JobStopped || time.Since(from) > 30*time.Second {
		t.Fatalf("the pause left the running job: %+v", runs)
	}
	j.ask(set)
	j.at(4, 0)
	if runs = j.tick(); len(started) != 0 || len(runs) != 2 || runs[1].Why != JobMissedHeld {
		t.Errorf("while paused: %+v", runs)
	}
	if err := SetPaused(j.dir, false); err != nil {
		t.Fatal(err)
	}
	j.ask(set)
	<-started
}

func TestMastersPauseHoldsThroughALostLink(t *testing.T) {
	j := newJobsRig(t)
	j.ask(JobsRequest{Jobs: []JobSpec{hourly()}})
	h := 3
	for _, c := range []struct {
		state  LinkState
		detail string
		held   bool
	}{
		{LinkOffline, "", false},
		{LinkPaused, "", true},
		{LinkOffline, "", true},
		{LinkRejected, "the master rejected this machine: EOF", true},
		{LinkConnected, "", false},
		{LinkOffline, "", false},
		{LinkRejected, "the master rejected this machine: EOF", false},
		{LinkRejected, notOfTheFleet, true},
		{LinkConnected, "", false},
		{LinkWaiting, "", true},
		{LinkConnected, "", false},
		{LinkRevoked, "", true},
		{LinkConnected, "", false},
		{LinkRemoved, "", true},
		{LinkOffline, "", true},
	} {
		h++
		j.at(h, 0)
		j.link(c.state, c.detail)
		runs := j.tick()
		if last := runs[len(runs)-1]; (last.Why == JobMissedHeld) != c.held {
			t.Fatalf("%s %q: %+v, want held %v", c.state, c.detail, last, c.held)
		}
		j.restart()
	}
}

func TestANotOfTheFleetAnswerIsRecorded(t *testing.T) {
	c := &Client{cfg: ClientConfig{Dir: t.TempDir()}}
	c.setStatus(LinkRejected, "203.0.113.7:1", "the master rejected this machine: EOF")
	c.setStatus(LinkRejected, "203.0.113.7:1", notOfTheFleet)
	if st := must(ReadChildStatus(c.cfg.Dir))(t); st.Detail != notOfTheFleet {
		t.Errorf("the file says %q", st.Detail)
	}
}

func TestJobCutByACrashIsOneStoppedResult(t *testing.T) {
	j := newJobsRig(t)
	started, release := j.blocking()
	set := JobsRequest{Jobs: []JobSpec{hourly()}}
	j.ask(set)
	j.at(4, 0)
	j.r.tick()
	<-started
	crashed := must(json.Marshal(j.disk()))(t)
	close(release)
	j.r.work.Wait()
	writeRaw(t, ChildJobsPath(j.dir), crashed)
	for range 2 {
		j.restart()
		if runs := j.tick(); len(runs) != 1 || runs[0].End != JobStopped || !runs[0].Due.Equal(clock(4, 0)) || !runs[0].Started.Equal(j.now) {
			t.Fatalf("results = %+v", runs)
		}
	}
	if len(started) != 0 {
		t.Error("the run was started again")
	}
}

func TestRunNowStartsADisabledJob(t *testing.T) {
	j := newJobsRig(t)
	off := hourly()
	off.Enabled = false
	j.ask(JobsRequest{Jobs: []JobSpec{off}, Run: []string{"backup", "nothing"}})
	j.r.work.Wait()
	if runs := j.disk().Runs; len(runs) != 1 || !runs[0].Manual || !runs[0].Due.IsZero() || runs[0].End != JobEnded {
		t.Fatalf("results = %+v", runs)
	}
	j.at(4, 0)
	if runs := j.tick(); len(runs) != 1 {
		t.Errorf("a disabled job ran by its schedule: %+v", runs)
	}
	on := hourly()
	j.ask(JobsRequest{Jobs: []JobSpec{on}})
	was := j.disk().Jobs[0].Cursor
	j.at(4, 30)
	j.ask(JobsRequest{Jobs: []JobSpec{on}, Run: []string{"backup"}})
	j.r.work.Wait()
	if at := j.disk().Jobs[0].Cursor; !at.Equal(was) {
		t.Errorf("run now moved the schedule from %v to %v", was, at)
	}
}

func TestRunNowIsIgnoredWhileItRuns(t *testing.T) {
	j := newJobsRig(t)
	started, release := j.blocking()
	now := JobsRequest{Jobs: []JobSpec{hourly()}, Run: []string{"backup", "backup"}}
	if res := j.ask(now); !res.Jobs[0].Running {
		t.Errorf("the answer = %+v", res)
	}
	j.ask(now)
	<-started
	close(release)
	if runs := j.tick(); len(runs) != 1 || len(started) != 0 {
		t.Errorf("results = %+v", runs)
	}
}

func TestANewScheduleStartsFromNow(t *testing.T) {
	j := newJobsRig(t)
	job := goodJob()
	job.Spec = "0 12 * * *"
	j.ask(JobsRequest{Jobs: []JobSpec{job}})
	j.at(5, 2)
	res := j.ask(JobsRequest{Jobs: []JobSpec{hourly()}})
	j.r.work.Wait()
	if d := j.disk(); len(d.Runs) != 0 || !res.Jobs[0].Next.Equal(clock(6, 0)) {
		t.Errorf("a due time from before the new schedule counted: %+v, next %v", d.Runs, res.Jobs[0].Next)
	}
}

func TestAClockSetBackDoesNotStallJobs(t *testing.T) {
	j := newJobsRig(t)
	j.ask(JobsRequest{Jobs: []JobSpec{hourly()}})
	j.now = j.now.AddDate(1, 0, 0)
	j.tick()
	j.at(3, 30)
	j.tick()
	j.at(4, 0)
	runs := j.tick()
	if last := runs[len(runs)-1]; last.End != JobEnded || !last.Due.Equal(clock(4, 0)) {
		t.Errorf("after the clock was set back: %+v", last)
	}

	j = newJobsRig(t)
	good := j.now
	j.now = time.Date(1970, 1, 1, 0, 0, 0, 0, time.UTC)
	j.ask(JobsRequest{Jobs: []JobSpec{hourly()}})
	j.now = good
	if runs := j.tick(); len(runs) != 0 {
		t.Errorf("a clock that was set for the first time gave %+v", runs)
	}
}

func TestDueTimesAreWalkedInBoundedSteps(t *testing.T) {
	j := newJobsRig(t)
	job := goodJob()
	job.Spec = "* * * * *"
	j.ask(JobsRequest{Jobs: []JobSpec{job}})
	j.now = j.now.Add(15000 * time.Minute)
	if runs := j.tick(); len(runs) != 1 || runs[0].Missed != maxDueSteps {
		t.Fatalf("one scan gave %+v", runs)
	}
	if runs := j.tick(); len(runs) != 2 || runs[0].Missed != 14999 || runs[1].End != JobEnded {
		t.Errorf("two scans gave %+v", runs)
	}
}

func TestARehomedMachineEndsTheOldMastersRun(t *testing.T) {
	j := newJobsRig(t)
	started, _ := j.blocking()
	j.ask(JobsRequest{Jobs: []JobSpec{hourly()}, Run: []string{"backup"}})
	<-started
	c := gateChild()
	c.MasterFingerprint = strings.Repeat("cd", 48)
	if err := SaveChild(ChildPath(j.dir), c); err != nil {
		t.Fatal(err)
	}
	j.r.tick()
	j.r.work.Wait()
	if res := j.ask(JobsRequest{}); len(res.Runs) != 0 || len(res.Jobs) != 0 || j.r.Running() != 0 {
		t.Errorf("the new master was given %+v", res)
	}
}

func TestAStoppedLoopStillDealsWithWhatIsDue(t *testing.T) {
	set := JobsRequest{Jobs: []JobSpec{hourly()}}
	j := newJobsRig(t)
	j.ask(set)
	j.at(4, 6)
	if res := j.ask(set); len(res.Runs) != 1 || !isMissed(res.Runs[0], JobMissedDown, 1, clock(4, 0), clock(4, 0)) || !res.Jobs[0].Next.Equal(clock(5, 0)) {
		t.Fatalf("six minutes late: %+v", res)
	}
	j.at(5, 1)
	if res := j.ask(set); !res.Jobs[0].Running {
		t.Fatalf("one minute late: %+v", res)
	}
	j.r.work.Wait()
	j.end()
	j.at(6, 1)
	set.Run = []string{"backup"}
	res := j.ask(set)
	if j.r.Wait(); len(res.Runs) != 2 || res.Jobs[0].Running || len(j.disk().Runs) != 2 {
		t.Errorf("after the end: %+v", res)
	}
}

func TestJobGrantAllowsOnlyItsOwnCommand(t *testing.T) {
	try := func(t *testing.T, ceiling Ceiling, ctx context.Context, action, command string) (string, bool, []AuditRecord) {
		t.Helper()
		r := newGateRig(t, func(c *Child) { c.Ceiling = ceiling })
		r.g = NewGate(r.dir, r.audit, func(action string) bool { return action != "os_write" })
		text, failed, err := r.g.Tools(jobTool{r.g, action, command}).Dispatch(ctx, model.ToolCall{ID: "job-backup-1", Name: "os_exec", Arguments: json.RawMessage(`{}`)})
		if err != nil {
			t.Fatal(err)
		}
		return text, !failed, r.records()
	}
	grant := withJob(context.Background(), "os_exec", "echo ok")
	for name, c := range map[string]struct {
		ceiling         Ceiling
		ctx             context.Context
		action, command string
		ok              bool
		trailer         string
	}{
		"its own command":   {CeilingFull, grant, "os_exec", "echo ok", true, ""},
		"another command":   {CeilingFull, grant, "os_exec", "echo ok; id", false, ""},
		"a dangerous one":   {CeilingFull, grant, "os_exec_dangerous", "echo ok", false, ""},
		"under no-exec":     {CeilingNoExec, grant, "os_exec", "echo ok", false, RefusedByItself + "os_exec (ceiling no-exec)]"},
		"without the grant": {CeilingFull, context.Background(), "os_exec", "echo ok", false, ""},
	} {
		t.Run(name, func(t *testing.T) {
			text, ok, recs := try(t, c.ceiling, c.ctx, c.action, c.command)
			if ok != c.ok || !strings.Contains(text, c.trailer) {
				t.Errorf("ran %v, said %q", ok, text)
			}
			if len(recs) != 2 || recs[0].Event != AuditCall || recs[1].Event != AuditDone || recs[0].Call != "job-backup-1" || len(recs[1].Asked) != 1 || (recs[1].Asked[0].Answer == AskAllowed) != c.ok {
				t.Errorf("audit = %+v", recs)
			}
		})
	}

	j := newJobsRig(t)
	var own, other atomic.Bool
	j.run = func(ctx context.Context, _ string, job JobSpec) JobOutcome {
		own.Store(Confirm(ctx, "os_exec", job.Command))
		other.Store(Confirm(ctx, "os_exec", job.Command+" "))
		return JobOutcome{End: JobEnded}
	}
	j.ask(JobsRequest{Jobs: []JobSpec{hourly()}, Run: []string{"backup"}})
	j.r.work.Wait()
	if !own.Load() || other.Load() {
		t.Errorf("a run may do its own command: %v, another: %v", own.Load(), other.Load())
	}
}

type jobTool struct {
	g               *Gate
	action, command string
}

func (jobTool) All() []model.ToolSpec { return []model.ToolSpec{{Name: "os_exec"}} }

func (t jobTool) Dispatch(ctx context.Context, _ model.ToolCall) (string, bool, error) {
	if !t.g.Confirm(ctx, t.action, t.command) {
		return "blocked", true, nil
	}
	return "ran", false, nil
}

func (j *jobsRig) breakSaving() (mend func()) {
	j.t.Helper()
	path := ChildJobsPath(j.dir)
	if err := os.Rename(path, path+".kept"); err != nil {
		j.t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		j.t.Fatal(err)
	}
	return func() {
		j.t.Helper()
		if err := os.Remove(path); err != nil {
			j.t.Fatal(err)
		}
		if err := os.Rename(path+".kept", path); err != nil {
			j.t.Fatal(err)
		}
	}
}

func (j *jobsRig) cannotSave(req JobsRequest) {
	j.t.Helper()
	if res, err := j.serve(req); code(err) != codeUnavailable || !strings.Contains(err.Error(), "could not save its jobs") {
		j.t.Errorf("while nothing can be saved: %+v, %v", res, err)
	}
}

func TestNoJobStartsWhileItsMarkCannotBeSaved(t *testing.T) {
	j := newJobsRig(t)
	started, release := j.blocking()
	close(release)
	set := JobsRequest{Jobs: []JobSpec{hourly()}}
	j.ask(set)
	mend := j.breakSaving()
	now := set
	now.Run = []string{"backup"}
	j.cannotSave(now)
	j.at(5, 1)
	for range 3 {
		j.r.tick()
	}
	j.cannotSave(set)
	j.r.work.Wait()
	if len(started) != 0 || j.r.Running() != 0 {
		t.Fatalf("%d runs were started, %d are running", len(started), j.r.Running())
	}
	if n := strings.Count(strings.Join(j.told, "\n"), "could not be saved"); n != 1 {
		t.Errorf("the failure was told %d times: %q", n, j.told)
	}
	mend()
	runs := j.tick()
	if len(started) != 1 || len(runs) != 2 || !isMissed(runs[0], JobMissedDown, 1, clock(4, 0), clock(4, 0)) || !runs[1].Due.Equal(clock(5, 0)) || runs[1].Manual {
		t.Errorf("once it could be saved: %+v", runs)
	}

	mend = j.breakSaving()
	j.at(6, 1)
	j.r.tick()
	j.at(6, 6)
	mend()
	if runs = j.tick(); len(runs) != 3 || !isMissed(runs[2], JobMissedDown, 1, clock(6, 0), clock(6, 0)) {
		t.Errorf("a run that could not be saved in time: %+v", runs)
	}
}

func TestAResultIsNotSentBeforeItIsSaved(t *testing.T) {
	j := newJobsRig(t)
	started, release := j.blocking()
	set := JobsRequest{Jobs: []JobSpec{hourly()}}
	epoch := j.ask(set).Epoch
	j.at(4, 0)
	j.r.tick()
	<-started
	mend := j.breakSaving()
	close(release)
	j.r.work.Wait()
	j.cannotSave(set)
	mend()
	j.restart()
	res := j.ask(set)
	if len(res.Runs) != 1 || res.Epoch != epoch || res.Runs[0].Seq != 1 || res.Runs[0].End != JobStopped {
		t.Fatalf("after a restart: %+v", res)
	}
	set.Epoch, set.Ack = epoch, 1
	mend = j.breakSaving()
	j.cannotSave(set)
	mend()
	if res = j.ask(set); len(res.Runs) != 0 || len(j.disk().Runs) != 0 {
		t.Errorf("after the ack was saved: %+v, %+v", res, j.disk())
	}
}

func TestPauseStopsAJobWhileChildJSONDoesNotRead(t *testing.T) {
	j := newJobsRig(t)
	started, _ := j.blocking()
	j.ask(JobsRequest{Jobs: []JobSpec{hourly()}, Run: []string{"backup"}})
	<-started
	writeRaw(t, ChildPath(j.dir), []byte("{"))
	j.r.tick()
	if j.r.Running() != 1 {
		t.Fatal("a child.json that does not read ended the job")
	}
	if err := SetPaused(j.dir, true); err != nil {
		t.Fatal(err)
	}
	from := time.Now()
	if runs := j.tick(); len(runs) != 1 || runs[0].End != JobStopped || time.Since(from) > 30*time.Second {
		t.Errorf("the pause left the running job: %+v", runs)
	}
}

func TestATrialAnswersAndStartsNothing(t *testing.T) {
	j := newJobsRig(t)
	set := JobsRequest{Jobs: []JobSpec{hourly()}}
	j.ask(set)
	was := j.disk().Jobs[0].Cursor
	j.at(4, 1)
	j.r.cfg.Trial = true
	if runs := j.tick(); len(runs) != 0 {
		t.Errorf("the trial's own clock gave %+v", runs)
	}
	if res := j.ask(set); len(res.Runs) != 0 || res.Jobs[0].Running || !res.Jobs[0].Next.Equal(clock(4, 0)) || !j.disk().Jobs[0].Cursor.Equal(was) {
		t.Errorf("the trial answers %+v", res)
	}
	now := set
	now.Run = []string{"backup"}
	if _, err := j.serve(now); code(err) != codeUnavailable {
		t.Errorf("run now in a trial = %v", err)
	}
	j.restart()
	if runs := j.tick(); len(runs) != 1 || runs[0].End != JobEnded || !runs[0].Due.Equal(clock(4, 0)) {
		t.Errorf("after the trial: %+v", runs)
	}
}

func TestADrainingMachineStartsNothing(t *testing.T) {
	j := newJobsRig(t)
	started, release := j.blocking()
	other := hourly()
	other.ID = "other"
	set := JobsRequest{Jobs: []JobSpec{hourly(), other}}
	now := set
	now.Run = []string{"backup"}
	j.ask(now)
	<-started
	j.r.Drain()
	j.at(4, 1)
	j.r.tick()
	j.ask(set)
	if n := j.r.Running(); n != 1 {
		t.Errorf("%d jobs run while the machine drains, want the one that ran before", n)
	}
	if _, err := j.serve(now); code(err) != codeUnavailable {
		t.Errorf("run now while the machine drains = %v", err)
	}
	close(release)
	if runs := j.tick(); len(runs) != 1 || runs[0].End != JobEnded || !runs[0].Manual {
		t.Errorf("after the drain: %+v", runs)
	}
	j.restart()
	runs := j.tick()
	if len(runs) != 3 || !runs[1].Due.Equal(clock(4, 0)) || !runs[2].Due.Equal(clock(4, 0)) || runs[1].End != JobEnded || runs[2].End != JobEnded {
		t.Errorf("the process that follows gives %+v", runs)
	}
}

func TestAPauseStopsAJobThatADrainWaitsFor(t *testing.T) {
	j := newJobsRig(t)
	started, _ := j.blocking()
	j.ask(JobsRequest{Jobs: []JobSpec{hourly()}, Run: []string{"backup"}})
	<-started
	j.r.Drain()
	if err := SetPaused(j.dir, true); err != nil {
		t.Fatal(err)
	}
	if runs := j.tick(); len(runs) != 1 || runs[0].End != JobStopped {
		t.Errorf("the pause left the running job: %+v", runs)
	}
}
