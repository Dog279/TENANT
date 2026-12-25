package main

import (
	"cmp"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	croneng "tenant/internal/cron"
	"tenant/internal/fleet"
	"tenant/internal/logs"
	"tenant/internal/logs/catalog"
	"tenant/internal/logs/event"
	cronp "tenant/internal/plugins/cron"
	"tenant/internal/plugins/osys"
)

const (
	fleetJobsSavedName = "fleet-jobs.json"
	fleetJobsSavedMax  = 1 << 20
	fleetJobRounds     = 8
	fleetJobsLimit     = 10 * time.Second
	fleetJobsToldEach  = 3
	fleetJobsShownMax  = 4 << 10
	fleetJobsWhyMax    = 200
	fleetJobMaxSeconds = 24 * 60 * 60
	fleetJobsRecord    = "the record of fleet job results"
	fleetJobsEffect    = "results a machine sends again after a restart may be recorded twice"
	fleetJobsTooOld    = "its Tenant is from before jobs on machines: update it"
	surfaceFleetGone   = "fleet"
)

func fleetJobsEvery() time.Duration { return 10 * fleetWatchInterval }

type fleetJobsOptions struct {
	dataDir string
	perRun  time.Duration
	zone    string
	tell    func(line string, rec croneng.RunRecord)
	history []croneng.RunRecord
	mgr     func() *fleet.Manager
	store   func() *fleet.Store
}

type fleetJobsMachine struct {
	Epoch string `json:"epoch,omitempty"`
	Acked uint64 `json:"acked,omitempty"`
	Lost  uint64 `json:"lost,omitempty"`
}

type fleetJobsSaved struct {
	Machines map[string]fleetJobsMachine `json:"machines"`
}

type fleetJobsLive struct {
	linked  time.Time
	sent    []fleet.JobSpec
	problem string
	left    map[string]string
	states  map[string]fleet.JobState
}

type fleetJobs struct {
	engine *croneng.Engine
	execOn func() bool
	o      fleetJobsOptions
	seen   map[string]bool
	kicked chan struct{}
	limit  time.Duration

	savedMu sync.Mutex
	saved   fleetJobsSaved
	unsaved bool

	mu    sync.Mutex
	live  map[string]fleetJobsLive
	turns map[string]*fleetJobsTurn
}

type fleetJobsTurn struct {
	held   chan struct{}
	queued atomic.Bool
}

func (t *fleetJobsTurn) take(ctx context.Context) error {
	select {
	case t.held <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (t *fleetJobsTurn) done() { <-t.held }

func (fj *fleetJobs) turnOf(machine string) *fleetJobsTurn {
	fj.mu.Lock()
	defer fj.mu.Unlock()
	t := fj.turns[machine]
	if t == nil {
		t = &fleetJobsTurn{held: make(chan struct{}, 1)}
		fj.turns[machine] = t
	}
	return t
}

type jobPlaceError string

func (e jobPlaceError) Error() string { return string(e) }

const (
	errJobNoLinks   = jobPlaceError("this Tenant does not hold the fleet's links, so the job was not started from here")
	errJobHeldThere = jobPlaceError("it is paused on the machine itself, or its Tenant is stopping")
)

func (m *cronManager) trackFleet(ctx context.Context, o fleetJobsOptions) {
	m.jobs = newFleetJobs(m.engine, m.ExecEnabled, o)
	go m.jobs.run(ctx, fleetJobsEvery())
}

func newFleetJobs(engine *croneng.Engine, execOn func() bool, o fleetJobsOptions) *fleetJobs {
	fj := &fleetJobs{engine: engine, execOn: execOn, o: o, seen: map[string]bool{}, kicked: make(chan struct{}, 1), limit: fleetJobsLimit,
		live: map[string]fleetJobsLive{}, turns: map[string]*fleetJobsTurn{}}
	for _, r := range o.history {
		if r.Run != "" {
			fj.seen[fleetJobSeen(r.Machine, r.Run)] = true
		}
	}
	saved, err := readFleetJobs(filepath.Join(o.dataDir, fleetJobsSavedName))
	if err != nil {
		sysUnavailable.Log(context.Background(), "component", fleetJobsRecord, "effect", fleetJobsEffect, "err", err)
	}
	fj.saved = saved
	return fj
}

func (fj *fleetJobs) run(ctx context.Context, every time.Duration) {
	tick := time.NewTicker(every)
	defer tick.Stop()
	var passes sync.WaitGroup
	defer passes.Wait()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-fj.kicked:
		}
		passes.Go(func() { fj.pass(ctx) })
	}
}

func (fj *fleetJobs) kick() {
	if fj == nil {
		return
	}
	select {
	case fj.kicked <- struct{}{}:
	default:
	}
}

func (fj *fleetJobs) pass(ctx context.Context) {
	st, mgr := fj.o.store(), fj.o.mgr()
	if st == nil || mgr == nil {
		return
	}
	fj.gone(ctx, st)
	machines, err := mgr.Machines()
	if err != nil {
		return
	}
	var each sync.WaitGroup
	for _, m := range machines {
		if m.Online && m.State == fleet.StateConfirmed {
			each.Go(func() { fj.refresh(ctx, mgr, m) })
		}
	}
	each.Wait()
}

func (fj *fleetJobs) gone(ctx context.Context, st *fleet.Store) {
	if !st.OnDisk() {
		return
	}
	for _, j := range fj.engine.List() {
		if !fleetMachineID.MatchString(j.Machine) {
			continue
		}
		m, err := st.Machine(j.Machine)
		if !errors.Is(err, fleet.ErrUnknown) && (err != nil || !m.Wipe) {
			continue
		}
		if removed, _ := fj.engine.Remove(j.ID); !removed {
			continue
		}
		_ = catalog.ScheduledJobRemoved.Audit(ctx, "id", j.ID, "actor", actorTenant, "surface", surfaceFleetGone)
		croneng.MachineJobGone.Log(ctx, "job", j.Label(), "id", j.ID, "name", cmp.Or(m.Name, j.Machine), "machine", j.Machine)
	}
}

func (fj *fleetJobs) refresh(ctx context.Context, mgr *fleet.Manager, m fleet.MachineStatus) {
	turn := fj.turnOf(m.ID)
	if !turn.queued.CompareAndSwap(false, true) {
		return
	}
	err := turn.take(ctx)
	turn.queued.Store(false)
	if err != nil {
		return
	}
	defer turn.done()
	jobs, live := fj.jobsOn(m.ID), fj.liveOf(m.ID)
	if len(jobs)+len(live.sent) > 0 || !live.linked.Equal(m.Since) {
		_ = fj.sync(ctx, mgr, m, jobs, "")
	}
}

func (fj *fleetJobs) jobsOn(machine string) []croneng.Job {
	return slices.DeleteFunc(fj.engine.List(), func(j croneng.Job) bool { return j.Machine != machine })
}

func (fj *fleetJobs) runNow(ctx context.Context, seen croneng.Job, checks ...func(croneng.Job) error) (name string, err error) {
	if fj == nil || fj.o.mgr() == nil {
		return "", errJobNoLinks
	}
	mgr := fj.o.mgr()
	turn := fj.turnOf(seen.Machine)
	waiting, cancel := context.WithTimeout(ctx, fj.limit)
	defer cancel()
	if turn.take(waiting) != nil {
		return "", jobPlaceError(machineName(seen.Machine) + " is still answering an earlier request, so the job was not started")
	}
	defer turn.done()
	jobs := fj.jobsOn(seen.Machine)
	i := slices.IndexFunc(jobs, func(j croneng.Job) bool { return j.ID == seen.ID })
	if i < 0 {
		return "", fmt.Errorf("no job with id %q", seen.ID)
	}
	for _, check := range checks {
		if err := check(jobs[i]); err != nil {
			return "", err
		}
	}
	if why := fj.held(jobs[i]); why != "" {
		why += ", so it was not started"
		if !fj.execOn() {
			why += ": turn that on first"
		}
		return "", jobPlaceError(why)
	}
	machines, err := mgr.Machines()
	if err != nil {
		return "", err
	}
	m := fleet.MachineStatus{Machine: fleet.Machine{ID: seen.Machine, Name: seen.Machine}}
	if at := slices.IndexFunc(machines, func(have fleet.MachineStatus) bool { return have.ID == seen.Machine }); at >= 0 {
		m = machines[at]
	}
	name = fleetName(m.Name)
	if _, left := fj.wanted(jobs); left[seen.ID] != "" {
		return name, fmt.Errorf("%s did not start the job: %s", name, left[seen.ID])
	}
	return name, jobNotStarted(name, fj.sync(ctx, mgr, m, jobs, seen.ID))
}

func jobNotStarted(name string, err error) error {
	switch {
	case err == nil:
		return nil
	case err == errJobHeldThere:
		return jobPlaceError(name + " did not start the job: " + err.Error())
	case errors.Is(err, fleet.ErrOffline):
		return jobPlaceError(name + " is offline, so the job was not started. It still runs there on its schedule")
	case errors.Is(err, fleet.ErrPaused):
		return jobPlaceError(name + " is paused, so the job was not started")
	case errors.Is(err, fleet.ErrNoJobs):
		return jobPlaceError(name + " runs a Tenant from before jobs on machines: update it first")
	case errors.Is(err, fleet.ErrOutcomeUnknown), errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return jobPlaceError("the link to " + name + " dropped as the job was being started: it may have started, and its result arrives when the machine next reports")
	}
	return fmt.Errorf("%s did not start the job: %s", name, fleetShown(err.Error(), fleetJobsWhyMax))
}

func (fj *fleetJobs) liveOf(machine string) fleetJobsLive {
	fj.mu.Lock()
	defer fj.mu.Unlock()
	return fj.live[machine]
}

func (fj *fleetJobs) setLive(machine string, edit func(*fleetJobsLive)) (was fleetJobsLive) {
	fj.mu.Lock()
	defer fj.mu.Unlock()
	was = fj.live[machine]
	now := was
	edit(&now)
	fj.live[machine] = now
	return was
}

func (fj *fleetJobs) held(j croneng.Job) string {
	switch {
	case !switchAllows(true, fj.execOn()):
		return "scheduled jobs may not make changes"
	case j.Modes[catExec] != croneng.ModeAllow:
		return "Run commands is Deny for this job"
	case fleetMachineSays(cronp.Machine{ID: j.Machine}, j.Prompt) == modeDeny:
		return "its machine's own permissions block the command"
	}
	return ""
}

func (fj *fleetJobs) wanted(jobs []croneng.Job) (specs []fleet.JobSpec, left map[string]string) {
	specs, left = []fleet.JobSpec{}, map[string]string{}
	limit := min(max(int64(fj.o.perRun/time.Second), 1), fleetJobMaxSeconds)
	for _, j := range jobs {
		spec := fleet.JobSpec{ID: j.ID, Spec: j.Spec, TZ: cmp.Or(j.TZ, fj.o.zone), Command: j.Prompt,
			Enabled: j.Enabled && fj.held(j) == "", TimeoutS: limit}
		err := spec.Validate()
		switch {
		case j.KindOf() != croneng.KindShell:
			err = errors.New(croneng.NotAMachineJob)
		case err == nil && len(specs) == fleet.MaxMachineJobs:
			err = fmt.Errorf("the machine already has %d scheduled jobs, the most one takes", fleet.MaxMachineJobs)
		}
		if err != nil {
			left[j.ID] = fleetShown(fmt.Sprintf("job %s: %v", j.Label(), err), fleetJobsWhyMax)
			continue
		}
		specs = append(specs, spec)
	}
	return specs, left
}

func (fj *fleetJobs) sync(ctx context.Context, mgr *fleet.Manager, m fleet.MachineStatus, jobs []croneng.Job, run string) (notStarted error) {
	limited, cancel := context.WithTimeout(ctx, fj.limit)
	defer cancel()
	specs, left := fj.wanted(jobs)
	was := fj.setLive(m.ID, func(l *fleetJobsLive) { l.left, l.linked = left, time.Time{} })
	for _, id := range slices.Sorted(maps.Keys(left)) {
		if was.left[id] != left[id] {
			fleet.JobsNotPlaced.Log(ctx, "name", m.Name, "machine", m.ID, "why", left[id])
		}
	}
	req := fleet.JobsRequest{Jobs: specs}
	if run != "" {
		req.Run = []string{run}
	}
	var told []croneng.RunRecord
	var last fleet.JobsResult
	for range fleetJobRounds {
		req.Epoch, req.Ack = fj.cursor(m.ID)
		res, err := mgr.Jobs(limited, m.ID, req)
		if err != nil {
			fj.announce(m.Machine, told)
			err = fj.failed(ctx, m, len(jobs), err)
			if run != "" && req.Run == nil {
				return notStarted
			}
			return err
		}
		if req.Run != nil && !slices.ContainsFunc(res.Jobs, func(s fleet.JobState) bool { return s.ID == run && s.Running }) {
			notStarted = errJobHeldThere
		}
		req.Run = nil
		recs, stored := fj.take(ctx, m.Machine, res, jobs)
		told, last = append(told, recs...), res
		if !stored || !res.More {
			break
		}
	}
	fj.placed(ctx, m, specs, last.Jobs)
	fj.announce(m.Machine, told)
	return notStarted
}

func (fj *fleetJobs) cursor(machine string) (epoch string, acked uint64) {
	fj.savedMu.Lock()
	defer fj.savedMu.Unlock()
	at := fj.saved.Machines[machine]
	return at.Epoch, at.Acked
}

func (fj *fleetJobs) placed(ctx context.Context, m fleet.MachineStatus, sent []fleet.JobSpec, states []fleet.JobState) {
	byID := make(map[string]fleet.JobState, len(states))
	for _, s := range states {
		byID[s.ID] = s
	}
	was := fj.setLive(m.ID, func(l *fleetJobsLive) {
		l.linked, l.sent, l.problem, l.states = m.Since, sent, "", byID
	})
	if len(sent) == 0 || slices.Equal(was.sent, sent) {
		return
	}
	enabled := 0
	for _, s := range sent {
		if s.Enabled {
			enabled++
		}
	}
	fleet.JobsPlaced.Log(ctx, "name", m.Name, "machine", m.ID, "jobs", len(sent), "enabled", enabled)
}

var fleetJobsLinkGone = []error{fleet.ErrOffline, fleet.ErrOutcomeUnknown, fleet.ErrPaused, fleet.ErrRevoked, fleet.ErrUnknown}

func (fj *fleetJobs) failed(ctx context.Context, m fleet.MachineStatus, jobs int, err error) error {
	gone := slices.ContainsFunc(fleetJobsLinkGone, func(e error) bool { return errors.Is(err, e) })
	if gone || ctx.Err() != nil || jobs == 0 && errors.Is(err, fleet.ErrNoJobs) {
		return err
	}
	why := fleetShown(err.Error(), fleetJobsWhyMax)
	switch {
	case errors.Is(err, fleet.ErrNoJobs):
		why = fleetJobsTooOld
	case errors.Is(err, fleet.ErrIncompatible):
		why = "the link versions do not go together: update the older side"
	case errors.Is(err, context.DeadlineExceeded):
		why = "it did not answer in time"
	}
	if was := fj.setLive(m.ID, func(l *fleetJobsLive) { l.problem = why }); was.problem != why {
		fleet.JobsNotPlaced.Log(ctx, "name", m.Name, "machine", m.ID, "why", why)
	}
	return err
}

func machineName(id string) string {
	if st := fleetStore(); st != nil {
		if m, err := st.Machine(id); err == nil {
			return fleetName(m.Name)
		}
	}
	return fleetName(id)
}

func (fj *fleetJobs) where(j croneng.Job) (machine, state, note, next string) {
	const unknown, notPlaced = "unknown", "not placed"
	machine = machineName(j.Machine)
	if !fleetMachineID.MatchString(j.Machine) {
		return machine, notPlaced, "its machine is not a fleet machine's id", ""
	}
	if fj == nil || fj.o.mgr() == nil {
		return machine, unknown, "this Tenant does not hold the fleet's links", ""
	}
	machines, err := fj.o.mgr().Machines()
	if err != nil {
		return machine, unknown, "the fleet's machines cannot be read", ""
	}
	i := slices.IndexFunc(machines, func(m fleet.MachineStatus) bool { return m.ID == j.Machine })
	switch {
	case i < 0 || machines[i].Wipe:
		return machine, unknown, "its machine left the fleet", ""
	case machines[i].State == fleet.StateRevoked:
		return machine, unknown, machine + " is revoked", ""
	case machines[i].State == fleet.StatePaused:
		return machine, unknown, machine + " is paused", ""
	}
	live := fj.liveOf(j.Machine)
	at, reported := live.states[j.ID]
	if at.Next.After(time.Now()) {
		next = cronFmtTime(at.Next.Local())
	}
	held := fj.held(j)
	switch m := machines[i]; {
	case !m.Online && m.Since.IsZero():
		state, note = unknown, machine+" has not connected since this Tenant started"
	case !m.Online:
		state, note = unknown, machine+" is offline since "+cronFmtTime(m.Since.Local())
	case live.problem == fleetJobsTooOld:
		state, note = notPlaced, machine+" runs a Tenant from before jobs on machines"
	case live.problem != "" || live.left[j.ID] != "":
		state, note = notPlaced, machine+" did not take it"
	case !reported:
		state = "waiting"
	case j.Enabled && held != "":
		state, note = "held", held
	case at.Running:
		state = "running"
	}
	return machine, state, note, next
}

func machineForJob(s *croneng.AddSpec, have []croneng.Job) (fleet.Machine, error) {
	m, err := cronMachine(strings.TrimSpace(s.Machine), true)
	if err != nil {
		return fleet.Machine{}, err
	}
	name, command, on := fleetName(m.Name), strings.TrimSpace(s.Prompt), 0
	for _, j := range have {
		if j.Machine == m.ID {
			on++
		}
	}
	dangerous, reason := osys.Classify(command)
	refusal := ""
	switch kind := cmp.Or(s.Kind, croneng.KindShell); {
	case kind != croneng.KindShell:
		refusal = "a job on another machine runs a command there, since only this computer has a model to ask: make it a command"
	case len(command) > fleet.MaxJobCommand:
		refusal = fmt.Sprintf("the command is %d bytes; a job on another machine takes at most %d. Put the script in a file on that machine and run the file", len(command), fleet.MaxJobCommand)
	case dangerous:
		refusal = fmt.Sprintf("the command looks destructive (%s): a scheduled job does not run it", reason)
	case on >= fleet.MaxMachineJobs:
		refusal = fmt.Sprintf("%s already has %d scheduled jobs, the most one machine takes", name, fleet.MaxMachineJobs)
	case fleet.Ceiling(m.Reported.Ceiling) != fleet.CeilingFull:
		refusal = fmt.Sprintf("%s lets its master run no commands (its ceiling is %s), so a job there would never run. The ceiling is set on the machine itself", name, m.Reported.Ceiling)
	}
	if refusal != "" {
		return fleet.Machine{}, jobPlaceError(refusal)
	}
	s.Machine, s.Kind = m.ID, croneng.KindShell
	return m, nil
}

func fleetJobSeen(machine, run string) string { return machine + "|" + run }

func readFleetJobs(path string) (fleetJobsSaved, error) {
	empty := fleetJobsSaved{Machines: map[string]fleetJobsMachine{}}
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return empty, nil
	}
	if err != nil {
		return empty, err
	}
	b, err := io.ReadAll(io.LimitReader(f, fleetJobsSavedMax+1))
	_ = f.Close()
	if err != nil {
		return empty, err
	}
	if len(b) > fleetJobsSavedMax {
		return empty, fmt.Errorf("%s is larger than the %d MB that is read", fleetJobsSavedName, fleetJobsSavedMax>>20)
	}
	var doc fleetJobsSaved
	if err := json.Unmarshal(b, &doc); err != nil {
		return empty, fmt.Errorf("%s does not read: %w", fleetJobsSavedName, err)
	}
	if doc.Machines == nil {
		return empty, nil
	}
	for id, m := range doc.Machines {
		if raw, err := hex.DecodeString(m.Epoch); err != nil || len(raw) != 16 || hex.EncodeToString(raw) != m.Epoch {
			return empty, fmt.Errorf("%s does not read: machine %q has an epoch that is not one", fleetJobsSavedName, id)
		}
	}
	return doc, nil
}

func (fj *fleetJobs) save() {
	if st := fj.o.store(); st != nil {
		if ms, err := st.Machines(); err == nil {
			for id := range fj.saved.Machines {
				if !slices.ContainsFunc(ms, func(m fleet.Machine) bool { return m.ID == id }) {
					delete(fj.saved.Machines, id)
				}
			}
		}
	}
	b, err := json.Marshal(fj.saved)
	if err == nil {
		err = os.MkdirAll(fj.o.dataDir, 0o700)
	}
	if err == nil {
		err = atomicWrite(filepath.Join(fj.o.dataDir, fleetJobsSavedName), b)
	}
	if err != nil && !fj.unsaved {
		sysUnavailable.Log(context.Background(), "component", fleetJobsRecord, "effect", fleetJobsEffect, "err", err)
	}
	fj.unsaved = err != nil
}

func (fj *fleetJobs) take(ctx context.Context, m fleet.Machine, res fleet.JobsResult, jobs []croneng.Job) (recs []croneng.RunRecord, stored bool) {
	fj.savedMu.Lock()
	defer fj.savedMu.Unlock()
	was := fj.saved.Machines[m.ID]
	now := was
	if res.Epoch != was.Epoch {
		if was.Epoch != "" {
			fleet.JobsStartedOver.Log(ctx, "name", m.Name, "machine", m.ID)
		}
		now = fleetJobsMachine{Epoch: res.Epoch}
	}
	if res.Lost > now.Lost {
		fleet.JobResultsLost.Log(ctx, "name", m.Name, "machine", m.ID, "count", res.Lost-now.Lost)
		now.Lost = res.Lost
	}
	stored = true
	for _, r := range res.Runs {
		if r.Seq <= now.Acked {
			continue
		}
		run := res.Epoch[:16] + ":" + strconv.FormatUint(r.Seq, 10)
		if !fj.seen[fleetJobSeen(m.ID, run)] {
			rec, ok, err := fj.takeOne(ctx, m, run, r, jobs)
			if err != nil {
				stored = false
				break
			}
			if ok {
				recs = append(recs, rec)
			}
		}
		now.Acked = r.Seq
	}
	if now != was || fj.unsaved {
		fj.saved.Machines[m.ID] = now
		fj.save()
	}
	return recs, stored
}

func (fj *fleetJobs) takeOne(ctx context.Context, m fleet.Machine, run string, r fleet.JobRun, jobs []croneng.Job) (rec croneng.RunRecord, ok bool, notStored error) {
	i := slices.IndexFunc(jobs, func(j croneng.Job) bool { return j.ID == r.Job && j.Machine == m.ID })
	err := r.Check()
	if err == nil && i >= 0 {
		rec, notStored = fj.record(ctx, m, jobs[i], run, r)
		return rec, notStored == nil, notStored
	}
	kv := []any{"name", m.Name, "machine", m.ID, "run", run}
	if err != nil {
		kv = append(kv, "why", "one of its values is out of range: "+err.Error())
	} else {
		kv = append(kv, "why", "it is for a job this Tenant does not have on that machine")
	}
	if err == nil || i >= 0 {
		kv = append(kv, "job", r.Job)
	}
	if !r.Started.IsZero() {
		kv = append(kv, "started", r.Started)
	}
	if r.End == fleet.JobEnded {
		kv = append(kv, "exit", r.Exit)
	}
	fleet.JobResultRefused.Log(ctx, kv...)
	return rec, false, nil
}

func (fj *fleetJobs) record(ctx context.Context, m fleet.Machine, j croneng.Job, run string, r fleet.JobRun) (croneng.RunRecord, error) {
	rec := croneng.RunRecord{JobID: j.ID, Name: j.Name, Machine: m.ID, Run: run}
	label := cmp.Or(j.Name, j.ID)
	kv := []any{"job", label, "id", j.ID, "name", m.Name, "machine", m.ID, "run", run}
	if r.Missed > 0 {
		reason := fleetJobMissedWhy(r.Why)
		rec.StartedAt, rec.Missed = r.Last.Local(), r.Missed
		rec.Err = fmt.Sprintf("missed %d runs, due from %s to %s: %s", r.Missed, cronFmtTime(r.Due.Local()), cronFmtTime(r.Last.Local()), reason)
		if r.Missed == 1 {
			rec.Err = fmt.Sprintf("missed 1 run, due %s: %s", cronFmtTime(r.Due.Local()), reason)
		}
		return rec, fj.store(ctx, rec, croneng.MachineRunMissed, append(kv, "count", r.Missed, "first", r.Due, "last", r.Last, "reason", reason))
	}
	took := time.Duration(r.TookMS) * time.Millisecond
	rec.StartedAt, rec.Duration = r.Started.Local(), r.TookMS
	rec.Err = fleetJobErr(r, took)
	rec.OK = rec.Err == ""
	kv = append(kv, "started", r.Started, "took", took, "manual", r.Manual)
	if r.End == fleet.JobEnded {
		rec.Exit = &r.Exit
		kv = append(kv, "exit", r.Exit)
	}
	if r.Tail != "" {
		output := fleetShown(logs.Scrub(r.Tail), fleetJobsShownMax)
		notes := ""
		if r.Clipped {
			notes = "; CLIPPED: only the end of the output is kept"
		}
		rec.Summary = fleetFrame(m, "job "+label, notes, output)
		kv = append(kv, "output", output)
	}
	if !rec.OK {
		return rec, fj.store(ctx, rec, croneng.MachineRunFailed, append(kv, "err", rec.Err))
	}
	return rec, fj.store(ctx, rec, croneng.MachineRun, kv)
}

func (fj *fleetJobs) store(ctx context.Context, rec croneng.RunRecord, said *event.Def, kv []any) error {
	if err := fj.engine.Record(rec); err != nil {
		return err
	}
	said.Log(ctx, kv...)
	return nil
}

func fleetJobErr(r fleet.JobRun, took time.Duration) string {
	switch r.End {
	case fleet.JobEnded:
		if r.Exit == 0 {
			return ""
		}
		return fmt.Sprintf("exit status %d", r.Exit)
	case fleet.JobTimedOut:
		return "timed out after " + took.Round(time.Second).String()
	case fleet.JobStopped:
		return "interrupted: the machine's Tenant stopped or was paused"
	case fleet.JobRefused:
		return "the machine refused to run it"
	}
	return "the command could not be started"
}

func fleetJobMissedWhy(why string) string {
	switch why {
	case fleet.JobMissedHeld:
		return "the machine was paused"
	case fleet.JobMissedBusy:
		return "the job's last run was still going"
	}
	return "the machine's Tenant was not running, or the machine was asleep"
}

func (fj *fleetJobs) announce(m fleet.Machine, recs []croneng.RunRecord) {
	if len(recs) > fleetJobsToldEach {
		n := map[string]int{}
		for _, r := range recs {
			n[r.Status()]++
		}
		fj.o.tell(fmt.Sprintf("cron: %d results from %s: %d ok, %d failed, %d missed", len(recs), m.Name, n["ok"], n["error"], n["missed"]), croneng.RunRecord{})
		return
	}
	for _, r := range recs {
		label := cmp.Or(r.Name, r.JobID)
		line := fmt.Sprintf("cron: job %q on %s failed: %s", label, m.Name, r.Err)
		switch r.Status() {
		case "ok":
			line = fmt.Sprintf("cron: ran %q on %s (%dms)", label, m.Name, r.Duration)
		case "missed":
			line = fmt.Sprintf("cron: job %q on %s %s", label, m.Name, r.Err)
		}
		fj.o.tell(line, r)
	}
}
