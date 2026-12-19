package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"tenant/internal/dashboard"
	"tenant/internal/procprotect"
	"tenant/internal/selfupdate"
	"tenant/internal/version"
)

var updateCommand = func(exe string, args []string) *exec.Cmd {
	return exec.Command(exe, append([]string{"update"}, args...)...)
}

func updateRunLog(dataDir string) string { return filepath.Join(dataDir, "update-run.log") }

func updateUnderWay() time.Duration { return drainTimeout + 2*updateHealth + time.Minute }

const updatePageTime = "2006-01-02 15:04"

type dashSelfUpdate struct {
	c    *commonFlags
	addr func() string

	mu      sync.Mutex
	running bool
	checked time.Time
	offers  []selfupdate.Offer
}

func (d *dashSelfUpdate) View() dashboard.UpdateView {
	v := dashboard.UpdateView{Version: version.Version}
	switch {
	case devBuild():
		v.Refused = "A development build is not updated from here. At a terminal: tenant update --force"
	case updateRepo() == "":
		v.Refused = "This build names no repository to take releases from."
	}
	d.mu.Lock()
	running, checked, offers := d.running, d.checked, d.offers
	d.mu.Unlock()
	if !checked.IsZero() {
		v.Checked = checked.Local().Format(updatePageTime)
	}
	for _, o := range offers {
		uo := dashboard.UpdateOffer{Stage: selfupdate.StageName(o.Stage)}
		if o.Found {
			uo.Tag = o.Release.Tag
			nv := selfupdate.VersionOf(uo.Tag)
			if c, ok := selfupdate.Compare(nv, version.Version); ok {
				uo.Is = map[bool]string{true: "newer", false: "older"}[c > 0]
				if c == 0 {
					uo.Is = "same"
				}
			} else if nv == version.Version {
				uo.Is = "same"
			}
		}
		v.Offers = append(v.Offers, uo)
	}
	v.Run = readUpdateRun(d.c.dataDir)
	st, marked, _ := selfupdate.ReadState(updateMarker(d.c.dataDir))
	switch {
	case marked && time.Since(st.Started) > updateUnderWay():
		v.Refused = fmt.Sprintf("The update from %s to %s was interrupted. At a terminal, tenant update finishes it or puts %s back.", st.From, st.To, st.From)
	case marked && v.Run == nil:
		v.Run = &dashboard.UpdateRun{To: st.To, Started: st.Started.Local().Format(updatePageTime)}
		fallthrough
	case marked || running:
		if v.Run != nil {
			v.Run.Running = true
			v.Run.Step, v.Run.Percent, v.Run.Restarting = updateProgress(v.Run.Lines, st.Step)
		}
	}
	return v
}

func updateProgress(lines []string, marker string) (step string, percent int, restarting bool) {
	switch marker {
	case "confirm":
		return "Waiting for the new version to answer", 92, true
	case "restart":
		return "Restarting Tenant", 82, true
	case "swap":
		return "Installing the new version", 70, false
	}
	has := func(prefix string) bool {
		return slices.ContainsFunc(lines, func(l string) bool { return strings.HasPrefix(l, prefix) })
	}
	switch {
	case has("backup written"):
		return "Installing the new version", 62, false
	case has("verified "):
		return "Backing up your data", 45, false
	case has("update available"):
		return "Downloading and verifying the release", 20, false
	}
	return "Checking the release", 5, false
}

func readUpdateRun(dataDir string) *dashboard.UpdateRun {
	b, err := os.ReadFile(updateRunLog(dataDir))
	if err != nil {
		return nil
	}
	lines := strings.Split(strings.TrimSpace(strings.ReplaceAll(string(b), "\r\n", "\n")), "\n")
	head := strings.Fields(lines[0])
	if len(head) != 2 {
		return nil
	}
	run := &dashboard.UpdateRun{To: head[0], Started: head[1]}
	if at, err := time.Parse(time.RFC3339, head[1]); err == nil {
		run.Started = at.Local().Format(updatePageTime)
	}
	run.Lines = lines[1:]
	if over := len(run.Lines) - 100; over > 0 {
		run.Lines = run.Lines[over:]
	}
	return run
}

func (d *dashSelfUpdate) Check(ctx context.Context) error {
	repo := updateRepo()
	if repo == "" {
		return dashboard.PlainError("This build names no repository to take releases from.")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	offers, err := selfupdate.Offers(ctx, &http.Client{Timeout: 30 * time.Second}, updateAPIBase, repo, os.Getenv("GITHUB_TOKEN"))
	if err != nil {
		return dashboard.PlainError("Couldn't check for updates: " + err.Error())
	}
	d.mu.Lock()
	d.checked, d.offers = time.Now(), offers
	d.mu.Unlock()
	return nil
}

func (d *dashSelfUpdate) Start(tag string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.running {
		return dashboard.PlainError("An update is already running.")
	}
	exe, err := selfExe()
	if err == nil {
		exe, err = resolveExe(exe)
	}
	if err != nil {
		return err
	}
	path := updateRunLog(d.c.dataDir)
	if err := os.WriteFile(path, []byte(tag+" "+time.Now().UTC().Format(time.RFC3339)+"\n"), 0o600); err != nil {
		return err
	}
	out, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = out.Close() }()
	args := []string{"--yes", "--self-restart", "--version", tag, "--hub", d.addr(),
		"--config", d.c.cfgDir, "--data", d.c.dataDir, "--agent", d.c.agent}
	if olderThanRunning(tag) {
		args = append(args, "--force")
	}
	start := func(away bool) error {
		cmd := updateCommand(exe, args)
		cmd.Stdout, cmd.Stderr = out, out
		if away {
			breakAway(cmd)
		}
		if err := procprotect.Start(cmd); err != nil {
			return err
		}
		go func() {
			_ = cmd.Wait()
			d.mu.Lock()
			d.running = false
			d.mu.Unlock()
		}()
		return nil
	}
	if err := start(true); err != nil {
		if err := start(false); err != nil {
			return errors.Join(err, os.Remove(path))
		}
	}
	d.running = true
	return nil
}
