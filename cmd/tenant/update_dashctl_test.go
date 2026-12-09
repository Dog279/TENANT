package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tenant/internal/dashboard"
	"tenant/internal/selfupdate"
	"tenant/internal/version"
)

// TestUpdateRunHelper is not a test: it stands in for the update the Update
// page starts. It prints what it was asked, waits to be let go, and ends.
func TestUpdateRunHelper(t *testing.T) {
	gate := os.Getenv("TENANT_TEST_UPDATE_GATE")
	if gate == "" {
		return
	}
	fmt.Println("asked: " + os.Getenv("TENANT_TEST_UPDATE_ARGS"))
	for {
		if _, err := os.Stat(gate); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	fmt.Println("updated 9.9.9 -> 10.0.0")
	os.Exit(0)
}

// The Update page's control: what runs, what each stage offers against it,
// the update it starts and what that printed, and the marker of an update
// that is under way or was interrupted.
// The page's bar follows the update: what it has printed says where it is
// until the binary is swapped, and from there its marker does. The steps
// only go up, and the two that stop this serve say so.
func TestUpdateProgressFollowsTheUpdate(t *testing.T) {
	last := 0
	for _, c := range []struct {
		lines      []string
		marker     string
		step       string
		restarting bool
	}{
		{nil, "", "Checking the release", false},
		{[]string{"update available: 0.4.0 -> 0.4.1"}, "", "Downloading and verifying the release", false},
		{[]string{"update available: 0.4.0 -> 0.4.1", "verified checksum and the project key's signature"}, "", "Backing up your data", false},
		{[]string{"update available: 0.4.0 -> 0.4.1", "verified checksum only (no key)", "backup written: /x"}, "", "Installing the new version", false},
		{[]string{"backup written: /x"}, "swap", "Installing the new version", false},
		{[]string{"backup written: /x"}, "restart", "Restarting Tenant", true},
		{[]string{"backup written: /x"}, "confirm", "Waiting for the new version to answer", true},
	} {
		step, percent, restarting := updateProgress(c.lines, c.marker)
		if step != c.step || restarting != c.restarting || percent <= last || percent >= 100 {
			t.Errorf("%v with marker %q: %q %d%% restarting=%v, want %q after %d%%, restarting=%v", c.lines, c.marker, step, percent, restarting, c.step, last, c.restarting)
		}
		last = percent
	}
}

func TestDashSelfUpdate(t *testing.T) {
	releaseBuild(t, "9.9.9")
	f := newFakeRelease(t, "v9.9.9", nil)
	api := updateAPIBase
	updateAPIBase = f.srv.URL
	t.Cleanup(func() { updateAPIBase = api })
	ctx := context.Background()
	data, cfg := t.TempDir(), t.TempDir()
	d := &dashSelfUpdate{c: &commonFlags{dataDir: data, cfgDir: cfg, agent: "main"}, addr: func() string { return "127.0.0.1:1" }}

	if v := d.View(); v.Version != "9.9.9" || v.Refused != "" || v.Checked != "" || len(v.Offers) != 0 || v.Run != nil {
		t.Fatalf("before anything is checked: %+v", v)
	}
	offers := func() string {
		var s []string
		for _, o := range d.View().Offers {
			s = append(s, o.Stage+"="+o.Tag+"/"+o.Is)
		}
		return strings.Join(s, " ")
	}
	if err := d.Check(ctx); err != nil {
		t.Fatal(err)
	}
	if got, want := offers(), "stable=v9.9.9/same rc=v9.9.9/same beta=v9.9.9/same alpha=v99.0.0-alpha.1/newer"; got != want || d.View().Checked == "" {
		t.Errorf("checked on 9.9.9:\n got %s\nwant %s", got, want)
	}
	// The same answer, seen from a later version.
	version.Version = "100.0.0-beta.1"
	if got, want := offers(), "stable=v9.9.9/older rc=v9.9.9/older beta=v9.9.9/older alpha=v99.0.0-alpha.1/older"; got != want {
		t.Errorf("seen from 100.0.0-beta.1:\n got %s\nwant %s", got, want)
	}
	version.Version = "9.9.9"
	// A source that does not answer says so in plain words, and what the
	// page showed stays.
	updateAPIBase = "http://127.0.0.1:1"
	var plain dashboard.PlainError
	if err := d.Check(ctx); !errors.As(err, &plain) || len(d.View().Offers) != 4 {
		t.Errorf("a source that does not answer: %v, offers %q", err, offers())
	}
	updateAPIBase = f.srv.URL

	// A development build, and a build that names no repository, are not
	// updated from the page.
	version.Dirty = "true"
	if v := d.View(); !strings.Contains(v.Refused, "development build") {
		t.Errorf("a development build: %+v", v)
	}
	version.Dirty, version.Repo = "false", ""
	if v := d.View(); !strings.Contains(v.Refused, "names no repository") {
		t.Errorf("no repository: %+v", v)
	}
	if err := d.Check(ctx); !errors.As(err, &plain) {
		t.Errorf("a check with no repository: %v", err)
	}
	version.Repo = "o/r"

	// Start runs the update as a process of its own, once at a time, and
	// the page reads what it printed.
	gate := filepath.Join(t.TempDir(), "go")
	letGo := func() { _ = os.WriteFile(gate, nil, 0o600) }
	t.Cleanup(letGo)
	command := updateCommand
	t.Cleanup(func() { updateCommand = command })
	updateCommand = func(exe string, args []string) *exec.Cmd {
		cmd := exec.Command(os.Args[0], "-test.run=^TestUpdateRunHelper$")
		cmd.Env = append(os.Environ(), "TENANT_TEST_UPDATE_GATE="+gate, "TENANT_TEST_UPDATE_ARGS="+strings.Join(args, " "))
		return cmd
	}
	if err := d.Start("v10.0.0"); err != nil {
		t.Fatal(err)
	}
	if v := d.View(); v.Run == nil || v.Run.To != "v10.0.0" || !v.Run.Running {
		t.Fatalf("a started update: %+v", v.Run)
	}
	if err := d.Start("v10.0.0"); !errors.As(err, &plain) || !strings.Contains(err.Error(), "already running") {
		t.Errorf("a second update while one runs: %v", err)
	}
	letGo()
	deadline := time.Now().Add(20 * time.Second)
	for d.View().Run.Running && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	want := []string{"asked: --yes --self-restart --version v10.0.0 --hub 127.0.0.1:1 --config " + cfg + " --data " + data + " --agent main", "updated 9.9.9 -> 10.0.0"}
	if run := d.View().Run; run.Running || strings.Join(run.Lines, "\n") != strings.Join(want, "\n") {
		t.Errorf("the update ended: running %v, lines\n%s\nwant\n%s", run.Running, strings.Join(run.Lines, "\n"), strings.Join(want, "\n"))
	}

	// The marker: an update that has swapped the binary is under way, also
	// in the serve that the update started, and also when a terminal started
	// it. One that has been at it for longer than an update takes was
	// interrupted, and the page starts none over it.
	marker := updateMarker(data)
	mark := func(started time.Time) {
		t.Helper()
		if err := selfupdate.WriteState(marker, selfupdate.State{From: "9.9.9", To: "10.0.0", Step: "confirm", Started: started}); err != nil {
			t.Fatal(err)
		}
	}
	mark(time.Now())
	if v := d.View(); v.Run == nil || !v.Run.Running || v.Run.To != "v10.0.0" || v.Refused != "" {
		t.Errorf("an update that is being confirmed: %+v, refused %q", v.Run, v.Refused)
	}
	if err := os.Remove(updateRunLog(data)); err != nil {
		t.Fatal(err)
	}
	if v := d.View(); v.Run == nil || !v.Run.Running || v.Run.To != "10.0.0" || len(v.Run.Lines) != 0 {
		t.Errorf("an update a terminal started: %+v", v.Run)
	}
	mark(time.Now().Add(-updateUnderWay() - time.Minute))
	if v := d.View(); !strings.Contains(v.Refused, "from 9.9.9 to 10.0.0 was interrupted") || v.Run != nil {
		t.Errorf("an interrupted update: refused %q, run %+v", v.Refused, v.Run)
	}

	// A downgrade is asked for with --force: the page's button has warned
	// and asked, and tenant update installs no older version without it. So
	// is a version that cannot be ordered against what runs, which the page
	// offers as a downgrade too.
	for _, tag := range []string{"v9.0.0", "nightly"} {
		if err := selfupdate.ClearState(marker); err != nil {
			t.Fatal(err)
		}
		if err := d.Start(tag); err != nil {
			t.Fatal(err)
		}
		for deadline := time.Now().Add(20 * time.Second); d.View().Run.Running && time.Now().Before(deadline); {
			time.Sleep(20 * time.Millisecond)
		}
		want := "asked: --yes --self-restart --version " + tag + " --hub 127.0.0.1:1 --config " + cfg + " --data " + data + " --agent main --force"
		if run := d.View().Run; run.Running || len(run.Lines) == 0 || run.Lines[0] != want {
			t.Errorf("a downgrade to %s: running %v, asked\n%q\nwant\n%q", tag, run.Running, run.Lines, want)
		}
	}
}
