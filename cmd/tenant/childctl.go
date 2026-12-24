package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"os/signal"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/mattn/go-isatty"

	"tenant/internal/attach"
	"tenant/internal/config"
	"tenant/internal/fleet"
	"tenant/internal/fleet/shadow"
	"tenant/internal/fsperm"
	"tenant/internal/memory/soul"
	"tenant/internal/plugins/desktop"
	"tenant/internal/sandbox"
	"tenant/internal/selfupdate"
	"tenant/internal/version"
)

const childUsage = "usage: tenant child install [--dir D] [--ceiling full|no-exec|read-only] [--updates release|master] | rehome | updates [release|master] | desktop [enable|disable|access] | status | pause | resume | audit | uninstall"

const childCodeEnv = "TENANT_ENROLL_CODE"

var (
	childSystemDir = fleet.SystemDir
	childOwnDir    = func() (string, error) {
		cfg, err := soul.DefaultDir()
		if err != nil {
			return "", fmt.Errorf("resolve config dir: %w", err)
		}
		return filepath.Join(cfg, "child"), nil
	}
	openChildOSLog       = fleet.OpenOSLog
	registerChildOSLog   = fleet.RegisterOSLog
	unregisterChildOSLog = fleet.UnregisterOSLog
	checkChildExe        = childExeSafe
	childPoll            = time.Second
)

func cmdChild(ctx context.Context, args []string) error {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return errors.New(childUsage)
	}
	verb, args := args[0], args[1:]
	fs := flag.NewFlagSet("child "+verb, flag.ContinueOnError)
	dirFlag := fs.String("dir", "", "the child's directory (default: the machine's own). install: a child in a directory you name runs as your account, from logon")
	system := fs.Bool("system", false, "the machine's own child, which runs as root or SYSTEM from boot. install: what it does without this flag, which older instructions still pass")
	ceiling := fs.String("ceiling", string(fleet.CeilingFull), "install: what this machine lets its master do: full, no-exec or read-only")
	sandboxName := fs.String("sandbox", "host", "install: the sandbox backend this machine runs commands through")
	updates := fs.String("updates", string(fleet.UpdatesRelease), "install: whose word an update from the master is taken on: release (the release, checked on this machine) or master (the hash the master names)")
	hidden := fs.Bool("hidden", false, "run: Windows: hide the console window (the logon task passes it)")
	trial := fs.Bool("trial", false, "run: the trial run of an update (started by the child itself)")
	kept := fs.Bool("kept", false, "run: kept by an older child process after an update (started by the child itself)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 && !((verb == "updates" || verb == "desktop") && fs.NArg() == 1) {
		if verb == "install" || verb == "rehome" {
			return exitError{2, "the enrollment code is read from standard input or from $" + childCodeEnv +
				", never from an argument: an argument shows in the process list and stays in the shell's history"}
		}
		return fmt.Errorf("unexpected argument %q\n%s", fs.Arg(0), childUsage)
	}
	if *system && *dirFlag != "" {
		return exitError{2, "--system keeps the child's files in " + childSystemDir() + "; it does not take --dir"}
	}
	sys := *system || verb == "install" && *dirFlag == ""
	if verb == "install" && !sys && runtime.GOOS != "windows" && childElevated() {
		return exitError{2, "from a root shell a child is the machine's own: `tenant child install` without --dir. " +
			"One in a directory you name runs as the account that installs it, and as root nothing would have checked its binary or its directory"}
	}
	dir, err := childDir(*dirFlag, sys)
	if err != nil {
		return err
	}
	if verb != "run" && stderrAtTerminal() {
		for _, m := range protection.Missing() {
			sayUnprotected(m)
		}
	}
	switch verb {
	case "install":
		return childInstall(ctx, os.Stdin, os.Stdout, dir, childInstallOpts{system: sys, ceiling: *ceiling, sandbox: *sandboxName, updates: *updates})
	case "run":
		return childRunHere(ctx, dir, *hidden, childRunOpts{trial: *trial, kept: *kept})
	case "rehome":
		return childRehome(ctx, os.Stdin, os.Stdout, dir)
	case "updates":
		return childUpdates(os.Stdout, dir, fs.Arg(0))
	case "desktop":
		return childDesktop(ctx, os.Stdout, dir, fs.Arg(0))
	case "status":
		return childStatus(ctx, os.Stdout, dir)
	case "pause", "resume":
		return childPause(os.Stdout, dir, verb == "pause")
	case "audit":
		return childAudit(os.Stdout, dir)
	case "uninstall":
		return childUninstall(ctx, os.Stdout, dir)
	}
	return fmt.Errorf("unknown child command %q\n%s", verb, childUsage)
}

func childRunHere(ctx context.Context, dir string, hidden bool, o childRunOpts) error {
	outliveClosedOutput()
	log := newLogger()
	if !o.trial && !o.kept {
		ending, err := watchSessionEnd("child", dir, hidden)
		if err != nil {
			log.Warn("fleet child: a logoff or shutdown will end the child without a clean stop", "err", err)
		}
		var stop context.CancelFunc
		ctx, stop = context.WithCancel(ctx)
		defer stop()
		go func() {
			select {
			case <-ending:
				stop()
			case <-ctx.Done():
			}
		}()
	}
	return childRun(ctx, dir, log, o)
}

func childDir(named string, system bool) (string, error) {
	switch {
	case named != "":
		return filepath.Abs(expandPath(named))
	case system:
		return childSystemDir(), nil
	}
	own, err := childOwnDir()
	if err != nil {
		return "", err
	}
	if !exists(fleet.ChildPath(own)) && exists(fleet.ChildPath(childSystemDir())) {
		return childSystemDir(), nil
	}
	return own, nil
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return !errors.Is(err, fs.ErrNotExist)
}

func isSystemChild(dir string) bool {
	a, b := filepath.Clean(dir), filepath.Clean(childSystemDir())
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

type unsafeFolderError struct{ what string }

func (e unsafeFolderError) Error() string { return e.what + ": delete it, then run this again" }

func childFolderRefusal(err error) string {
	var unsafe unsafeFolderError
	if errors.As(err, &unsafe) {
		return "this machine's child does not start, because the folder that holds its files is not safe to use: " + unsafe.what +
			". Delete it from an elevated terminal, then start the service again"
	}
	return "this machine's child does not start, because the folder that holds its files could not be closed to other accounts: " + err.Error()
}

type childInstallOpts struct {
	system                    bool
	ceiling, sandbox, updates string
}

func childInstall(ctx context.Context, in io.Reader, out io.Writer, dir string, o childInstallOpts) error {
	switch fleet.Ceiling(o.ceiling) {
	case fleet.CeilingFull, fleet.CeilingNoExec, fleet.CeilingReadOnly:
	default:
		return exitError{2, fmt.Sprintf("--ceiling %q: it is full, no-exec or read-only", o.ceiling)}
	}
	rule, err := parseUpdateRule(o.updates)
	if err != nil {
		return exitError{2, err.Error()}
	}
	if _, err := sandbox.For(o.sandbox); err != nil {
		return exitError{2, fmt.Sprintf("--sandbox %q: %v", o.sandbox, err)}
	}
	if o.system && !childElevated() {
		return exitError{2, "tenant child install needs an elevated terminal (" + childElevate() + "): the service it installs runs as " + childAccount(true) +
			" from boot, and its key is written where only that account reads it. " +
			"A machine nobody may administer can run a child as this account instead, in a directory you name: tenant child install --dir <directory>"}
	}
	if exists(fleet.ChildPath(dir)) || exists(fleet.ChildIdentityPath(dir)) {
		return exitError{2, "this machine is already enrolled (" + dir + "): `tenant child status` shows where it stands. " +
			"To enroll it again, `tenant child uninstall` first: a new enrollment is a new key"}
	}
	if o.system {
		if own, err := childOwnDir(); err == nil && filepath.Clean(own) != filepath.Clean(dir) && exists(fleet.ChildPath(own)) {
			return exitError{2, "this account already has a child of its own (" + own + "), from before a child was the machine's own. " +
				"`tenant child uninstall` removes it; then enroll again from here. Installed beside it, this machine would be two machines to its master"}
		}
	}
	exe, err := selfExe()
	if err == nil {
		exe, err = resolveExe(exe)
	}
	if err != nil {
		return err
	}
	if o.system {
		if err := checkChildExe(exe); err != nil {
			return exitError{2, err.Error()}
		}
	}
	spec, err := childSpecFor(runtime.GOOS, exe, dir, o.system)
	if err != nil {
		return err
	}
	if o.system {
		if err := sealSystemParent(dir); err != nil {
			return exitError{2, "the folder for the child's files is not safe to use: " + err.Error()}
		}
	}
	code, err := readEnrollCode(in, out)
	if err != nil {
		return err
	}

	id, err := fleet.MintIdentity(fleet.ChildIdentityPath(dir))
	if err != nil {
		return err
	}
	child, digits, err := fleet.Enroll(ctx, code, id, fleet.Reported{OS: runtime.GOOS, User: childAccount(o.system),
		Version: version.Version, Sandbox: o.sandbox, Ceiling: o.ceiling})
	if err == nil {
		child.Updates = rule
		err = fleet.SaveChild(fleet.ChildPath(dir), child)
	}
	if err == nil {
		err = fsperm.MkdirAll(childDataDir(dir))
	}
	if err == nil && o.system {
		if err = sealSystemChild(dir, childDataDir(dir)); err != nil {
			err = fmt.Errorf("the child's files could not be closed to other accounts, so the service was not installed: %w", err)
		}
	}
	if err != nil {
		for _, p := range []string{fleet.ChildPath(dir), fleet.ChildIdentityPath(dir), childDataDir(dir), dir} {
			_ = os.Remove(p)
		}
		return err
	}
	if digits == "" {
		fmt.Fprintf(out, "Enrolled as %s (%s). Its master confirmed it with the enrollment code: nothing more to type.\n", child.Name, child.ID)
	} else {
		fmt.Fprintf(out, "Enrolled as %s (%s). This machine now waits for its master to confirm it.\n\n    confirmation code: %s\n\n"+
			"Type that code on the master (tenant fleet confirm %s). Until then the master sends this machine nothing.\n",
			child.Name, child.ID, digits, child.Name)
	}
	if o.system {
		if err := registerChildOSLog(); err != nil {
			fmt.Fprintf(out, "note: %v (the audit lines still reach the system log, under a longer heading)\n", err)
		}
	}
	if signsBinaries {
		if err := installHardened(ctx, exe); err != nil {
			fmt.Fprintln(out, unsignedNote(exe, err))
		}
	}
	if err := spec.install(ctx); err != nil {
		return fmt.Errorf("this machine is enrolled, but its service was not installed: %w\n"+
			"`tenant child run --dir %q` holds the link from this terminal; `tenant child uninstall` undoes the enrollment", err, dir)
	}
	childInstalled(ctx, out, dir, spec, child, o.system)
	return nil
}

func readEnrollCode(in io.Reader, out io.Writer) (string, error) {
	code := strings.TrimSpace(os.Getenv(childCodeEnv))
	_ = os.Unsetenv(childCodeEnv)
	if code == "" {
		if f, ok := in.(*os.File); ok && isatty.IsTerminal(f.Fd()) {
			fmt.Fprint(out, "Enrollment code (from `tenant fleet enroll <name>` on the master): ")
		}
		sc := bufio.NewScanner(io.LimitReader(in, 64<<10))
		sc.Buffer(make([]byte, 0, 4096), 64<<10)
		for sc.Scan() && code == "" {
			code = strings.TrimSpace(sc.Text())
		}
	}
	if code == "" {
		return "", exitError{2, "no enrollment code: pipe it on standard input or set $" + childCodeEnv +
			" (`tenant fleet enroll <name>` on the master prints one)"}
	}
	return code, nil
}

func childElevate() string {
	if runtime.GOOS == "windows" {
		return "a PowerShell run as administrator"
	}
	return "a root shell, or sudo"
}

func childAccount(system bool) string {
	if system {
		if runtime.GOOS == "windows" {
			return "SYSTEM"
		}
		return "root"
	}
	if u, err := user.Current(); err == nil && u.Username != "" {
		return u.Username
	}
	return firstNonEmpty(os.Getenv("USER"), os.Getenv("USERNAME"), "unknown")
}

func childRehome(ctx context.Context, in io.Reader, out io.Writer, dir string) error {
	path := fleet.ChildPath(dir)
	old, err := fleet.LoadChild(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("no child is enrolled here (%s): `tenant child install` enrolls this machine", dir)
	case errors.Is(err, fs.ErrPermission):
		return exitError{2, err.Error() + "\nthis account may not read the child's files: run the command as the account that owns them (for the machine's own child, an elevated terminal)"}
	case err != nil:
		return err
	}
	system := isSystemChild(dir)
	if system && !childElevated() {
		return exitError{2, "this is the machine's own child: `tenant child rehome` needs an elevated terminal"}
	}
	id, err := fleet.LoadIdentity(fleet.ChildIdentityPath(dir))
	if err != nil {
		return exitError{2, "this machine's key cannot be read, so it cannot be given another master: " + err.Error()}
	}
	var oslog func(string)
	if write, done, err := openChildOSLog(); err == nil {
		defer done()
		oslog = func(line string) { _ = write(line) }
	}
	audit, err := fleet.OpenAudit(dir, oslog)
	if errors.Is(err, fleet.ErrAuditHeld) {
		return exitError{2, "a child process is running on this directory: stop it first (its service, or the `tenant child run` holding it), then rehome, then start it again"}
	}
	if err != nil {
		return err
	}
	defer audit.Close()
	if err := audit.Ready(); err != nil {
		return exitError{2, "this account may not write the child's audit log, so nothing was changed: " + err.Error()}
	}
	if err := childWritable(dir); err != nil {
		return exitError{2, "this account may not write the child's files, so nothing was changed: " + err.Error()}
	}

	code, err := readEnrollCode(in, out)
	if err != nil {
		return err
	}
	next, digits, err := fleet.Enroll(ctx, code, id, fleet.Reported{OS: runtime.GOOS, User: childAccount(system),
		Version: version.Version, Sandbox: old.Sandbox, Ceiling: string(old.Ceiling)})
	if err != nil {
		return fmt.Errorf("%w\nthis machine still trusts its master at %s, and nothing here was changed", err, strings.Join(old.MasterAddresses, ", "))
	}
	err = fleet.UpdateChild(path, func(c *fleet.Child) error {
		if c.ID != old.ID || c.MasterFingerprint != old.MasterFingerprint {
			return errors.New("child.json was changed while this ran")
		}
		c.ID, c.Name, c.MasterAddresses, c.MasterFingerprint = next.ID, next.Name, next.MasterAddresses, next.MasterFingerprint
		return nil
	})
	if err != nil {
		return fmt.Errorf("the new master enrolled this machine, but child.json was not changed: %w\n"+
			"this machine still trusts its old master; on the new one, revoke the pending %s and make a new code", err, next.Name)
	}
	if system && runtime.GOOS == "windows" {
		if err := sealSystemChild(dir); err != nil {
			fmt.Fprintf(out, "note: the child's files could not be closed to this account again: %v\n", err)
		}
	}
	_ = os.Remove(fleet.ChildStatusPath(dir))
	recorded := audit.Rehome(childAccount(false), old.MasterFingerprint, next.MasterFingerprint)

	fmt.Fprintf(out, "This machine now trusts the master at %s, as %s (%s); it was %s under its old master.\n",
		strings.Join(next.MasterAddresses, ", "), next.Name, next.ID, old.ID)
	if digits == "" {
		fmt.Fprintln(out, "That master confirmed it with the enrollment code: nothing more to type. The old master is refused.")
	} else {
		fmt.Fprintf(out, "It waits for that master to confirm it.\n\n    confirmation code: %s\n\n"+
			"Type that code on the new master (tenant fleet confirm %s). Until then that master sends this machine nothing, and the old master is refused.\n",
			digits, next.Name)
	}
	if next.ID != old.ID {
		fmt.Fprintf(out, "Its memory copies were made as %s and stay here: the new master reads them with the old fleet's recovery identity "+
			"(tenant fleet recover %s --was %s).\n", old.ID, next.Name, old.ID)
	}
	if fleet.Paused(dir) {
		fmt.Fprintln(out, "It is paused on this machine, and stays so until `tenant child resume`.")
	}
	fmt.Fprintln(out, "Start the child again (its service, or `tenant child run`).")
	if recorded != nil {
		return fmt.Errorf("the machine was given its new master, but the audit log did not take the record of it: %w", recorded)
	}
	return nil
}

func parseUpdateRule(s string) (fleet.UpdateRule, error) {
	switch fleet.UpdateRule(strings.TrimSpace(s)) {
	case "", fleet.UpdatesRelease:
		return "", nil
	case fleet.UpdatesMaster:
		return fleet.UpdatesMaster, nil
	}
	return "", fmt.Errorf("--updates %q: it is release (the release, checked on this machine: its signature, or with nothing to verify one its checksums as the repository publishes them) or master (the hash the master names)", s)
}

func updatesLine(c fleet.Child) string {
	if c.Rule() == fleet.UpdatesMaster {
		return "updates:  master: an update is taken on the SHA-256 the master names (`tenant child updates release` verifies the release's signature here instead)"
	}
	keys, err := selfupdate.ParseKeys(version.ReleaseKeys)
	repo := childReleaseRepo()
	switch {
	case err != nil:
		return "updates:  release, refused: this build's project key does not read (" + err.Error() + ")"
	case len(keys) > 0:
		return "updates:  release: an update is taken only if its signature verifies here with the project key this Tenant carries"
	case repo != "":
		return "updates:  release: an update is taken only if it is " + repo + "'s release by the checksums this machine fetches from there itself (this Tenant carries no project key to verify a signature with)"
	}
	return "updates:  release, refused: " + errNoReleaseIdentity
}

func desktopLine(c fleet.Child) string {
	switch {
	case !desktop.Built:
		return "Computer use: not built for " + runtime.GOOS + " yet, so the master cannot see or work this machine's screen."
	case c.Desktop:
		return "Computer use: on. The master's agent may be shown this machine's screen and may click and type on it; each look and each action is asked of the master first, unless the master's permissions for this machine allow computer use. `tenant child desktop disable` turns it off."
	}
	return "Computer use: off. The master cannot see or work this machine's screen. `tenant child desktop enable` turns it on, and so can its master."
}

func childDesktop(ctx context.Context, out io.Writer, dir, arg string) error {
	path := fleet.ChildPath(dir)
	old, err := fleet.LoadChild(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("no child is enrolled here (%s)", dir)
	case errors.Is(err, fs.ErrPermission):
		return fmt.Errorf("%w\nthis is the machine's own child: run the command from an elevated terminal", err)
	case err != nil:
		return err
	}
	var on, ask bool
	switch strings.ToLower(arg) {
	case "", "status":
		fmt.Fprintln(out, desktopLine(old))
		if line := accessLine(dir); line != "" {
			fmt.Fprintln(out, line)
		}
		return nil
	case "enable", "on":
		on = true
	case "disable", "off":
	case "access":
		ask = true
	default:
		return exitError{2, "usage: tenant child desktop [enable|disable|access]"}
	}
	if on && !desktop.Built {
		return exitError{2, "the screen tools are not built for " + runtime.GOOS + " yet, so there is nothing to switch on"}
	}
	if isSystemChild(dir) && !childElevated() {
		return exitError{2, "this is the machine's own child: `tenant child desktop` needs an elevated terminal"}
	}
	if ask {
		return childAccess(ctx, out, dir, old, true)
	}
	now := old
	if old.Desktop != on {
		if err := fleet.UpdateChild(path, func(c *fleet.Child) error {
			c.Desktop = on
			now = *c
			return nil
		}); err != nil {
			return err
		}
		if isSystemChild(dir) && runtime.GOOS == "windows" {
			if err := sealSystemChild(dir); err != nil {
				fmt.Fprintf(out, "note: the child's files could not be closed to this account again: %v\n", err)
			}
		}
	}
	fmt.Fprintln(out, desktopLine(now))
	if old.Desktop != on {
		fmt.Fprintln(out, "A running child takes this up within a second and writes it in its audit log (`tenant child audit`).")
	}
	return nil
}

func childUpdates(out io.Writer, dir, arg string) error {
	path := fleet.ChildPath(dir)
	old, err := fleet.LoadChild(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("no child is enrolled here (%s)", dir)
	case err != nil:
		return err
	}
	if arg == "" {
		fmt.Fprintln(out, updatesLine(old))
		return nil
	}
	rule, err := parseUpdateRule(arg)
	if err != nil {
		return exitError{2, err.Error()}
	}
	if isSystemChild(dir) && !childElevated() {
		return exitError{2, "this is the machine's own child: `tenant child updates` needs an elevated terminal"}
	}
	if old.Rule() == (fleet.Child{Updates: rule}).Rule() {
		fmt.Fprintln(out, updatesLine(old))
		return nil
	}
	var oslog func(string)
	if write, done, err := openChildOSLog(); err == nil {
		defer done()
		oslog = func(line string) { _ = write(line) }
	}
	audit, err := fleet.OpenAudit(dir, oslog)
	if errors.Is(err, fleet.ErrAuditHeld) {
		return exitError{2, "a child process is running on this directory: stop it first (its service, or the `tenant child run` holding it), change the rule, then start it again"}
	}
	if err != nil {
		return err
	}
	defer audit.Close()
	if err := audit.Ready(); err != nil {
		return exitError{2, "this account may not write the child's audit log, so nothing was changed: " + err.Error()}
	}
	var now fleet.Child
	if err := fleet.UpdateChild(path, func(c *fleet.Child) error {
		c.Updates = rule
		now = *c
		return nil
	}); err != nil {
		return err
	}
	if isSystemChild(dir) && runtime.GOOS == "windows" {
		if err := sealSystemChild(dir); err != nil {
			fmt.Fprintf(out, "note: the child's files could not be closed to this account again: %v\n", err)
		}
	}
	fmt.Fprintln(out, updatesLine(now))
	if err := audit.UpdatesChanged(childAccount(false), string(old.Rule()), string(now.Rule())); err != nil {
		return fmt.Errorf("the rule was changed, but the audit log did not take the record of it: %w", err)
	}
	return nil
}

func childWritable(dir string) error {
	f, err := os.CreateTemp(dir, ".rehome-*")
	if err != nil {
		return err
	}
	name := f.Name()
	_ = f.Close()
	return os.Remove(name)
}

type childRunOpts struct {
	trial bool
	kept  bool
}

func childRun(ctx context.Context, dir string, log *slog.Logger, o childRunOpts) error {
	for _, m := range protection.Missing() {
		log.Warn("fleet child: process protection: running without a control. `tenant doctor` says what that leaves open",
			"control", m.ID, "name", m.Name, "reason", m.Reason)
	}
	ctx, stopSignals := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stopSignals()
	if o.trial || o.kept {
		var stop context.CancelFunc
		ctx, stop = context.WithCancel(ctx)
		defer stop()
		go func() {
			_, _ = io.Copy(io.Discard, os.Stdin)
			stop()
		}()
	}
	if !exists(fleet.ChildPath(dir)) {
		return fmt.Errorf("no child is enrolled in %s (tenant child install)", dir)
	}
	if isSystemChild(dir) {
		if err := sealSystemParent(dir); err != nil {
			msg := childFolderRefusal(err)
			log.Error("fleet child: "+msg, "folder", filepath.Dir(dir))
			return exitError{2, msg}
		}
	}
	exe, err := selfExe()
	if err == nil {
		exe, err = resolveExe(exe)
	}
	if err != nil {
		return err
	}
	var (
		pending = &childPending{dir: dir, log: log, confirmed: make(chan struct{})}
		hello   = trialHello(dir)
		upd     *childUpdater
	)
	if !o.trial {
		pending = settleChildUpdate(dir, exe, log)
		hello, upd = pending.hello, newChildUpdater(dir, exe, log)
	}
	for {
		serveCtx, stopServing := context.WithCancel(ctx)
		expired := make(chan struct{})
		if pending.confirm {
			go func() {
				t := time.NewTimer(max(0, time.Until(pending.st.Deadline)))
				defer t.Stop()
				select {
				case <-t.C:
					if pending.expire() {
						close(expired)
						stopServing()
					}
				case <-pending.confirmed:
				case <-serveCtx.Done():
				}
			}()
		}
		staged, err := childServe(serveCtx, dir, log, hello, upd)
		stopServing()
		if errors.Is(err, errChildRemoved) {
			childRemoved(ctx, dir, exe, log)
			return nil
		}
		select {
		case <-expired:
			if err := pending.rollBack(exe); err != nil {
				log.Error("fleet child: the new version did not reach the master, and the old one could not be put back", "err", err)
				return err
			}
			return childReplace(ctx, exe, dir, o.kept, log)
		default:
		}
		if staged == nil || ctx.Err() != nil {
			return err
		}
		if !childApply(ctx, dir, exe, *staged, log) {
			upd.reset()
			continue
		}
		err = childReplace(ctx, exe, dir, o.kept, log)
		if !errors.Is(err, errNotReplaced) {
			return err
		}
		st, _, _ := fleet.ReadChildUpdate(dir)
		if rerr := selfupdate.Rollback(exe); rerr != nil {
			return fmt.Errorf("%w; and the old binary could not be put back: %v", err, rerr)
		}
		rolledBack(dir, st, "the new version could not be started in this process's place: "+err.Error(), log)
		upd.reset()
	}
}

func childGate(dir string, audit *fleet.AuditLog) *fleet.Gate {
	gate := fleet.NewGate(dir, audit, childRunsCommand)
	gate.Fit = attach.Fit
	return gate
}

func childServe(ctx context.Context, dir string, log *slog.Logger, hello func() *fleet.UpdateReport, upd *childUpdater) (*childStaged, error) {
	var oslog func(string)
	if write, done, err := openChildOSLog(); err != nil {
		log.Warn("fleet child: the system log is not available; the audit log is kept in the child's own file only", "err", err)
	} else {
		defer done()
		var once sync.Once
		oslog = func(line string) {
			if err := write(line); err != nil {
				once.Do(func() {
					log.Warn("fleet child: an audit line did not reach the system log; the child's own file has it", "err", err)
				})
			}
		}
	}
	audit, err := fleet.OpenAudit(dir, oslog)
	if err != nil {
		return nil, err
	}
	defer audit.Close()
	if err := audit.Ready(); err != nil {
		log.Error("fleet child: the audit log cannot be written, so every call is refused until it can", "err", err)
	}
	childUnprotectedAudited.Do(func() {
		for _, m := range protection.Missing() {
			if err := audit.Unprotected(m.ID, m.Reason); err != nil {
				log.Warn("fleet child: a missing process protection could not be written to the audit log", "control", m.ID, "err", err)
			}
		}
	})

	if err := fsperm.MkdirAll(childDataDir(dir)); err != nil {
		log.Warn("fleet child: the working directory could not be made", "dir", childDataDir(dir), "err", err)
	}
	gate := childGate(dir, audit)
	mux, stopTools := buildChildMux(ctx, dir, gate.Confirm, gate.Current, log)
	screen := &desktopWatch{access: newAccessWatch(dir, audit, mux, upd == nil)}
	seeSwitch := func() { screen.look(ctx, gate.Current, audit, mux) }
	seeSwitch()
	defer mux.Close()
	jobs := startChildJobs(ctx, dir, gate, audit, mux, upd == nil, log)
	memory, err := shadow.OpenChildStore(childMemoryDir(dir))
	if err != nil {
		log.Warn("fleet child: no copy of this machine's memory can be kept", "err", err)
		memory = nil
	}
	cfg := fleet.ClientConfig{Dir: dir, Tools: gate.Tools(mux), Version: version.Version, User: childAccount(false), Hello: hello, Memory: memory, Jobs: jobs, Log: log,
		DesktopBuilt: desktop.Built, DesktopSet: screen.fromMaster, DesktopAccess: screen.access.report}
	var ready chan childStaged
	if upd != nil {
		cfg.Update, ready = upd.piece, upd.ready
	}

	var told string
	for {
		seeSwitch()
		for fleet.Paused(dir) {
			if told != "paused" {
				told = "paused"
				log.Info("fleet child: paused on this machine; holding no link until `tenant child resume`")
			}
			if !sleepCtx(ctx, childPoll) {
				return nil, nil
			}
			seeSwitch()
		}
		client, err := fleet.NewClient(cfg)
		if err != nil {
			if told != err.Error() {
				told = err.Error()
				log.Error("fleet child: no link can be held, and nothing is served, until this is put right", "err", err)
			}
			if !sleepCtx(ctx, 5*childPoll) {
				return nil, nil
			}
			continue
		}
		told = ""
		linkCtx, drop := context.WithCancel(ctx)
		go func(poll time.Duration) {
			for sleepCtx(linkCtx, poll) {
				seeSwitch()
				if fleet.Paused(dir) {
					drop()
				}
			}
		}(childPoll)
		var staged *childStaged
		got := make(chan childStaged, 1)
		go func() {
			select {
			case s := <-ready:
				got <- s
				sleepCtx(linkCtx, time.Second)
				childDrain(linkCtx, func() int { return client.Running() + jobs.Running() }, log)
				drop()
			case <-linkCtx.Done():
			}
		}()
		err = client.Run(linkCtx)
		drop()
		select {
		case s := <-got:
			staged = &s
		default:
		}
		switch {
		case staged != nil:
			stopTools()
			return staged, nil
		case ctx.Err() != nil:
			return nil, nil
		case errors.Is(err, fleet.ErrRevoked):
			log.Warn("fleet child: the master revoked this machine; the child has stopped and will not connect with this key again")
			return nil, nil
		case errors.Is(err, fleet.ErrRemoved):
			stopTools()
			return nil, errChildRemoved
		}
		stopTools()
	}
}

var errChildRemoved = errors.New("the master's operator removed this machine from the fleet")

func childRemoved(ctx context.Context, dir, exe string, log *slog.Logger) {
	said := "tenant fleet child: the master's operator removed this machine from the fleet. Deleted from this machine: its fleet key and child.json, " +
		"the copies of its memory, its audit log, its working files, the previous Tenant binary and its service. The Tenant binary stays, as after a fresh install"
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	write, done, oerr := openChildOSLog()
	if oerr != nil {
		write, done = func(string) error { return nil }, func() {}
	}
	defer done()
	_ = write("tenant fleet child: the master's operator removed this machine from the fleet; deleting everything of the child's in " + dir)
	if err := childWipe(ctx, dir, exe); err != nil {
		log.Error("fleet child: the master removed this machine, and not everything of the child's could be deleted. Its key is gone: it cannot connect again. "+
			"`tenant child uninstall` from an elevated terminal removes what is left", "err", err)
		_ = write("tenant fleet child: removed by its master, but not everything could be deleted: " + err.Error())
		return
	}
	log.Warn(said)
	_ = write(said)
}

func childWipe(ctx context.Context, dir, exe string) error {
	system := isSystemChild(dir)
	if runtime.GOOS == "windows" {
		if wd, err := os.Getwd(); err == nil {
			defer func() { _ = os.Chdir(wd) }()
		}
		_ = os.Chdir(filepath.Dir(exe))
	}
	var errs []error
	remove := func(paths ...string) {
		for _, p := range paths {
			if err := os.RemoveAll(p); err != nil {
				errs = append(errs, err)
			}
		}
	}
	remove(fleet.ChildIdentityPath(dir), fleet.ChildNextIdentityPath(dir), fleet.ChildPath(dir), fleet.ChildPath(dir)+".lock",
		fleet.ChildStatusPath(dir), fleet.PausedPath(dir), fleet.ChildUpdatePath(dir), fleet.AccessPath(dir), fleet.AccessAskPath(dir), fleet.ChildJobsPath(dir), childMemoryDir(dir), fleet.AuditDir(dir),
		filepath.Join(dir, "config.json"), config.CredentialsPath(dir),
		childDataDir(dir), selfupdate.PrevPath(exe))
	sweepOldBinaries(exe)
	if own, err := childOwnDir(); system || err == nil && filepath.Clean(own) == filepath.Clean(dir) {
		remove(dir)
		if system {
			_ = os.Remove(filepath.Dir(dir))
		}
	} else if err := os.Remove(dir); err != nil && !errors.Is(err, fs.ErrNotExist) {
		errs = append(errs, fmt.Errorf("%s holds files that are not the child's, and was left: %w", dir, err))
	}
	if system {
		_ = unregisterChildOSLog()
	}
	spec, err := childSpecFor(runtime.GOOS, exe, dir, system)
	if err == nil {
		if ok, _ := spec.installed(ctx); ok {
			err = spec.removeSelf(ctx)
		}
	}
	if err != nil {
		errs = append(errs, fmt.Errorf("the service was not removed: %w", err))
	}
	return errors.Join(errs...)
}

var childUnprotectedAudited sync.Once

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func childStatus(ctx context.Context, out io.Writer, dir string) error {
	child, err := fleet.LoadChild(fleet.ChildPath(dir))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("no child is enrolled here (%s): `tenant child install` enrolls this machine", dir)
	case errors.Is(err, fs.ErrPermission):
		return fmt.Errorf("%w\nthis is the machine's own child: run the command from an elevated terminal", err)
	case err != nil:
		return fmt.Errorf("this machine serves nothing: its child.json does not load, and a child that cannot read its limits refuses everything\n%w", err)
	}
	only := ""
	if child.Tools != nil {
		only = fmt.Sprintf(", serving only %s", strings.Join(child.Tools, ", "))
	}
	fmt.Fprintf(out, "machine:  %s (%s)\nmaster:   %s\nceiling:  %s%s\nsandbox:  %s\n", child.Name, child.ID,
		strings.Join(child.MasterAddresses, ", "), child.Ceiling, only, child.Sandbox)
	fmt.Fprintln(out, updatesLine(child))
	fmt.Fprintln(out, desktopLine(child))
	if line := accessLine(dir); line != "" {
		fmt.Fprintln(out, line)
	}
	if spec, err := childSpecFor(runtime.GOOS, "", dir, isSystemChild(dir)); err == nil {
		if ok, where := spec.installed(ctx); ok {
			fmt.Fprintf(out, "service:  %s\n", where)
		} else {
			fmt.Fprintf(out, "service:  not installed (`tenant child run --dir %q` holds the link from a terminal)\n", dir)
		}
	}
	if isSystemChild(dir) {
		var unsafe unsafeFolderError
		if err := checkSystemParent(dir); errors.As(err, &unsafe) {
			fmt.Fprintf(out, "folder:   not safe to use, and the child does not start while it is: %s. Delete it, then start the service again\n", unsafe.what)
		}
	}
	state, connected := childStateLine(dir, child)
	fmt.Fprintf(out, "state:    %s\n", state)
	if line := childUpdateLine(dir); line != "" {
		fmt.Fprintf(out, "update:   %s\n", line)
	}
	if !connected {
		return exitError{code: 3}
	}
	return nil
}

func childStateLine(dir string, child fleet.Child) (string, bool) {
	if fleet.Paused(dir) {
		return "paused on this machine: it holds no link and serves nothing (`tenant child resume`)", false
	}
	st, err := fleet.ReadChildStatus(dir)
	if err != nil {
		return "not started yet: the child has not run since it was enrolled", false
	}
	since := st.Since.Local().Format("2006-01-02 15:04:05")
	if !fleet.AuditHeld(dir) && st.State != fleet.LinkRevoked {
		return "not running: no child process holds this directory (it last recorded \"" + string(st.State) + "\" at " + since + ")", false
	}
	switch st.State {
	case fleet.LinkConnected:
		line := "connected to the master at " + st.Address + " since " + since
		if st.Detail != "" {
			line += " (" + st.Detail + ")"
		}
		return line, true
	case fleet.LinkWaiting:
		line := "waiting for confirmation since " + since
		if st.Certificate != "" {
			line += ": type " + fleet.ConfirmCode(child.MasterFingerprint, st.Certificate) + " on the master (tenant fleet confirm " + child.Name + ")"
		}
		return line, false
	case fleet.LinkPaused:
		return "paused on the master since " + since + ": the operator paused this machine there", false
	case fleet.LinkRejected:
		return "the master rejected this machine (since " + since + "): its certificate is not one the master has, or the master cannot read its fleet just now. " +
			"The child keeps trying; if the machine was revoked or the master rebuilt, uninstall and enroll it again", false
	case fleet.LinkRevoked:
		return "the master rejected this machine: it is revoked (since " + since + "). The child has stopped and will not connect with this key again; " +
			"to use the machine again, `tenant child uninstall` and enroll it anew", false
	}
	return "offline since " + since + ", trying again: " + firstNonEmpty(st.Detail, "the master could not be reached"), false
}

func childUpdateLine(dir string) string {
	st, ok, err := fleet.ReadChildUpdate(dir)
	switch {
	case err != nil:
		return "its record cannot be read: " + err.Error()
	case !ok:
		return ""
	}
	at := st.At.Local().Format("2006-01-02 15:04:05")
	switch st.State {
	case fleet.UpdateDone:
		return fmt.Sprintf("updated from %s to %s at %s", st.From, st.To, at)
	case fleet.UpdateRolledBack:
		return fmt.Sprintf("the update from %s to %s was rolled back at %s: %s", st.From, st.To, at, st.Reason)
	}
	line := fmt.Sprintf("in the middle of an update from %s to %s, since %s", st.From, st.To, at)
	if st.Step == fleet.StepCommit {
		line += "; the new version is in place, and goes back to " + st.From + " if it has not reached the master by " +
			st.Deadline.Local().Format("15:04:05")
	}
	if !fleet.AuditHeld(dir) {
		line += " (no child process is running: the next start finishes or undoes it)"
	}
	return line
}

func childPause(out io.Writer, dir string, pause bool) error {
	if !exists(fleet.ChildPath(dir)) {
		return fmt.Errorf("no child is enrolled here (%s)", dir)
	}
	if err := fleet.SetPaused(dir, pause); err != nil {
		if errors.Is(err, fs.ErrPermission) {
			err = fmt.Errorf("%w\nthis is the machine's own child: run the command from an elevated terminal", err)
		}
		return err
	}
	if pause && isSystemChild(dir) && runtime.GOOS == "windows" {
		if err := sealSystemChild(dir); err != nil {
			return fmt.Errorf("paused, but the child's files could not be closed to this account again: %w", err)
		}
	}
	if pause {
		fmt.Fprintln(out, "Paused. Within a second this machine drops its link, stops the calls that are running and ends its background commands; "+
			"it serves nothing until `tenant child resume`, across restarts too.")
	} else {
		fmt.Fprintln(out, "Resumed. The child connects to its master again within a second, if it is running (`tenant child status`).")
	}
	return nil
}

func childAudit(out io.Writer, dir string) error {
	sum, err := fleet.VerifyAudit(dir)
	if err != nil {
		return err
	}
	if sum.Records == 0 && sum.Torn == 0 {
		fmt.Fprintf(out, "The audit log in %s is empty: this machine has not been called.\n", fleet.AuditDir(dir))
		return nil
	}
	fmt.Fprintf(out, "The audit log's chain holds: %d records (%d to %d) in %d file(s) under %s.\nLast line: %s\n",
		sum.Records, sum.First, sum.Last, sum.Files, fleet.AuditDir(dir), sum.LastHash)
	if sum.Torn > 0 {
		fmt.Fprintf(out, "%d line(s) are not records but belong where they are: writes that a crash cut short.\n", sum.Torn)
	}
	fmt.Fprintln(out, "The chain shows a change inside the log. It cannot show records cut off its end: the master holds each call's hash, and the system log has a line per record.")
	return nil
}

func childUninstall(ctx context.Context, out io.Writer, dir string) error {
	if !exists(fleet.ChildPath(dir)) && !exists(fleet.ChildIdentityPath(dir)) {
		return fmt.Errorf("no child is enrolled here (%s)", dir)
	}
	system := isSystemChild(dir)
	if system && !childElevated() {
		return exitError{2, "this is the machine's own child: `tenant child uninstall` needs an elevated terminal"}
	}
	spec, err := childSpecFor(runtime.GOOS, "", dir, system)
	if err != nil {
		return err
	}
	if ok, where := spec.installed(ctx); ok {
		if err := spec.uninstall(ctx); err != nil {
			return fmt.Errorf("the service was not removed, so nothing was deleted: %w", err)
		}
		fmt.Fprintf(out, "Removed %s.\n", where)
	}
	name := ""
	if child, err := fleet.LoadChild(fleet.ChildPath(dir)); err == nil {
		name = " " + child.Name
	}
	for _, p := range []string{fleet.ChildPath(dir), fleet.ChildPath(dir) + ".lock", fleet.ChildIdentityPath(dir), fleet.ChildNextIdentityPath(dir),
		fleet.ChildStatusPath(dir), fleet.PausedPath(dir), fleet.ChildUpdatePath(dir), fleet.AccessPath(dir), fleet.AccessAskPath(dir), fleet.ChildJobsPath(dir)} {
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	if err := os.RemoveAll(childDataDir(dir)); err != nil {
		return err
	}
	if system {
		_ = unregisterChildOSLog()
	}
	fmt.Fprintf(out, "Deleted this machine's fleet key and child.json. It can no longer connect; revoke it on the master too (tenant fleet revoke%s).\n", name)
	if exists(fleet.AuditDir(dir)) {
		fmt.Fprintf(out, "Kept: the audit log in %s, the record of what the master did here. Delete it when you no longer need it.\n", fleet.AuditDir(dir))
	}
	return nil
}
