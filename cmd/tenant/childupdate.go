package main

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

const childRestartCode = 75

var errNotReplaced = errors.New("the new version could not be started")

var (
	childUpdateHealth = 60 * time.Second
	childUpdateDrain  = 2 * time.Minute
	childSmokeWait    = 20 * time.Second
	childSmokeLimit   = 90 * time.Second
	childCommand      = func(ctx context.Context, exe string, args ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, exe, args...)
		childNoWindow(cmd)
		return cmd
	}
)

func childStageDir(exe string) string {
	return filepath.Join(filepath.Dir(exe), ".tenant-child-update")
}

func removeStage(exe string) {
	dir := childStageDir(exe)
	for try := 0; os.RemoveAll(dir) != nil && try < 50; try++ {
		time.Sleep(100 * time.Millisecond)
	}
}

type childStaged struct {
	to, sha, binary string
	first           *childFirstRun
	checked         selfupdate.Checked
}

type childFirstRun struct {
	done chan error
	took time.Duration
	stop context.CancelFunc
}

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

type childUpdater struct {
	dir, exe string
	log      *slog.Logger
	ready    chan childStaged

	mu       sync.Mutex
	applying *childStaged
	verified string
	checked  selfupdate.Checked
}

var (
	childReleaseRepo    = func() string { return version.Repo }
	childFetchChecksums = func(ctx context.Context, repo, version string) ([]byte, error) {
		return selfupdate.PublishedChecksums(ctx, nil, "", repo, "v"+version)
	}
)

const errNoReleaseIdentity = "this build of Tenant names no release to verify an update against (a development build), and this machine takes only updates whose release signature it verified: it refuses every update until `tenant child updates master` makes it trust its master's hash"

func childReason(err error) error {
	s := err.Error()
	if len(s) > 1024 {
		s = strings.ToValidUTF8(s[:1024], "") + "..."
	}
	return errors.New(s)
}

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

func verifyPublished(ctx context.Context, p fleet.Update, repo string, chk selfupdate.Checked) (string, selfupdate.Checked, error) {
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

func (u *childUpdater) reset() {
	u.mu.Lock()
	u.applying = nil
	u.mu.Unlock()
}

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
	part := filepath.Join(dir, p.SHA256+".part")
	how, chk, err := u.checksFor(ctx, p, rule)
	if err != nil {
		_ = os.Remove(part)
		return fleet.UpdateAck{}, fmt.Errorf("%w; nothing was changed", err)
	}
	ack, err := u.write(ctx, p, dir, part, chk)
	ack.Rule, ack.Verified = string(rule), how
	return ack, err
}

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
		_ = os.Remove(part)
		return fleet.UpdateAck{}, err
	}
	if have += int64(len(p.Data)); have < p.Size {
		return fleet.UpdateAck{Received: have}, nil
	}
	defer os.Remove(part)
	chk, err = chk.Hashed(part)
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

func (u *childUpdater) stage(ctx context.Context, archive, want string) (string, *childFirstRun, error) {
	ext, err := archiveKind(archive)
	if err != nil {
		return "", nil, err
	}
	named := archive + ext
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

func childUpdateNow() time.Time { return time.Now().UTC().Truncate(time.Second) }

func childFinishWork(ctx context.Context, client *fleet.Client, jobs *fleet.JobRunner, log *slog.Logger) {
	if sleepCtx(ctx, time.Second) {
		jobs.Drain()
	}
	childDrain(ctx, func() int { return client.Running() + jobs.Running() }, log)
}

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

func rolledBack(dir string, st fleet.ChildUpdate, reason string, log *slog.Logger) {
	st.State, st.Step, st.Reason, st.At, st.Deadline = fleet.UpdateRolledBack, "", reason, childUpdateNow(), time.Time{}
	if err := fleet.WriteChildUpdate(dir, st); err != nil {
		log.Warn("fleet child: could not record the rolled-back update", "err", err)
	}
	log.Warn("fleet child: update rolled back; this machine runs the version it had", "from", st.From, "to", st.To, "why", reason)
}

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

type childProc struct {
	cmd   *exec.Cmd
	in    io.Closer
	kill  context.CancelFunc
	done  chan struct{}
	err   error
	once  sync.Once
	until time.Duration
	said  *tailBuffer
}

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
		cmd.Stderr = os.Stderr
	}
	var in io.WriteCloser
	var err error
	procprotect.Child(cmd)
	procprotect.Ordinary(func() {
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
		case 0:
			return nil
		case childRestartCode:
		default:
			log.Warn("fleet child: the child this process kept has ended", "how", p.result())
			return exitError{code: max(1, p.code()), msg: "the fleet child ended: " + p.result()}
		}
		log.Info("fleet child: starting the child again, as it asked")
	}
}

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

func sweepOldBinaries(exe string) {
	old, _ := filepath.Glob(selfupdate.PrevPath(exe) + ".*.old")
	for _, p := range old {
		_ = os.Remove(p)
	}
	selfupdate.RemoveParked(exe)
}

type childPending struct {
	dir string
	log *slog.Logger

	mu        sync.Mutex
	st        fleet.ChildUpdate
	confirm   bool
	confirmed chan struct{}
	expired   bool
}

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
	st, ok, _ := fleet.ReadChildUpdate(p.dir)
	if !ok {
		return nil
	}
	return reportOf(st)
}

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

func (p *childPending) expire() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.confirm {
		return false
	}
	p.expired = true
	return true
}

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
