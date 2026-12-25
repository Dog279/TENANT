package fleet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"time"

	"tenant/internal/cron"
	"tenant/internal/mcp"
)

const (
	childJobsFileName = "child-jobs.json"
	childJobsVersion  = 1
	maxChildJobsBytes = 8 << 20
	maxDueSteps       = 10000
)

func ChildJobsPath(dir string) string { return filepath.Join(dir, childJobsFileName) }

type childJobs struct {
	Version int        `json:"version"`
	Master  string     `json:"master"`
	Epoch   string     `json:"epoch"`
	Seq     uint64     `json:"seq"`
	Lost    uint64     `json:"lost,omitempty"`
	Held    string     `json:"held,omitempty"`
	Jobs    []childJob `json:"jobs,omitempty"`
	Runs    []JobRun   `json:"runs,omitempty"`
}

type childJob struct {
	JobSpec
	Cursor  time.Time `json:"cursor"`
	Started time.Time `json:"started,omitzero"`
	Due     time.Time `json:"due,omitzero"`
	Manual  bool      `json:"manual,omitempty"`
}

type jobsDiff struct{ added, changed, removed int }

type JobOutcome struct {
	End     string
	Exit    int
	Tail    string
	Clipped bool
}

type JobRunnerConfig struct {
	Dir    string
	Audit  *AuditLog
	Action string
	Run    func(ctx context.Context, call string, job JobSpec) JobOutcome
	Tick   time.Duration
	Late   time.Duration
	Trial  bool
	Now    func() time.Time
	Tell   func(warn bool, line string, kv ...any)
}

type JobRunner struct {
	cfg   JobRunnerConfig
	child *ChildFile
	ctx   context.Context
	work  sync.WaitGroup

	mu       sync.Mutex
	st       *childJobs
	live     map[string]*liveJob
	answered uint64
	unsaved  error
	draining bool
}

type jobStart struct {
	job  *childJob
	back time.Time
	run  func()
}

type liveJob struct {
	master       string
	started, due time.Time
	manual       bool
	cancel       context.CancelFunc
}

func newJobRunner(ctx context.Context, cfg JobRunnerConfig) *JobRunner {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Tell == nil {
		cfg.Tell = func(bool, string, ...any) {}
	}
	if cfg.Tick <= 0 {
		cfg.Tick = time.Second
	}
	return &JobRunner{cfg: cfg, child: OpenChild(ChildPath(cfg.Dir)), ctx: ctx, live: map[string]*liveJob{}}
}

func StartJobs(ctx context.Context, cfg JobRunnerConfig) *JobRunner {
	r := newJobRunner(ctx, cfg)
	r.work.Go(func() {
		tick := time.NewTicker(r.cfg.Tick)
		defer tick.Stop()
		for r.tick() {
			select {
			case <-ctx.Done():
			case <-tick.C:
			}
		}
	})
	return r
}

func (r *JobRunner) Wait() { r.work.Wait() }

func (r *JobRunner) Drain() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.draining = true
}

func (r *JobRunner) Running() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.live)
}

func (r *JobRunner) tick() (more bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.ctx.Err() != nil {
		return false
	}
	if r.ready() == nil {
		r.scan(r.wall(), nil)
	} else if Paused(r.cfg.Dir) {
		r.stop()
	}
	return r.ctx.Err() == nil
}

func (r *JobRunner) wall() time.Time { return r.cfg.Now().Round(0).UTC() }

func (r *JobRunner) scan(now time.Time, runNow []string) {
	if r.cfg.Trial || r.ctx.Err() != nil || len(r.st.Jobs)+len(r.live) == 0 {
		return
	}
	held, changed := r.hold()
	var starts []jobStart
	for i := range r.st.Jobs {
		if r.draining {
			break
		}
		j := &r.st.Jobs[i]
		if !held && r.live[j.ID] == nil && slices.Contains(runNow, j.ID) {
			starts, changed = append(starts, r.begin(j, now, time.Time{})), true
		}
		start, moved := r.due(j, now, held)
		if start.run != nil {
			starts = append(starts, start)
		}
		changed = changed || moved
	}
	if changed || r.unsaved != nil {
		r.keep(r.st)
	}
	for _, start := range starts {
		if r.unsaved != nil {
			r.undo(start)
			continue
		}
		r.work.Go(start.run)
	}
}

func (r *JobRunner) undo(s jobStart) {
	r.live[s.job.ID].cancel()
	delete(r.live, s.job.ID)
	s.job.Started, s.job.Due, s.job.Manual = time.Time{}, time.Time{}, false
	if !s.back.IsZero() {
		s.job.Cursor = s.back
	}
}

func (r *JobRunner) hold() (held, changed bool) {
	was := r.st.Held
	if held = Paused(r.cfg.Dir); !held {
		if link, err := ReadChildStatus(r.cfg.Dir); err == nil {
			r.st.Held = heldBy(link, was)
		}
		held = r.st.Held != ""
	}
	if held {
		r.stop()
	}
	return held, r.st.Held != was
}

func heldBy(link ChildStatus, was string) string {
	switch link.State {
	case LinkConnected:
		return ""
	case LinkPaused, LinkWaiting, LinkRevoked, LinkRemoved:
		return string(link.State)
	case LinkRejected:
		if link.Detail == notOfTheFleet {
			return string(link.State)
		}
	}
	return was
}

func (r *JobRunner) stop() {
	for _, l := range r.live {
		l.cancel()
	}
}

func (r *JobRunner) due(j *childJob, now time.Time, held bool) (start jobStart, moved bool) {
	if !j.Enabled {
		return start, false
	}
	if !jobTime(j.Cursor) || j.Cursor.After(now.Add(r.cfg.Late)) {
		j.Cursor = now
		return start, true
	}
	first, before, last, n := j.dueBy(now)
	if n == 0 {
		return start, false
	}
	back := j.Cursor
	j.Cursor = last
	switch {
	case held:
		r.miss(j.ID, first, last, n, JobMissedHeld)
	case r.live[j.ID] != nil:
		r.miss(j.ID, first, last, n, JobMissedBusy)
	case now.Sub(last) > r.cfg.Late:
		r.miss(j.ID, first, last, n, JobMissedDown)
	default:
		if n > 1 {
			r.miss(j.ID, first, before, n-1, JobMissedDown)
			back = before
		}
		start = r.begin(j, now, last)
		start.back = back
	}
	return start, true
}

func (r *JobRunner) miss(job string, first, last time.Time, n int, why string) {
	r.cfg.Tell(true, "fleet child: scheduled runs were missed", "job", job, "count", n, "why", why)
	for i := len(r.st.Runs) - 1; i >= 0; i-- {
		run := &r.st.Runs[i]
		if run.Job != job {
			continue
		}
		if run.Missed > 0 && run.Why == why && run.Seq > r.answered && run.Missed+n <= maxJobMissed {
			run.Missed, run.Last = run.Missed+n, last
			return
		}
		break
	}
	r.st.queue(JobRun{Job: job, Due: first, Last: last, Missed: n, Why: why})
}

func (r *JobRunner) begin(j *childJob, now, due time.Time) jobStart {
	ctx, cancel := context.WithCancel(withJob(r.ctx, r.cfg.Action, j.Command))
	l := &liveJob{master: r.st.Master, started: now, due: due, manual: due.IsZero(), cancel: cancel}
	r.live[j.ID] = l
	j.Started, j.Due, j.Manual = l.started, l.due, l.manual
	job := j.JobSpec
	return jobStart{job: j, run: func() { r.run(ctx, job, l) }}
}

func (r *JobRunner) run(ctx context.Context, job JobSpec, l *liveJob) {
	defer l.cancel()
	ctx, cancel := context.WithTimeout(ctx, time.Duration(job.TimeoutS+1)*time.Second)
	defer cancel()
	from := r.cfg.Now()
	out := r.outcome(ctx, "job-"+job.ID+"-"+strconv.FormatInt(l.started.UnixNano(), 36), job)
	took := min(max(r.cfg.Now().Sub(from).Milliseconds(), 0), maxJobTookMS)

	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.live, job.ID)
	r.cfg.Tell(false, "fleet child: a scheduled job ended", "job", job.ID, "end", out.End, "exit", out.Exit, "took", time.Duration(took)*time.Millisecond)
	if r.st.Master != l.master {
		return
	}
	for i := range r.st.Jobs {
		if j := &r.st.Jobs[i]; j.ID == job.ID {
			j.Started, j.Due, j.Manual = time.Time{}, time.Time{}, false
		}
	}
	r.st.queue(JobRun{Job: job.ID, Due: l.due, Started: l.started, TookMS: took,
		End: out.End, Exit: out.Exit, Tail: out.Tail, Clipped: out.Clipped, Manual: l.manual})
	r.keep(r.st)
}

func (r *JobRunner) outcome(ctx context.Context, call string, job JobSpec) (out JobOutcome) {
	defer func() {
		if p := recover(); p != nil {
			out = JobOutcome{End: JobNotStarted, Tail: fmt.Sprintf("fleet: the job panicked: %v", p)}
		}
	}()
	return r.cfg.Run(ctx, call, job)
}

func (r *JobRunner) ready() error {
	cur, err := r.child.Current()
	if err != nil {
		return err
	}
	if r.st == nil || r.st.Master != cur.MasterFingerprint {
		r.stop()
		r.load(cur.MasterFingerprint)
		r.answered = r.st.Seq
	}
	return nil
}

func (r *JobRunner) load(master string) {
	r.st = &childJobs{Version: childJobsVersion, Master: master, Epoch: newCallID()}
	old, err := readChildJobs(ChildJobsPath(r.cfg.Dir))
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	if err == nil && old.Master != master {
		err = errors.New("it is of another master")
	}
	if err != nil {
		r.cfg.Tell(true, "fleet child: the record of scheduled jobs does not read; a new one is started", "err", err)
		return
	}
	r.st = &old
	if old.mend() {
		r.keep(r.st)
	}
}

func readChildJobs(path string) (childJobs, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return childJobs{}, err
	}
	if fi.Size() > maxChildJobsBytes {
		return childJobs{}, fmt.Errorf("larger than %d bytes", maxChildJobsBytes)
	}
	b, err := peekSteady(path)
	if err != nil {
		return childJobs{}, err
	}
	var s childJobs
	if err := json.Unmarshal(b, &s); err != nil {
		return childJobs{}, err
	}
	if s.Version != childJobsVersion {
		return childJobs{}, fmt.Errorf("version %d, and this Tenant reads version %d", s.Version, childJobsVersion)
	}
	if !validEpoch(s.Epoch) {
		return childJobs{}, errors.New("an epoch that is not one")
	}
	last := uint64(0)
	for _, run := range s.Runs {
		if run.Seq <= last || run.Seq > s.Seq {
			return childJobs{}, errors.New("results out of order")
		}
		last = run.Seq
	}
	return s, nil
}

func (s *childJobs) mend() (stopped bool) {
	held := s.Jobs
	s.Jobs = nil
	for _, j := range held {
		twice := slices.ContainsFunc(s.Jobs, func(k childJob) bool { return k.ID == j.ID })
		if j.Validate() != nil || twice || len(s.Jobs) == MaxMachineJobs {
			continue
		}
		if !j.Started.IsZero() {
			s.queue(JobRun{Job: j.ID, Due: j.Due, Started: j.Started, End: JobStopped, Manual: j.Manual})
			j.Started, j.Due, j.Manual = time.Time{}, time.Time{}, false
			stopped = true
		}
		s.Jobs = append(s.Jobs, j)
	}
	s.trim()
	return stopped
}

func (s *childJobs) queue(run JobRun) {
	s.Seq++
	run.Seq = s.Seq
	tail, clipped := cut(run.Tail, maxJobTail)
	run.Tail, run.Clipped = tail, run.Clipped || clipped
	s.Runs = append(s.Runs, run)
	s.trim()
}

func (s *childJobs) trim() {
	if over := len(s.Runs) - maxJobResults; over > 0 {
		s.Runs = slices.Delete(s.Runs, 0, over)
		s.Lost += uint64(over)
	}
}

func (s childJobs) clone() *childJobs {
	s.Jobs, s.Runs = slices.Clone(s.Jobs), slices.Clone(s.Runs)
	return &s
}

func (s *childJobs) ack(epoch string, upTo uint64) (changed bool) {
	if epoch != s.Epoch {
		return false
	}
	if upTo > s.Seq {
		s.Epoch = newCallID()
		for i := range s.Runs {
			s.Runs[i].Seq = uint64(i) + 1
		}
		s.Seq = uint64(len(s.Runs))
		return true
	}
	n := len(s.Runs)
	s.Runs = slices.DeleteFunc(s.Runs, func(run JobRun) bool { return run.Seq <= upTo })
	return len(s.Runs) != n
}

func (s *childJobs) set(want []JobSpec, now time.Time) jobsDiff {
	var d jobsDiff
	held := make(map[string]childJob, len(s.Jobs))
	for _, j := range s.Jobs {
		held[j.ID] = j
	}
	jobs := make([]childJob, 0, len(want))
	for _, w := range want {
		j, had := held[w.ID]
		delete(held, w.ID)
		if !had {
			d.added++
		} else if j.JobSpec != w {
			d.changed++
		}
		if !had || w.Enabled && !j.Enabled || w.Spec != j.Spec || w.TZ != j.TZ {
			j.Cursor = now.UTC()
		}
		j.JobSpec = w
		jobs = append(jobs, j)
	}
	d.removed = len(held)
	if d != (jobsDiff{}) {
		s.Jobs = jobs
	}
	return d
}

func (j childJob) clock() (*cron.Schedule, *time.Location) {
	sched, err := cron.Parse(j.Spec)
	if err != nil {
		return nil, time.UTC
	}
	loc, err := j.zone()
	if err != nil {
		return nil, time.UTC
	}
	return sched, loc
}

func (j childJob) next() time.Time {
	if !j.Enabled {
		return time.Time{}
	}
	sched, loc := j.clock()
	return sched.Next(j.Cursor.In(loc))
}

func (j childJob) dueBy(now time.Time) (first, before, last time.Time, n int) {
	sched, loc := j.clock()
	at := j.Cursor.In(loc)
	for n < maxDueSteps {
		at = sched.Next(at)
		if at.IsZero() || at.After(now) {
			break
		}
		before, last = last, at.UTC()
		if n++; n == 1 {
			first = last
		}
	}
	return first, before, last, n
}

func (s *childJobs) answer() JobsResult {
	res := JobsResult{Epoch: s.Epoch, Lost: s.Lost, More: len(s.Runs) > jobResultsPerAsk}
	res.Runs = s.Runs[:min(len(s.Runs), jobResultsPerAsk)]
	for _, j := range s.Jobs {
		res.Jobs = append(res.Jobs, JobState{ID: j.ID, Next: j.next(), Running: !j.Started.IsZero()})
	}
	return res
}

func (r *JobRunner) save(s *childJobs) error {
	b, err := encode(s)
	if err != nil {
		return err
	}
	if err := writePrivate(ChildJobsPath(r.cfg.Dir), append(b, '\n')); err != nil {
		return err
	}
	r.unsaved = nil
	return nil
}

func (r *JobRunner) keep(s *childJobs) {
	err := r.save(s)
	if err != nil && r.unsaved == nil {
		r.cfg.Tell(true, "fleet child: the record of scheduled jobs could not be saved; no job is started until it can", "err", err)
	}
	r.unsaved = err
}

func (r *JobRunner) take(next *childJobs, d jobsDiff, jobs []JobSpec, now time.Time) error {
	said, err := encode(jobs)
	if err != nil {
		return mcp.NewError(codeUnavailable, "fleet: this machine could not write its audit record, so it did not take the jobs: "+err.Error())
	}
	args, _ := cut(string(said), maxAuditArgs)
	call := "jobs-" + strconv.FormatInt(now.UnixNano(), 36)
	if _, err := r.cfg.Audit.append(AuditRecord{Event: AuditCall, Call: call, Tool: methodJobs,
		Args: args, ArgsSHA256: sha256Hex(said)}); err != nil {
		return mcp.NewError(codeUnavailable, "fleet: this machine could not write its audit record, so it did not take the jobs: "+err.Error())
	}
	done := AuditRecord{Event: AuditDone, Call: call, Tool: methodJobs, Outcome: AuditOK,
		Note: fmt.Sprintf("%d added, %d changed, %d removed", d.added, d.changed, d.removed)}
	saveErr := r.save(next)
	if saveErr != nil {
		done.Outcome, done.Note = AuditError, cutNote(saveErr.Error())
	}
	if _, err := r.cfg.Audit.append(done); err != nil {
		r.cfg.Tell(true, "fleet child: how a change of the scheduled jobs ended could not be written to the audit log", "err", err)
	}
	if saveErr != nil {
		return mcp.NewError(codeUnavailable, "fleet: this machine could not save its jobs: "+saveErr.Error())
	}
	r.cfg.Tell(false, "fleet child: the master changed this machine's scheduled jobs",
		"jobs", len(jobs), "added", d.added, "changed", d.changed, "removed", d.removed)
	return nil
}

func (r *JobRunner) serve(params json.RawMessage) (json.RawMessage, error) {
	if len(params) > maxJobsBytes {
		return nil, mcp.NewError(mcp.ErrInvalidParams, "fleet: fleet/jobs carries more than a machine takes")
	}
	var req JobsRequest
	err := json.Unmarshal(params, &req)
	if err == nil {
		err = req.check()
	}
	if err != nil {
		return nil, mcp.NewError(mcp.ErrInvalidParams, fmt.Sprintf(
			"fleet: fleet/jobs needs a list of at most %d jobs, each with an id, a schedule and a command: %v", MaxMachineJobs, err))
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if (r.cfg.Trial || r.draining) && len(req.Run) > 0 {
		return nil, mcp.NewError(codeUnavailable, "fleet: this machine is taking an update and starts no job until that is over; ask again in a minute")
	}
	if err := r.ready(); err != nil {
		return nil, mcp.NewError(codeUnavailable, "fleet: this machine could not read its settings: "+err.Error())
	}
	now := r.wall()
	next := r.st.clone()
	acked := next.ack(req.Epoch, req.Ack)
	d := next.set(req.Jobs, now)
	for i := range next.Jobs {
		j := &next.Jobs[i]
		if l := r.live[j.ID]; l != nil && l.master == next.Master {
			j.Started, j.Due, j.Manual = l.started, l.due, l.manual
		}
	}
	if d != (jobsDiff{}) {
		if err := r.take(next, d, req.Jobs, now); err != nil {
			return nil, err
		}
	} else if acked {
		r.keep(next)
	}
	if next.Epoch != r.st.Epoch {
		r.answered = next.Seq
	}
	r.st = next
	r.scan(now, req.Run)
	if r.unsaved != nil {
		r.keep(r.st)
	}
	if r.unsaved != nil {
		return nil, mcp.NewError(codeUnavailable, "fleet: this machine could not save its jobs: "+r.unsaved.Error())
	}
	res := r.st.answer()
	if n := len(res.Runs); n > 0 {
		r.answered = max(r.answered, res.Runs[n-1].Seq)
	}
	return encode(res)
}
