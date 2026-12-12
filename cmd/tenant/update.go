package main

// update.go (TEN-500): `tenant update` moves an install to a newer release
// with a way back: resolve the release on GitHub, download and verify its
// archive, smoke-test the new binary, back up the data, swap the binary with
// no gap, restart the service and confirm the hub runs the new version, or
// roll the binary back. internal/selfupdate holds each step; this file is
// the sequence, the flags and the exit codes (0 ok, 10 update available, 1
// error, 2 refused). D2 in docs/plans/install-upgrade-plan.md: serve checks
// daily and only says so; nothing is ever applied unasked.

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"tenant/internal/backup"
	"tenant/internal/lifecycle"
	"tenant/internal/logs/catalog"
	"tenant/internal/privacy"
	"tenant/internal/procprotect"
	"tenant/internal/selfupdate"
	"tenant/internal/version"
)

const updateUsage = "usage: tenant update [--check] [--version vX.Y.Z | --stage stable|rc|beta|alpha] [--yes] [--now] [--force] | --rollback"

// The health check after a restart: /api/status is read every updatePoll
// until it reports the new version or updateHealth has passed. Tests shrink
// both.
var updatePoll, updateHealth = 3 * time.Second, 90 * time.Second

var (
	// updateAPIBase is where `tenant update` looks releases up: "" is
	// GitHub's API. Tests point it at a release source of their own.
	updateAPIBase = ""
	// updateSmoke is the new binary's first run, before anything is touched:
	// `version --protection`. Tests that update real processes replace it.
	updateSmoke = func(ctx context.Context, staged string) *exec.Cmd {
		return exec.CommandContext(ctx, staged, "version", "--protection")
	}
	// updateSmokeLimit is all the time that first run has, and
	// updateSmokeSlow how long it goes on before the update says that it is
	// waiting for it. Where a virus scanner reads every program it has not
	// seen before it lets it start, a first run can take longer than the 20
	// seconds it once had, and every update is such a program (TEN-641).
	// Tests shorten both.
	updateSmokeSlow, updateSmokeLimit = 20 * time.Second, 90 * time.Second
)

// exitError is a command result with an exit status of its own: `tenant
// update` exits 10 for "update available" and 2 for a refusal. main prints
// msg when there is one and exits with code.
type exitError struct {
	code int
	msg  string
}

func (e exitError) Error() string { return e.msg }

type updateOpts struct {
	check, yes, now, force, rollback bool
	version                          string
	stage                            string // stable, rc, beta or alpha: the newest version of that stage, in place of the one that runs (--stage)
	selfRestart                      bool   // serve starts again by itself, whatever runs it (--self-restart)
}

// updateEnv is what one run acts on. cmdUpdate fills it from the real
// binary, dirs and hub; TestUpdateFlow from temp files and an httptest
// server, so no test ever touches the binary it runs in.
type updateEnv struct {
	c       *commonFlags
	exe     string // the installed binary, symlinks resolved: the file the supervisor starts
	apiBase string // "" is api.github.com
	hub     string // the hub's base URL
	token   string // the dashboard token
	repo    string // owner/name
	client  *http.Client
	stdin   io.Reader // the confirm prompt's answer
	out     io.Writer
	// restart restarts the installed service (drain-aware unless now); nil
	// when no service is installed, or when serve is to start again by itself.
	restart func(ctx context.Context, now bool) error
	// ask asks the serve that runs on this data folder to start again by
	// itself, as the binary now at its path (serverestart.go), and says
	// whether one took the request. It is how an update finishes where no
	// service manager runs Tenant, and always when serve itself started the
	// update: a stop by the service manager would end the updater with it.
	// Nil asks nobody.
	ask func(ctx context.Context, now bool) (bool, error)
}

func cmdUpdate(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("update", flag.ContinueOnError)
	c := bindCommon(fs)
	var o updateOpts
	fs.BoolVar(&o.check, "check", false, "only say whether a newer release exists; exit 10 when one does")
	fs.StringVar(&o.version, "version", "", "install this tag (vX.Y.Z) instead of the next release for what runs: the latest release, or on a prerelease the newest version that is at least as finished (alpha, beta, rc, release)")
	fs.StringVar(&o.stage, "stage", "", "take the newest version of this stage (stable, rc, beta or alpha) in place of the stage that runs; an older version is still installed only with --force")
	fs.BoolVar(&o.yes, "yes", false, "don't ask before updating")
	fs.BoolVar(&o.now, "now", false, "restart without waiting for the running turn to finish")
	fs.BoolVar(&o.force, "force", false, "update a development build, reinstall the running version, or install a version older than the one that runs")
	fs.BoolVar(&o.rollback, "rollback", false, "put the previous binary back")
	hub := fs.String("hub", "", "the running Tenant's dashboard address, when it is not where config.json says")
	fs.BoolVar(&o.selfRestart, "self-restart", false, "have the running Tenant start again by itself instead of asking the service manager (the dashboard's Update page passes it)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q\n%s", fs.Arg(0), updateUsage)
	}
	if err := c.resolve(); err != nil { // loads c.lc: the dashboard address and token
		return err
	}
	exe, err := selfExe()
	if err != nil {
		return err
	}
	if exe, err = resolveExe(exe); err != nil {
		return err
	}
	token, _ := dashboardClientToken(c.cfgDir, c.lc, true) // "" when none yet; the hub then just isn't reachable
	u := &updateEnv{c: c, exe: exe, apiBase: updateAPIBase, hub: attachBaseURL(*hub, c.lc), token: token, repo: updateRepo(),
		client: &http.Client{Timeout: 10 * time.Minute}, stdin: os.Stdin, out: os.Stdout}
	if spec, err := newServiceSpec(c, actsOnSystem(ctx)); err == nil && !o.selfRestart {
		if ok, _ := spec.installed(ctx); ok {
			u.restart = func(ctx context.Context, now bool) error { return serviceRestart(ctx, spec, u.hub, u.token, now) }
		}
	}
	if u.restart == nil {
		u.ask = func(ctx context.Context, now bool) (bool, error) {
			if !now { // as a service restart waits: the turn that runs finishes first
				if err := waitDrained(ctx, u.hub, u.token, drainTimeout); err != nil {
					return false, err
				}
			}
			return askServeRestart(ctx, c.dataDir, "an update", serveRestartTake)
		}
	}
	return runUpdate(ctx, u, o)
}

// updateRepo is where releases come from: the repository the build was
// stamped with, or TENANT_UPDATE_REPO, which lets a local build dogfood the
// real releases.
func updateRepo() string {
	if r := os.Getenv("TENANT_UPDATE_REPO"); r != "" {
		return r
	}
	return version.Repo
}

// devBuild: not a release. A dev build's binary is nobody's release asset,
// so updating it would only ever replace it with something else. A build
// that scripts/devbuild stamped says so in its version (X.Y.Z-dev.TIME.COMMIT).
func devBuild() bool {
	return version.Version == "0.0.1" || version.Dirty == "true" || strings.Contains(version.Version, "-dev.")
}

// nextRelease is the release an update with no version aims at. It follows
// what this computer runs. On a release that is GitHub's latest, which skips
// prereleases. On a prerelease it is the highest version among the releases
// at least as finished as the one that runs (selfupdate.Stage): on a release
// candidate, candidates and releases; on a beta, betas too; on an alpha,
// everything. So one prerelease updates to the next and the last one to the
// release, after which this computer sees releases only, and it is never
// moved to a less finished stage. Nothing sets this: installing a prerelease
// by name (--version) is how a computer gets onto that stage. A development
// build is on no line and gets the latest.
func nextRelease(ctx context.Context, client *http.Client, apiBase, repo, token string) (selfupdate.Release, error) {
	if selfupdate.Pre(version.Version) && !devBuild() {
		return selfupdate.Newest(ctx, client, apiBase, repo, token, selfupdate.Stage(version.Version))
	}
	return selfupdate.Latest(ctx, client, apiBase, repo, token)
}

// newerThanRunning: is the release tagged tag a later version than the one
// that runs? Two versions that cannot be ordered count as newer when they
// differ, as every release did before updates looked at the order.
func newerThanRunning(tag string) bool {
	v := selfupdate.VersionOf(tag)
	if c, ok := selfupdate.Compare(v, version.Version); ok {
		return c > 0
	}
	return v != version.Version
}

// olderThanRunning: would the release tagged tag be a step back from the
// version that runs? It is asked of a version the operator named. One that
// cannot be ordered against what runs counts as older when it differs, as
// `fleet update` and the dashboard's Downgrade button count it: nothing says
// that it is the later one.
func olderThanRunning(tag string) bool {
	v := selfupdate.VersionOf(tag)
	if c, ok := selfupdate.Compare(v, version.Version); ok {
		return c < 0
	}
	return v != version.Version
}

func updateMarker(dataDir string) string { return filepath.Join(dataDir, "update-state.json") }

// exeName is the binary's name in a release archive (GoReleaser's flat
// archives): tenant, or tenant.exe on Windows.
func exeName() string {
	if runtime.GOOS == "windows" {
		return "tenant.exe"
	}
	return "tenant"
}

// runUpdate is the plan's eleven steps (docs/plans/install-upgrade-plan.md,
// PR B). Nothing of the install changes before step 8, so every failure up
// to the swap leaves only staging files, which the next run wipes.
func runUpdate(ctx context.Context, u *updateEnv, o updateOpts) (err error) {
	marker := updateMarker(u.c.dataDir)
	if o.rollback {
		return u.rollback(ctx, marker, o.now)
	}
	// 11. A marker from an interrupted run: finished when the binary that
	// runs now is the one it was installing; otherwise the operator chooses.
	st, ok, err := selfupdate.ReadState(marker)
	if err != nil {
		return err
	}
	if ok {
		if st.To != version.Version {
			return exitError{2, fmt.Sprintf("the update from %s to %s was interrupted at %s; running %s. `tenant update --rollback` puts %s back; delete %s to forget it",
				st.From, st.To, st.Step, version.Version, st.From, marker)}
		}
		_ = selfupdate.ClearState(marker)
		fmt.Fprintf(u.out, "update to %s finished\n", st.To)
	}
	// 1. Refuse what isn't ours.
	if devBuild() && !o.force {
		return exitError{2, "this is a development build (" + strings.TrimSpace(version.String()) + "), not a release, so no release is its next version. " +
			"To replace it with a release: tenant update --force (the latest release), or tenant update --force --version vX.Y.Z"}
	}
	if u.repo == "" {
		return exitError{2, "no release source: this build names no repository (TENANT_UPDATE_REPO=owner/name sets one)"}
	}
	// 2. Resolve the release: the one named, or the next one for what this
	// computer runs (nextRelease).
	gh := os.Getenv("GITHUB_TOKEN")
	var rel selfupdate.Release
	floor, byStage := selfupdate.StageByName(o.stage)
	switch {
	case o.stage != "" && o.version != "":
		return exitError{2, "--stage picks the newest version of a stage and --version names one: give one of them"}
	case o.stage != "" && !byStage:
		return exitError{2, fmt.Sprintf("--stage %q: it is stable, rc, beta or alpha", o.stage)}
	case o.version != "":
		rel, err = selfupdate.ByTag(ctx, u.client, u.apiBase, u.repo, o.version, gh)
	case floor == selfupdate.StageRelease:
		rel, err = selfupdate.Latest(ctx, u.client, u.apiBase, u.repo, gh)
	case byStage:
		rel, err = selfupdate.Newest(ctx, u.client, u.apiBase, u.repo, gh, floor)
	default:
		rel, err = nextRelease(ctx, u.client, u.apiBase, u.repo, gh)
	}
	if err != nil {
		return err
	}
	newV := selfupdate.VersionOf(rel.Tag)
	if newV == version.Version && (o.check || !o.force) {
		fmt.Fprintf(u.out, "up to date (%s)\n", version.Version)
		return nil
	}
	// Never backwards unasked. An older version is installed when it is
	// forced. Not because it was named: a newer version may have changed a
	// store that the older one cannot read, and one mistyped tag is all it
	// takes. Nothing has been fetched or changed at this point.
	if o.version != "" && !o.force && olderThanRunning(rel.Tag) {
		msg := fmt.Sprintf("%s is older than the %s that runs", rel.Tag, version.Version)
		if _, ordered := selfupdate.Compare(newV, version.Version); !ordered {
			msg = fmt.Sprintf("%s cannot be ordered against the %s that runs, so it may be older", rel.Tag, version.Version)
		}
		if o.check {
			fmt.Fprintf(u.out, "no update: %s\n", msg)
			return nil
		}
		return exitError{2, msg + ": nothing was changed. An older version may not read what a newer one wrote. To install it all the same: tenant update --force --version " + rel.Tag}
	}
	// And not because it is the newest release there is: GitHub's latest is
	// 0.2.0 while this computer runs 0.3.0-rc.3.
	if o.version == "" && !o.force && !newerThanRunning(rel.Tag) {
		if byStage {
			fmt.Fprintf(u.out, "not updated: the newest %s version is %s, which is not later than the %s that runs. To go to it all the same: tenant update --force --version %s\n",
				o.stage, rel.Tag, version.Version, rel.Tag)
			return nil
		}
		fmt.Fprintf(u.out, "up to date (%s; the newest release for it is %s, which is not a later version)\n", version.Version, rel.Tag)
		return nil
	}
	if o.check {
		fmt.Fprintf(u.out, "update available: %s -> %s\n", version.Version, newV)
		return exitError{code: 10}
	}
	// 3. Download into a staging dir beside the binary: same filesystem, so
	// the swap's renames are atomic. Wiped first, which also cleans up after
	// an interrupted run.
	stage := filepath.Join(filepath.Dir(u.exe), ".tenant-update")
	if err := os.RemoveAll(stage); err != nil {
		return err
	}
	if err := os.MkdirAll(stage, 0o700); err != nil {
		return err
	}
	archive, said, chk, err := fetchRelease(ctx, u.client, gh, rel, runtime.GOOS, runtime.GOARCH, stage)
	if err != nil {
		return err
	}
	fmt.Fprintln(u.out, said)
	// 5. Smoke-test before touching anything: the new binary must run and
	// be the version the tag says.
	member := exeName()
	staged := filepath.Join(stage, member)
	if err := selfupdate.ExtractBinary(archive, staged, member); err != nil {
		return err
	}
	// macOS: the staged binary is the copy that gets the hardened-runtime
	// flag (codesign.go), before it runs for the first time and before it is
	// moved into place. If it cannot be signed, nothing has changed.
	if signsBinaries {
		if err := signHardened(ctx, staged); err != nil {
			return fmt.Errorf("not updated; %s keeps running: the new binary could not be signed with the hardened runtime: %w", version.Version, err)
		}
	}
	smokeLimit := updateSmokeLimit
	smoke, cancel := context.WithTimeout(ctx, smokeLimit)
	defer cancel()
	type firstRun struct {
		out []byte
		err error
	}
	began, ran, smokeCmd := time.Now(), make(chan firstRun, 1), updateSmoke(smoke, staged)
	go func() {
		out, err := procprotect.CombinedOutput(smokeCmd)
		ran <- firstRun{out, err}
	}()
	var first firstRun
	slow := time.NewTimer(updateSmokeSlow)
	defer slow.Stop()
	select {
	case first = <-ran:
	case <-slow.C:
		fmt.Fprintf(u.out, "the new binary has not answered in %s, on its first run here: waiting for it, for up to %s in all (a virus scanner that reads a new program before it starts can take this long)\n",
			updateSmokeSlow, smokeLimit)
		if first = <-ran; first.err == nil {
			fmt.Fprintf(u.out, "waited %s for the new binary's first run\n", time.Since(began).Round(100*time.Millisecond))
		}
	}
	smokeOut, err := first.out, first.err
	if err != nil || !strings.Contains(string(smokeOut), newV) {
		if err != nil {
			err = firstRunFailure(smoke, smokeLimit, err)
		}
		return fmt.Errorf("the new binary failed its smoke test (%s version: %v): %s", member, err, strings.TrimSpace(string(smokeOut)))
	}
	// 5b. The same run is the new binary's process protection on this system
	// (TEN-535). A new version asks again about a control it cannot apply,
	// and the service it runs as has nobody to ask: so it is asked here, at
	// this terminal, while nothing has changed. With no terminal the update
	// stops and the running version stays. --yes answers the update's own
	// question, not this one.
	f, isFile := u.stdin.(*os.File)
	atTerminal := !isFile || fileIsTerminal(f) // a Git Bash window counts, as it does for serve
	in := bufio.NewReader(u.stdin)
	newReport, err := reportedProtection(smokeOut)
	if err != nil {
		return exitError{2, fmt.Sprintf("not updated; %s keeps running: %v", version.Version, err)}
	}
	if err := acknowledgeProtection(u.c.cfgDir, u.c.agent, newReport, newV, in, u.out, atTerminal); err != nil {
		var refused *protectionRefused
		if errors.As(err, &refused) && !refused.declined {
			return exitError{2, fmt.Sprintf("not updated; %s keeps running. On this system %s cannot apply a process protection, and there is no terminal here to acknowledge that at: %s. Run `tenant update` at a terminal",
				version.Version, newV, describeControls(refused.missing))}
		}
		return exitError{2, fmt.Sprintf("not updated; %s keeps running: %v", version.Version, err)}
	}
	// 6. Confirm. Without a terminal there is nobody to ask: --yes.
	backupPath := preUpdateBackupPath(u.c.dataDir, version.Version)
	if !o.yes {
		if !atTerminal {
			return exitError{2, "no terminal to confirm on; pass --yes"}
		}
		fmt.Fprintf(u.out, "Update %s -> %s? A backup goes to %s. [y/N] ", version.Version, newV, backupPath)
		ans, _ := in.ReadString('\n')
		if a := strings.ToLower(strings.TrimSpace(ans)); a != "y" && a != "yes" {
			return exitError{2, "not confirmed"}
		}
	}
	// From here the update is under way, and the log book says so: who started
	// it and from where, then how it ended (an Audit each: a command's plain
	// events are not filed). What is printed stays the terminal's, or the
	// Update page's file.
	surface := surfaceCLI
	if o.selfRestart { // only the dashboard's Update page passes it
		surface = surfaceDashboard
	}
	who := []any{"from", version.Version, "to", newV, "actor", actorOperator, "surface", surface}
	_ = catalog.SoftwareUpdated.Audit(ctx, append(who, "verified", said)...)
	_ = catalog.UpdateStarted.Audit(ctx, append(who, "verified", said)...)
	defer func() {
		if err != nil {
			_ = catalog.UpdateFailed.Audit(ctx, append(who, "step", cmp.Or(st.Step, "backup"), "err", err)...)
		}
	}()
	// 7. The rollback point for the data: the binary alone cannot go back
	// once a newer version has migrated a store (the log book refuses a
	// newer schema).
	if err := preUpdateBackup(ctx, u.c, backupPath, surface); err != nil {
		return err
	}
	fmt.Fprintf(u.out, "backup written: %s\n", backupPath)
	// 8. The marker, then the swap. A failed swap leaves the binary as it
	// was (selfupdate.Swap), so the marker goes with it.
	st = selfupdate.State{From: version.Version, To: newV, Step: "swap", Started: time.Now()}
	if err := selfupdate.WriteState(marker, st); err != nil {
		return err
	}
	hubUp := false
	if u.restart != nil || u.ask != nil {
		_, err := attachFetchStatus(ctx, &http.Client{Timeout: 10 * time.Second}, u.hub, u.token)
		hubUp = err == nil
	}
	// With nothing to restart, say afterwards what still runs the old binary
	// (update_running.go). Read now: the swap renames the file they run.
	var running, tasks []string
	if u.restart == nil {
		running, tasks = runningTenant(u.exe), startersOf(ctx, u.exe)
	}
	waited, err := u.swapIn(staged, chk)
	if err != nil {
		_ = selfupdate.ClearState(marker)
		if errors.Is(err, selfupdate.ErrPrevInUse) {
			return exitError{2, err.Error()}
		}
		return err
	}
	if waited > 0 {
		fmt.Fprintf(u.out, "waited %s for the binary: another program had it open\n", waited.Round(100*time.Millisecond))
	}
	_ = os.RemoveAll(stage)
	// 9. Restart (restartNew). One that fails has put the previous binary
	// back. When nothing was restarted, the operator restarts, and the new
	// binary is simply what starts.
	st.Step = "restart"
	_ = selfupdate.WriteState(marker, st)
	restart, err := u.restartNew(ctx, o.now, marker, newV, backupPath)
	if err != nil {
		return err
	}
	if restart == nil {
		_ = selfupdate.ClearState(marker)
		_ = catalog.UpdateDone.Audit(ctx, append(who, "restart", "nothing was restarted: the old version runs until Tenant is")...)
		fmt.Fprint(u.out, restartNotice(version.Version, newV, running, tasks))
		return nil
	}
	// 10. Confirm, when a running Tenant answered before the swap: the new
	// version must answer, or the old binary goes back. When none answered
	// (Tenant was not running, or not where this looked), there is nothing to
	// ask: the update ends at the restart, and says that nothing confirmed
	// it. Data is never restored unasked; the command for it is printed.
	if hubUp {
		st.Step = "confirm"
		_ = selfupdate.WriteState(marker, st)
		if !hubRunsVersion(ctx, u.hub, u.token, newV) {
			if err := selfupdate.Rollback(u.exe); err != nil {
				return fmt.Errorf("the hub did not come up on %s, and the rollback failed: %w", newV, err)
			}
			msg := "the hub did not come up on " + newV + "; rolled the binary back"
			if err := restart(ctx, true); err != nil {
				msg += " (restart failed: " + err.Error() + ")"
			}
			_ = selfupdate.ClearState(marker)
			return exitError{1, msg + "; " + restoreHint(backupPath)}
		}
	}
	_ = selfupdate.ClearState(marker)
	by := "the service manager"
	if u.restart == nil {
		by = "serve, by itself"
	}
	_ = catalog.UpdateDone.Audit(ctx, append(who, "restart", by)...)
	fmt.Fprintf(u.out, "updated %s -> %s\n", version.Version, newV)
	if !hubUp {
		fmt.Fprintf(u.out, "not confirmed: no running Tenant answered at %s before the update, so nothing was asked whether %s came up. `tenant update --rollback` puts %s back\n", u.hub, newV, version.Version)
	}
	return nil
}

// swapIn is step 8's swap, on the verdict that the checks fetchRelease made
// add up to (selfupdate.Decide, TEN-636): without one selfupdate.Swap
// installs nothing. A serve that started again by itself after an earlier
// update is kept by the process of the version before (serverestart.go),
// which on Windows still holds that binary's file: it is set aside as a fleet
// child's is (childSwap), and deleted once that process has gone.
func (u *updateEnv) swapIn(staged string, chk selfupdate.Checked) (time.Duration, error) {
	if u.ask == nil {
		return selfupdate.Swap(u.exe, staged, selfupdate.Decide(chk))
	}
	sweepOldBinaries(u.exe)
	return childSwap(u.exe, staged, chk)
}

// restartNew is step 9: the service manager's restart, where it runs Tenant;
// else the running serve is asked to start again by itself. It returns the
// restart that starts Tenant again after a rollback, or nil when nothing was
// restarted: no serve took the request (none runs here, or one from before it
// could). A restart that fails puts the previous binary back (TEN-636):
// nothing has shown that the new version runs here, and the binary on disk is
// then the one that runs, or starts next.
func (u *updateEnv) restartNew(ctx context.Context, now bool, marker, newV, backupPath string) (func(context.Context, bool) error, error) {
	if u.restart != nil {
		if err := u.restart(ctx, now); err != nil {
			return nil, u.notRestarted(ctx, err, marker, newV, backupPath)
		}
		return u.restart, nil
	}
	if u.ask == nil {
		return nil, nil
	}
	took, err := u.ask(ctx, now)
	if err != nil && took { // stopped after serve took the request: it starts again on the new binary
		return nil, fmt.Errorf("%w after serve took the request to start again on %s: nothing confirmed that it came up; `tenant update --rollback` puts %s back", err, newV, version.Version)
	}
	if err != nil {
		return nil, u.notRestarted(ctx, err, marker, newV, backupPath)
	}
	if !took {
		return nil, nil
	}
	return func(ctx context.Context, now bool) error {
		if took, err := u.ask(ctx, now); err != nil || !took {
			return cmp.Or(err, errors.New("nothing took the request to start again"))
		}
		return nil
	}, nil
}

// notRestarted is a restart that failed with the new binary in place: the
// previous binary goes back, the marker with it, and the error says so. When
// the previous binary cannot be put back the marker stays, so that `tenant
// update` and serve go on reporting an update that did not finish.
//
// A turn that ran past the wait stopped nothing: the old version still runs
// and the new one never did. A service manager's restart that failed may
// have stopped Tenant (Windows stops, then starts; launchctl's kickstart
// ends the process first), so the service manager is asked again, now to
// start the old binary, and the error says how that went. Only a version
// that may have run can have migrated data: only then is the restore said.
func (u *updateEnv) notRestarted(ctx context.Context, err error, marker, newV, backupPath string) error {
	if rerr := selfupdate.Rollback(u.exe); rerr != nil {
		return fmt.Errorf("%w; Tenant was not restarted on %s, and the previous binary could not be put back (%v): %s is in place and is what starts next; `tenant update --rollback` tries again to put %s back",
			err, newV, rerr, newV, version.Version)
	}
	_ = selfupdate.ClearState(marker)
	back := fmt.Sprintf("Tenant was not restarted on %s, so the previous binary was put back", newV)
	switch {
	case errors.Is(err, errNotStopped):
		return fmt.Errorf("%w; %s: %s still runs, and the update can be run again", err, back, version.Version)
	case u.restart == nil: // the running serve was not asked, or did not take it: the new version never ran
		return fmt.Errorf("%w; %s: %s is what runs, or starts next", err, back, version.Version)
	}
	// Started even when this update was interrupted: Tenant may be stopped.
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
	defer cancel()
	if serr := u.restart(rctx, true); serr != nil {
		return fmt.Errorf("%w; %s, and starting it failed too (%v): `tenant service start` starts %s; %s", err, back, serr, version.Version, restoreHint(backupPath))
	}
	return fmt.Errorf("%w; %s, and %s was started again; %s", err, back, version.Version, restoreHint(backupPath))
}

// fetchRelease is steps 3 and 4 for one target: the archive release rel
// publishes for goos and goarch, its checksums and, when the release has
// one, the project signature, downloaded into stage; then verified, the
// checksum always and the signature when this build carries the project
// key, and then it is required. `tenant update` takes its own target;
// `tenant fleet update` takes the machine's (fleetupdate.go), so a child is
// sent nothing this Tenant would not install on itself. said is the line
// that tells the operator what was verified, and chk what held, for the
// verdict a swap takes (selfupdate.Decide).
func fetchRelease(ctx context.Context, client *http.Client, gh string, rel selfupdate.Release, goos, goarch, stage string) (archive, said string, chk selfupdate.Checked, err error) {
	asset := selfupdate.AssetName(selfupdate.VersionOf(rel.Tag), goos, goarch)
	for _, name := range []string{asset, "checksums.txt"} {
		url, ok := rel.Assets[name]
		if !ok {
			return "", "", selfupdate.Checked{}, fmt.Errorf("release %s has no %s", rel.Tag, name)
		}
		if err := selfupdate.Download(ctx, client, url, gh, filepath.Join(stage, name)); err != nil {
			return "", "", selfupdate.Checked{}, err
		}
	}
	archive = filepath.Join(stage, asset)
	// The project signature (TEN-542), fetched whenever the release has one
	// (a master sends it on to its machines), checked when this build
	// carries the project key, and then required.
	signed := false
	if url, ok := rel.Assets[selfupdate.SignatureAsset]; ok {
		signed = true
		if err := selfupdate.Download(ctx, client, url, gh, filepath.Join(stage, selfupdate.SignatureAsset)); err != nil {
			return "", "", selfupdate.Checked{}, err
		}
	}
	if chk, err = checkRelease(stage, asset, rel.Tag, signed); err != nil {
		return "", "", selfupdate.Checked{}, err
	}
	if chk.Keys() > 0 {
		return archive, "verified checksum and the project key's signature", chk, nil
	}
	return archive, "verified checksum only (this build of Tenant carries no project key to check a signature with)", chk, nil
}

// checkRelease runs the release rule's checks on what fetchRelease left in
// dir, through selfupdate, which alone records them (selfupdate.Checked): the
// project signature over checksums.txt when this build carries the key, and
// then it is required (signed says the release has one); the archive found in
// those checksums; and its bytes hashed to what they list. Each file is read
// within its bound.
func checkRelease(dir, asset, tag string, signed bool) (selfupdate.Checked, error) {
	chk, err := selfupdate.ReleaseChecks()
	if err != nil {
		return chk, fmt.Errorf("this build's project key does not read (%v), so it takes no update", err)
	}
	sums, err := readReleaseFile(dir, "checksums.txt", selfupdate.MaxChecksums, true)
	if err != nil {
		return chk, err
	}
	if chk.Keys() == 0 {
		chk = chk.Published(sums)
	} else {
		if !signed {
			return chk, fmt.Errorf("release %s carries no project signature (%s), and this build of Tenant takes only a release signed with the project key it carries", tag, selfupdate.SignatureAsset)
		}
		sig, err := readReleaseFile(dir, selfupdate.SignatureAsset, selfupdate.MaxSignature, true)
		if err != nil {
			return chk, fmt.Errorf("release %s: %w", tag, err)
		}
		if chk, err = chk.Signed(sums, sig); err != nil {
			return chk, fmt.Errorf("release %s: %w", tag, err)
		}
	}
	if chk, err = chk.Lists(asset, ""); err != nil {
		return chk, fmt.Errorf("checksums.txt lists no checksum for %s", asset)
	}
	if chk, err = chk.Hashed(filepath.Join(dir, asset)); err != nil {
		return chk, fmt.Errorf("%s: %w", asset, err)
	}
	return chk, nil
}

// rollback is --rollback: the previous binary back, a restart, and the
// data-restore command, since a newer version may have migrated a store.
func (u *updateEnv) rollback(ctx context.Context, marker string, now bool) error {
	if err := selfupdate.Rollback(u.exe); err != nil {
		return err
	}
	if u.restart != nil {
		if err := u.restart(ctx, now); err != nil {
			return err
		}
	}
	_ = selfupdate.ClearState(marker)
	path := "<the pre-update backup>"
	if m, _ := filepath.Glob(filepath.Join(preUpdateBackupDir(u.c.dataDir), "pre-update-*")); len(m) > 0 {
		path = m[len(m)-1]
	}
	fmt.Fprintf(u.out, "rolled the binary back; %s\n", restoreHint(path))
	return nil
}

func restoreHint(backupPath string) string {
	return "if the new version migrated data, restore with: tenant service stop && tenant backup restore " + quoteArg(backupPath) + " --yes && tenant service start"
}

// hubRunsVersion polls /api/status until it reports want. The old process
// may still answer right after the restart, so a mismatch is waited out,
// not failed.
func hubRunsVersion(ctx context.Context, base, token, want string) bool {
	httpc := &http.Client{Timeout: 10 * time.Second}
	deadline := time.Now().Add(updateHealth)
	for {
		if st, err := attachFetchStatus(ctx, httpc, base, token); err == nil && st.Version == want {
			return true
		}
		if !time.Now().Before(deadline) {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(updatePoll):
		}
	}
}

// The rollback point lives beside the data dir, not in it: backup.Create
// refuses a backup inside the directories it captures, and a restore swaps
// the data dir away.
func preUpdateBackupDir(dataDir string) string { return dataDir + "-backups" }

func preUpdateBackupPath(dataDir, from string) string {
	return filepath.Join(preUpdateBackupDir(dataDir), "pre-update-"+from+".tenant-backup")
}

// preUpdateBackup writes the rollback point, unencrypted (no prompt;
// credentials are left out, and migrations never touch them), replacing the
// one from the last update. It is filed like any backup, so the audit trail
// and `tenant privacy status` know it exists.
//
// ponytail: one rollback point; keep N when someone needs to go back two
// versions.
func preUpdateBackup(ctx context.Context, c *commonFlags, dest, surface string) error {
	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		return err
	}
	old, _ := filepath.Glob(filepath.Join(filepath.Dir(dest), "pre-update-*"))
	for _, p := range old {
		if err := os.Remove(p); err != nil {
			return err
		}
	}
	managed, err := managedSecrets(c.cfgDir, c.dataDir)
	if err != nil {
		return err
	}
	res, err := backup.Create(ctx, dest, backupOptions(c, managed, false))
	if err != nil {
		return err
	}
	_ = privacy.NoteBackup(privacy.Data{DataDir: c.dataDir}, res.Path, res.Manifest.CreatedAt)
	_ = catalog.BackupWritten.Audit(ctx, "path", res.Path, "bytes", res.Bytes, "encrypted", false, "actor", actorOperator, "surface", surface)
	return nil
}

// The daily check (D2: check, never apply).

// startUpdateCheck files a marker an interrupted update left behind, deletes
// the binaries an update or a rollback set aside, then looks for a newer
// release 5 minutes after boot and daily after that, an
// hour of jitter either way so a fleet does not poll in step. One
// UpdateAvailable event per new tag; the existing alert rules can turn it
// into a message. Off with "update_check": false.
func startUpdateCheck(ctx context.Context, life *lifecycle.Group, c *commonFlags) {
	reportInterruptedUpdate(ctx, c.dataDir)
	// What an update or a rollback set aside while its process still ran is
	// deleted by the Tenant that starts next: this one (TEN-658).
	if exe, err := selfExe(); err == nil {
		if exe, err = resolveExe(exe); err == nil {
			sweepOldBinaries(exe)
		}
	}
	if !updateCheckOn(c.lc) {
		return
	}
	ctx, cancel := context.WithCancel(ctx)
	life.StartFunc(lifecycle.Drain, "update check", lifecycle.Subsystem, "system", cancel)
	go func() {
		announced := ""
		wait := 5 * time.Minute
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
			updateCheck(ctx, c.lc, nil, "", &announced)
			wait = 23*time.Hour + rand.N(2*time.Hour)
		}
	}()
}

// updateCheckOn: the check runs for a release build that names a
// repository, unless "update_check": false opts out.
func updateCheckOn(lc *launchConfig) bool {
	return !(lc != nil && lc.UpdateCheck != nil && !*lc.UpdateCheck) && !devBuild() && updateRepo() != ""
}

// updateCheck is one check. A tag newer than the running version and not
// yet announced writes UpdateAvailable. A network error is not news, so it
// is silent.
func updateCheck(ctx context.Context, lc *launchConfig, client *http.Client, apiBase string, announced *string) {
	if !updateCheckOn(lc) {
		return
	}
	rel, err := nextRelease(ctx, client, apiBase, updateRepo(), os.Getenv("GITHUB_TOKEN"))
	if err != nil || !newerThanRunning(rel.Tag) || rel.Tag == *announced {
		return
	}
	*announced = rel.Tag
	catalog.UpdateAvailable.Log(ctx, "latest", rel.Tag, "current", version.Version)
}

// reportInterruptedUpdate files the marker of an update that never
// finished, once per boot; `tenant update` finishes it or offers --rollback.
// An update that put this very version in place a moment ago is not one: it
// is watching this start, and clears its marker when serve answers.
func reportInterruptedUpdate(ctx context.Context, dataDir string) {
	st, ok, _ := selfupdate.ReadState(updateMarker(dataDir))
	if !ok || st.To == version.Version && time.Since(st.Started) < updateUnderWay() {
		return
	}
	catalog.UpdateInterrupted.Log(ctx, "from", st.From, "to", st.To, "step", st.Step, "running", version.Version)
}

// checkUpdate (doctor): an update that was interrupted, else whether a newer
// release exists. Doctor has no INFO status: a newer release is reported OK
// with the detail, since it is not a fault.
func checkUpdate(ctx context.Context, e *doctorEnv) checkResult {
	st, ok, err := selfupdate.ReadState(updateMarker(e.c.dataDir))
	if err != nil {
		return checkResult{Status: statusWarn, Detail: err.Error()}
	}
	if ok {
		return checkResult{Status: statusWarn,
			Detail: fmt.Sprintf("the update from %s to %s was interrupted at %s; running %s", st.From, st.To, st.Step, version.Version),
			Fix:    "tenant update (finishes it, or offers --rollback)"}
	}
	repo := updateRepo()
	if devBuild() || repo == "" {
		return checkResult{Status: statusSkip, Detail: "development build; no release to compare with"}
	}
	rel, err := nextRelease(ctx, e.httpc, "", repo, os.Getenv("GITHUB_TOKEN"))
	if err != nil {
		return checkResult{Status: statusSkip, Detail: "offline: " + err.Error()}
	}
	if !newerThanRunning(rel.Tag) {
		return checkResult{Status: statusOK, Detail: "up to date (" + version.Version + ")"}
	}
	return checkResult{Status: statusOK, Detail: fmt.Sprintf("update available: %s (running %s)", rel.Tag, version.Version), Fix: "tenant update"}
}
