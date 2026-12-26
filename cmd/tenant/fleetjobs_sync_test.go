package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	croneng "tenant/internal/cron"
	"tenant/internal/dashboard"
	"tenant/internal/fleet"
	"tenant/internal/logs/catalog"
	"tenant/internal/logs/event"
	"tenant/internal/plugins/osys"
)

type machineJobsLab struct {
	*fleetLab
	ch    labChild
	clock atomic.Int64
	m     *cronManager
	ev    *channelEvents
	down  func()
}

type machineJobsFile struct {
	Jobs []fleet.JobSpec `json:"jobs"`
	Runs []fleet.JobRun  `json:"runs"`
}

func newMachineJobsLab(t *testing.T) *machineJobsLab {
	t.Helper()
	l := &machineJobsLab{fleetLab: wiredLab(t)}
	l.ch = l.machine("web1", false)
	l.clock.Store(time.Date(2026, 5, 4, 3, 1, 0, 0, time.UTC).UnixNano())
	dir := t.TempDir()
	lc := &launchConfig{}
	if err := lc.Save(dir); err != nil {
		t.Fatal(err)
	}
	l.m = cronManagerOn(t, dir, lc)
	l.m.execGate = &execGate{}
	l.m.execGate.set(true)
	l.m.engine.Prime(croneng.PrimeOptions{HistoryPersist: func(r croneng.RunRecord) error { return appendCronHistory(dir, r) }})
	l.m.jobs = newFleetJobs(l.m.engine, l.m.ExecEnabled, l.options(dir))
	l.ev = captureChannelEvents(t)
	return l
}

func (l *machineJobsLab) options(dir string) fleetJobsOptions {
	return fleetJobsOptions{dataDir: dir, perRun: time.Minute, zone: "UTC", mgr: fleetManager, store: fleetStore,
		tell: func(string, croneng.RunRecord) {}}
}

func (l *machineJobsLab) up() {
	l.t.Helper()
	l.down = l.serve(l.ch, l.now)
}

func (l *machineJobsLab) now() time.Time { return time.Unix(0, l.clock.Load()) }

func (l *machineJobsLab) stalling() (now func() time.Time, stall, release func()) {
	var gate sync.RWMutex
	var held atomic.Bool
	stall = func() { gate.Lock(); held.Store(true) }
	release = func() {
		if held.CompareAndSwap(true, false) {
			gate.Unlock()
		}
	}
	return func() time.Time {
		gate.RLock()
		defer gate.RUnlock()
		return l.now()
	}, stall, release
}

func (l *machineJobsLab) serve(ch labChild, now func() time.Time) (down func()) {
	l.t.Helper()
	home, err := os.UserHomeDir()
	if err == nil {
		err = os.MkdirAll(home, 0o700)
	}
	if err != nil {
		l.t.Fatal(err)
	}
	audit, err := fleet.OpenAudit(ch.dir, nil)
	if err != nil {
		l.t.Fatal(err)
	}
	gate := fleet.NewGate(ch.dir, audit, childRunsCommand)
	cfg := childJobsConfig(ch.dir, gate, audit, quietLog)
	cfg.Now = now
	ctx, cancel := context.WithCancel(context.Background())
	jobs := fleet.StartJobs(ctx, cfg)
	client, err := fleet.NewClient(fleet.ClientConfig{Dir: ch.dir, Tools: gate.Tools(&labTools{}), Version: "test", User: "svc", Jobs: jobs, Log: quietLog})
	if err != nil {
		cancel()
		l.t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = client.Run(ctx)
	}()
	down = func() {
		cancel()
		<-done
		jobs.Wait()
	}
	l.t.Cleanup(func() {
		down()
		_ = audit.Close()
	})
	eventually(l.t, "the machine links to the master", func() bool { return online(fleetManager(), ch.id) })
	return down
}

func (l *machineJobsLab) awaitOnline() {
	l.t.Helper()
	eventually(l.t, "the machine links to the master", func() bool { return online(fleetManager(), l.ch.id) })
}

func (l *machineJobsLab) at(minute int) {
	l.clock.Store(time.Date(2026, 5, 4, 3, minute, 1, 0, time.UTC).UnixNano())
}

func (l *machineJobsLab) add(command string) croneng.Job {
	l.t.Helper()
	j, err := l.m.addJob(context.Background(), croneng.AddSpec{Name: "export", Spec: "*/10 * * * *", Prompt: command, Enabled: true, Machine: "web1"}, actorOperator, surfaceTUI)
	if err != nil {
		l.t.Fatal(err)
	}
	return j
}

func (l *machineJobsLab) pass() { l.m.jobs.pass(context.Background()) }

func (l *machineJobsLab) passAtOnce() {
	l.t.Helper()
	select {
	case <-l.m.jobs.kicked:
	default:
		l.t.Error("the change did not ask for a pass")
	}
	l.pass()
}

func (l *machineJobsLab) file() machineJobsFile { return l.fileOf(l.ch) }

func (l *machineJobsLab) fileOf(ch labChild) (f machineJobsFile) {
	b, err := os.ReadFile(fleet.ChildJobsPath(ch.dir))
	if err == nil {
		_ = json.Unmarshal(b, &f)
	}
	return f
}

func (l *machineJobsLab) enabled(want bool) {
	l.t.Helper()
	if f := l.file(); len(f.Jobs) != 1 || f.Jobs[0].Enabled != want {
		l.t.Errorf("the machine holds %+v, want one job with enabled %v", f.Jobs, want)
	}
}

func (l *machineJobsLab) count(d *event.Def) int { return len(l.ev.matching(d, "")) }

func (l *machineJobsLab) awaitResults(n int) {
	l.t.Helper()
	eventually(l.t, "the machine keeps its results", func() bool { return len(l.file().Runs) == n })
}

func (l *machineJobsLab) restartMaster(addr string) {
	l.t.Helper()
	l.must("init", "--listen", addr)
	l.stop = startFleetHub(context.Background(), l.c, "serve", l.broker, l.tell, slog.Default())
	if fleetManager() == nil {
		l.t.Fatalf("the hub did not take the fleet again: %v", l.told())
	}
	l.awaitOnline()
}

func TestMachineJobWithTheLinkDown(t *testing.T) {
	l := newMachineJobsLab(t)
	l.up()
	j := l.add(say("export-done"))
	l.passAtOnce()
	l.at(10)
	l.awaitResults(1)
	l.pass()
	if h := l.m.engine.History(); len(h) != 1 || !h[0].OK {
		t.Fatalf("with the link up: %+v", h)
	}

	addr := fleetManager().Addr().String()
	l.stop()
	l.stop = nil
	l.pass()
	l.awaitResults(1)
	l.at(20)
	l.awaitResults(2)
	if err := fleet.SetPaused(l.ch.dir, true); err != nil {
		t.Fatal(err)
	}
	l.at(30)
	l.awaitResults(3)
	if err := fleet.SetPaused(l.ch.dir, false); err != nil {
		t.Fatal(err)
	}
	l.at(40)
	l.awaitResults(4)
	if h := l.m.engine.History(); len(h) != 1 {
		t.Fatalf("with the link down the master has %+v", h)
	}
	l.restartMaster(addr)

	for range 2 {
		l.pass()
		h := l.m.engine.History()
		if len(h) != 4 {
			t.Fatalf("%d records, want 4: %+v", len(h), h)
		}
		for i, minute := range []int{10, 20, 30, 40} {
			r, missed := h[i], minute == 30
			if r.JobID != j.ID || r.Machine != l.ch.id || r.StartedAt.UTC().Minute() != minute || r.StartedAt.UTC().Hour() != 3 {
				t.Errorf("record %d: %+v", i, r)
			}
			if missed && (r.Status() != "missed" || r.Missed != 1 || !strings.HasSuffix(r.Err, "the machine was paused")) {
				t.Errorf("the paused run: %+v", r)
			}
			if !missed && (r.Status() != "ok" || r.Exit == nil || *r.Exit != 0 || !strings.Contains(r.Summary, "\nexport-done\n")) {
				t.Errorf("run %d: %+v", i, r)
			}
		}
		if ran, miss := l.count(croneng.MachineRun), l.count(croneng.MachineRunMissed); ran != 3 || miss != 1 {
			t.Errorf("%d runs and %d misses are logged, want 3 and 1", ran, miss)
		}
		if now, err := l.m.job(j.ID); err != nil || now.LastStatus != "ok" || now.LastRun.UTC().Minute() != 40 || now.Runs != 3 {
			t.Errorf("the job stands at %+v (%v)", now, err)
		}
	}
	if left := l.file().Runs; len(left) != 0 {
		t.Errorf("the machine still keeps %+v", left)
	}
}

func TestMachineJobIsPlaced(t *testing.T) {
	l := newMachineJobsLab(t)
	l.up()
	l.pass()
	if n := l.count(fleet.JobsPlaced); n != 0 {
		t.Errorf("a machine with no job logs %d placements", n)
	}
	j := l.add("uptime")
	if j.Machine != l.ch.id || j.KindOf() != croneng.KindShell {
		t.Errorf("the job is %+v", j)
	}
	l.passAtOnce()
	want := fleet.JobSpec{ID: j.ID, Spec: "*/10 * * * *", TZ: "UTC", Command: "uptime", Enabled: true, TimeoutS: 60}
	if f := l.file(); len(f.Jobs) != 1 || f.Jobs[0] != want {
		t.Errorf("the machine holds %+v, want %+v", f.Jobs, want)
	}
	if s := l.m.jobs.liveOf(l.ch.id).states[j.ID]; s.Next.UTC() != time.Date(2026, 5, 4, 3, 10, 0, 0, time.UTC) {
		t.Errorf("the machine says the job runs next at %s", s.Next)
	}
	l.pass()
	if n := l.count(fleet.JobsPlaced); n != 1 {
		t.Errorf("%d placements are logged, want 1", n)
	}
	if _, _, err := l.m.setJobEnabled(context.Background(), j.ID, false, actorOperator, surfaceTUI); err != nil {
		t.Fatal(err)
	}
	l.passAtOnce()
	l.enabled(false)
	if _, err := l.m.removeJob(context.Background(), j.ID, actorOperator, surfaceTUI); err != nil {
		t.Fatal(err)
	}
	l.passAtOnce()
	if f := l.file(); len(f.Jobs) != 0 {
		t.Errorf("the machine still holds the removed job: %+v", f.Jobs)
	}
}

func TestMachineJobIsPlacedByTheLoop(t *testing.T) {
	l := newMachineJobsLab(t)
	l.up()
	stopped, stop := context.WithCancel(context.Background())
	stop()
	l.m.trackFleet(stopped, l.options(t.TempDir()))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		l.m.jobs.run(ctx, time.Hour)
	}()
	l.add("uptime")
	eventually(t, "the job is on the machine", func() bool { return len(l.file().Jobs) == 1 })
	cancel()
	<-done
}

func TestExecSwitchOffHoldsMachineJobs(t *testing.T) {
	l := newMachineJobsLab(t)
	l.up()
	l.add(say("on-again"))
	l.passAtOnce()
	l.enabled(true)
	if err := l.m.SetExec(false, surfaceTUI); err != nil {
		t.Fatal(err)
	}
	l.passAtOnce()
	l.enabled(false)
	l.at(10)
	if err := l.m.SetExec(true, surfaceTUI); err != nil {
		t.Fatal(err)
	}
	l.passAtOnce()
	l.enabled(true)
	l.at(20)
	l.awaitResults(1)
	if run := l.file().Runs[0]; run.Missed != 0 || run.Due.UTC().Minute() != 20 {
		t.Errorf("after the switch is on again: %+v", run)
	}
}

func TestMachineJobFollowsTheJobsExecSetting(t *testing.T) {
	l := newMachineJobsLab(t)
	l.up()
	j := l.add("uptime")
	l.passAtOnce()
	l.enabled(true)
	for _, c := range []struct {
		id, value string
		want      bool
	}{{j.ID, "deny", false}, {j.ID, "default", true}, {"", "deny", false}, {"", "allow", true}} {
		if err := l.m.setPerm(c.id, cronPermCategory+catExec, []string{c.value}, surfaceTUI); err != nil {
			t.Fatal(err)
		}
		l.passAtOnce()
		l.enabled(c.want)
	}
	if err := l.m.setPerm(j.ID, cronPermCategory+catExec, []string{"deny"}, surfaceTUI); err != nil {
		t.Fatal(err)
	}
	l.passAtOnce()
	if err := l.m.resetPerms(j.ID, surfaceTUI); err != nil {
		t.Fatal(err)
	}
	l.passAtOnce()
	l.enabled(true)
}

func TestMachineJobIsHeldWhenTheMachinesPermissionsBlockCommands(t *testing.T) {
	l := newMachineJobsLab(t)
	l.up()
	j := l.add("uptime")
	for _, c := range []struct{ mode, held string }{
		{"ask", ""}, {"deny", "its machine's own permissions block the command"}, {"allow", ""},
	} {
		l.must("permissions", "web1", "set", "exec", c.mode)
		l.sync()
		l.pass()
		l.enabled(c.held == "")
		if got := l.m.jobs.held(j); got != c.held {
			t.Errorf("exec on %s: held %q, want %q", c.mode, got, c.held)
		}
	}
}

func TestMachineJobPlacementRefusals(t *testing.T) {
	l := newMachineJobsLab(t)
	limited := l.enroll("ro1", fleet.Reported{OS: runtime.GOOS, User: "svc", Version: "test", Sandbox: "host", Ceiling: "no-exec"})
	l.confirm("ro1", limited)
	old := l.enroll("old1", fleet.Reported{})
	l.confirm("old1", old)
	l.must("revoke", "old1", "--keep-scheme")
	l.enroll("new1", fleet.Reported{})
	_, reason := osys.Classify(destructive())
	long := strings.Repeat("a", 8189)
	refused := func(on, kind, command, want string, own bool) {
		t.Helper()
		_, err := l.m.addJob(context.Background(), croneng.AddSpec{Spec: "@daily", Prompt: command, Kind: kind, Enabled: true, Machine: on}, actorOperator, surfaceTUI)
		var place jobPlaceError
		if err == nil || err.Error() != want || errors.As(err, &place) != own {
			t.Errorf("%s on %s: %v, want %q", kind, on, err, want)
		}
	}
	refused("nobody", "", "uptime", `no machine "nobody" in this fleet (tenant fleet list)`, false)
	refused(old.id, "", "uptime", "old1 is revoked", false)
	refused("new1", "", "uptime", "new1 waits for the operator to confirm it on the master", false)
	refused("web1", croneng.KindPrompt, "say hi", "a job on another machine runs a command there, since only this computer has a model to ask: make it a command", true)
	refused("web1", "", long, "the command is 8189 bytes; a job on another machine takes at most 8188. Put the script in a file on that machine and run the file", true)
	refused("web1", "", destructive(), "the command looks destructive ("+reason+"): a scheduled job does not run it", true)
	refused("ro1", "", "uptime", "ro1 lets its master run no commands (its ceiling is no-exec), so a job there would never run. The ceiling is set on the machine itself", true)
	if n := len(l.m.engine.List()); n != 0 {
		t.Fatalf("%d refused jobs were added", n)
	}
	for range 16 {
		l.add("uptime")
	}
	refused("web1", "", "uptime", "web1 already has 16 scheduled jobs, the most one machine takes", true)
}

func TestAnOlderMachineIsNotPlaced(t *testing.T) {
	l := newMachineJobsLab(t)
	l.ch.start(t, &labTools{})
	l.awaitOnline()
	l.pass()
	if n := l.count(fleet.JobsNotPlaced); n != 0 {
		t.Errorf("a machine with no job logs %d problems", n)
	}
	l.add("uptime")
	l.pass()
	l.pass()
	logged := l.ev.matching(fleet.JobsNotPlaced, "")
	if len(logged) != 1 || eventField(logged[0], "why").Text() != "its Tenant is from before jobs on machines: update it" {
		t.Errorf("the log has %+v", logged)
	}
	if exists(filepath.Join(l.ch.dir, "child-jobs.json")) {
		t.Error("the older machine holds a job file")
	}
}

func TestAMachineJobThatCannotBeSentDoesNotStallTheRest(t *testing.T) {
	l := newMachineJobsLab(t)
	l.up()
	l.add("uptime")
	if _, err := l.m.engine.Add(croneng.AddSpec{Name: "broken", Spec: "@daily", Prompt: "echo \x00", Kind: croneng.KindShell, Enabled: true, Machine: l.ch.id}); err != nil {
		t.Fatal(err)
	}
	l.pass()
	l.pass()
	l.enabled(true)
	logged := l.ev.matching(fleet.JobsNotPlaced, "")
	if len(logged) != 1 || eventField(logged[0], "why").Text() != "job broken: fleet: a job's command is 1 to 8188 bytes of text" {
		t.Errorf("the log has %+v", logged)
	}
	l.ev.clear()
	var last croneng.Job
	for range fleet.MaxMachineJobs {
		var err error
		if last, err = l.m.engine.Add(croneng.AddSpec{Name: "extra", Spec: "@daily", Prompt: "uptime", Kind: croneng.KindShell, Enabled: true, Machine: l.ch.id}); err != nil {
			t.Fatal(err)
		}
	}
	l.pass()
	if n := len(l.file().Jobs); n != fleet.MaxMachineJobs {
		t.Errorf("the machine holds %d jobs, want the %d it takes", n, fleet.MaxMachineJobs)
	}
	logged = l.ev.matching(fleet.JobsNotPlaced, "")
	if len(logged) != 1 || eventField(logged[0], "why").Text() != "job extra: the machine already has 16 scheduled jobs, the most one takes" {
		t.Errorf("for one job too many the log has %+v", logged)
	}
	if _, err := l.m.removeJob(context.Background(), last.ID, actorOperator, surfaceTUI); err != nil {
		t.Fatal(err)
	}
	l.pass()
	if left := l.m.jobs.liveOf(l.ch.id).left; len(left) != 1 {
		t.Errorf("with one job fewer, left out: %v", left)
	}
}

func (l *machineJobsLab) refusedRun(id, want string, own bool) {
	l.t.Helper()
	for path, run := range map[string]func() error{
		"terminal": func() error { return tuiCron{l.m}.RunNow(id) },
		"webhook":  func() error { return dashCron{l.m}.Trigger(id, "") },
		"agent": func() error {
			j, err := l.m.job(id)
			if err != nil {
				return err
			}
			_, err = l.m.RunJobNow(context.Background(), cronView(j))
			return err
		},
	} {
		if err := run(); err == nil || err.Error() != want {
			l.t.Errorf("%s: %v, want %q", path, err, want)
		}
	}
	err := dashCron{l.m}.RunNow(id, false)
	var plain dashboard.PlainError
	if errors.As(err, &plain) != own {
		l.t.Errorf("the page got %T %v, want its own sentence %v", err, err, own)
	}
	if shown := strings.ToUpper(want[:1]) + want[1:] + "."; own && string(plain) != shown {
		l.t.Errorf("the page shows %q, want %q", plain, shown)
	}
}

func TestMachineJobRunsNow(t *testing.T) {
	l := newMachineJobsLab(t)
	l.up()
	j := l.add(say("now"))
	seen := cronView(j)
	for i, run := range []func() error{
		func() error { return dashCron{l.m}.RunNow(j.ID, false) },
		func() error { return tuiCron{l.m}.RunNow(j.ID) },
		func() error { return dashCron{l.m}.Trigger(j.ID, "") },
		func() error {
			said, err := l.m.RunJobNow(context.Background(), seen)
			if want := "running on web1: its result arrives with the machine's next report"; err == nil && said != want {
				t.Errorf("the agent is told %q, want %q", said, want)
			}
			return err
		},
	} {
		if err := run(); err != nil {
			t.Fatalf("path %d: %v", i, err)
		}
		eventually(t, "the run is recorded", func() bool {
			l.pass()
			return len(l.m.engine.History()) == i+1
		})
		if r := l.m.engine.History()[i]; !r.OK || r.Machine != l.ch.id || !strings.Contains(r.Summary, "\nnow\n") {
			t.Errorf("path %d: %+v", i, r)
		}
	}
	ran := l.ev.matching(croneng.MachineRun, "")
	if len(ran) != 4 {
		t.Fatalf("%d runs are logged, want 4", len(ran))
	}
	for _, e := range ran {
		if eventField(e, "manual").Text() != "true" {
			t.Errorf("a run now is logged as %s", fields(e))
		}
	}
	if err := l.m.runAsyncWith(j.ID, "payload"); !errors.Is(err, errPayloadNeedsSafeJob) {
		t.Errorf("a payload for a command: %v", err)
	}
	seen.Prompt = say("another")
	if _, err := l.m.RunJobNow(context.Background(), seen); !errors.Is(err, errCronJobMoved) {
		t.Errorf("a job that changed since it was approved: %v", err)
	}
	if err := l.m.runAsync("nope"); err == nil || err.Error() != `no job with id "nope"` {
		t.Errorf("no such job: %v", err)
	}
}

func TestRunNowOnAnOfflineMachineSaysSo(t *testing.T) {
	l := newMachineJobsLab(t)
	j := l.add("uptime")
	l.refusedRun(j.ID, "web1 is offline, so the job was not started. It still runs there on its schedule", true)
	l.must("pause", "web1")
	l.refusedRun(j.ID, "web1 is paused, so the job was not started", true)
	l.must("resume", "web1")
	l.must("revoke", "web1", "--keep-scheme")
	l.refusedRun(j.ID, "web1 did not start the job: fleet: the machine is revoked", false)
	l.m.jobs.o.mgr = func() *fleet.Manager { return nil }
	noLinks := "this Tenant does not hold the fleet's links, so the job was not started from here"
	l.refusedRun(j.ID, noLinks, true)
	l.m.jobs = nil
	l.refusedRun(j.ID, noLinks, true)
}

func TestRunNowOnAnOlderMachineSaysSo(t *testing.T) {
	l := newMachineJobsLab(t)
	l.ch.start(t, &labTools{})
	l.awaitOnline()
	j := l.add("uptime")
	l.refusedRun(j.ID, "web1 runs a Tenant from before jobs on machines: update it first", true)
}

func TestRunNowOnAMachinePausedThereSaysSo(t *testing.T) {
	l := newMachineJobsLab(t)
	l.up()
	j := l.add("uptime")
	if err := fleet.SetPaused(l.ch.dir, true); err != nil {
		t.Fatal(err)
	}
	l.refusedRun(j.ID, "web1 did not start the job: it is paused on the machine itself, or its Tenant is stopping", true)
	l.pass()
	if h := l.m.engine.History(); len(h) != 0 {
		t.Errorf("the paused machine ran %+v", h)
	}
}

func TestRunNowIsRefusedWhileTheSwitchIsOff(t *testing.T) {
	l := newMachineJobsLab(t)
	l.up()
	j := l.add(say("never"))
	if err := l.m.SetExec(false, surfaceTUI); err != nil {
		t.Fatal(err)
	}
	l.refusedRun(j.ID, "scheduled jobs may not make changes, so it was not started: turn that on first", true)
	if err := l.m.SetExec(true, surfaceTUI); err != nil {
		t.Fatal(err)
	}
	if err := l.m.setPerm(j.ID, cronPermCategory+catExec, []string{"deny"}, surfaceTUI); err != nil {
		t.Fatal(err)
	}
	l.refusedRun(j.ID, "Run commands is Deny for this job, so it was not started", true)
	if f := l.file(); len(f.Jobs)+len(f.Runs) != 0 {
		t.Errorf("a refused run reached the machine: %+v", f)
	}
}

func TestRunNowSaysWhenTheOutcomeIsUnknown(t *testing.T) {
	want := "the link to web1 dropped as the job was being started: it may have started, and its result arrives when the machine next reports"
	for _, err := range []error{fleet.ErrOutcomeUnknown, context.DeadlineExceeded, context.Canceled} {
		if got := jobNotStarted("web1", err); got != jobPlaceError(want) {
			t.Errorf("%v: %v", err, got)
		}
	}
}

func TestRemovingAMachineRemovesItsJobs(t *testing.T) {
	for name, leave := range map[string][]string{
		"remove":            {"remove", "web1", "--yes"},
		"revoke and delete": {"revoke", "web1", "--delete-scheme"},
	} {
		t.Run(name, func(t *testing.T) {
			l := newMachineJobsLab(t)
			j := l.add("uptime")
			here, err := l.m.engine.Add(croneng.AddSpec{Name: "here", Spec: "@daily", Prompt: "say hi", Enabled: true})
			if err != nil {
				t.Fatal(err)
			}
			l.pass()
			if n := len(l.m.engine.List()); n != 2 {
				t.Fatalf("%d jobs before the machine leaves, want 2", n)
			}
			l.must(leave...)
			l.pass()
			if left := l.m.engine.List(); len(left) != 1 || left[0].ID != here.ID {
				t.Errorf("the jobs left: %+v", left)
			}
			if r := recordsOf(l.ev, catalog.ScheduledJobRemoved); len(r) != 1 || !hasRecord(r, "tenant@fleet", "id="+j.ID) {
				t.Errorf("the Security log has %q", r)
			}
			gone := l.ev.matching(croneng.MachineJobGone, "")
			if len(gone) != 1 || eventField(gone[0], "job").Text() != "export" || eventField(gone[0], "machine").Text() != l.ch.id {
				t.Errorf("the cron log has %+v", gone)
			}
			l.pass()
			if n := l.count(croneng.MachineJobGone); n != 1 {
				t.Errorf("a second pass logs the removal again: %d", n)
			}
		})
	}
}

func TestARevokedMachineKeepsItsJobs(t *testing.T) {
	l := newMachineJobsLab(t)
	j := l.add("uptime")
	l.must("revoke", "web1", "--keep-scheme")
	l.pass()
	if left := l.m.engine.List(); len(left) != 1 || left[0].ID != j.ID || !left[0].Enabled {
		t.Errorf("the jobs left: %+v", left)
	}
}

func TestMachineJobsStayWhileTheFleetCannotBeRead(t *testing.T) {
	l := newMachineJobsLab(t)
	l.add("uptime")
	path := filepath.Join(l.cfg, "fleet.json")
	if !exists(path) {
		t.Fatal("the fleet's file is not where this test looks")
	}
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	l.pass()
	if n := len(l.m.engine.List()); n != 1 {
		t.Errorf("%d jobs are left, want 1", n)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	fresh := fleet.Open(l.cfg)
	l.m.jobs.o.store = func() *fleet.Store { return fresh }
	l.pass()
	if n := len(l.m.engine.List()); n != 1 {
		t.Errorf("after a start without the fleet's file %d jobs are left, want 1", n)
	}
}

func TestAJobRemovedAfterALostAnswerLeavesItsMachine(t *testing.T) {
	l := newMachineJobsLab(t)
	now, stall, release := l.stalling()
	l.down = l.serve(l.ch, now)
	t.Cleanup(release)
	l.pass()
	j := l.add("uptime")
	l.m.jobs.limit = 300 * time.Millisecond
	stall()
	l.pass()
	release()
	eventually(t, "the machine keeps the job whose answer came too late", func() bool { return len(l.file().Jobs) == 1 })
	l.m.jobs.limit = fleetJobsLimit
	if got := l.m.jobs.liveOf(l.ch.id).problem; got != "it did not answer in time" {
		t.Errorf("the problem is %q", got)
	}
	if _, err := l.m.removeJob(context.Background(), j.ID, actorOperator, surfaceTUI); err != nil {
		t.Fatal(err)
	}
	l.pass()
	if f := l.file(); len(f.Jobs) != 0 {
		t.Errorf("the machine still runs the removed job: %+v", f.Jobs)
	}
}

func TestASlowMachineHoldsUpNoOther(t *testing.T) {
	l := newMachineJobsLab(t)
	now, stall, release := l.stalling()
	l.down = l.serve(l.ch, now)
	other := l.machine("web2", false)
	l.serve(other, l.now)
	t.Cleanup(release)
	slow := l.add("uptime")
	l.pass()
	if _, err := l.m.addJob(context.Background(), croneng.AddSpec{Name: "second", Spec: "@daily", Prompt: "uptime", Enabled: true, Machine: "web2"}, actorOperator, surfaceTUI); err != nil {
		t.Fatal(err)
	}
	l.m.jobs.limit = time.Minute
	stall()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		l.m.jobs.run(ctx, time.Hour)
	}()
	eventually(t, "the other machine takes its job", func() bool { return len(l.fileOf(other).Jobs) == 1 })
	if err := l.m.SetExec(false, surfaceTUI); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the other machine is told of the switch", func() bool {
		f := l.fileOf(other)
		return len(f.Jobs) == 1 && !f.Jobs[0].Enabled
	})
	cancel()
	<-done

	if err := l.m.SetExec(true, surfaceTUI); err != nil {
		t.Fatal(err)
	}
	l.m.jobs.limit = 300 * time.Millisecond
	turn := l.m.jobs.turnOf(l.ch.id)
	if err := turn.take(context.Background()); err != nil {
		t.Fatal(err)
	}
	want := "web1 is still answering an earlier request, so the job was not started"
	if err := l.m.runAsync(slow.ID); err == nil || err.Error() != want {
		t.Errorf("behind another request: %v, want %q", err, want)
	}
	turn.done()
	from := time.Now()
	if err := l.m.runAsync(slow.ID); err == nil || !strings.Contains(err.Error(), "it may have started") {
		t.Errorf("a machine that does not answer: %v", err)
	}
	if took := time.Since(from); took > fleetJobsLimit {
		t.Errorf("run now came back after %s", took)
	}
}

func TestRunNowTwiceSaysOnlyThatItRuns(t *testing.T) {
	l := newMachineJobsLab(t)
	l.up()
	command := "sleep 2"
	if runtime.GOOS == "windows" {
		command = "Start-Sleep 2"
	}
	seen := cronView(l.add(command))
	for range 2 {
		if said, err := l.m.RunJobNow(context.Background(), seen); err != nil || !strings.HasPrefix(said, "running on web1: ") {
			t.Errorf("told %q, %v", said, err)
		}
	}
	l.awaitResults(1)
}

func TestAPromptJobOnAMachineSaysWhyItDoesNotRun(t *testing.T) {
	l := newMachineJobsLab(t)
	l.up()
	l.m.engine = croneng.NewEngine([]croneng.JobDef{{ID: "typed", Spec: "@daily", Prompt: "say hi", Enabled: true, Machine: l.ch.id}}, nil, nil)
	l.m.engine.SetDefaults(croneng.Defaults{Modes: map[string]string{catExec: croneng.ModeAllow}})
	l.m.jobs = newFleetJobs(l.m.engine, l.m.ExecEnabled, l.options(t.TempDir()))
	why := "job typed: a job on a fleet machine is a shell job"
	if err := l.m.runAsync("typed"); err == nil || err.Error() != "web1 did not start the job: "+why {
		t.Errorf("run now: %v", err)
	}
	l.pass()
	if logged := l.ev.matching(fleet.JobsNotPlaced, ""); len(logged) != 1 || eventField(logged[0], "why").Text() != why {
		t.Errorf("the log has %+v", logged)
	}
}

func TestAHandWrittenMachineIsNotRemoved(t *testing.T) {
	l := newMachineJobsLab(t)
	if _, err := l.m.engine.Add(croneng.AddSpec{Name: "typed", Spec: "@daily", Prompt: "uptime", Kind: croneng.KindShell, Enabled: true, Machine: "mac-studio"}); err != nil {
		t.Fatal(err)
	}
	l.pass()
	if left := l.m.engine.List(); len(left) != 1 || left[0].Machine != "mac-studio" {
		t.Errorf("the jobs left: %+v", left)
	}
}

func TestAProcessWithoutTheFleetRemovesNoJob(t *testing.T) {
	l := newMachineJobsLab(t)
	j := l.add("uptime")
	saves := 0
	defs := []croneng.JobDef{{ID: j.ID, Name: j.Name, Spec: j.Spec, Prompt: j.Prompt, Enabled: true, Kind: croneng.KindShell, Machine: j.Machine}}
	other := croneng.NewEngine(defs, nil, func([]croneng.JobDef) error { saves++; return nil })
	o := l.options(t.TempDir())
	o.mgr = func() *fleet.Manager { return nil }
	l.must("revoke", "web1", "--delete-scheme")
	newFleetJobs(other, l.m.ExecEnabled, o).pass(context.Background())
	if n := len(other.List()); n != 1 || saves != 0 {
		t.Errorf("%d jobs are left after %d saves, want 1 and 0", n, saves)
	}
	o.mgr = fleetManager
	newFleetJobs(other, l.m.ExecEnabled, o).pass(context.Background())
	if n := len(other.List()); n != 0 || saves != 1 {
		t.Errorf("with the fleet's links: %d jobs are left after %d saves, want 0 and 1", n, saves)
	}
}
