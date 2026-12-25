package cron

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"tenant/internal/logs/event/eventtest"
)

func logged(c *eventtest.Recorder) []string {
	var out []string
	for _, e := range c.Events() {
		if e.Provider == "cron" {
			out = append(out, e.Msg)
		}
	}
	return out
}

func TestEngineLogsMissedRunsAndBadSchedules(t *testing.T) {
	now := time.Date(2026, 6, 7, 10, 0, 0, 0, time.Local)
	due := now.Add(-time.Hour).UTC().Format(time.RFC3339Nano)
	_, perr := Parse("not a spec")
	defs := []JobDef{
		{ID: "safe", Spec: "@every 1h", Prompt: "p", Enabled: true},
		{ID: "execj", Name: "deploy", Spec: "@every 1h", Prompt: "p", Enabled: true, Exec: true},
		{ID: "bad", Spec: "not a spec", Prompt: "p", Enabled: true},
	}
	hist := []RunRecord{{JobID: "safe", StartedAt: now.Add(-2 * time.Hour)}, {JobID: "execj", StartedAt: now.Add(-2 * time.Hour)}}
	for _, catchup := range []bool{true, false} {
		c := eventtest.Capture(t)
		e := NewEngine(defs, nil, nil)
		e.now = func() time.Time { return now }
		e.Prime(PrimeOptions{Catchup: catchup, History: hist})
		want := []string{"Job bad can't be scheduled and stays disabled: invalid schedule: " + perr.Error()}
		if catchup {
			want = append(want, "Job safe missed its run at "+due+"; it runs once now",
				"Job deploy missed its run at "+due+": shell and exec jobs never catch up")
		} else {
			want = append(want, "Job safe missed its run at "+due+": catch-up is off",
				"Job deploy missed its run at "+due+": catch-up is off")
		}
		if got := logged(c); !slices.Equal(got, want) {
			t.Errorf("catchup=%v:\n got %q\nwant %q", catchup, got, want)
		}
	}
}

func TestEngineLogsJobChanges(t *testing.T) {
	c := eventtest.Capture(t)
	e, _ := newTestEngine(func(context.Context, Job) (string, string, error) { return "ok", "", nil }, nil)
	e.historyPersist = func(RunRecord) error { return errors.New("disk full") }
	j, err := e.Add(AddSpec{Name: "brief", Spec: "@daily", Prompt: "p", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.SetEnabled(j.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := e.RunNow(context.Background(), j.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Remove(j.ID); err != nil {
		t.Fatal(err)
	}
	want := []string{"Job brief added: @daily", "Job brief disabled",
		"The run of job brief was not saved to the run history: disk full", "Job brief removed"}
	if got := logged(c); !slices.Equal(got, want) {
		t.Errorf("got %q\nwant %q", got, want)
	}
}

func TestEngineLogsNoMissedRunForAMachineJob(t *testing.T) {
	defs := []JobDef{{ID: "far", Name: "far", Spec: "@every 5m", Prompt: "echo hi", Kind: KindShell, Enabled: true, Machine: "m1"}}
	history := []RunRecord{{JobID: "far", StartedAt: time.Now().Add(-time.Hour), OK: true}}
	for _, catchup := range []bool{false, true} {
		for _, machine := range []string{"m1", ""} {
			c := eventtest.Capture(t)
			defs[0].Machine = machine
			e := NewEngine(defs, nil, nil)
			e.Prime(PrimeOptions{Catchup: catchup, History: history})
			if got := logged(c); (len(got) == 0) != (machine != "") {
				t.Errorf("machine %q, catch-up %v logged %v; only a job of this computer misses runs here", machine, catchup, got)
			}
		}
	}
}

func TestNewEngineDisablesAPromptJobOnAMachine(t *testing.T) {
	c := eventtest.Capture(t)
	e := NewEngine([]JobDef{
		{ID: "bad", Spec: "@every 5m", Prompt: "look around", Enabled: true, Machine: "m1"},
		{ID: "good", Spec: "@every 5m", Prompt: "echo hi", Kind: KindShell, Enabled: true, Machine: "m1"},
	}, nil, nil)
	if j := listed(t, e, "bad"); j.Enabled || j.LastStatus != "error" || j.LastError != "a job on a fleet machine is a shell job" {
		t.Errorf("a prompt job on a machine is %+v, want it kept and off", j)
	}
	if j := listed(t, e, "good"); !j.Enabled || j.LastError != "" {
		t.Errorf("a shell job on a machine is %+v, want it on", j)
	}
	if got := logged(c); len(got) != 1 || !strings.Contains(got[0], "a job on a fleet machine is a shell job") {
		t.Errorf("logged %v, want one cron/2001", got)
	}
}
