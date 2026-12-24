package main

import (
	"fmt"
	"os"
	"testing"

	"tenant/internal/config"
	croneng "tenant/internal/cron"
)

func TestCronJobsRoundTripThroughConfig(t *testing.T) {
	dir := t.TempDir()
	jobs := []cronJobConfig{
		{
			ID: "a1", Name: "disks", Spec: "0 9 * * *", Prompt: "check the disks", Enabled: true,
			Kind: croneng.KindPrompt, Exec: true, TZ: "UTC", Fleet: []string{"group:lab", "m0123456789abcdef"},
			Permissions: map[string]string{"send": "allow", "write": "deny"},
		},
		{
			ID: "b2", Name: "brief", Spec: "@daily", Prompt: "write the brief", Enabled: true,
			UseDefault: []string{"exec", "fleet"},
		},
		{ID: "c3", Name: "sweep", Spec: "@hourly", Prompt: "echo hi", Enabled: true, Kind: croneng.KindShell},
	}
	if err := (&launchConfig{Cron: config.Cron{Jobs: jobs}}).Save(dir); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(launchConfigPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	lc, err := loadLaunchConfig(dir)
	if err != nil {
		t.Fatal(err)
	}

	engine := croneng.NewEngine(cronJobDefs(lc), nil, cronSaveJobs(dir, lc))
	if _, changed, err := engine.SetEnabled("c3", false); err != nil || !changed {
		t.Fatalf("turning a job off: changed %v, err %v", changed, err)
	}
	off, err := loadLaunchConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(off.Cron.Jobs) != len(jobs) || off.Cron.Jobs[2].Enabled {
		t.Fatalf("the engine's change is not in the file: %+v", off.Cron.Jobs)
	}
	if _, _, err := engine.SetEnabled("c3", true); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(launchConfigPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Errorf("the jobs changed on the way through the engine\nbefore %s\nafter  %s", before, after)
	}
	if got, want := fmt.Sprintf("%+v", lc.Cron.Jobs), fmt.Sprintf("%+v", jobs); got != want {
		t.Errorf("the config in memory holds %s, want %s", got, want)
	}
}

func TestCronJobsWithoutAConfig(t *testing.T) {
	dir := t.TempDir()
	engine := croneng.NewEngine(cronJobDefs(nil), nil, cronSaveJobs(dir, nil))
	if _, err := engine.Add(croneng.AddSpec{Spec: "@daily", Prompt: "check the disks"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(launchConfigPath(dir)); !os.IsNotExist(err) {
		t.Errorf("a run without a config wrote one (stat: %v)", err)
	}
}
