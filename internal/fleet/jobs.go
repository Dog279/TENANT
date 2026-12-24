package fleet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"tenant/internal/cron"
)

const (
	methodJobs = "fleet/jobs"

	MaxMachineJobs   = 16
	MaxJobCommand    = maxDetailLen
	maxJobSpec       = 512
	maxJobZone       = 64
	maxJobSeconds    = 24 * 60 * 60
	maxJobTail       = 2 << 10
	maxJobResults    = 1024
	jobResultsPerAsk = 32
	maxJobsBytes     = 1 << 20
	maxJobMissed     = 1 << 20
	maxJobTookMS     = 31 * 24 * 60 * 60 * 1000
)

type JobSpec struct {
	ID       string `json:"id"`
	Spec     string `json:"spec"`
	TZ       string `json:"tz,omitempty"`
	Command  string `json:"command"`
	Enabled  bool   `json:"enabled"`
	TimeoutS int64  `json:"timeout_s"`
}

type JobsRequest struct {
	Epoch string    `json:"epoch,omitempty"`
	Ack   uint64    `json:"ack"`
	Jobs  []JobSpec `json:"jobs"`
	Run   []string  `json:"run,omitempty"`
}

const (
	JobEnded      = "exit"
	JobTimedOut   = "timeout"
	JobStopped    = "stopped"
	JobRefused    = "refused"
	JobNotStarted = "failed"

	JobMissedDown = "down"
	JobMissedHeld = "held"
	JobMissedBusy = "busy"
)

type JobRun struct {
	Seq     uint64    `json:"seq"`
	Job     string    `json:"job"`
	Due     time.Time `json:"due,omitzero"`
	Started time.Time `json:"started,omitzero"`
	TookMS  int64     `json:"took_ms,omitempty"`
	End     string    `json:"end,omitempty"`
	Exit    int       `json:"exit,omitempty"`
	Tail    string    `json:"tail,omitempty"`
	Clipped bool      `json:"clipped,omitempty"`
	Manual  bool      `json:"manual,omitempty"`
	Missed  int       `json:"missed,omitempty"`
	Last    time.Time `json:"last,omitzero"`
	Why     string    `json:"why,omitempty"`
}

type JobState struct {
	ID      string    `json:"id"`
	Next    time.Time `json:"next,omitzero"`
	Running bool      `json:"running,omitempty"`
}

type JobsResult struct {
	Epoch string     `json:"epoch"`
	Runs  []JobRun   `json:"runs,omitempty"`
	More  bool       `json:"more,omitempty"`
	Lost  uint64     `json:"lost,omitempty"`
	Jobs  []JobState `json:"jobs,omitempty"`
}

var ErrNoJobs = errors.New("fleet: this machine holds no scheduled jobs (its Tenant does not know how yet)")

func (j JobSpec) Validate() error {
	if !validCallID(j.ID) {
		return errors.New("fleet: a job's id is 1 to 64 letters, digits, '-' or '_'")
	}
	if len(j.Command) == 0 || len(j.Command) > MaxJobCommand || !utf8.ValidString(j.Command) || strings.Contains(j.Command, "\x00") {
		return fmt.Errorf("fleet: a job's command is 1 to %d bytes of text", MaxJobCommand)
	}
	if len(j.Spec) > maxJobSpec {
		return fmt.Errorf("fleet: a job's schedule: longer than %d bytes", maxJobSpec)
	}
	if _, err := cron.Parse(j.Spec); err != nil {
		return fmt.Errorf("fleet: a job's schedule: %w", err)
	}
	if len(j.TZ) > maxJobZone {
		return fmt.Errorf("fleet: a job's time zone: longer than %d bytes", maxJobZone)
	}
	if _, err := j.zone(); err != nil {
		return fmt.Errorf("fleet: a job's time zone: %w", err)
	}
	if j.TimeoutS < 1 || j.TimeoutS > maxJobSeconds {
		return errors.New("fleet: a job's time limit is between a second and 24 hours")
	}
	return nil
}

func (j JobSpec) zone() (*time.Location, error) {
	if j.TZ == "" {
		return time.Local, nil
	}
	return time.LoadLocation(j.TZ)
}

func validEpoch(s string) bool { return len(s) == 32 && lowerHex(s) }

func (q JobsRequest) check() error {
	if q.Epoch != "" && !validEpoch(q.Epoch) {
		return errors.New("an epoch that is not one")
	}
	if len(q.Jobs) > MaxMachineJobs {
		return fmt.Errorf("%d jobs", len(q.Jobs))
	}
	seen := make(map[string]bool, len(q.Jobs))
	for _, j := range q.Jobs {
		if err := j.Validate(); err != nil {
			return err
		}
		if seen[j.ID] {
			return fmt.Errorf("job %s is there twice", j.ID)
		}
		seen[j.ID] = true
	}
	if len(q.Run) > MaxMachineJobs {
		return fmt.Errorf("%d jobs to run now", len(q.Run))
	}
	for _, id := range q.Run {
		if !validCallID(id) {
			return errors.New("a job to run now has an id that is not one")
		}
	}
	return nil
}

func jobTime(t time.Time) bool { return t.Year() >= 2000 && t.Year() <= 2200 }

func (r JobRun) Check() error {
	if !validCallID(r.Job) {
		return errors.New("fleet: a job result names no job")
	}
	if r.Missed != 0 {
		return r.checkMissed()
	}
	if !slices.Contains([]string{JobEnded, JobTimedOut, JobStopped, JobRefused, JobNotStarted}, r.End) {
		return errors.New("fleet: a job result does not say how the run ended")
	}
	if !jobTime(r.Started) {
		return errors.New("fleet: a job result has a start that is not a time a job runs at")
	}
	if r.TookMS < 0 || r.TookMS > maxJobTookMS {
		return errors.New("fleet: a job result has a duration no job has")
	}
	if exit := int64(r.Exit); exit < -1<<31 || exit > 1<<32-1 {
		return errors.New("fleet: a job result has an exit code no command has")
	}
	return nil
}

func (r JobRun) checkMissed() error {
	if r.Missed < 1 || r.Missed > maxJobMissed {
		return errors.New("fleet: a job result has a count of missed runs that is not one")
	}
	if r.Why != JobMissedDown && r.Why != JobMissedHeld && r.Why != JobMissedBusy {
		return errors.New("fleet: a job result does not say why the runs were missed")
	}
	if !jobTime(r.Due) || !jobTime(r.Last) {
		return errors.New("fleet: a job result has a due time that is not a time a job runs at")
	}
	return nil
}

func (m *Manager) Jobs(ctx context.Context, id string, req JobsRequest) (JobsResult, error) {
	if err := req.check(); err != nil {
		return JobsResult{}, fmt.Errorf("fleet: not a list of jobs a machine takes: %w", err)
	}
	l, err := m.live(id, true)
	if err != nil {
		return JobsResult{}, err
	}
	var raw json.RawMessage
	if err := l.request(ctx, requestTime, methodJobs, req, &raw); err != nil {
		if errors.Is(err, errNotServed) {
			return JobsResult{}, fmt.Errorf("%w (%v)", ErrNoJobs, err)
		}
		return JobsResult{}, err
	}
	res, err := parseJobsResult(raw, req)
	if err != nil {
		return JobsResult{}, fmt.Errorf("fleet: machine %s answered fleet/jobs with %w", id, err)
	}
	return res, nil
}

func parseJobsResult(raw []byte, req JobsRequest) (JobsResult, error) {
	if len(raw) > maxJobsBytes {
		return JobsResult{}, errors.New("more than a master reads")
	}
	var res JobsResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return JobsResult{}, errors.New("what cannot be read: " + clip(err.Error()))
	}
	if !validEpoch(res.Epoch) {
		return JobsResult{}, errors.New("an epoch that is not one")
	}
	if len(res.Runs) > jobResultsPerAsk {
		return JobsResult{}, errors.New("more results than one answer carries")
	}
	last := uint64(0)
	for i := range res.Runs {
		run := &res.Runs[i]
		if run.Seq <= last {
			return JobsResult{}, errors.New("results out of order")
		}
		last = run.Seq
		tail, clipped := cut(run.Tail, maxJobTail)
		run.Tail, run.Clipped = tail, run.Clipped || clipped
	}
	if len(res.Runs) > 0 && res.Epoch == req.Epoch && res.Runs[0].Seq <= req.Ack {
		return JobsResult{}, errors.New("a result the master already has")
	}
	if len(res.Jobs) > MaxMachineJobs {
		return JobsResult{}, errors.New("more jobs than a machine holds")
	}
	seen := make(map[string]bool, len(res.Jobs))
	for _, j := range res.Jobs {
		if !validCallID(j.ID) || seen[j.ID] {
			return JobsResult{}, errors.New("a job whose id is not valid or is there twice")
		}
		seen[j.ID] = true
	}
	return res, nil
}
