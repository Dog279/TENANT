package fleet

import (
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

type JobRunnerConfig struct {
	Dir   string
	Audit *AuditLog
	Now   func() time.Time
	Tell  func(warn bool, line string, kv ...any)
}

type JobRunner struct {
	cfg   JobRunnerConfig
	child *ChildFile

	mu sync.Mutex
	st *childJobs
}

func newJobRunner(cfg JobRunnerConfig) *JobRunner {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Tell == nil {
		cfg.Tell = func(bool, string, ...any) {}
	}
	return &JobRunner{cfg: cfg, child: OpenChild(ChildPath(cfg.Dir))}
}

func (r *JobRunner) ready() error {
	cur, err := r.child.Current()
	if err != nil {
		return err
	}
	if r.st == nil || r.st.Master != cur.MasterFingerprint {
		r.load(cur.MasterFingerprint)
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

func (j childJob) next() time.Time {
	if !j.Enabled {
		return time.Time{}
	}
	sched, err := cron.Parse(j.Spec)
	if err != nil {
		return time.Time{}
	}
	loc, err := j.zone()
	if err != nil {
		return time.Time{}
	}
	return sched.Next(j.Cursor.In(loc))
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
	return writePrivate(ChildJobsPath(r.cfg.Dir), append(b, '\n'))
}

func (r *JobRunner) keep(s *childJobs) {
	if err := r.save(s); err != nil {
		r.cfg.Tell(true, "fleet child: the record of scheduled jobs could not be saved", "err", err)
	}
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
	if err := r.ready(); err != nil {
		return nil, mcp.NewError(codeUnavailable, "fleet: this machine could not read its settings: "+err.Error())
	}
	now := r.cfg.Now()
	next := r.st.clone()
	acked := next.ack(req.Epoch, req.Ack)
	if d := next.set(req.Jobs, now); d != (jobsDiff{}) {
		if err := r.take(next, d, req.Jobs, now); err != nil {
			return nil, err
		}
	} else if acked {
		r.keep(next)
	}
	r.st = next
	return encode(r.st.answer())
}
