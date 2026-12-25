package main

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

func updateStageDir(exe string) string {
	return filepath.Join(filepath.Dir(exe), ".tenant-update")
}

var updatePoll, updateHealth = 3 * time.Second, 90 * time.Second

var (
	updateAPIBase = ""
	updateSmoke   = func(ctx context.Context, staged string) *exec.Cmd {
		return exec.CommandContext(ctx, staged, "version", "--protection")
	}
	updateSmokeSlow, updateSmokeLimit = 20 * time.Second, 90 * time.Second
)

type exitError struct {
	code int
	msg  string
}

func (e exitError) Error() string { return e.msg }

type updateOpts struct {
	check, yes, now, force, rollback bool
	version                          string
	stage                            string
	selfRestart                      bool
}

type updateEnv struct {
	c       *commonFlags
	exe     string
	apiBase string
	hub     string
	token   string
	repo    string
	client  *http.Client
	stdin   io.Reader
	out     io.Writer
	restart func(ctx context.Context, now bool) error
	ask     func(ctx context.Context, now bool) (bool, error)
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
	if err := c.resolve(); err != nil {
		return err
	}
	exe, err := selfExe()
	if err != nil {
		return err
	}
	if exe, err = resolveExe(exe); err != nil {
		return err
	}
	token, _ := dashboardClientToken(c.cfgDir, c.lc, true)
	u := &updateEnv{c: c, exe: exe, apiBase: updateAPIBase, hub: attachBaseURL(*hub, c.lc), token: token, repo: updateRepo(),
		client: &http.Client{Timeout: 10 * time.Minute}, stdin: os.Stdin, out: os.Stdout}
	if spec, err := newServiceSpec(c, actsOnSystem(ctx)); err == nil && !o.selfRestart {
		if ok, _ := spec.installed(ctx); ok {
			u.restart = func(ctx context.Context, now bool) error { return serviceRestart(ctx, spec, u.hub, u.token, now) }
		}
	}
	if u.restart == nil {
		u.ask = func(ctx context.Context, now bool) (bool, error) {
			if !now {
				if err := waitDrained(ctx, u.hub, u.token, drainTimeout); err != nil {
					return false, err
				}
			}
			return askServeRestart(ctx, c.dataDir, "an update", serveRestartTake)
		}
	}
	return runUpdate(ctx, u, o)
}

func updateRepo() string {
	if r := os.Getenv("TENANT_UPDATE_REPO"); r != "" {
		return r
	}
	return version.Repo
}

func devBuild() bool {
	return version.Version == "0.0.1" || version.Dirty == "true" || strings.Contains(version.Version, "-dev.")
}

func nextRelease(ctx context.Context, client *http.Client, apiBase, repo, token string) (selfupdate.Release, error) {
	if selfupdate.Pre(version.Version) && !devBuild() {
		return selfupdate.Newest(ctx, client, apiBase, repo, token, selfupdate.Stage(version.Version))
	}
	return selfupdate.Latest(ctx, client, apiBase, repo, token)
}

func newerThanRunning(tag string) bool {
	v := selfupdate.VersionOf(tag)
	if c, ok := selfupdate.Compare(v, version.Version); ok {
		return c > 0
	}
	return v != version.Version
}

func olderThanRunning(tag string) bool {
	v := selfupdate.VersionOf(tag)
	if c, ok := selfupdate.Compare(v, version.Version); ok {
		return c < 0
	}
	return v != version.Version
}

func updateMarker(dataDir string) string { return filepath.Join(dataDir, "update-state.json") }

func exeName() string {
	if runtime.GOOS == "windows" {
		return "tenant.exe"
	}
	return "tenant"
}

func runUpdate(ctx context.Context, u *updateEnv, o updateOpts) (err error) {
	marker := updateMarker(u.c.dataDir)
	if o.rollback {
		return u.rollback(ctx, marker, o.now)
	}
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
	if devBuild() && !o.force {
		return exitError{2, "this is a development build (" + strings.TrimSpace(version.String()) + "), not a release, so no release is its next version. " +
			"To replace it with a release: tenant update --force (the latest release), or tenant update --force --version vX.Y.Z"}
	}
	if u.repo == "" {
		return exitError{2, "no release source: this build names no repository (TENANT_UPDATE_REPO=owner/name sets one)"}
	}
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
	stage := updateStageDir(u.exe)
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
	member := exeName()
	staged := filepath.Join(stage, member)
	if err := selfupdate.ExtractBinary(archive, staged, member); err != nil {
		return err
	}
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
	f, isFile := u.stdin.(*os.File)
	atTerminal := !isFile || fileIsTerminal(f)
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
	surface := surfaceCLI
	if o.selfRestart {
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
	if err := preUpdateBackup(ctx, u.c, backupPath, surface); err != nil {
		return err
	}
	fmt.Fprintf(u.out, "backup written: %s\n", backupPath)
	st = selfupdate.State{From: version.Version, To: newV, Step: "swap", Started: time.Now()}
	if err := selfupdate.WriteState(marker, st); err != nil {
		return err
	}
	hubUp := false
	if u.restart != nil || u.ask != nil {
		_, err := attachFetchStatus(ctx, &http.Client{Timeout: 10 * time.Second}, u.hub, u.token)
		hubUp = err == nil
	}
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

func (u *updateEnv) swapIn(staged string, chk selfupdate.Checked) (time.Duration, error) {
	if u.ask == nil {
		return selfupdate.Swap(u.exe, staged, selfupdate.Decide(chk))
	}
	sweepOldBinaries(u.exe)
	return childSwap(u.exe, staged, chk)
}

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
	if err != nil && took {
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
	case u.restart == nil:
		return fmt.Errorf("%w; %s: %s is what runs, or starts next", err, back, version.Version)
	}
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
	defer cancel()
	if serr := u.restart(rctx, true); serr != nil {
		return fmt.Errorf("%w; %s, and starting it failed too (%v): `tenant service start` starts %s; %s", err, back, serr, version.Version, restoreHint(backupPath))
	}
	return fmt.Errorf("%w; %s, and %s was started again; %s", err, back, version.Version, restoreHint(backupPath))
}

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

func preUpdateBackupDir(dataDir string) string { return dataDir + "-backups" }

func preUpdateBackupPath(dataDir, from string) string {
	return filepath.Join(preUpdateBackupDir(dataDir), "pre-update-"+from+".tenant-backup")
}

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

func startUpdateCheck(ctx context.Context, life *lifecycle.Group, c *commonFlags) {
	reportInterruptedUpdate(ctx, c.dataDir)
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

func updateCheckOn(lc *launchConfig) bool {
	return !(lc != nil && lc.UpdateCheck != nil && !*lc.UpdateCheck) && !devBuild() && updateRepo() != ""
}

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

func reportInterruptedUpdate(ctx context.Context, dataDir string) {
	st, ok, _ := selfupdate.ReadState(updateMarker(dataDir))
	if !ok || st.To == version.Version && time.Since(st.Started) < updateUnderWay() {
		return
	}
	catalog.UpdateInterrupted.Log(ctx, "from", st.From, "to", st.To, "step", st.Step, "running", version.Version)
}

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
