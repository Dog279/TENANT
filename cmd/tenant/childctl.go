package main

// childctl.go (TEN-531): `tenant child`, the side of a fleet that runs on a
// machine its operator owns. A child is this same binary with no model, no
// agent loop, no dashboard and no memory: it holds one link to its master
// (internal/fleet) and serves this machine's tools over it (childmux.go).
//
//	tenant child install [--dir D] [--ceiling C] [--sandbox B]
//	tenant child rehome         trust another master (one rebuilt from nothing)
//	tenant child updates [release|master]  whose word an update is taken on
//	tenant child desktop [enable|disable]  computer use: whether the master may see and work this machine's screen
//	tenant child status | pause | resume | audit | uninstall
//	tenant child run            what the installed service runs
//
// Exit codes: 0 done; 1 an error; 2 refused before anything was changed
// (the enrollment code given as an argument, a machine that is already
// enrolled, an install without elevation); 3 from status, when the machine is
// not connected to its master.
//
// A child is the machine's own: `tenant child install` installs a service
// that runs as root or SYSTEM from boot, with everything of the child's in
// the machine's directory (fleet.SystemDir). Whoever installs a child owns or
// administers the machine, and a child that runs as one account stops when
// that account logs off and reaches only what that account may. The other
// kind is still there for a machine nobody may administer, and for tests:
// `tenant child install --dir D` keeps the child in D and runs it as the
// account that typed it, from logon. What a child's tools work with goes
// beside its directory, in <dir>-data.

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

const childUsage = "usage: tenant child install [--dir D] [--ceiling full|no-exec|read-only] [--updates release|master] | rehome | updates [release|master] | desktop [enable|disable] | status | pause | resume | audit | uninstall"

// childCodeEnv is the environment variable `tenant child install` reads the
// enrollment code from when it is set, before standard input.
const childCodeEnv = "TENANT_ENROLL_CODE"

// Seams. Tests keep a child away from this machine's own system directory
// and its own system log, and shorten the watch.
var (
	childSystemDir = fleet.SystemDir
	// childOwnDir is this account's own child directory: where an install
	// put a child before a child was the machine's own (TEN-558).
	childOwnDir = func() (string, error) {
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
	// childPoll is how often a running child looks for the pause mark.
	childPoll = time.Second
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
	// An update's own (childupdate.go): the new version's trial run, and on
	// Windows the child an older process keeps. Both end when their standard
	// input closes.
	trial := fs.Bool("trial", false, "run: the trial run of an update (started by the child itself)")
	kept := fs.Bool("kept", false, "run: kept by an older child process after an update (started by the child itself)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	// `updates` and `desktop` take one word after them; nothing else takes any.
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
	// An install is the machine's own unless a directory is named.
	sys := *system || verb == "install" && *dirFlag == ""
	// A child in a directory someone names runs as the account that installs
	// it, with none of the checks a root service gets (who can replace its
	// binary, who can write its directory). Root has no use for one. On
	// Windows an elevated terminal is still the same account, and its logon
	// task runs without the administrator's token.
	if verb == "install" && !sys && runtime.GOOS != "windows" && childElevated() {
		return exitError{2, "from a root shell a child is the machine's own: `tenant child install` without --dir. " +
			"One in a directory you name runs as the account that installs it, and as root nothing would have checked its binary or its directory"}
	}
	dir, err := childDir(*dirFlag, sys)
	if err != nil {
		return err
	}
	// A child has no log book, and never passes commonFlags.resolveDirs where
	// every other command files a process protection that is not in force
	// (logUnprotected, TEN-535). The operator's short commands say it on
	// stderr at a terminal; `child run` in its log and its audit log.
	if verb != "run" && stderrAtTerminal() {
		for _, m := range protection.Missing() {
			sayUnprotected(m)
		}
	}
	switch verb {
	case "install":
		return childInstall(ctx, os.Stdin, os.Stdout, dir, childInstallOpts{system: sys, ceiling: *ceiling, sandbox: *sandboxName, updates: *updates})
	case "run":
		log := newLogger()
		if !*trial && !*kept { // an update's own runs end when the child that started them closes their input
			// As serve's (sessionend_windows.go): on Windows a helper process
			// owns the window by which a logoff or a shutdown is told, and hides
			// the console for --hidden. main answers it once this has returned.
			ending, err := watchSessionEnd("child", dir, *hidden)
			if err != nil {
				log.Warn("fleet child: a logoff or shutdown will end the child without a clean stop", "err", err)
			}
			var stop context.CancelFunc
			ctx, stop = context.WithCancel(ctx)
			defer stop()
			go func() {
				select {
				case <-ending: // nil, so never, where there is no window
					stop()
				case <-ctx.Done():
				}
			}()
		}
		return childRun(ctx, dir, log, childRunOpts{trial: *trial, kept: *kept})
	case "rehome":
		return childRehome(ctx, os.Stdin, os.Stdout, dir)
	case "updates":
		return childUpdates(os.Stdout, dir, fs.Arg(0))
	case "desktop":
		return childDesktop(os.Stdout, dir, fs.Arg(0))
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

// childDir is the directory a command acts on: the one named, else the
// machine's for an install or with --system (system). A command other than
// install, given neither, acts on this account's own child where there is
// one (an older Tenant installed those), else on the machine's.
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

// exists reports that something is at path, or may be: a path this account
// may not look at counts, so that the command goes on to say so.
func exists(path string) bool {
	_, err := os.Lstat(path)
	return !errors.Is(err, fs.ErrNotExist)
}

// isSystemChild reports whether dir is the machine's own child directory.
func isSystemChild(dir string) bool {
	a, b := filepath.Clean(dir), filepath.Clean(childSystemDir())
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// unsafeFolderError is what the look at the folder above a --system child's
// found (checkSystemParent): something its maker can change. what names it.
type unsafeFolderError struct{ what string }

func (e unsafeFolderError) Error() string { return e.what + ": delete it, then run this again" }

// childFolderRefusal is why a child does not start on a folder that could
// not be closed, and what to do about it.
func childFolderRefusal(err error) string {
	var unsafe unsafeFolderError
	if errors.As(err, &unsafe) {
		return "this machine's child does not start, because the folder that holds its files is not safe to use: " + unsafe.what +
			". Delete it from an elevated terminal, then start the service again"
	}
	return "this machine's child does not start, because the folder that holds its files could not be closed to other accounts: " + err.Error()
}

// --- install ---

type childInstallOpts struct {
	system                    bool
	ceiling, sandbox, updates string
}

// childInstall enrolls this machine and installs the service that holds its
// link. Everything that can refuse does so before the code is spent, and the
// key, the certificate and child.json are in place, readable by the
// service's account alone, before the service is first started.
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
		// Found out now, and not by the first command the master sends.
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
	// A child an earlier Tenant installed for this account is still this
	// machine's child: a second one beside it would be a second machine to
	// the master, and the commands without a flag would go on acting on the
	// old one. (Under sudo this sees the account sudo leaves as home.)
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
		// Before the code is spent: the folder the child's files go in must be
		// closed, and nobody else's.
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
		// A key nobody enrolled, or one whose files are not safe, is no use:
		// the next attempt starts clean. A code is spent once it was sent.
		for _, p := range []string{fleet.ChildPath(dir), fleet.ChildIdentityPath(dir), childDataDir(dir), dir} {
			_ = os.Remove(p) // the two directories only if nothing else is in them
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
	// macOS: the binary the unit runs gets the hardened-runtime flag, as for
	// `tenant service install` (codesign.go); a failure is said, and it stays.
	if signsBinaries {
		if err := installHardened(ctx, exe); err != nil {
			fmt.Fprintln(out, unsignedNote(exe, err))
		}
	}
	if err := spec.install(ctx); err != nil {
		return fmt.Errorf("this machine is enrolled, but its service was not installed: %w\n"+
			"`tenant child run --dir %q` holds the link from this terminal; `tenant child uninstall` undoes the enrollment", err, dir)
	}
	fmt.Fprintln(out, updatesLine(child))
	_, where := spec.installed(ctx)
	when := "every time this account logs on"
	if o.system {
		when = "at every boot"
	}
	fmt.Fprintf(out, "Installed %s: it connects again %s. `tenant child status` shows where this machine stands.\n", where, when)
	return nil
}

// readEnrollCode takes the one-time code from $TENANT_ENROLL_CODE or, when
// that is not set, from the first line of standard input. The variable is
// taken out of this process's environment at once, so nothing this command
// starts inherits it.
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

// childElevate says how a terminal is elevated on this system.
func childElevate() string {
	if runtime.GOOS == "windows" {
		return "a PowerShell run as administrator"
	}
	return "a root shell, or sudo"
}

// childAccount names the account a child runs as: what the master's confirm
// screen shows, marked as the machine's own word.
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

// --- rehome ---

// childRehome gives this machine another master: the one whose enrollment
// code it is given (the case of a lost master: a
// master restored from a plain backup, or rebuilt from nothing, is a
// stranger to its machines). It is enrollment again with the key this
// machine already has: the code comes from the new master's `tenant fleet
// enroll`, is read as install reads it, pins the new master's certificate
// and spends the code (fleet.Enroll); the new master holds the machine as
// pending until the operator types the six digits printed here, as for any
// new machine.
//
// Only which master this machine trusts changes: child.json's id, name,
// addresses and master fingerprint, swapped in one replace of the file. The
// key and certificate, the ceiling, the tool list, the sandbox, the secret
// list, the pause mark, the audit log and the memory copies stay: the copies
// are sealed for the old fleet and read again on the new master only with
// the recovery identity (tenant fleet recover).
//
// It runs with no child process on the directory: it holds the audit log for
// as long as it works, so none can start meanwhile, and the old master's
// link is not up while child.json changes under it. Nothing reaches it from
// the link: it is a command on this machine, by an account that may write
// the child's files.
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
		// Writing as an administrator put that account on the directory again
		// (internal/secrets), as for the pause mark; take it back off.
		if err := sealSystemChild(dir); err != nil {
			fmt.Fprintf(out, "note: the child's files could not be closed to this account again: %v\n", err)
		}
	}
	// What the old link last said ("revoked", "rejected") is not this master's.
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

// parseUpdateRule is --updates or the argument of `child updates`, as
// child.json keeps it: the default, release, is written as nothing.
func parseUpdateRule(s string) (fleet.UpdateRule, error) {
	switch fleet.UpdateRule(strings.TrimSpace(s)) {
	case "", fleet.UpdatesRelease:
		return "", nil
	case fleet.UpdatesMaster:
		return fleet.UpdatesMaster, nil
	}
	return "", fmt.Errorf("--updates %q: it is release (the release, checked on this machine: its signature, or with nothing to verify one its checksums as the repository publishes them) or master (the hash the master names)", s)
}

// updatesLine is the update rule in force, for status and install.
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

// desktopLine is this machine's switch for computer use, for status.
func desktopLine(c fleet.Child) string {
	switch {
	case !desktop.Built:
		return "Computer use: not built for " + runtime.GOOS + " yet, so the master cannot see or work this machine's screen."
	case c.Desktop:
		return "Computer use: on. The master's agent may be shown this machine's screen and may click and type on it; each look and each action is asked of the master first, unless the master's permissions for this machine allow computer use. `tenant child desktop disable` turns it off."
	}
	return "Computer use: off. The master cannot see or work this machine's screen. `tenant child desktop enable` turns it on, and so can its master."
}

// childDesktop is `tenant child desktop [enable|disable]`: this machine's
// switch for computer use. With no word it says how the switch stands. It is
// turned here, on the machine, or by the master over the link (fleet/desktop);
// the running child reads child.json for every call, so the change takes
// effect at once, and it is the running child that writes the audit record
// of it, saying which of the two it was.
func childDesktop(out io.Writer, dir, arg string) error {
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
	var on bool
	switch strings.ToLower(arg) {
	case "", "status":
		fmt.Fprintln(out, desktopLine(old))
		return nil
	case "enable", "on":
		on = true
	case "disable", "off":
	default:
		return exitError{2, "usage: tenant child desktop [enable|disable]"}
	}
	if on && !desktop.Built {
		return exitError{2, "the screen tools are not built for " + runtime.GOOS + " yet, so there is nothing to switch on"}
	}
	if isSystemChild(dir) && !childElevated() {
		return exitError{2, "this is the machine's own child: `tenant child desktop` needs an elevated terminal"}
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

// childUpdates is `tenant child updates [release|master]`: with no rule it
// says the one in force; with one, it sets it in child.json, on this
// machine only, and the audit log records the change. Like rehome it runs
// with the child stopped: it holds the audit log while it writes.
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

// childWritable reports whether this account may write in the child's
// directory: a file is made there and removed.
func childWritable(dir string) error {
	f, err := os.CreateTemp(dir, ".rehome-*")
	if err != nil {
		return err
	}
	name := f.Name()
	_ = f.Close()
	return os.Remove(name)
}

// --- run ---

// childRunOpts are the two ways an update starts a child itself
// (childupdate.go). Both read standard input and stop when it closes.
type childRunOpts struct {
	trial bool // the new version's trial run: it applies no update and settles none
	kept  bool // kept by an older process (Windows): it restarts by exiting with childRestartCode
}

// childRun is what the installed service runs: it holds the link to the
// master, serving this machine's tools behind the gate, until it is stopped
// or the master revokes the machine. While the pause mark is there it holds
// no link; the mark is looked for once a second. An update the master sends
// is applied between two links (childApply), and this process then gives
// way to the new version (childReplace).
func childRun(ctx context.Context, dir string, log *slog.Logger, o childRunOpts) error {
	// Every child process, the trial and the kept one too: each serves calls.
	// The audit log has it as well (childServe).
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
		go func() { // the process that started this one closed its end, or died
			_, _ = io.Copy(io.Discard, os.Stdin)
			stop()
		}()
	}
	if !exists(fleet.ChildPath(dir)) {
		return fmt.Errorf("no child is enrolled in %s (tenant child install)", dir)
	}
	if isSystemChild(dir) {
		// The folder that holds the child's is closed at install. A child an
		// earlier Tenant installed left it open to every account, and it is
		// closed here, at the first start of a version that knows to. One that
		// cannot be closed, because something in it is a link or another
		// account's, may hold a child.json that account put there, and this
		// process would follow it as the service account. So it does not start
		// (TEN-621). An update's trial run is refused the same way: the update
		// is then rolled back, and the master is told this line.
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
			// The new version on its first run: the master's hello by the
			// deadline, or the old version back.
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
			return nil // a clean end: nothing starts a child that is gone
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
			continue // rolled back: the link again, on this version
		}
		err = childReplace(ctx, exe, dir, o.kept, log)
		if !errors.Is(err, errNotReplaced) {
			return err
		}
		// Not replaced, and still this process: the old binary back, and on.
		st, _, _ := fleet.ReadChildUpdate(dir)
		if rerr := selfupdate.Rollback(exe); rerr != nil {
			return fmt.Errorf("%w; and the old binary could not be put back: %v", err, rerr)
		}
		rolledBack(dir, st, "the new version could not be started in this process's place: "+err.Error(), log)
		upd.reset()
	}
}

// childServe holds the link, with this machine's tools behind the gate and
// its audit log open, until ctx ends, the master revokes the machine, or an
// update arrives whole and checked: then it gives up the link, the tools and
// the audit log, and returns the update for childRun to apply. upd is nil in
// a trial, which takes no update.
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
		return nil, err // another child runs on this directory
	}
	defer audit.Close()
	if err := audit.Ready(); err != nil {
		log.Error("fleet child: the audit log cannot be written, so every call is refused until it can", "err", err)
	}
	// Once per process, before the first link: the calls recorded after it ran
	// without the control. On Windows nothing keeps a child's own log, so this
	// record, and its line in the system's log, is what the operator has.
	childUnprotectedAudited.Do(func() {
		for _, m := range protection.Missing() {
			if err := audit.Unprotected(m.ID, m.Reason); err != nil {
				log.Warn("fleet child: a missing process protection could not be written to the audit log", "control", m.ID, "err", err)
			}
		}
	})

	// The unit's working directory. An operator who cleared it out gets it
	// back, not a service that cannot start.
	if err := fsperm.MkdirAll(childDataDir(dir)); err != nil {
		log.Warn("fleet child: the working directory could not be made", "dir", childDataDir(dir), "err", err)
	}
	gate := fleet.NewGate(dir, audit, childRunsCommand)
	mux, stopTools := buildChildMux(ctx, dir, gate.Confirm, gate.Current, log)
	screen := &desktopWatch{}
	seeSwitch := func() { screen.look(ctx, gate.Current, audit, mux) }
	seeSwitch()
	defer mux.Close()
	who := childAccount(false)
	// The copies of this machine's memory the master sends (TEN-532): sealed
	// snapshots it cannot read, kept inside the child's own directory, which
	// the file tools refuse. Without them the child serves its tools and says
	// it keeps no copy.
	memory, err := shadow.OpenChildStore(childMemoryDir(dir))
	if err != nil {
		log.Warn("fleet child: no copy of this machine's memory can be kept", "err", err)
		memory = nil
	}
	cfg := fleet.ClientConfig{Dir: dir, Tools: gate.Tools(mux), Version: version.Version, User: who, Hello: hello, Memory: memory, Log: log,
		DesktopBuilt: desktop.Built, DesktopSet: screen.fromMaster}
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
			// A child.json that does not load, or a key that is gone. The child
			// stays up and serves nothing, and takes the file up again when the
			// operator has put it right.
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
		go func() { // the pause, noticed while the link is up, and the switch for computer use
			for sleepCtx(linkCtx, childPoll) {
				seeSwitch()
				if fleet.Paused(dir) {
					drop()
				}
			}
		}()
		var staged *childStaged
		got := make(chan childStaged, 1)
		go func() { // an update, whole and checked: the link goes once the master has its answer, and the calls that are running theirs
			select {
			case s := <-ready: // nil in a trial: never
				got <- s
				sleepCtx(linkCtx, time.Second)
				childDrain(linkCtx, client.Running, log)
				drop()
			case <-linkCtx.Done():
			}
		}()
		err = client.Run(linkCtx) // returns once the calls that were running have stopped
		drop()
		select {
		case s := <-got:
			staged = &s
		default:
		}
		switch {
		case staged != nil:
			stopTools() // the background commands and the browser end at the restart
			return staged, nil
		case ctx.Err() != nil:
			return nil, nil
		case errors.Is(err, fleet.ErrRevoked):
			log.Warn("fleet child: the master revoked this machine; the child has stopped and will not connect with this key again")
			return nil, nil
		case errors.Is(err, fleet.ErrRemoved):
			stopTools()
			return nil, errChildRemoved // childRun deletes the child, once the audit log and the tools here are closed
		}
		stopTools() // paused: the background commands and the browser end with the link
	}
}

// errChildRemoved is childServe's word that the master answered "removed":
// its operator took this machine out of the fleet.
var errChildRemoved = errors.New("the master's operator removed this machine from the fleet")

// childRemoved deletes the child and says so where it will still be read
// afterwards: this process's own log and the system's. The child's audit log
// is among what goes; the system log keeps its line per record.
func childRemoved(ctx context.Context, dir, exe string, log *slog.Logger) {
	said := "tenant fleet child: the master's operator removed this machine from the fleet. Deleted from this machine: its fleet key and child.json, " +
		"the copies of its memory, its audit log, its working files, the previous Tenant binary and its service. The Tenant binary stays, as after a fresh install"
	// Not ended by the signal that ends this process: taking its own service
	// away sends one.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	write, done, oerr := openChildOSLog()
	if oerr != nil {
		write, done = func(string) error { return nil }, func() {}
	}
	defer done()
	// Before the service goes: on macOS taking it away ends this process.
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

// childWipe deletes everything `tenant child install` and the master put on
// this machine and leaves the Tenant binary, as a fresh install would. The
// key and child.json go first: without them this machine is no child,
// whatever else could not be deleted. The service goes last, from inside
// itself (serviceSpec.removeSelf), because on macOS that ends this process.
//
// The machine's own child directory is Tenant's, and goes whole. One the
// operator named (--dir) may hold other things: there the child's own files
// go, and the directory only if nothing else is in it.
func childWipe(ctx context.Context, dir, exe string) error {
	system := isSystemChild(dir)
	// Windows deletes no directory a process stands in, and the unit starts
	// the child in its working directory. It steps back afterwards if that
	// directory is still there: the child's own is not, and that process ends.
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
		fleet.ChildStatusPath(dir), fleet.PausedPath(dir), fleet.ChildUpdatePath(dir), childMemoryDir(dir), fleet.AuditDir(dir),
		filepath.Join(dir, "config.json"), config.CredentialsPath(dir), // the tools' settings and their keys
		childDataDir(dir), selfupdate.PrevPath(exe))
	sweepOldBinaries(exe)
	if own, err := childOwnDir(); system || err == nil && filepath.Clean(own) == filepath.Clean(dir) {
		remove(dir)
		if system {
			_ = os.Remove(filepath.Dir(dir)) // the folder both stood in, if nothing else does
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

// childUnprotectedAudited: the audit log is told of a missing control once per
// process, though childServe opens it again after a rolled-back update.
var childUnprotectedAudited sync.Once

// sleepCtx waits d and reports whether ctx is still live.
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

// --- status ---

// childStatus says in plain words where this machine stands with its
// master. It only reads.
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

// childStateLine is the one line that matters, and whether it says
// "connected".
func childStateLine(dir string, child fleet.Child) (string, bool) {
	if fleet.Paused(dir) {
		return "paused on this machine: it holds no link and serves nothing (`tenant child resume`)", false
	}
	st, err := fleet.ReadChildStatus(dir)
	if err != nil {
		return "not started yet: the child has not run since it was enrolled", false
	}
	since := st.Since.Local().Format("2006-01-02 15:04:05")
	// A child that is not running left its last state behind.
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

// childUpdateLine is the last update the master sent, in words: one in
// progress, or what became of it. "" when there was none.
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

// --- pause, resume, audit, uninstall ---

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
		// Writing the mark as an administrator put that account's own name on
		// the directory again (internal/secrets); take it back off.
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

// childUninstall stops and removes the service and deletes the machine's
// fleet identity. The audit log and a config.json the operator wrote stay:
// the one is the record of what was done here, the other is theirs.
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
		fleet.ChildStatusPath(dir), fleet.PausedPath(dir), fleet.ChildUpdatePath(dir)} {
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
