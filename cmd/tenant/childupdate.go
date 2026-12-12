package main

// childupdate.go (TEN-533): a fleet
// child replaced by a newer Tenant its master sent over the link, with no way
// to the internet of its own and no moment at which the machine has no
// working child.
//
// How it goes, and who does what:
//
//  0. Whose word it is taken on (decision A71, child.json "updates"). By
//     default the release's own: the master's first piece of each send, the
//     one with no data, carries the release's checksums.txt and its project
//     signature (verifyRelease), and nothing else is taken until they verify
//     on this machine with the project key built into its binary. With
//     "updates": "master", the SHA-256 the master names, as before.
//  1. The master sends the archive in pieces with its SHA-256 (fleet/update).
//     The child keeps them in <dir>-data/update/<sha256>.part and touches
//     nothing else until the last piece is in and the whole file hashes to
//     what the master said. Then it unpacks the binary for this OS beside the
//     installed one (same filesystem, for the swap), and runs it with
//     `version`: it must run here and say the version it was sent as. Only
//     then does the master hear "applying". Any failure up to here deletes
//     what arrived and changes nothing. One case goes on unproven: a first
//     run that has not ended after childSmokeWait, which is as long as the
//     master's wait for a piece's answer allows. Where a virus scanner reads
//     every program it has not seen before it lets it start, a first run can
//     take longer, and every update is such a program (TEN-641). That run is
//     not stopped: the master hears "applying", and step 2 waits for it.
//  2. The trial. The running child lets the calls it is running finish
//     (childDrain; its master sends it no new one from "applying" on, and
//     keeps them back until this machine says how the update went:
//     fleet.Manager, TEN-552). Then it drops its link, ends its background
//     commands and its browser, gives up its audit log, waits for a first
//     run that had not ended (it has childSmokeLimit from its start; one
//     that fails is the update rolled back), and starts the new
//     binary from where it was unpacked, as `child run --trial`, reading its
//     standard input: the trial ends when the old child closes it or dies.
//     The old child waits, up to childUpdateHealth, for the trial to say hello
//     to the master (child-update.json goes to StepProven). If the trial
//     exits, or the time passes, the old child stops it, deletes it, records
//     why, and takes its link back on the old version: rolled back.
//  3. The swap. The trial proved the new binary starts and reaches the
//     master on this machine. The old child stops it, records StepCommit with
//     a deadline, and swaps the binaries the way `tenant update` does
//     (selfupdate.Swap), keeping the old one beside it. The swap takes the
//     verdict of what steps 0 and 1 checked (selfupdate.Decide, TEN-636).
//  4. The restart, by the child itself, not by the service manager (whose
//     restart rules differ by OS and by what an operator installed): on
//     Linux and macOS the process execs the new binary in place, same
//     process, same unit; on Windows, which has no exec, the process stays as
//     a keeper of the new one (childKeep), passing a stop on to it and
//     starting it again when it asks. So does a process on a system whose
//     exec answers "function not implemented" (VMware ESXi).
//  5. The new child reads StepCommit. Its first hello to the master marks the
//     update done. If the deadline passes first, it puts the old binary back
//     itself and restarts into it: rolled back.
//
// A process that starts on the directory and finds an update in progress
// that is not its own to confirm (the old child was killed during the trial,
// or between the steps) finishes it as rolled back: the installed binary is
// the old one until the swap, and the swap is the last thing before the
// restart.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"tenant/internal/fleet"
	"tenant/internal/fsperm"
	"tenant/internal/procprotect"
	"tenant/internal/selfupdate"
	"tenant/internal/version"
)

// childRestartCode is the exit code with which a child kept by an older
// process (Windows, childKeep) asks to be started again: after its own
// update, or after it put the old binary back. EX_TEMPFAIL.
const childRestartCode = 75

// errNotReplaced: the new version could not be started in this process's
// place, and this process is still the old one.
var errNotReplaced = errors.New("the new version could not be started")

var (
	// childUpdateHealth is how long the new binary has to reach the master,
	// in its trial and again once it is installed. Tests shorten it.
	childUpdateHealth = 60 * time.Second
	// childUpdateDrain is how long a child with an update to apply gives the
	// calls it is running to finish before it drops its link (childDrain).
	// With childUpdateHealth it has to fit inside fleet.UpdateHold, the time
	// the master keeps new calls back for. Tests shorten it.
	childUpdateDrain = 2 * time.Minute
	// childSmokeWait is how long the answer to an archive's last piece waits
	// for the new binary's first run on this machine, `version`. The master
	// gives a piece's answer 30 seconds (fleetPieceWait), an older master
	// too, so this stays well inside that. Tests shorten it.
	childSmokeWait = 20 * time.Second
	// childSmokeLimit is all the time that first run has. A run that goes on
	// past childSmokeWait is not stopped (TEN-641): the update goes on, and
	// waits for the run before the trial (childApply). The wait runs beside
	// the one for the calls that are running, so it adds nothing to the time
	// fleet.UpdateHold allows for. Tests shorten it.
	childSmokeLimit = 90 * time.Second
	// childCommand starts this binary, or the one an update unpacked, again:
	// the smoke test, the trial, the restart. With no console window: a child
	// runs as a service with no console, and Windows would open one for a
	// console program it starts. Tests replace it with a helper process.
	childCommand = func(ctx context.Context, exe string, args ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, exe, args...)
		childNoWindow(cmd)
		return cmd
	}
)

// childStageDir is where an update's binary is unpacked: beside the
// installed one, so the swap is a rename on one filesystem.
func childStageDir(exe string) string {
	return filepath.Join(filepath.Dir(exe), ".tenant-child-update")
}

// removeStage removes what an update unpacked beside the installed binary.
// On Windows a binary that has just run can stay held for a moment after its
// process ended (the system, or a scanner, still has the file open), and a
// single try then leaves the copy where it is: so it tries for a few seconds.
func removeStage(exe string) {
	dir := childStageDir(exe)
	for try := 0; os.RemoveAll(dir) != nil && try < 50; try++ {
		time.Sleep(100 * time.Millisecond)
	}
}

// childStaged is an update whose archive arrived whole and checked, and whose
// binary is unpacked and ran, or (first) is still on its first run.
type childStaged struct {
	to, sha, binary string
	// first is the binary's first run when it had not ended by the time the
	// master had to be answered; nil when it had, and well.
	first *childFirstRun
	// checked is what held of the archive, for the verdict the swap takes
	// (selfupdate.Decide): the rule it was taken under and its checks.
	checked selfupdate.Checked
}

// childFirstRun is a new binary's first run on this machine, `version`: it
// must run here, and say it is the version it was sent as.
type childFirstRun struct {
	done chan error // how it ended, once
	took time.Duration
	stop context.CancelFunc
}

// startFirstRun runs bin with `version`, for up to childSmokeLimit. The run
// is not tied to the call that brought the archive's last piece: that call
// is answered while the run may still be going.
func startFirstRun(bin, want string) *childFirstRun {
	limit, began := childSmokeLimit, time.Now()
	ctx, stop := context.WithTimeout(context.Background(), limit)
	r := &childFirstRun{done: make(chan error, 1), stop: stop}
	cmd := childCommand(ctx, bin, "version")
	go func() {
		defer stop()
		out, err := procprotect.Output(cmd)
		r.took = time.Since(began)
		switch f := strings.Fields(string(out)); {
		case err != nil:
			r.done <- fmt.Errorf("the new binary does not run on this machine (%s/%s): %v", runtime.GOOS, runtime.GOARCH, firstRunFailure(ctx, limit, err))
		case len(f) < 2 || f[1] != want:
			said, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
			r.done <- fmt.Errorf("the new binary says it is %s, not version %s", fleetQuote(said), want)
		default:
			r.done <- nil
		}
	}()
	return r
}

// firstRan waits for a first run that had not ended when the master was
// answered, and says how it ended. With none to wait for it is nil at once.
func (s childStaged) firstRan(ctx context.Context, log *slog.Logger) error {
	if s.first == nil {
		return nil
	}
	select {
	case err := <-s.first.done:
		if err == nil {
			log.Info("fleet child: the new binary answered on its first run", "after", s.first.took.Round(100*time.Millisecond).String())
		}
		return err
	case <-ctx.Done():
		s.first.stop()
		return errors.New("the child was stopped before the new version had first run")
	}
}

// childUpdater takes the pieces of an update (fleet.ClientConfig.Update).
type childUpdater struct {
	dir, exe string
	log      *slog.Logger
	ready    chan childStaged // the staged update, for childRun to apply

	mu       sync.Mutex
	applying *childStaged
	verified string             // the SHA-256 the release's verified material lists for this machine's archive
	checked  selfupdate.Checked // what verifyRelease established about that material
}

var (
	// childReleaseRepo is the release identity an update's signature is
	// matched against: the repository this binary was built from, stamped
	// in at release time (version.Repo). Never the master's word, never the
	// environment: a child that could be told whose signature to accept
	// would accept anyone's. Tests replace it.
	childReleaseRepo = func() string { return version.Repo }
	// childFetchChecksums fetches the checksums that repo itself publishes
	// for its release of version, over HTTPS (selfupdate.PublishedChecksums):
	// what a machine that can check no signature holds its master's archive
	// against. Tests replace it.
	childFetchChecksums = func(ctx context.Context, repo, version string) ([]byte, error) {
		return selfupdate.PublishedChecksums(ctx, nil, "", repo, "v"+version)
	}
)

// errNoReleaseIdentity: this build names no release, so the default rule
// can verify nothing. Said at install, in status, and to the master.
const errNoReleaseIdentity = "this build of Tenant names no release to verify an update against (a development build), and this machine takes only updates whose release signature it verified: it refuses every update until `tenant child updates master` makes it trust its master's hash"

// childReason keeps what the master is told one bounded sentence.
func childReason(err error) error {
	s := err.Error()
	if len(s) > 1024 {
		s = strings.ToValidUTF8(s[:1024], "") + "..."
	}
	return errors.New(s)
}

// verifyRelease is the default rule (decisions A71, TEN-542), on this
// machine: the archive named is this machine's for the version named; the
// checksums are signed with the project key this binary carries, and that
// signature is required; and the verified checksums list the archive with the
// SHA-256 the master sent. The archive itself is then checked against that
// hash when it is whole. A machine whose binary carries no key (a fork's
// build that sets none) can check no signature and asks the repository itself
// instead (verifyPublished), which is the one step here that needs the
// network. It says which check it was (fleet.VerifiedProjectKey,
// fleet.VerifiedPublished), and what selfupdate recorded of the checks it ran
// (selfupdate.Checked), which the verdict at the swap is given.
func (u *childUpdater) verifyRelease(ctx context.Context, p fleet.Update) (string, selfupdate.Checked, error) {
	repo := childReleaseRepo()
	chk, err := selfupdate.ReleaseChecks()
	if err != nil {
		return "", chk, fmt.Errorf("this build's project key does not read (%v), and this machine takes no update until it runs a build whose key does", err)
	}
	switch want := selfupdate.AssetName(p.Version, runtime.GOOS, runtime.GOARCH); {
	case repo == "" && chk.Keys() == 0:
		return "", chk, errors.New(errNoReleaseIdentity)
	case p.Asset == "" || len(p.Checksums) == 0:
		return "", chk, errors.New("the master sent no release checksums or signature with the update, and this machine takes only an update whose release it verified " +
			"(update the master's Tenant, or on this machine `tenant child updates master`)")
	case p.Asset != want:
		return "", chk, fmt.Errorf("the archive is %s, not %s, this machine's for version %s", fleetQuote(p.Asset), want, fleetQuote(p.Version))
	case chk.Keys() == 0:
		// A build that names no release and carries no key was refused above,
		// so there is a repository to ask.
		return verifyPublished(ctx, p, repo, chk)
	case len(p.Signature) == 0:
		return "", chk, errors.New("the master sent no project signature with the release (its Tenant may be older, or the release carries none), and this machine takes only a release signed with the project key its Tenant carries " +
			"(`tenant child updates master` on this machine trusts the master's hash instead)")
	}
	if chk, err = chk.Signed(p.Checksums, p.Signature); err != nil {
		return "", chk, fmt.Errorf("the release's project signature does not verify on this machine: %v", err)
	}
	if chk, err = chk.Lists(p.Asset, p.SHA256); err != nil {
		return "", chk, err
	}
	return fleet.VerifiedProjectKey, chk, nil
}

// verifyPublished is the default rule on a machine that can check no
// signature: its Tenant carries no project key. It asks the repository its
// own Tenant was built from, over HTTPS, for the checksums of the release
// named, and the archive is taken only if they list it with the SHA-256 the
// master sent. The proof is the repository's own word, fetched by this
// machine, never the master's: a master cannot have an archive installed
// here that is not that release's. It is what `tenant update` checks on a
// build with no key. What it does not withstand, and a signature does:
// someone who can answer for the repository's host to this machine as well
// as for its master. A machine whose Tenant carries the key never comes
// here, so that it cannot be talked down to this.
func verifyPublished(ctx context.Context, p fleet.Update, repo string, chk selfupdate.Checked) (string, selfupdate.Checked, error) {
	// Both go into an address. The repository is this binary's own; the
	// version is the master's word, and is held to a version's form.
	if !repoShape.MatchString(repo) || strings.Contains(repo, "..") || !releaseShape.MatchString(p.Version) {
		return "", chk, fmt.Errorf("this machine can check no signature, and cannot ask for a release's checksums either: %s is not a release's version, or %s not a repository", fleetQuote(p.Version), fleetQuote(repo))
	}
	fctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	sums, err := childFetchChecksums(fctx, repo, p.Version)
	if err != nil {
		return "", chk, fmt.Errorf("this machine can check no signature (its Tenant carries no project key), so it asked %s itself for release %s's checksums, and did not get them: %v. "+
			"To update it: on the machine, `tenant update --version v%s`, then restart its child; or `tenant child updates master` there, and it takes its master's word", repo, p.Version, err, p.Version)
	}
	switch got, ok := selfupdate.ParseChecksums(bytes.NewReader(sums))[p.Asset]; {
	case !ok:
		return "", chk, fmt.Errorf("release %s of %s, as this machine fetched its checksums, lists no %s", p.Version, repo, p.Asset)
	case got != p.SHA256:
		return "", chk, fmt.Errorf("the archive is not the one release %s of %s lists: this machine fetched that release's checksums itself, and they give another SHA-256 for %s than the master named", p.Version, repo, p.Asset)
	}
	chk, err = chk.Published(sums).Lists(p.Asset, p.SHA256)
	if err != nil {
		return "", chk, err
	}
	return fleet.VerifiedPublished, chk, nil
}

func newChildUpdater(dir, exe string, log *slog.Logger) *childUpdater {
	return &childUpdater{dir: dir, exe: exe, log: log, ready: make(chan childStaged, 1)}
}

// reset forgets an update that was rolled back, so another can be sent.
func (u *childUpdater) reset() {
	u.mu.Lock()
	u.applying = nil
	u.mu.Unlock()
}

// piece takes one piece of an archive. The master's pieces come in order; a
// piece at another offset, or one with no data, is answered with how much is
// here, and the master goes on from there. What arrives is kept on disk under
// its SHA-256, so a link that drops mid-transfer goes on where it stopped.
func (u *childUpdater) piece(ctx context.Context, p fleet.Update) (fleet.UpdateAck, error) {
	ack, err := u.take(ctx, p)
	if err != nil {
		return fleet.UpdateAck{}, childReason(err)
	}
	return ack, nil
}

func (u *childUpdater) take(ctx context.Context, p fleet.Update) (fleet.UpdateAck, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	// The rule is child.json's as it is now: the operator's word on this
	// machine, read at every piece.
	child, err := fleet.LoadChild(fleet.ChildPath(u.dir))
	if err != nil {
		return fleet.UpdateAck{}, err
	}
	rule := child.Rule()
	if u.applying != nil {
		if u.applying.sha == p.SHA256 {
			return fleet.UpdateAck{Received: p.Size, Applying: true, Rule: string(rule)}, nil
		}
		return fleet.UpdateAck{}, errors.New("this machine is already applying another update")
	}
	dir := filepath.Join(childDataDir(u.dir), "update")
	if err := fsperm.MkdirAll(dir); err != nil {
		return fleet.UpdateAck{}, err
	}
	// One transfer at a time: anything else in the folder is an older one.
	part := filepath.Join(dir, p.SHA256+".part") // p.SHA256 is 64 lowercase hex digits (fleet.Update.validate)
	how, chk, err := u.checksFor(ctx, p, rule)
	if err != nil {
		_ = os.Remove(part) // nothing of an archive this machine will not take stays
		return fleet.UpdateAck{}, fmt.Errorf("%w; nothing was changed", err)
	}
	ack, err := u.write(ctx, p, dir, part, chk)
	ack.Rule, ack.Verified = string(rule), how
	return ack, err
}

// write takes one piece of an archive whose rule has been applied: chk is
// what held of the archive under it.
// checksFor starts what the swap's verdict will be given, under the rule in
// force on this machine, read from its own child.json by take: under the
// master rule the archive is held to the SHA-256 the master named; under the
// release rule the release's material is verified first (verifyRelease),
// once per archive. Only this function may start the master rule's checks
// (internal/archtest): which rule applies is this machine's word, not a
// caller's. A rule that is neither fails closed.
func (u *childUpdater) checksFor(ctx context.Context, p fleet.Update, rule fleet.UpdateRule) (string, selfupdate.Checked, error) {
	switch rule {
	case fleet.UpdatesMaster:
		return "", selfupdate.MasterChecks(p.SHA256), nil
	case fleet.UpdatesRelease:
	default:
		return "", selfupdate.Checked{}, fmt.Errorf("this machine's update rule %q is neither %q nor %q", rule, fleet.UpdatesRelease, fleet.UpdatesMaster)
	}
	sent := p.Asset != "" || len(p.Checksums) > 0 || len(p.Signature) > 0
	if sent || u.verified != p.SHA256 {
		u.verified = ""
		how, checked, err := u.verifyRelease(ctx, p)
		if err != nil {
			return "", checked, err
		}
		u.verified, u.checked = p.SHA256, checked
		return how, checked, nil
	}
	return "", u.checked, nil
}

func (u *childUpdater) write(ctx context.Context, p fleet.Update, dir, part string, chk selfupdate.Checked) (fleet.UpdateAck, error) {
	if old, err := os.ReadDir(dir); err == nil {
		for _, e := range old {
			if e.Name() != filepath.Base(part) {
				_ = os.RemoveAll(filepath.Join(dir, e.Name()))
			}
		}
	}
	var have int64
	if fi, err := os.Stat(part); err == nil {
		have = fi.Size()
	}
	if have > p.Size {
		_ = os.Remove(part)
		have = 0
	}
	if len(p.Data) == 0 || p.Offset != have {
		return fleet.UpdateAck{Received: have}, nil
	}
	f, err := fsperm.OpenFile(part, os.O_WRONLY|os.O_CREATE|os.O_APPEND)
	if err != nil {
		return fleet.UpdateAck{}, err
	}
	_, err = f.Write(p.Data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(part) // a torn piece: start again
		return fleet.UpdateAck{}, err
	}
	if have += int64(len(p.Data)); have < p.Size {
		return fleet.UpdateAck{Received: have}, nil
	}
	// Whole. Untrusted until its hash is the one it was sent with.
	defer os.Remove(part)
	chk, err = chk.Hashed(part) // held to the SHA-256 it was sent with: the master's, which a release's checksums list under the release rule
	if errors.Is(err, selfupdate.ErrMismatch) {
		u.log.Warn("fleet child: an update arrived damaged and was deleted", "err", err)
		return fleet.UpdateAck{}, errors.New("the archive that arrived does not hash to the SHA-256 it was sent with: it was deleted and nothing was changed")
	}
	if err != nil {
		return fleet.UpdateAck{}, err
	}
	bin, first, err := u.stage(ctx, part, p.Version)
	if err != nil {
		removeStage(u.exe)
		return fleet.UpdateAck{}, fmt.Errorf("%w; nothing was changed", err)
	}
	s := childStaged{to: p.Version, sha: p.SHA256, binary: bin, first: first, checked: chk}
	u.applying = &s
	select {
	case u.ready <- s:
	default:
	}
	u.log.Info("fleet child: an update arrived whole and checked; applying it", "to", p.Version)
	return fleet.UpdateAck{Received: p.Size, Applying: true}, nil
}

// stage unpacks this OS's binary from the archive beside the installed one
// and runs it once: it must run here, and say it is version want. A first
// run that has not ended after childSmokeWait is returned still going, for
// childApply to wait for: the master is owed its answer by then.
func (u *childUpdater) stage(ctx context.Context, archive, want string) (string, *childFirstRun, error) {
	ext, err := archiveKind(archive)
	if err != nil {
		return "", nil, err
	}
	named := archive + ext // ExtractBinary goes by the name
	if err := os.Rename(archive, named); err != nil {
		return "", nil, err
	}
	defer os.Remove(named)
	stage := childStageDir(u.exe)
	if err := os.RemoveAll(stage); err != nil {
		return "", nil, err
	}
	if err := os.MkdirAll(stage, 0o700); err != nil {
		return "", nil, fmt.Errorf("the folder of this machine's tenant binary cannot be written to: %w", err)
	}
	bin := filepath.Join(stage, exeName())
	if err := selfupdate.ExtractBinary(named, bin, exeName()); err != nil {
		return "", nil, fmt.Errorf("the archive is not a Tenant for this machine (%s/%s): %w", runtime.GOOS, runtime.GOARCH, err)
	}
	// macOS: as `tenant update` does (codesign.go), before it first runs.
	if signsBinaries {
		if err := signHardened(ctx, bin); err != nil {
			return "", nil, fmt.Errorf("the new binary could not be signed with the hardened runtime: %w", err)
		}
	}
	first := startFirstRun(bin, want)
	wait := time.NewTimer(childSmokeWait)
	defer wait.Stop()
	select {
	case err := <-first.done:
		if err != nil {
			return "", nil, err
		}
		return bin, nil, nil
	case <-wait.C:
		u.log.Info("fleet child: the new binary has not answered yet on its first run; the update goes on, and waits for it before the trial",
			"after", childSmokeWait.String(), "limit", childSmokeLimit.String())
		return bin, first, nil
	case <-ctx.Done():
		first.stop()
		<-first.done
		return "", nil, ctx.Err()
	}
}

// firstRunFailure says why the first run of a new binary failed. A run that
// is stopped at its time limit leaves "exit status 1" on Windows, which
// reads like a binary that cannot run. So the limit is named, and for a
// binary that ended by itself, the first line it wrote.
func firstRunFailure(ctx context.Context, wait time.Duration, err error) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("it did not answer within %s and was stopped", wait)
	}
	var ended *exec.ExitError
	if errors.As(err, &ended) {
		if said, _, _ := strings.Cut(strings.TrimSpace(string(ended.Stderr)), "\n"); said != "" {
			return fmt.Errorf("%w: %s", err, fleetQuote(said))
		}
	}
	return err
}

// archiveKind tells a zip from a gzip'd tar by their first bytes.
func archiveKind(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	var head [4]byte
	if _, err := io.ReadFull(f, head[:]); err == nil {
		switch {
		case string(head[:]) == "PK\x03\x04":
			return ".zip", nil
		case head[0] == 0x1f && head[1] == 0x8b:
			return ".tar.gz", nil
		}
	}
	return "", errors.New("the archive is neither a zip nor a gzip'd tar")
}

// --- the update, step by step ---

func childUpdateNow() time.Time { return time.Now().UTC().Truncate(time.Second) }

// childDrain is step 2's first half (TEN-552): before the child drops its
// link for an update, the calls it is running get to finish, up to
// childUpdateDrain. A call cut off by the restart is one whose outcome its
// master cannot know. The master sends no new call meanwhile (it keeps them
// back from the moment this machine said "applying"), so the count only
// falls; an older master still sends them, and then the limit is what ends
// the wait. The calls still running at the limit end with the link, as every
// running call did before.
func childDrain(ctx context.Context, running func() int, log *slog.Logger) {
	n := running()
	if n == 0 {
		return
	}
	log.Info("fleet child: an update is ready; the calls that are running finish first", "calls", n, "limit", childUpdateDrain)
	for deadline := time.Now().Add(childUpdateDrain); n > 0 && time.Now().Before(deadline) && sleepCtx(ctx, 100*time.Millisecond); {
		n = running()
	}
	if n > 0 && ctx.Err() == nil {
		log.Warn("fleet child: calls are still running after the time an update gives them; they end with the restart", "calls", n, "limit", childUpdateDrain)
	}
}

// rolledBack records an update as rolled back, and why.
func rolledBack(dir string, st fleet.ChildUpdate, reason string, log *slog.Logger) {
	st.State, st.Step, st.Reason, st.At, st.Deadline = fleet.UpdateRolledBack, "", reason, childUpdateNow(), time.Time{}
	if err := fleet.WriteChildUpdate(dir, st); err != nil {
		log.Warn("fleet child: could not record the rolled-back update", "err", err)
	}
	log.Warn("fleet child: update rolled back; this machine runs the version it had", "from", st.From, "to", st.To, "why", reason)
}

// childApply is steps 2 and 3: the trial run of the staged binary, and its
// swap into place once it has reached the master. restart is true when the
// new binary is in place and this process must give way to it; false when
// the update was rolled back and this process carries on with the old one.
// The link, the tools and the audit log are already given up.
func childApply(ctx context.Context, dir, exe string, s childStaged, log *slog.Logger) (restart bool) {
	st := fleet.ChildUpdate{UpdateReport: fleet.UpdateReport{From: version.Version, To: s.to, State: fleet.UpdateTrial, At: childUpdateNow()},
		Step: fleet.StepTrial, SHA256: s.sha}
	if err := fleet.WriteChildUpdate(dir, st); err != nil {
		removeStage(exe)
		log.Warn("fleet child: the update was not applied: its state cannot be recorded", "err", err)
		return false
	}
	fail := func(reason string) bool {
		removeStage(exe)
		rolledBack(dir, st, reason, log)
		return false
	}
	// A first run that had not ended when the master had to be answered
	// (stage): it is what says this binary runs here and is the version
	// asked for, so the trial waits for it.
	if err := s.firstRan(ctx, log); err != nil {
		return fail(err.Error())
	}
	trial, err := startChildProc(s.binary, dir, "--trial")
	if err != nil {
		return fail("the new version could not be started: " + err.Error())
	}
	proven := false
	deadline := time.NewTimer(childUpdateHealth)
	defer deadline.Stop()
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	for !proven {
		select {
		case <-ctx.Done():
			trial.stop()
			return fail("the child was stopped during the trial run of the new version")
		case <-trial.done:
			return fail("the new version stopped before it reached the master: " + trial.result())
		case <-deadline.C:
			trial.stop()
			return fail(fmt.Sprintf("the new version did not reach the master within %s", childUpdateHealth))
		case <-tick.C:
			cur, ok, _ := fleet.ReadChildUpdate(dir)
			proven = ok && cur.Step == fleet.StepProven && cur.To == s.to
		}
	}
	trial.stop()
	st.Step, st.Deadline = fleet.StepCommit, childUpdateNow().Add(2*childUpdateHealth)
	if err := fleet.WriteChildUpdate(dir, st); err != nil {
		return fail("the update's state cannot be recorded: " + err.Error())
	}
	waited, err := childSwap(exe, s.binary, s.checked)
	if err != nil {
		return fail("the new version could not be put in place: " + err.Error())
	}
	if waited > 0 {
		log.Info("fleet child: waited for the binary, which another program had open", "waited", waited.Round(100*time.Millisecond).String())
	}
	removeStage(exe)
	log.Info("fleet child: the new version reached the master in its trial and is in place; restarting into it", "to", s.to)
	return true
}

// childProc is a child process of a child: a trial, or (Windows) the child a
// keeper keeps. It reads its standard input and ends when that closes.
type childProc struct {
	cmd   *exec.Cmd
	in    io.Closer
	kill  context.CancelFunc
	done  chan struct{}
	err   error
	once  sync.Once
	until time.Duration
	said  *tailBuffer // the end of what it wrote to standard error
}

// tailBuffer keeps the last bytes written to it.
type tailBuffer struct {
	mu  sync.Mutex
	buf []byte
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if over := len(t.buf) - 4096; over > 0 {
		t.buf = t.buf[over:]
	}
	return len(p), nil
}

// last is the last line written that is not empty, cut short.
func (t *tailBuffer) last() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	lines := strings.Split(strings.TrimSpace(string(t.buf)), "\n")
	line := strings.TrimSpace(lines[len(lines)-1])
	if len(line) > 200 {
		line = line[:200] + "..."
	}
	return line
}

func startChildProc(exe, dir string, mode string) (*childProc, error) {
	ctx, kill := context.WithCancel(context.Background())
	cmd := childCommand(ctx, exe, "child", "run", "--dir", dir, mode)
	said := &tailBuffer{}
	cmd.Stderr = said
	if mode == "--kept" && runtime.GOOS != "windows" {
		// A kept child off Windows writes its log where this process does (a
		// file an operator redirected it to): the log goes on after an update.
		cmd.Stderr = os.Stderr
	}
	var in io.WriteCloser
	var err error
	procprotect.Child(cmd)
	procprotect.Ordinary(func() { // the pipes, its input and its standard error, are made here
		if in, err = cmd.StdinPipe(); err == nil {
			err = cmd.Start()
		}
	})
	if err != nil {
		kill()
		return nil, err
	}
	p := &childProc{cmd: cmd, in: in, kill: kill, done: make(chan struct{}), until: 30 * time.Second, said: said}
	go func() {
		p.err = cmd.Wait()
		close(p.done)
	}()
	return p, nil
}

// stop asks the process to end (its standard input closes), and kills it if
// it has not within until.
func (p *childProc) stop() {
	p.once.Do(func() {
		_ = p.in.Close()
		select {
		case <-p.done:
		case <-time.After(p.until):
			p.kill()
			<-p.done
		}
		p.kill()
	})
}

// result is how the process ended, in words, with the last line it wrote
// to standard error. Call it after done.
func (p *childProc) result() string {
	out := "it exited with code 0"
	var exit *exec.ExitError
	if errors.As(p.err, &exit) {
		out = fmt.Sprintf("it exited with code %d", exit.ExitCode())
	} else if p.err != nil {
		out = p.err.Error()
	}
	if line := p.said.last(); line != "" {
		out += " (" + line + ")"
	}
	return out
}

// code is the process's exit code, -1 when it did not exit by itself.
func (p *childProc) code() int {
	var exit *exec.ExitError
	switch {
	case p.err == nil:
		return 0
	case errors.As(p.err, &exit):
		return exit.ExitCode()
	}
	return -1
}

// childKeep runs the child at exe as `child run --kept` until ctx ends,
// which it passes on by closing the child's standard input. A child that
// exits with childRestartCode is started again, from whatever binary is at
// exe by then: after its own update, or after it put the old one back. Any
// other end is this process's end, with the same code. The keeper holds
// nothing of the child's (no link, no audit log, no tools). On Windows it is
// in this process's job, so the child dies with it however it ends; on a
// system with no exec (childReplace) the child ends when its standard input
// closes, which this process's end does.
func childKeep(ctx context.Context, exe, dir string, log *slog.Logger) error {
	for first := true; ; first = false {
		p, err := startChildProc(exe, dir, "--kept")
		if err != nil && first {
			return fmt.Errorf("%w: %v", errNotReplaced, err)
		}
		if err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			p.stop()
			return nil
		case <-p.done:
		}
		p.stop()
		switch p.code() {
		case 0: // stopped by itself: revoked
			return nil
		case childRestartCode:
		default:
			log.Warn("fleet child: the child this process kept has ended", "how", p.result())
			return exitError{code: max(1, p.code()), msg: "the fleet child ended: " + p.result()}
		}
		log.Info("fleet child: starting the child again, as it asked")
	}
}

// childSwap is selfupdate.Swap on the verdict chk adds up to
// (selfupdate.Decide, TEN-636), with room made for it: on Windows the
// previous binary may still run (a keeper, childKeep), and a running binary
// cannot be deleted but can be renamed, so it is renamed aside to be
// deleted once it has exited. With no verdict nothing is moved, and Swap
// refuses.
func childSwap(exe, staged string, chk selfupdate.Checked) (waited time.Duration, err error) {
	v := selfupdate.Decide(chk)
	prev := selfupdate.PrevPath(exe)
	if runtime.GOOS == "windows" && v != nil {
		if err := os.Remove(prev); err != nil && !errors.Is(err, os.ErrNotExist) {
			if err := os.Rename(prev, fmt.Sprintf("%s.%d.old", prev, time.Now().UnixNano())); err != nil {
				return 0, err
			}
		}
	}
	return selfupdate.Swap(exe, staged, v)
}

// sweepOldBinaries deletes the binaries an update or a rollback set aside
// because their process was still running: those childSwap renamed, and the
// one a rollback on Windows parked (selfupdate.RemoveParked). Each goes once
// its process has exited; one that still runs stays for the next sweep.
func sweepOldBinaries(exe string) {
	old, _ := filepath.Glob(selfupdate.PrevPath(exe) + ".*.old")
	for _, p := range old {
		_ = os.Remove(p)
	}
	selfupdate.RemoveParked(exe)
}

// --- what the next process does ---

// childPending is an update in progress as a starting child finds it.
type childPending struct {
	dir string
	log *slog.Logger

	mu        sync.Mutex
	st        fleet.ChildUpdate
	confirm   bool          // this process is the new version, and must reach the master
	confirmed chan struct{} // closed by the hello that does
	expired   bool          // the deadline passed first: no hello confirms it any more
}

// settleChildUpdate finishes what the last process on dir left of an update.
// It returns the update this process has to confirm, if it is the new
// version on its first run; otherwise it records an unfinished update as
// rolled back, since the installed binary is the old one until StepCommit.
func settleChildUpdate(dir, exe string, log *slog.Logger) *childPending {
	sweepOldBinaries(exe)
	st, ok, err := fleet.ReadChildUpdate(dir)
	if err != nil {
		log.Warn("fleet child: the record of the last update cannot be read", "err", err)
	}
	if !ok || st.State != fleet.UpdateTrial {
		return &childPending{dir: dir, log: log, st: st, confirmed: make(chan struct{})}
	}
	p := &childPending{dir: dir, log: log, st: st, confirmed: make(chan struct{})}
	switch {
	case st.Step == fleet.StepCommit && st.To == version.Version:
		p.confirm = true
	case st.Step == fleet.StepCommit:
		rolledBack(dir, st, "the update was interrupted before the new version first ran; this machine kept the version it had", log)
		p.st, _, _ = fleet.ReadChildUpdate(dir)
	default:
		removeStage(exe)
		rolledBack(dir, st, "the update was interrupted during the trial run of the new version; this machine kept the version it had", log)
		p.st, _, _ = fleet.ReadChildUpdate(dir)
	}
	return p
}

// hello is fleet.ClientConfig.Hello: what this child says of the last
// update, and, for the new version on its first run, the moment the update
// is done: the master is saying hello.
func (p *childPending) hello() *fleet.UpdateReport {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.confirm && !p.expired {
		p.confirm = false
		p.st.State, p.st.Step, p.st.Reason, p.st.At, p.st.Deadline = fleet.UpdateDone, "", "", childUpdateNow(), time.Time{}
		if err := fleet.WriteChildUpdate(p.dir, p.st); err != nil {
			p.log.Warn("fleet child: could not record the finished update", "err", err)
		}
		p.log.Info("fleet child: updated; the new version reached the master", "from", p.st.From, "to", p.st.To)
		close(p.confirmed)
	}
	// The file as it is now: an update this process applied and rolled back
	// since it started is told too.
	st, ok, _ := fleet.ReadChildUpdate(p.dir)
	if !ok {
		return nil
	}
	return reportOf(st)
}

// trialHello is the trial's Hello: the hello is the proof the old child is
// waiting for.
func trialHello(dir string) func() *fleet.UpdateReport {
	return func() *fleet.UpdateReport {
		st, ok, _ := fleet.ReadChildUpdate(dir)
		if !ok {
			return nil
		}
		if st.State == fleet.UpdateTrial && st.Step == fleet.StepTrial && st.To == version.Version {
			st.Step = fleet.StepProven
			_ = fleet.WriteChildUpdate(dir, st)
		}
		return reportOf(st)
	}
}

func reportOf(st fleet.ChildUpdate) *fleet.UpdateReport {
	if st.To == "" {
		return nil
	}
	r := st.UpdateReport
	return &r
}

// expire is the deadline of an update this process must confirm: false when
// the hello came first; true when it did not, and then no hello confirms it.
func (p *childPending) expire() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.confirm {
		return false
	}
	p.expired = true
	return true
}

// rollBack is the new version giving up its place: the old binary goes back
// where it was, and the update is recorded as rolled back.
func (p *childPending) rollBack(exe string) error {
	if err := selfupdate.Rollback(exe); err != nil {
		return err
	}
	p.mu.Lock()
	st := p.st
	p.mu.Unlock()
	rolledBack(p.dir, st, fmt.Sprintf("the new version ran but did not reach the master by %s", st.Deadline.Local().Format(time.DateTime)), p.log)
	return nil
}
