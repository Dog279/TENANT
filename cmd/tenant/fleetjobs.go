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
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	croneng "tenant/internal/cron"
	"tenant/internal/fleet"
	"tenant/internal/logs"
)

const (
	fleetJobsSavedName = "fleet-jobs.json"
	fleetJobsSavedMax  = 1 << 20
	fleetJobsToldEach  = 3
	fleetJobsShownMax  = 4 << 10
	fleetJobsRecord    = "the record of fleet job results"
	fleetJobsEffect    = "results a machine sends again after a restart may be recorded twice"
)

type fleetJobsOptions struct {
	dataDir string
	tell    func(line string, rec croneng.RunRecord)
	history []croneng.RunRecord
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

type fleetJobs struct {
	engine  *croneng.Engine
	o       fleetJobsOptions
	seen    map[string]bool
	saved   fleetJobsSaved
	unsaved bool
}

func newFleetJobs(engine *croneng.Engine, o fleetJobsOptions) *fleetJobs {
	fj := &fleetJobs{engine: engine, o: o, seen: map[string]bool{}}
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

func (fj *fleetJobs) take(ctx context.Context, m fleet.Machine, res fleet.JobsResult, jobs []croneng.Job) []croneng.RunRecord {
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
	var recs []croneng.RunRecord
	for _, r := range res.Runs {
		if r.Seq <= now.Acked {
			continue
		}
		now.Acked = r.Seq
		run := res.Epoch[:16] + ":" + strconv.FormatUint(r.Seq, 10)
		if fj.seen[fleetJobSeen(m.ID, run)] {
			continue
		}
		if rec, ok := fj.takeOne(ctx, m, run, r, jobs); ok {
			recs = append(recs, rec)
		}
	}
	if now != was || fj.unsaved {
		fj.saved.Machines[m.ID] = now
		fj.save()
	}
	return recs
}

func (fj *fleetJobs) takeOne(ctx context.Context, m fleet.Machine, run string, r fleet.JobRun, jobs []croneng.Job) (croneng.RunRecord, bool) {
	i := slices.IndexFunc(jobs, func(j croneng.Job) bool { return j.ID == r.Job && j.Machine == m.ID })
	err := r.Check()
	if err == nil && i >= 0 {
		return fj.record(ctx, m, jobs[i], run, r), true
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
	return croneng.RunRecord{}, false
}

func (fj *fleetJobs) record(ctx context.Context, m fleet.Machine, j croneng.Job, run string, r fleet.JobRun) croneng.RunRecord {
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
		croneng.MachineRunMissed.Log(ctx, append(kv, "count", r.Missed, "first", r.Due, "last", r.Last, "reason", reason)...)
		fj.engine.Record(rec)
		return rec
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
	if rec.OK {
		croneng.MachineRun.Log(ctx, kv...)
	} else {
		croneng.MachineRunFailed.Log(ctx, append(kv, "err", rec.Err)...)
	}
	fj.engine.Record(rec)
	return rec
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
