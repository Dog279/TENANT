package cron

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	defaultTick    = 30 * time.Second
	defaultPerRun  = 5 * time.Minute
	defaultMaxJobs = 50
	defaultHistory = 64
)

const (
	KindPrompt = "prompt"
	KindShell  = "shell"
)

type JobDef struct {
	ID      string   `json:"id"`
	Name    string   `json:"name,omitempty"`
	Spec    string   `json:"spec"`
	Prompt  string   `json:"prompt"`
	Enabled bool     `json:"enabled"`
	Kind    string   `json:"kind,omitempty"`
	Exec    bool     `json:"exec,omitempty"`
	TZ      string   `json:"tz,omitempty"`
	Fleet   []string `json:"fleet,omitempty"`
}

func (d JobDef) KindOf() string {
	if d.Kind == "" {
		return KindPrompt
	}
	return d.Kind
}

func (d JobDef) Label() string { return cmp.Or(d.Name, d.ID) }

type Job struct {
	JobDef
	NextRun     time.Time
	LastRun     time.Time
	LastStatus  string
	LastError   string
	LastSummary string
	Runs        int

	schedule *Schedule
	loc      *time.Location
}

type AddSpec struct {
	Name    string
	Spec    string
	Prompt  string
	Enabled bool
	Kind    string
	Exec    bool
	TZ      string
}

type Runner func(ctx context.Context, job Job) (summary, trace string, err error)

type RunRecord struct {
	JobID     string    `json:"job_id"`
	Name      string    `json:"name,omitempty"`
	TraceID   string    `json:"trace_id,omitempty"`
	StartedAt time.Time `json:"started_at"`
	Duration  int64     `json:"duration_ms"`
	Summary   string    `json:"summary,omitempty"`
	Err       string    `json:"err,omitempty"`
	OK        bool      `json:"ok"`
	Webhook   bool      `json:"webhook,omitempty"`
}

type PrimeOptions struct {
	Location       *time.Location
	Catchup        bool
	History        []RunRecord
	HistoryPersist func(RunRecord) error
	PerRun         time.Duration
}

type Engine struct {
	mu      sync.Mutex
	jobs    []*Job
	history []RunRecord

	runner         Runner
	persist        func([]JobDef) error
	historyPersist func(RunRecord) error
	now            func() time.Time
	notify         func(string, RunRecord)

	defaultLoc *time.Location
	catchup    bool
	paused     func() bool

	tick    time.Duration
	perRun  time.Duration
	maxJobs int
	histCap int

	runMu sync.Mutex

	running    bool
	loopCancel context.CancelFunc
	wg         sync.WaitGroup
}

func NewEngine(defs []JobDef, runner Runner, persist func([]JobDef) error) *Engine {
	e := &Engine{
		runner: runner, persist: persist, now: time.Now, defaultLoc: time.Local,
		tick: defaultTick, perRun: defaultPerRun, maxJobs: defaultMaxJobs, histCap: defaultHistory,
	}
	seen := map[string]bool{}
	for _, d := range defs {
		if seen[d.ID] || d.ID == "" {
			d.ID = newID()
		}
		seen[d.ID] = true
		j := &Job{JobDef: d}
		if sched, err := Parse(d.Spec); err != nil {
			j.LastStatus = "error"
			j.LastError = "invalid schedule: " + err.Error()
			j.Enabled = false
		} else {
			j.schedule = sched
			if tz := strings.TrimSpace(d.TZ); tz != "" {
				if loc, lerr := time.LoadLocation(tz); lerr != nil {
					j.LastStatus = "error"
					j.LastError = "invalid timezone: " + lerr.Error()
					j.Enabled = false
				} else {
					j.loc = loc
				}
			}
		}
		if j.LastError != "" {
			JobUnschedulable.Log(context.Background(), "job", d.Label(), "id", d.ID, "err", j.LastError)
		}
		e.jobs = append(e.jobs, j)
	}
	e.scheduleAllLocked(e.now())
	return e
}

func (e *Engine) Prime(o PrimeOptions) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if o.Location != nil {
		e.defaultLoc = o.Location
	}
	e.catchup = o.Catchup && !(e.paused != nil && e.paused())
	e.historyPersist = o.HistoryPersist
	if o.PerRun > 0 {
		e.perRun = o.PerRun
	}
	if len(o.History) > 0 {
		h := o.History
		if len(h) > e.histCap {
			h = h[len(h)-e.histCap:]
		}
		e.history = append([]RunRecord(nil), h...)
		runs := map[string]int{}
		latest := map[string]RunRecord{}
		for _, r := range e.history {
			latest[r.JobID] = r
			runs[r.JobID]++
		}
		for _, j := range e.jobs {
			if r, ok := latest[j.ID]; ok {
				j.LastRun = r.StartedAt
				j.LastSummary = r.Summary
				j.Runs = runs[j.ID]
				if r.OK {
					j.LastStatus = "ok"
				} else {
					j.LastStatus = "error"
					j.LastError = r.Err
				}
			}
		}
	}
	e.scheduleAllLocked(e.now())
}

func (e *Engine) SetNotify(fn func(line string, rec RunRecord)) {
	e.mu.Lock()
	e.notify = fn
	e.mu.Unlock()
}

func (e *Engine) SetPaused(fn func() bool) {
	e.mu.Lock()
	e.paused = fn
	e.mu.Unlock()
}

func (e *Engine) isPaused() bool {
	e.mu.Lock()
	fn := e.paused
	e.mu.Unlock()
	return fn != nil && fn()
}

func (e *Engine) effLoc(j *Job) *time.Location {
	if j.loc != nil {
		return j.loc
	}
	if e.defaultLoc != nil {
		return e.defaultLoc
	}
	return time.Local
}

func (e *Engine) nextFor(j *Job, after time.Time) time.Time {
	if j.schedule == nil {
		return time.Time{}
	}
	return j.schedule.Next(after.In(e.effLoc(j)))
}

func (e *Engine) scheduleJobLocked(j *Job, now time.Time) {
	if !j.Enabled || j.schedule == nil {
		j.NextRun = time.Time{}
		return
	}
	if !j.LastRun.IsZero() {
		if due := e.nextFor(j, j.LastRun); !due.IsZero() && !due.After(now) {
			switch {
			case e.catchup && j.KindOf() == KindPrompt && !j.Exec:
				JobCatchup.Log(context.Background(), "job", j.Label(), "id", j.ID, "due", due)
				j.NextRun = now
				return
			case e.catchup:
				JobMissed.Log(context.Background(), "job", j.Label(), "id", j.ID, "due", due, "reason", "shell and exec jobs never catch up")
			default:
				JobMissed.Log(context.Background(), "job", j.Label(), "id", j.ID, "due", due, "reason", "catch-up is off")
			}
		}
	}
	j.NextRun = e.nextFor(j, now)
}

func (e *Engine) scheduleAllLocked(now time.Time) {
	for _, j := range e.jobs {
		e.scheduleJobLocked(j, now)
	}
}

func (e *Engine) Has(id string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.indexLocked(id) >= 0
}

func (e *Engine) History() []RunRecord {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]RunRecord, len(e.history))
	copy(out, e.history)
	return out
}

func (e *Engine) List() []Job {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]Job, 0, len(e.jobs))
	for _, j := range e.jobs {
		out = append(out, *j)
	}
	sort.Slice(out, func(i, k int) bool {
		if out[i].Name != out[k].Name {
			return out[i].Name < out[k].Name
		}
		return out[i].ID < out[k].ID
	})
	return out
}

func (e *Engine) Add(spec AddSpec) (Job, error) {
	name := strings.TrimSpace(spec.Name)
	prompt := strings.TrimSpace(spec.Prompt)
	if prompt == "" {
		return Job{}, fmt.Errorf("cron: job prompt/command is required")
	}
	kind := spec.Kind
	if kind == "" {
		kind = KindPrompt
	}
	if kind != KindPrompt && kind != KindShell {
		return Job{}, fmt.Errorf("cron: unknown kind %q (want prompt or shell)", kind)
	}
	sched, err := Parse(spec.Spec)
	if err != nil {
		return Job{}, err
	}
	var loc *time.Location
	tz := strings.TrimSpace(spec.TZ)
	if tz != "" {
		loc, err = time.LoadLocation(tz)
		if err != nil {
			return Job{}, fmt.Errorf("cron: bad timezone %q: %w", tz, err)
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.jobs) >= e.maxJobs {
		return Job{}, fmt.Errorf("cron: job limit reached (%d) — remove one before adding another", e.maxJobs)
	}
	j := &Job{
		JobDef: JobDef{
			ID: newID(), Name: name, Spec: sched.String(), Prompt: prompt,
			Enabled: spec.Enabled, Kind: kind, Exec: spec.Exec, TZ: tz,
		},
		schedule: sched, loc: loc,
	}
	e.scheduleJobLocked(j, e.now())
	e.jobs = append(e.jobs, j)
	if err := e.persistLocked(); err != nil {
		e.jobs = e.jobs[:len(e.jobs)-1]
		return Job{}, err
	}
	JobAdded.Log(context.Background(), "job", j.Label(), "id", j.ID, "spec", j.Spec, "kind", kind, "exec", j.Exec, "tz", tz, "enabled", j.Enabled)
	return *j, nil
}

func (e *Engine) Remove(id string) (bool, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	idx := e.indexLocked(id)
	if idx < 0 {
		return false, nil
	}
	removed := e.jobs[idx]
	e.jobs = append(e.jobs[:idx], e.jobs[idx+1:]...)
	if err := e.persistLocked(); err != nil {
		e.jobs = append(e.jobs, nil)
		copy(e.jobs[idx+1:], e.jobs[idx:])
		e.jobs[idx] = removed
		return false, err
	}
	JobRemoved.Log(context.Background(), "job", removed.Label(), "id", id)
	return true, nil
}

func (e *Engine) SetEnabled(id string, on bool) (Job, bool, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	idx := e.indexLocked(id)
	if idx < 0 {
		return Job{}, false, nil
	}
	j := e.jobs[idx]
	if j.Enabled == on {
		return *j, false, nil
	}
	prevEnabled, prevNext := j.Enabled, j.NextRun
	j.Enabled = on
	e.scheduleJobLocked(j, e.now())
	if err := e.persistLocked(); err != nil {
		j.Enabled, j.NextRun = prevEnabled, prevNext
		return Job{}, false, err
	}
	state := "disabled"
	if on {
		state = "enabled"
	}
	JobSwitched.Log(context.Background(), "job", j.Label(), "id", j.ID, "state", state)
	return *j, true, nil
}

const maxJobFleet = 64

func (e *Engine) SetFleet(id string, machines []string) (Job, error) {
	machines = slices.Compact(slices.Sorted(slices.Values(machines)))
	if len(machines) > maxJobFleet || slices.Contains(machines, "") {
		return Job{}, fmt.Errorf("cron: a job reaches at most %d fleet machines, each named by its id", maxJobFleet)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	idx := e.indexLocked(id)
	if idx < 0 {
		return Job{}, fmt.Errorf("cron: no job with id %q", id)
	}
	j := e.jobs[idx]
	prev := j.Fleet
	j.Fleet = machines
	if err := e.persistLocked(); err != nil {
		j.Fleet = prev
		return Job{}, err
	}
	return *j, nil
}

func (e *Engine) RunNow(ctx context.Context, id string) (RunRecord, error) {
	e.mu.Lock()
	idx := e.indexLocked(id)
	if idx < 0 {
		e.mu.Unlock()
		return RunRecord{}, fmt.Errorf("cron: no job with id %q", id)
	}
	job := *e.jobs[idx]
	e.mu.Unlock()
	return e.execute(ctx, job), nil
}

type webhookKey struct{}

func WithPayload(ctx context.Context, payload string) context.Context {
	return context.WithValue(ctx, webhookKey{}, payload)
}

func PayloadOf(ctx context.Context) string {
	p, _ := ctx.Value(webhookKey{}).(string)
	return p
}

func fromWebhook(ctx context.Context) bool {
	_, ok := ctx.Value(webhookKey{}).(string)
	return ok
}

func (e *Engine) runOne(ctx context.Context, job Job) (summary, trace string, err error) {
	if e.runner == nil {
		return "", "", fmt.Errorf("cron: no runner configured")
	}
	if fromWebhook(ctx) {
		fresh, on := e.stillOn(job.ID)
		if !on {
			return "", "", errors.New("not run: the job was turned off or removed while the webhook's run waited")
		}
		job = fresh
	}
	runCtx := ctx
	if e.perRun > 0 {
		var cancel context.CancelFunc
		runCtx, cancel = context.WithTimeout(ctx, e.perRun)
		defer cancel()
	}
	return e.runner(runCtx, job)
}

func (e *Engine) stillOn(id string) (Job, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if i := e.indexLocked(id); i >= 0 && e.jobs[i].Enabled {
		return *e.jobs[i], true
	}
	return Job{}, false
}

func (e *Engine) RunOnce(ctx context.Context, def JobDef) RunRecord {
	if def.ID == "" {
		def.ID = newID()
	}
	return e.execute(ctx, Job{JobDef: def})
}

func (e *Engine) runDue(ctx context.Context, now time.Time) []RunRecord {
	if e.isPaused() {
		return nil
	}
	e.mu.Lock()
	var due []Job
	for _, j := range e.jobs {
		if !j.Enabled || j.schedule == nil || j.NextRun.IsZero() {
			continue
		}
		if !now.Before(j.NextRun) {
			due = append(due, *j)
			j.NextRun = e.nextFor(j, now)
		}
	}
	e.mu.Unlock()

	var out []RunRecord
	for _, job := range due {
		if ctx.Err() != nil {
			break
		}
		out = append(out, e.execute(ctx, job))
	}
	return out
}

func (e *Engine) execute(ctx context.Context, job Job) RunRecord {
	e.runMu.Lock()
	defer e.runMu.Unlock()

	start := e.now()
	rec := RunRecord{JobID: job.ID, Name: job.Name, StartedAt: start, Webhook: fromWebhook(ctx)}

	summary, trace, err := e.runOne(ctx, job)
	rec.TraceID = trace

	rec.Duration = e.now().Sub(start).Milliseconds()
	rec.Summary = summary
	rec.OK = err == nil
	if err != nil {
		rec.Err = err.Error()
		if ctx.Err() != nil {
			rec.Err = "interrupted: Tenant stopped"
		}
	}

	e.mu.Lock()
	if idx := e.indexLocked(job.ID); idx >= 0 {
		j := e.jobs[idx]
		j.LastRun = start
		j.Runs++
		j.LastSummary = summary
		if err != nil {
			j.LastStatus = "error"
			j.LastError = rec.Err
		} else {
			j.LastStatus = "ok"
			j.LastError = ""
		}
	}
	e.history = append(e.history, rec)
	if len(e.history) > e.histCap {
		e.history = append([]RunRecord(nil), e.history[len(e.history)-e.histCap:]...)
	}
	notify := e.notify
	persist := e.historyPersist
	e.mu.Unlock()

	if persist != nil {
		if perr := persist(rec); perr != nil {
			HistoryNotSaved.Log(ctx, "job", job.Label(), "id", job.ID, "err", perr)
		}
	}
	if notify != nil {
		notify(formatRunLine(rec), rec)
	}
	return rec
}

func (e *Engine) Start(ctx context.Context) error {
	e.mu.Lock()
	if e.running {
		e.mu.Unlock()
		return fmt.Errorf("cron: engine already running")
	}
	loopCtx, cancel := context.WithCancel(ctx)
	e.running = true
	e.loopCancel = cancel
	tick := e.tick
	enabled := 0
	for _, j := range e.jobs {
		if j.Enabled {
			enabled++
		}
	}
	SchedulerStarted.Log(ctx, "jobs", len(e.jobs), "enabled", enabled, "tz", e.defaultLoc.String(), "catchup", e.catchup)
	e.mu.Unlock()

	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		t := time.NewTicker(tick)
		defer t.Stop()
		for {
			select {
			case <-loopCtx.Done():
				return
			case <-t.C:
				e.runDue(loopCtx, e.now())
			}
		}
	}()
	return nil
}

func (e *Engine) Stop() {
	e.mu.Lock()
	if !e.running {
		e.mu.Unlock()
		return
	}
	e.running = false
	cancel := e.loopCancel
	e.loopCancel = nil
	e.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	e.wg.Wait()
}

func (e *Engine) persistLocked() error {
	if e.persist == nil {
		return nil
	}
	defs := make([]JobDef, len(e.jobs))
	for i, j := range e.jobs {
		defs[i] = j.JobDef
	}
	return e.persist(defs)
}

func (e *Engine) indexLocked(id string) int {
	for i, j := range e.jobs {
		if j.ID == id {
			return i
		}
	}
	return -1
}

func formatRunLine(r RunRecord) string {
	label := r.Name
	if label == "" {
		label = r.JobID
	}
	if r.OK {
		return fmt.Sprintf("cron: ran %q (%dms)", label, r.Duration)
	}
	return fmt.Sprintf("cron: job %q failed: %s", label, r.Err)
}

func newID() string {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("job-%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}
