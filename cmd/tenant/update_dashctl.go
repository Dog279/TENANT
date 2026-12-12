package main

// update_dashctl.go is the dashboard's Update page (internal/dashboard,
// update.go) over `tenant update`. Checking asks the release source what each
// stage offers. Updating runs `tenant update --version <tag> --self-restart`
// as a process of its own: the same verified download, backup, swap, health
// check and rollback as at a terminal, and serve starts again by itself
// (serverestart.go). The update outlives the serve that started it, so what it
// prints goes to a file in the data folder, which the page reads after the
// restart too.
//
// Only serve wires this: nothing else starts again by itself.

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

// updateCommand is the command line of the update the page starts: the binary
// at exe, as `update` with args. It has no context: it outlives the serve
// that starts it. Tests replace it.
var updateCommand = func(exe string, args []string) *exec.Cmd {
	return exec.Command(exe, append([]string{"update"}, args...)...)
}

// updateRunLog is what the update started from the page printed: its first
// line the version asked for and when, then the update's own lines.
func updateRunLog(dataDir string) string { return filepath.Join(dataDir, "update-run.log") }

// updateUnderWay is how long after its swap an update can still be working:
// the turn that runs is waited for, then the new version is watched, and put
// back when it does not come up. A marker older than that is an update that
// was interrupted.
func updateUnderWay() time.Duration { return drainTimeout + 2*updateHealth + time.Minute }

const updatePageTime = "2006-01-02 15:04"

type dashSelfUpdate struct {
	c    *commonFlags
	addr func() string // the dashboard's own address: where the update looks for the new version

	mu      sync.Mutex
	running bool // an update started by this process has not ended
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
	// The marker says an update has swapped the binary and not finished:
	// under way while it is young (this serve may be the new version, being
	// watched), interrupted after that.
	st, marked, _ := selfupdate.ReadState(updateMarker(d.c.dataDir))
	switch {
	case marked && time.Since(st.Started) > updateUnderWay():
		v.Refused = fmt.Sprintf("The update from %s to %s was interrupted. At a terminal, tenant update finishes it or puts %s back.", st.From, st.To, st.From)
	case marked && v.Run == nil: // started at a terminal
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

// updateProgress is where a running update is, for the page's bar: read from
// what it has printed so far and, once the binary is being swapped, from the
// step its marker names (update.go: swap, restart, confirm). The percentages
// are steps on the way, not a measure of time: the download and the backup
// are the long ones. restarting is from the step in which serve is asked to
// start again: the page's sign-in ends there.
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

// readUpdateRun reads the file of the update last started from the page; nil
// when there is none.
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
	// ponytail: the last 100 lines; an update prints about ten.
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
	// This process writes nothing through out: the update holds its own copy
	// as its output from here, so what closing this one says is of no use.
	defer func() { _ = out.Close() }()
	args := []string{"--yes", "--self-restart", "--version", tag, "--hub", d.addr(),
		"--config", d.c.cfgDir, "--data", d.c.dataDir, "--agent", d.c.agent}
	if olderThanRunning(tag) {
		// The page's Downgrade button has asked, with its warning: tenant
		// update installs no older version without this.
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
			d.mu.Lock() // held by Start until it has said the update runs
			d.running = false
			d.mu.Unlock()
		}()
		return nil
	}
	// The update stops this serve and must go on: on Windows a Tenant's
	// children end with it unless they break away from its job
	// (childprocs_windows.go). An outer job that forbids breakaway refuses
	// the flag, as it does for the browser (startBrowser); this Tenant then
	// holds no job of its own to end the update, which starts as it is.
	if err := start(true); err != nil {
		if err := start(false); err != nil {
			return errors.Join(err, os.Remove(path))
		}
	}
	d.running = true
	return nil
}
