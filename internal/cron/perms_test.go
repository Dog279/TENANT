package cron

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"tenant/internal/logs/event/eventtest"
)

func testDefaults() Defaults {
	return Defaults{
		Exec:  true,
		Fleet: []string{"group:lab", "m1"},
		Modes: map[string]string{"write": ModeAllow, "send": ModeDeny, "web": ModeAllow},
	}
}

type savedJobs struct {
	saves int
	defs  []JobDef
	err   error
}

func (s *savedJobs) save(defs []JobDef) error {
	if s.err != nil {
		return s.err
	}
	s.saves++
	s.defs = slices.Clone(defs)
	return nil
}

func (s *savedJobs) job(t *testing.T, id string) JobDef {
	t.Helper()
	i := slices.IndexFunc(s.defs, func(d JobDef) bool { return d.ID == id })
	if i < 0 {
		t.Fatalf("job %s was not saved: %+v", id, s.defs)
	}
	return s.defs[i]
}

func listed(t *testing.T, e *Engine, id string) Job {
	t.Helper()
	jobs := e.List()
	i := slices.IndexFunc(jobs, func(j Job) bool { return j.ID == id })
	if i < 0 {
		t.Fatalf("job %s is not listed: %+v", id, jobs)
	}
	return jobs[i]
}

func mustAdd(t *testing.T, e *Engine, spec AddSpec) Job {
	t.Helper()
	spec.Spec, spec.Prompt = "@every 1h", "look"
	j, err := e.Add(spec)
	if err != nil {
		t.Fatal(err)
	}
	return j
}

func wantInForce(t *testing.T, what string, j Job, exec bool, fleet []string, modes map[string]string) {
	t.Helper()
	if j.Exec != exec || !slices.Equal(j.Fleet, fleet) || !maps.Equal(j.Modes, modes) {
		t.Errorf("%s: exec %v, fleet %v, modes %v; want %v, %v, %v", what, j.Exec, j.Fleet, j.Modes, exec, fleet, modes)
	}
}

func wantError(t *testing.T, what string, err error, want string) {
	t.Helper()
	if err == nil || err.Error() != want {
		t.Errorf("%s: error %v, want %q", what, err, want)
	}
}

func TestJobOnTheDefaultsFollowsThem(t *testing.T) {
	var ran Job
	var store savedJobs
	e, _ := newTestEngine(func(_ context.Context, j Job) (string, string, error) { ran = j; return "", "", nil }, store.save)
	def := testDefaults()
	e.SetDefaults(def)
	j := mustAdd(t, e, AddSpec{Enabled: true, Exec: true, Fleet: []string{"m9"}, UseDefault: []string{SettingFleet, SettingExec}})
	if _, err := e.RunNow(context.Background(), j.ID); err != nil {
		t.Fatal(err)
	}
	wantInForce(t, "added", j, true, def.Fleet, def.Modes)
	wantInForce(t, "listed", listed(t, e, j.ID), true, def.Fleet, def.Modes)
	wantInForce(t, "ran", ran, true, def.Fleet, def.Modes)
	if d := store.job(t, j.ID); d.Exec || d.Fleet != nil || !slices.Equal(d.UseDefault, []string{SettingExec, SettingFleet}) {
		t.Errorf("stored %+v, want neither execute nor machines", d)
	}
	def.Fleet[0], def.Modes["write"] = "m8", ModeDeny
	got := e.Defaults()
	got.Fleet[0], got.Modes["web"] = "m7", ModeDeny
	want := testDefaults()
	wantInForce(t, "after the caller changed its own copies", listed(t, e, j.ID), true, want.Fleet, want.Modes)
}

func TestJobWithItsOwnSettingsKeepsThem(t *testing.T) {
	e, _ := newTestEngine(nil, nil)
	def := testDefaults()
	def.Exec = false
	e.SetDefaults(def)
	j := mustAdd(t, e, AddSpec{Exec: true, Fleet: []string{"m2"}, Permissions: map[string]string{"send": ModeAllow}})
	wantInForce(t, "own settings", j, true, []string{"m2"}, map[string]string{"write": ModeAllow, "send": ModeAllow, "web": ModeAllow})
	if j.UsesDefault(SettingExec) || j.UsesDefault(SettingFleet) {
		t.Errorf("a job with its own settings says it uses the defaults: %v", j.UseDefault)
	}
}

func TestADefaultChangeMovesOnlyItsFollowers(t *testing.T) {
	var store savedJobs
	e, _ := newTestEngine(nil, store.save)
	e.SetDefaults(testDefaults())
	follower := mustAdd(t, e, AddSpec{Name: "follower", Enabled: true, UseDefault: []string{SettingExec, SettingFleet}})
	own := mustAdd(t, e, AddSpec{Name: "own", Enabled: true, Exec: true, Fleet: []string{"m2"},
		Permissions: map[string]string{"write": ModeAllow, "send": ModeAllow, "web": ModeDeny}})
	saves := store.saves
	for _, change := range []struct {
		what  string
		apply func(*Defaults)
	}{
		{"execute", func(d *Defaults) { d.Exec = false }},
		{"machines", func(d *Defaults) { d.Fleet = []string{"m5"} }},
		{"a kind of action", func(d *Defaults) { d.Modes["write"] = ModeDeny }},
	} {
		def := e.Defaults()
		change.apply(&def)
		e.SetDefaults(def)
		got := listed(t, e, follower.ID)
		wantInForce(t, "the follower after "+change.what, got, def.Exec, def.Fleet, def.Modes)
		if !got.NextRun.Equal(follower.NextRun) {
			t.Errorf("%s moved the follower's next run to %v", change.what, got.NextRun)
		}
		if got := listed(t, e, own.ID); !reflect.DeepEqual(got, own) {
			t.Errorf("%s changed the other job:\n got %+v\nwant %+v", change.what, got, own)
		}
	}
	if store.saves != saves {
		t.Errorf("SetDefaults saved the jobs %d times", store.saves-saves)
	}
}

func TestOldJobsStayTheirOwn(t *testing.T) {
	e := NewEngine([]JobDef{
		{ID: "safe", Spec: "@daily", Prompt: "p"},
		{ID: "exec", Spec: "@daily", Prompt: "p", Exec: true, Fleet: []string{"m3"}},
	}, nil, nil)
	open := testDefaults()
	for _, def := range []Defaults{{}, open, {Modes: open.Modes}} {
		e.SetDefaults(def)
		wantInForce(t, "safe", listed(t, e, "safe"), false, nil, def.Modes)
		wantInForce(t, "exec", listed(t, e, "exec"), true, []string{"m3"}, def.Modes)
	}
}

func TestResolveClosesOnWhatItCannotRead(t *testing.T) {
	d := JobDef{
		UseDefault:  []string{"everything"},
		Permissions: map[string]string{"write": "ask", "web": "Allow", "sandbox": "ask", "moon": ModeAllow},
	}
	def := Defaults{Exec: true, Fleet: []string{"m1"}, Modes: map[string]string{
		"write": ModeAllow, "web": ModeAllow, "send": "alow", "egress": "ask", "exec": ModeAllow,
	}}
	got, modes := d.resolved(def)
	if got.Exec || got.Fleet != nil {
		t.Errorf("an unknown use_default opened the job: %+v", got)
	}
	want := map[string]string{"write": ModeDeny, "web": ModeDeny, "send": ModeDeny, "egress": ModeDeny, "exec": ModeAllow}
	if !maps.Equal(modes, want) {
		t.Errorf("modes %v, want %v", modes, want)
	}

	d = JobDef{Exec: true, Fleet: []string{"m2"}, UseDefault: []string{SettingExec, SettingFleet}, Permissions: map[string]string{"write": ModeAllow}}
	e := NewEngine([]JobDef{{ID: "x", Spec: "@daily", Prompt: "p", Exec: d.Exec, Fleet: d.Fleet, UseDefault: d.UseDefault, Permissions: d.Permissions}}, nil, nil)
	wantInForce(t, "an engine never given defaults", listed(t, e, "x"), false, nil, nil)
}

func TestUpdateChangesAJob(t *testing.T) {
	var store savedJobs
	e, clk := newTestEngine(func(context.Context, Job) (string, string, error) { return "ok", "", nil }, store.save)
	e.SetDefaults(testDefaults())
	before := mustAdd(t, e, AddSpec{Name: "old", Enabled: true, Fleet: []string{"m2"}, Permissions: map[string]string{"write": ModeAllow}})
	handedOut := listed(t, e, before.ID)
	clk.set(clk.now().Add(10 * time.Minute))
	saves := store.saves

	got, err := e.Update(before.ID, func(d *JobDef) error {
		d.Permissions["write"] = ModeDeny
		d.Fleet[0] = "m4"
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	wantInForce(t, "after a permissions change", got, false, []string{"m4"}, map[string]string{"write": ModeDeny, "send": ModeDeny, "web": ModeAllow})
	if !got.NextRun.Equal(before.NextRun) {
		t.Errorf("a permissions change moved the next run from %v to %v", before.NextRun, got.NextRun)
	}
	if !reflect.DeepEqual(handedOut, before) {
		t.Errorf("a job handed out earlier changed:\n got %+v\nwant %+v", handedOut, before)
	}

	got, err = e.Update(before.ID, func(d *JobDef) error {
		*d = JobDef{
			ID: "other", Kind: KindShell, Enabled: false,
			Name: " new ", Prompt: " do it ", Spec: "@every 2h", TZ: " UTC ",
			Exec: true, Fleet: []string{"m6", "m5", "m6"}, UseDefault: []string{SettingFleet, SettingExec, SettingFleet},
			Permissions: map[string]string{},
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	want := JobDef{ID: before.ID, Kind: KindPrompt, Enabled: true, Name: "new", Prompt: "do it", Spec: "@every 2h", TZ: "UTC",
		UseDefault: []string{SettingExec, SettingFleet}}
	if d := store.job(t, before.ID); !reflect.DeepEqual(d, want) {
		t.Errorf("stored %+v\nwant   %+v", d, want)
	}
	if due := clk.now().Add(2 * time.Hour); !got.NextRun.Equal(due) {
		t.Errorf("a new schedule gives the next run %v, want %v", got.NextRun, due)
	}
	if store.saves != saves+2 {
		t.Errorf("two changes saved %d times", store.saves-saves)
	}
	if rec, err := e.RunNow(context.Background(), before.ID); err != nil || !rec.OK || rec.Name != "new" {
		t.Errorf("the edited job ran as %+v, %v", rec, err)
	}

	got, err = e.SetFleet(before.ID, []string{"m7"})
	if err != nil || !slices.Equal(got.Fleet, []string{"m7"}) || !slices.Equal(got.UseDefault, []string{SettingExec}) {
		t.Errorf("SetFleet on a job that followed the default: fleet %v, use_default %v, %v", got.Fleet, got.UseDefault, err)
	}
}

func TestUpdateReschedulesForANewTimezone(t *testing.T) {
	e, _ := newTestEngine(nil, nil)
	j, err := e.Add(AddSpec{Spec: "0 9 * * *", Prompt: "p", Enabled: true, TZ: "Asia/Tokyo"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := e.Update(j.ID, func(d *JobDef) error { d.TZ = "UTC"; return nil })
	if err != nil || got.NextRun.Equal(j.NextRun) || got.NextRun.UTC().Hour() != 9 {
		t.Errorf("next run %v (was %v), %v", got.NextRun, j.NextRun, err)
	}
}

func TestUpdate(t *testing.T) {
	const tooMany = "cron: a job reaches at most 64 fleet machines, each named by its id"
	var store savedJobs
	e, clk := newTestEngine(nil, store.save)
	e.SetDefaults(testDefaults())
	j := mustAdd(t, e, AddSpec{Name: "a", Enabled: true, Fleet: []string{"m2"}, Permissions: map[string]string{"web": ModeDeny}})
	shell := mustAdd(t, e, AddSpec{Name: "sh", Kind: KindShell})
	clk.set(clk.now().Add(time.Minute))
	saves, all := store.saves, e.List()

	numbered := func(n int) (ids []string, perms map[string]string) {
		perms = map[string]string{}
		for i := range n {
			ids = append(ids, fmt.Sprintf("m%d", i))
			perms[fmt.Sprintf("k%d", i)] = ModeAllow
		}
		return ids, perms
	}
	machines, _ := numbered(65)
	_, kinds := numbered(17)
	perm := func(kind, mode string) func(*JobDef) error {
		return func(d *JobDef) error { d.Permissions = map[string]string{kind: mode}; return nil }
	}
	_, badSpec := Parse("nonsense")
	_, badZone := time.LoadLocation("Mars/Phobos")
	for _, c := range []struct {
		what, id string
		edit     func(*JobDef) error
		want     string
	}{
		{"an unknown id", "nope", func(*JobDef) error { return nil }, `cron: no job with id "nope"`},
		{"the callback's error", j.ID, func(d *JobDef) error { d.Name = "b"; d.Permissions["web"] = ModeAllow; return errors.New("stop") }, "stop"},
		{"an empty prompt", j.ID, func(d *JobDef) error { d.Prompt = "  "; return nil }, "cron: job prompt/command is required"},
		{"a bad schedule", j.ID, func(d *JobDef) error { d.Spec = "nonsense"; return nil }, badSpec.Error()},
		{"a bad zone", j.ID, func(d *JobDef) error { d.TZ = "Mars/Phobos"; return nil }, `cron: bad timezone "Mars/Phobos": ` + badZone.Error()},
		{"too many machines", j.ID, func(d *JobDef) error { d.Fleet = machines; return nil }, tooMany},
		{"an empty machine", j.ID, func(d *JobDef) error { d.Fleet = []string{""}; return nil }, tooMany},
		{"a long machine", j.ID, func(d *JobDef) error { d.Fleet = []string{strings.Repeat("m", 81)}; return nil }, tooMany},
		{"an unknown setting", j.ID, func(d *JobDef) error { d.UseDefault = []string{"x"}; return nil },
			`cron: "x" is not a setting a job takes from the defaults (exec or fleet)`},
		{"a shell job on a default", shell.ID, func(d *JobDef) error { d.UseDefault = []string{SettingExec}; return nil },
			"cron: a shell job takes no exec or fleet setting from the defaults"},
		{"ask", j.ID, perm("write", "ask"), `cron: write is "ask", not allow or deny`},
		{"too many kinds", j.ID, func(d *JobDef) error { d.Permissions = kinds; return nil },
			"cron: a job has at most 16 settings of its own for kinds of action"},
		{"an unnamed kind", j.ID, perm("", ModeAllow), "cron: a kind of action is named in 1 to 32 bytes"},
		{"a long kind", j.ID, perm(strings.Repeat("k", 33), ModeAllow), "cron: a kind of action is named in 1 to 32 bytes"},
	} {
		_, err := e.Update(c.id, c.edit)
		wantError(t, c.what, err, c.want)
	}
	store.err = errors.New("disk full")
	_, err := e.Update(j.ID, func(d *JobDef) error {
		d.Name, d.Spec, d.TZ, d.Exec, d.Fleet, d.Permissions["web"] = "b", "@every 5h", "UTC", true, nil, ModeAllow
		return nil
	})
	wantError(t, "a failed save", err, "disk full")
	if got := e.List(); !reflect.DeepEqual(got, all) {
		t.Errorf("a refused change left a mark:\n got %+v\nwant %+v", got, all)
	}
	if store.saves != saves {
		t.Errorf("a refused change was saved %d times", store.saves-saves)
	}
}

func TestUpdateLeavesTheMachineAsItWas(t *testing.T) {
	var store savedJobs
	e, _ := newTestEngine(nil, store.save)
	j := mustAdd(t, e, AddSpec{Name: "far", Kind: KindShell, Enabled: true, Machine: " m1 "})
	for _, machine := range []string{"m2", ""} {
		got, err := e.Update(j.ID, func(d *JobDef) error { d.Name, d.Spec, d.Machine = "farther", "@every 2h", machine; return nil })
		if err != nil || got.Name != "farther" || got.Machine != "m1" || !got.NextRun.IsZero() || store.job(t, j.ID).Machine != "m1" {
			t.Errorf("an edit that names machine %q gives %+v, err %v; want it still on m1, not due here", machine, got, err)
		}
	}
}

func TestSettingsAtTheirLimitsAreTaken(t *testing.T) {
	e, _ := newTestEngine(nil, nil)
	spec := AddSpec{Permissions: map[string]string{strings.Repeat("k", 32): ModeDeny}, Fleet: []string{strings.Repeat("m", 80)}}
	for i := range 15 {
		spec.Permissions[fmt.Sprintf("k%d", i)] = ModeAllow
	}
	for i := range 63 {
		spec.Fleet = append(spec.Fleet, fmt.Sprintf("m%d", i))
	}
	if j := mustAdd(t, e, spec); len(j.Permissions) != 16 || len(j.Fleet) != 64 {
		t.Errorf("kept %d kinds and %d machines, want 16 and 64", len(j.Permissions), len(j.Fleet))
	}
}

func TestTheLogSaysWhichJobsRunCommands(t *testing.T) {
	c := eventtest.Capture(t)
	e, _ := newTestEngine(nil, nil)
	for _, spec := range []AddSpec{{Name: "reads"}, {Name: "changes", Exec: true}, {Name: "command", Kind: KindShell}, {Name: "there", Kind: KindShell, Machine: "m1"}} {
		mustAdd(t, e, spec)
	}
	got := map[string]string{}
	for _, ev := range c.Events() {
		fields := map[string]string{}
		for _, f := range ev.Data {
			fields[f.Key] = fmt.Sprint(f.Value)
		}
		if ev.Provider == "cron" {
			got[fields["job"]] = fields["exec"]
		}
	}
	if want := map[string]string{"reads": "false", "changes": "true", "command": "true", "there": "true"}; !maps.Equal(got, want) {
		t.Errorf("exec in the log = %v, want %v", got, want)
	}
}

func TestAddTakesSettings(t *testing.T) {
	var store savedJobs
	c := eventtest.Capture(t)
	e, _ := newTestEngine(nil, store.save)
	e.SetDefaults(testDefaults())
	own := map[string]string{"send": ModeAllow}
	j := mustAdd(t, e, AddSpec{Name: "a", Fleet: []string{"m2", "m1", "m2"}, UseDefault: []string{SettingExec, SettingExec}, Permissions: own})
	own["send"] = ModeDeny
	d := store.job(t, j.ID)
	if store.saves != 1 || !slices.Equal(d.Fleet, []string{"m1", "m2"}) || !slices.Equal(d.UseDefault, []string{SettingExec}) ||
		!maps.Equal(d.Permissions, map[string]string{"send": ModeAllow}) {
		t.Errorf("%d saves, stored %+v", store.saves, d)
	}
	added := false
	for _, ev := range c.Events() {
		for _, f := range ev.Data {
			added = added || (ev.Provider == "cron" && f.Key == "exec" && fmt.Sprint(f.Value) == "true")
		}
	}
	if !added {
		t.Errorf("the log of the added job does not hold the execute in force: %+v", c.Events())
	}
	plain := mustAdd(t, e, AddSpec{Name: "b", Fleet: []string{}, UseDefault: []string{}, Permissions: map[string]string{}})
	if d := store.job(t, plain.ID); d.Fleet != nil || d.UseDefault != nil || d.Permissions != nil {
		t.Errorf("empty settings are stored as %#v", d)
	}
	_, err := e.Add(AddSpec{Spec: "@daily", Prompt: "ls", Kind: KindShell, UseDefault: []string{SettingFleet}})
	wantError(t, "a shell job on a default", err, "cron: a shell job takes no exec or fleet setting from the defaults")
	if len(e.List()) != 2 {
		t.Errorf("a refused job was kept: %+v", e.List())
	}
}

func TestAJobThatExecutesByDefaultNeverCatchesUp(t *testing.T) {
	now := time.Date(2026, 6, 7, 10, 0, 0, 0, time.Local)
	for _, exec := range []bool{true, false} {
		c := eventtest.Capture(t)
		e := NewEngine([]JobDef{{ID: "x", Spec: "@every 1h", Prompt: "p", Enabled: true, UseDefault: []string{SettingExec}}}, nil, nil)
		e.now = func() time.Time { return now }
		e.SetDefaults(Defaults{Exec: exec})
		e.Prime(PrimeOptions{Catchup: true, History: []RunRecord{{JobID: "x", StartedAt: now.Add(-2 * time.Hour), OK: true}}})
		if caught := listed(t, e, "x").NextRun.Equal(now); caught == exec {
			t.Errorf("default execute %v: caught up %v", exec, caught)
		}
		said := slices.ContainsFunc(logged(c), func(m string) bool { return strings.HasSuffix(m, "shell and exec jobs never catch up") })
		if said != exec {
			t.Errorf("default execute %v: log %q", exec, logged(c))
		}
	}
}

func TestTheRunnerGetsTheValuesInForce(t *testing.T) {
	var ran []Job
	e, clk := newTestEngine(func(_ context.Context, j Job) (string, string, error) { ran = append(ran, j); return "", "", nil }, nil)
	use := []string{SettingExec, SettingFleet}
	j := mustAdd(t, e, AddSpec{Enabled: true, UseDefault: use})
	def := testDefaults()
	e.SetDefaults(def)
	ctx := context.Background()

	if _, err := e.RunNow(ctx, j.ID); err != nil {
		t.Fatal(err)
	}
	clk.set(j.NextRun)
	e.runDue(ctx, clk.now())
	e.RunOnce(ctx, JobDef{Prompt: "p", UseDefault: use})
	if len(ran) != 3 {
		t.Fatalf("%d runs, want 3", len(ran))
	}
	for i, what := range []string{"run now", "a due run", "run once"} {
		wantInForce(t, what, ran[i], true, def.Fleet, def.Modes)
	}

	queued := listed(t, e, j.ID)
	e.SetDefaults(Defaults{Modes: map[string]string{"write": ModeDeny}})
	e.execute(WithPayload(ctx, "{}"), queued)
	wantInForce(t, "a webhook run after the defaults changed", ran[3], false, nil, map[string]string{"write": ModeDeny})
}

func TestAWaitingRunGetsTheValuesInForceWhenItStarts(t *testing.T) {
	var ran []Job
	var meanwhile func()
	e, clk := newTestEngine(func(_ context.Context, j Job) (string, string, error) {
		if ran = append(ran, j); len(ran) == 1 {
			meanwhile()
		}
		return "", "", nil
	}, nil)
	ctx := context.Background()
	use := []string{SettingExec, SettingFleet}
	mustAdd(t, e, AddSpec{Name: "first", Enabled: true, UseDefault: use})
	second := mustAdd(t, e, AddSpec{Name: "second", Enabled: true, UseDefault: use})
	third := mustAdd(t, e, AddSpec{Name: "third", Enabled: true})
	def := testDefaults()
	e.SetDefaults(def)
	meanwhile = func() {
		e.SetDefaults(Defaults{Modes: map[string]string{"write": ModeDeny}})
		if _, err := e.Remove(third.ID); err != nil {
			t.Error(err)
		}
	}
	clk.set(second.NextRun)
	recs := e.runDue(ctx, clk.now())
	if len(ran) != 2 || len(recs) != 3 || recs[2].OK || !strings.Contains(recs[2].Err, "removed") {
		t.Fatalf("%d runs, records %+v, want two runs and the removed job refused", len(ran), recs)
	}
	wantInForce(t, "the first due run", ran[0], true, def.Fleet, def.Modes)
	wantInForce(t, "a due run that waited", ran[1], false, nil, map[string]string{"write": ModeDeny})

	moved := errors.New("moved")
	if rec := e.execute(ctx, second, func(Job) error { return moved }); rec.OK || rec.Err != "moved" || len(ran) != 2 {
		t.Errorf("a run whose job moved while it waited: %+v", rec)
	}
}

func TestSwitchingAJobReturnsTheValuesInForce(t *testing.T) {
	e, _ := newTestEngine(nil, nil)
	def := testDefaults()
	e.SetDefaults(def)
	j := mustAdd(t, e, AddSpec{Enabled: true, UseDefault: []string{SettingExec, SettingFleet}})
	for _, on := range []bool{true, false} {
		got, _, err := e.SetEnabled(j.ID, on)
		if err != nil {
			t.Fatal(err)
		}
		wantInForce(t, fmt.Sprintf("switched %v", on), got, true, def.Fleet, def.Modes)
	}
}

func TestANewScheduleIsNotMeasuredFromTheOldLastRun(t *testing.T) {
	for _, catchup := range []bool{true, false} {
		for what, edit := range map[string]func(*JobDef) error{
			"schedule": func(d *JobDef) error { d.Spec = "0 * * * *"; return nil },
			"zone":     func(d *JobDef) error { d.TZ = "America/New_York"; return nil },
		} {
			e, clk := newTestEngine(func(context.Context, Job) (string, string, error) { return "ok", "", nil }, nil)
			e.Prime(PrimeOptions{Catchup: catchup})
			clk.set(time.Date(2026, 6, 7, 9, 0, 0, 0, time.UTC))
			j, err := e.Add(AddSpec{Name: "daily", Spec: "0 9 * * *", Prompt: "p", Enabled: true, TZ: "UTC"})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := e.RunNow(context.Background(), j.ID); err != nil {
				t.Fatal(err)
			}
			clk.set(clk.now().Add(5 * time.Hour))
			c := eventtest.Capture(t)
			got, err := e.Update(j.ID, edit)
			if err != nil || got.LastRun.IsZero() || !got.NextRun.After(clk.now()) {
				t.Errorf("new %s, catch-up %v: last run %v, next run %v, %v", what, catchup, got.LastRun, got.NextRun, err)
			}
			if evs := c.Events(); len(evs) != 0 {
				t.Errorf("new %s, catch-up %v logged %+v", what, catchup, evs)
			}
		}
	}
}

func TestDataSetting(t *testing.T) {
	for _, c := range []struct {
		kind, data, saved string
		internal, refused bool
	}{
		{"", "", "", true, false}, {"", DataInternal, "", true, false}, {"", DataExternal, DataExternal, false, false},
		{"", "public", "public", true, true}, {KindShell, DataExternal, DataExternal, false, true},
	} {
		d := JobDef{Kind: c.kind, Data: c.data}
		if err := normalize(&d); (err != nil) != c.refused || d.Data != c.saved || d.Internal() != c.internal {
			t.Errorf("%s job, data %q: saved %q, internal %v, %v", d.KindOf(), c.data, d.Data, d.Internal(), err)
		}
	}
}

func TestImproveSetting(t *testing.T) {
	for _, c := range []struct {
		kind, improve, saved string
		frozen, refused      bool
	}{
		{KindPrompt, "", "", true, false},
		{KindPrompt, "off", "", true, false},
		{"", "ask", "ask", false, false},
		{KindPrompt, "allow", "allow", false, false},
		{KindPrompt, "always", "always", true, true},
		{KindShell, "off", "", false, false},
		{KindShell, "ask", "ask", false, true},
	} {
		d := JobDef{Kind: c.kind, Improve: c.improve}
		if err := normalize(&d); (err != nil) != c.refused || d.Improve != c.saved || d.Frozen() != c.frozen {
			t.Errorf("%s job, improve %q: saved %q, frozen %v, %v", d.KindOf(), c.improve, d.Improve, d.Frozen(), err)
		}
	}
}

func TestPowersOnlyOneJobIsGiven(t *testing.T) {
	both := map[string]string{PermSandbox: ModeAllow, PermComputer: ModeAllow}
	def := testDefaults()
	def.Modes = maps.Clone(def.Modes)
	maps.Copy(def.Modes, both)
	for _, c := range []struct {
		name string
		job  JobDef
		def  Defaults
		want []string
	}{
		{"a default is never enough", JobDef{}, def, nil},
		{"an agent job's own", JobDef{Permissions: both}, def, []string{PermComputer, PermSandbox}},
		{"a shell job never sees the screen", JobDef{Kind: KindShell, Permissions: both}, def, []string{PermSandbox}},
		{"a job on a machine has neither", JobDef{Kind: KindShell, Machine: "m1", Permissions: both}, def, nil},
		{"only the word allow", JobDef{Permissions: map[string]string{PermSandbox: "Allow", PermComputer: "ask"}}, def, nil},
		{"an engine never given defaults", JobDef{Permissions: both}, Defaults{}, nil},
	} {
		_, modes := c.job.resolved(c.def)
		var got []string
		for _, kind := range []string{PermComputer, PermSandbox} {
			if mode, ok := modes[kind]; ok && mode == ModeAllow {
				got = append(got, kind)
			}
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: allowed %v, want %v", c.name, got, c.want)
		}
	}

	e := NewEngine(nil, nil, nil)
	e.SetDefaults(def)
	for _, c := range []struct {
		kind, machine, power string
		want                 error
	}{
		{KindPrompt, "", PermSandbox, nil}, {KindPrompt, "", PermComputer, nil}, {KindShell, "", PermSandbox, nil},
		{KindShell, "", PermComputer, errComputerForShell},
		{KindPrompt, "", StartOutside, nil}, {KindShell, "", StartOutside, nil}, {KindShell, "m1", StartOutside, errOutsideOnMachine},
		{KindShell, "m1", PermSandbox, errSandboxOnMachine}, {KindShell, "m1", PermComputer, errComputerOnMachine},
	} {
		own := map[string]string{c.power: ModeAllow}
		if _, err := e.Add(AddSpec{Spec: "@daily", Prompt: "p", Kind: c.kind, Machine: c.machine, Permissions: own}); c.power != StartOutside && !errors.Is(err, c.want) {
			t.Errorf("adding a %s job on %q with %s: %v, want %v", c.kind, c.machine, c.power, err, c.want)
		}
		j := mustAdd(t, e, AddSpec{Spec: "@daily", Prompt: "p", Kind: c.kind, Machine: c.machine})
		got, err := e.Update(j.ID, func(d *JobDef) error {
			if d.Outside = c.power == StartOutside; !d.Outside {
				d.Permissions = own
			}
			return nil
		})
		if !errors.Is(err, c.want) || (c.want == nil) != slices.Equal(got.Held(), []string{c.power}) {
			t.Errorf("giving a %s job on %q %s: %v, holds %v; want %v", c.kind, c.machine, c.power, err, got.Held(), c.want)
		}
	}
}
