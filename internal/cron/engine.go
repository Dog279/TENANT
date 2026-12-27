package cron

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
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
	ID          string            `json:"id"`
	Name        string            `json:"name,omitempty"`
	Spec        string            `json:"spec"`
	Prompt      string            `json:"prompt"`
	Enabled     bool              `json:"enabled"`
	Kind        string            `json:"kind,omitempty"`
	Exec        bool              `json:"exec,omitempty"`
	TZ          string            `json:"tz,omitempty"`
	Fleet       []string          `json:"fleet,omitempty"`
	UseDefault  []string          `json:"use_default,omitempty"`
	Permissions map[string]string `json:"permissions,omitempty"`
	Machine     string            `json:"machine,omitempty"`
	Improve     string            `json:"improve,omitempty"`
	Data        string            `json:"data,omitempty"`
	Outside     bool              `json:"outside,omitempty"`
}

var ErrOnMachine = errors.New("cron: this job runs on a fleet machine, not on this computer")

func (d JobDef) KindOf() string {
	if d.Kind == "" {
		return KindPrompt
	}
	return d.Kind
}

func (d JobDef) Label() string { return cmp.Or(d.Name, d.ID) }

func (d JobDef) PromptDigest() string {
	sum := sha256.Sum256([]byte(d.Prompt))
	return hex.EncodeToString(sum[:6])
}

type Job struct {
	JobDef
	NextRun     time.Time
	LastRun     time.Time
	LastStatus  string
	LastError   string
	LastSummary string
	Runs        int
	Modes       map[string]string

	schedule *Schedule
	loc      *time.Location
	unlisted bool
}

type AddSpec struct {
	Name        string
	Spec        string
	Prompt      string
	Enabled     bool
	Kind        string
	Exec        bool
	TZ          string
	Fleet       []string
	UseDefault  []string
	Permissions map[string]string
	Machine     string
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
	Machine   string    `json:"machine,omitempty"`
	Run       string    `json:"run,omitempty"`
	Exit      *int      `json:"exit,omitempty"`
	Missed    int       `json:"missed,omitempty"`
	Prompt    string    `json:"prompt_digest,omitempty"`
}

func (r RunRecord) Status() string {
	switch {
	case r.Missed > 0:
		return "missed"
	case r.OK:
		return "ok"
	}
	return "error"
}

type PrimeOptions struct {
	Location       *time.Location
	Catchup        bool
	History        []RunRecord
	HistoryPersist func(RunRecord) error
	PerRun         time.Duration
}

type Engine struct {
	mu       sync.Mutex
	jobs     []*Job
	history  []RunRecord
	defaults Defaults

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

const Interrupted = "interrupted: Tenant stopped"

const NotAMachineJob = "a job on a fleet machine is a shell job"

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
		if d.Machine != "" && d.KindOf() != KindShell {
			j.LastStatus = "error"
			j.LastError = NotAMachineJob
			j.Enabled = false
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
		e.history = append([]RunRecord(nil), o.History[max(0, len(o.History)-e.histCap):]...)
		runs := map[string]int{}
		latest := map[string]RunRecord{}
		for _, r := range o.History {
			latest[r.JobID] = r
			if r.Missed == 0 {
				runs[r.JobID]++
			}
		}
		for _, j := range e.jobs {
			if r, ok := latest[j.ID]; ok {
				j.LastRun = r.StartedAt
				j.LastSummary = r.Summary
				j.Runs = runs[j.ID]
				j.LastStatus = r.Status()
				if !r.OK {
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

func (e *Engine) fromNowLocked(j *Job, now time.Time) {
	j.NextRun = time.Time{}
	if j.Enabled && j.Machine == "" {
		j.NextRun = e.nextFor(j, now)
	}
}

func (e *Engine) scheduleJobLocked(j *Job, now time.Time) {
	e.fromNowLocked(j, now)
	if j.Enabled && j.schedule != nil && j.Machine == "" && !j.LastRun.IsZero() {
		if due := e.nextFor(j, j.LastRun); !due.IsZero() && !due.After(now) {
			switch {
			case e.catchup && j.KindOf() == KindPrompt && !j.execWith(e.defaults):
				JobCatchup.Log(context.Background(), "job", j.Label(), "id", j.ID, "due", due)
				j.NextRun = now
			case e.catchup:
				JobMissed.Log(context.Background(), "job", j.Label(), "id", j.ID, "due", due, "reason", "shell and exec jobs never catch up")
			default:
				JobMissed.Log(context.Background(), "job", j.Label(), "id", j.ID, "due", due, "reason", "catch-up is off")
			}
		}
	}
}

func (e *Engine) scheduleAllLocked(now time.Time) {
	for _, j := range e.jobs {
		e.scheduleJobLocked(j, now)
	}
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
		out = append(out, e.viewLocked(j))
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
	def := JobDef{
		ID: newID(), Name: spec.Name, Spec: spec.Spec, Prompt: spec.Prompt,
		Enabled: spec.Enabled, Kind: cmp.Or(spec.Kind, KindPrompt), Exec: spec.Exec, TZ: spec.TZ,
		Fleet: spec.Fleet, UseDefault: spec.UseDefault, Permissions: spec.Permissions,
		Machine: strings.TrimSpace(spec.Machine),
	}
	if def.Kind != KindPrompt && def.Kind != KindShell {
		return Job{}, fmt.Errorf("cron: unknown kind %q (want prompt or shell)", def.Kind)
	}
	if def.Machine != "" && def.Kind != KindShell {
		return Job{}, errors.New("cron: a job on a fleet machine runs a command there: its kind is shell")
	}
	sched, loc, err := prepare(&def)
	if err != nil {
		return Job{}, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.jobs) >= e.maxJobs {
		return Job{}, fmt.Errorf("cron: job limit reached (%d) — remove one before adding another", e.maxJobs)
	}
	j := &Job{JobDef: def, schedule: sched, loc: loc}
	e.scheduleJobLocked(j, e.now())
	e.jobs = append(e.jobs, j)
	if err := e.persistLocked(); err != nil {
		e.jobs = e.jobs[:len(e.jobs)-1]
		return Job{}, err
	}
	JobAdded.Log(context.Background(), "job", j.Label(), "id", j.ID, "spec", j.Spec, "kind", j.Kind, "exec", j.KindOf() == KindShell || j.execWith(e.defaults), "tz", j.TZ, "enabled", j.Enabled, "machine", j.Machine)
	return e.viewLocked(j), nil
}

func When(spec, tz string) (*Schedule, *time.Location, error) {
	sched, err := Parse(spec)
	if err != nil {
		return nil, nil, err
	}
	var loc *time.Location
	if tz = strings.TrimSpace(tz); tz != "" {
		if loc, err = time.LoadLocation(tz); err != nil {
			return nil, nil, fmt.Errorf("cron: bad timezone %q: %w", tz, err)
		}
	}
	return sched, loc, nil
}

func prepare(def *JobDef) (*Schedule, *time.Location, error) {
	def.Name, def.Prompt, def.TZ = strings.TrimSpace(def.Name), strings.TrimSpace(def.Prompt), strings.TrimSpace(def.TZ)
	if def.Prompt == "" {
		return nil, nil, fmt.Errorf("cron: job prompt/command is required")
	}
	sched, loc, err := When(def.Spec, def.TZ)
	if err != nil {
		return nil, nil, err
	}
	if err := normalize(def); err != nil {
		return nil, nil, err
	}
	def.Spec = sched.String()
	return sched, loc, nil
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

func (e *Engine) checkLocked(j *Job, checks []func(Job) error) error {
	for _, check := range checks {
		if err := check(e.viewLocked(j)); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) SetEnabled(id string, on bool, checks ...func(Job) error) (Job, bool, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	idx := e.indexLocked(id)
	if idx < 0 {
		return Job{}, false, nil
	}
	j := e.jobs[idx]
	if j.Enabled == on {
		return e.viewLocked(j), false, nil
	}
	if err := e.checkLocked(j, checks); err != nil {
		return Job{}, false, err
	}
	if on && j.Machine != "" && j.KindOf() != KindShell {
		return Job{}, false, errors.New("cron: " + NotAMachineJob)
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
	return e.viewLocked(j), true, nil
}

func (e *Engine) Update(id string, edit func(*JobDef) error, checks ...func(Job) error) (Job, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	idx := e.indexLocked(id)
	if idx < 0 {
		return Job{}, fmt.Errorf("cron: no job with id %q", id)
	}
	j := e.jobs[idx]
	if err := e.checkLocked(j, checks); err != nil {
		return Job{}, err
	}
	prev, def := *j, j.JobDef
	def.Fleet, def.UseDefault, def.Permissions = slices.Clone(def.Fleet), slices.Clone(def.UseDefault), maps.Clone(def.Permissions)
	if err := edit(&def); err != nil {
		return Job{}, err
	}
	def.ID, def.Kind, def.Enabled, def.Machine = prev.ID, prev.Kind, prev.Enabled, prev.Machine
	sched, loc, err := prepare(&def)
	if err != nil {
		return Job{}, err
	}
	j.JobDef, j.schedule, j.loc = def, sched, loc
	if def.Spec != prev.schedule.String() || def.TZ != strings.TrimSpace(prev.TZ) {
		e.fromNowLocked(j, e.now())
	}
	if err := e.persistLocked(); err != nil {
		*j = prev
		return Job{}, err
	}
	return e.viewLocked(j), nil
}

func (e *Engine) SetFleet(id string, machines []string) (Job, error) {
	return e.Update(id, func(d *JobDef) error {
		d.Fleet = machines
		d.UseDefault = slices.DeleteFunc(d.UseDefault, func(setting string) bool { return setting == SettingFleet })
		return nil
	})
}

func (e *Engine) RunNow(ctx context.Context, id string, checks ...func(Job) error) (RunRecord, error) {
	e.mu.Lock()
	idx := e.indexLocked(id)
	if idx < 0 {
		e.mu.Unlock()
		return RunRecord{}, fmt.Errorf("cron: no job with id %q", id)
	}
	job, err := e.viewLocked(e.jobs[idx]), e.checkLocked(e.jobs[idx], checks)
	e.mu.Unlock()
	if err != nil {
		return RunRecord{}, err
	}
	if job.Machine != "" {
		return RunRecord{}, ErrOnMachine
	}
	return e.execute(ctx, job, checks...), nil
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

func (e *Engine) runOne(ctx context.Context, job *Job, checks []func(Job) error) (summary, trace string, err error) {
	if e.runner == nil {
		return "", "", fmt.Errorf("cron: no runner configured")
	}
	if !job.unlisted {
		now, err := e.inForce(job.ID, fromWebhook(ctx), checks)
		if err != nil {
			return "", "", err
		}
		*job = now
	}
	runCtx := ctx
	if e.perRun > 0 {
		var cancel context.CancelFunc
		runCtx, cancel = context.WithTimeout(ctx, e.perRun)
		defer cancel()
	}
	return e.runner(runCtx, *job)
}

func (e *Engine) inForce(id string, webhook bool, checks []func(Job) error) (Job, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	i := e.indexLocked(id)
	switch {
	case webhook && (i < 0 || !e.jobs[i].Enabled):
		return Job{}, errors.New("not run: the job was turned off or removed while the webhook's run waited")
	case i < 0:
		return Job{}, errors.New("not run: the job was removed while it waited")
	}
	return e.viewLocked(e.jobs[i]), e.checkLocked(e.jobs[i], checks)
}

func (e *Engine) RunOnce(ctx context.Context, def JobDef) RunRecord {
	if def.ID == "" {
		def.ID = newID()
	}
	return e.execute(ctx, e.view(Job{JobDef: def, unlisted: true}))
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
			due = append(due, e.viewLocked(j))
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

func (e *Engine) execute(ctx context.Context, job Job, checks ...func(Job) error) RunRecord {
	e.runMu.Lock()
	defer e.runMu.Unlock()

	start := e.now()
	rec := RunRecord{JobID: job.ID, Name: job.Name, StartedAt: start, Webhook: fromWebhook(ctx)}

	summary, trace, err := e.runOne(ctx, &job, checks)
	rec.TraceID, rec.Prompt = trace, job.PromptDigest()

	rec.Duration = e.now().Sub(start).Milliseconds()
	rec.Summary = summary
	rec.OK = err == nil
	if err != nil {
		rec.Err = err.Error()
		if ctx.Err() != nil {
			rec.Err = Interrupted
		}
	}

	notify := e.note(rec)
	_ = e.store(ctx, job.Label(), rec)
	if notify != nil {
		notify(formatRunLine(rec), rec)
	}
	return rec
}

var ErrRecordKept = errors.New("record kept")

func (e *Engine) Record(rec RunRecord) error {
	if err := e.store(context.Background(), cmp.Or(rec.Name, rec.JobID), rec); err != nil && !errors.Is(err, ErrRecordKept) {
		return err
	}
	e.note(rec)
	return nil
}

func (e *Engine) note(rec RunRecord) (notify func(string, RunRecord)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if idx := e.indexLocked(rec.JobID); idx >= 0 {
		j := e.jobs[idx]
		j.LastRun, j.LastSummary = rec.StartedAt, rec.Summary
		j.LastStatus, j.LastError = rec.Status(), rec.Err
		if rec.Missed == 0 {
			j.Runs++
		}
	}
	e.history = append(e.history, rec)
	if len(e.history) > e.histCap {
		e.history = append([]RunRecord(nil), e.history[len(e.history)-e.histCap:]...)
	}
	return e.notify
}

func (e *Engine) store(ctx context.Context, label string, rec RunRecord) error {
	e.mu.Lock()
	persist := e.historyPersist
	e.mu.Unlock()
	if persist == nil {
		return nil
	}
	err := persist(rec)
	if err != nil {
		HistoryNotSaved.Log(ctx, "job", label, "id", rec.JobID, "err", err)
	}
	return err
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
