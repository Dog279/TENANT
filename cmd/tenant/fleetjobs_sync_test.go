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
	"sync/atomic"
	"testing"
	"time"

	croneng "tenant/internal/cron"
	"tenant/internal/fleet"
	"tenant/internal/logs/event"
	"tenant/internal/plugins/osys"
)

type machineJobsLab struct {
	*fleetLab
	ch    labChild
	clock atomic.Int64
	m     *cronManager
	ev    *channelEvents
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
	home, err := os.UserHomeDir()
	if err == nil {
		err = os.MkdirAll(home, 0o700)
	}
	if err != nil {
		l.t.Fatal(err)
	}
	audit, err := fleet.OpenAudit(l.ch.dir, nil)
	if err != nil {
		l.t.Fatal(err)
	}
	gate := fleet.NewGate(l.ch.dir, audit, childRunsCommand)
	cfg := childJobsConfig(l.ch.dir, gate, audit, quietLog)
	cfg.Now = func() time.Time { return time.Unix(0, l.clock.Load()) }
	ctx, cancel := context.WithCancel(context.Background())
	jobs := fleet.StartJobs(ctx, cfg)
	client, err := fleet.NewClient(fleet.ClientConfig{Dir: l.ch.dir, Tools: gate.Tools(&labTools{}), Version: "test", User: "svc", Jobs: jobs, Log: quietLog})
	if err != nil {
		cancel()
		l.t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = client.Run(ctx)
	}()
	l.t.Cleanup(func() {
		cancel()
		<-done
		jobs.Wait()
		_ = audit.Close()
	})
	l.awaitOnline()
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

func (l *machineJobsLab) file() (f machineJobsFile) {
	b, err := os.ReadFile(fleet.ChildJobsPath(l.ch.dir))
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
}
