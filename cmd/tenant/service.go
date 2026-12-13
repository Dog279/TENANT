package main

// service.go (TEN-498): `tenant service` runs serve under the OS's own
// supervisor, so a newcomer gets a background Tenant that survives logout
// and reboot without hand-editing a unit: a LaunchAgent on macOS, a systemd
// user unit on Linux, a logon scheduled task on Windows (or, with --system,
// a real SCM service for a headless box). Each OS file (service_<os>.go)
// owns its unit text and the calls to its manager; this file is the
// dispatch, the spec they share, the one seam every external command goes
// through, and the drain before a restart. docs/plans/install-upgrade-plan.md
// (PR A) is the design; PR E adds what serve does with the stop budget.

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"tenant/internal/procprotect"
	"tenant/internal/version"
)

// serviceSpec is everything a unit needs. Paths are absolute: a supervisor
// has no shell and no working directory of ours to resolve them against.
type serviceSpec struct {
	Exe, CfgDir, DataDir, LogDir string
	System                       bool          // serve: Windows only, an SCM service as SYSTEM. A child: every OS, as root or SYSTEM
	StopBudget                   time.Duration // passed as --stop-budget: the grace the OS grants a stop (the plan's PR E table)
	Label                        string        // the unit's name under its manager
	// Child, when set, is a fleet child's directory: the unit runs `tenant
	// child run --dir <Child>` instead of serve (TEN-531, childctl.go).
	Child string
}

// what says what the unit runs, where a manager shows a description.
func (s serviceSpec) what() string {
	if s.Child != "" {
		return "Tenant fleet child (tenant child run)"
	}
	return "Tenant agent (tenant serve)"
}

// childSpecFor is the unit of the fleet child in dir: its own label, so it
// stands beside a `tenant service` install, and with system a unit that the
// machine starts at boot as root or SYSTEM, on every OS.
func childSpecFor(goos, exe, dir string, system bool) (serviceSpec, error) {
	dir, err := filepath.Abs(expandPath(dir))
	if err != nil {
		return serviceSpec{}, err
	}
	s := serviceSpec{Exe: exe, Child: dir, CfgDir: dir, DataDir: childDataDir(dir), System: system, StopBudget: 30 * time.Second, Label: "tenant-child"}
	switch goos {
	case "darwin":
		// launchd writes the child's output where the unit says. Beside the
		// child's other working files, whoever it runs as.
		s.Label, s.LogDir = "com.tenant.child", filepath.Join(s.DataDir, "logs")
	case "windows":
		if s.Label = `\Tenant\Child`; system {
			s.Label = "TenantChild"
		}
	}
	return s, nil
}

// runCmd runs one service-manager command and returns its combined output.
// The only way out to launchctl, systemctl, loginctl, schtasks and sc; tests
// swap in a recorder, the way holdDataDir and promptPassphrase are swapped.
var runCmd = func(ctx context.Context, name string, args ...string) (string, error) {
	out, err := procprotect.CombinedOutput(exec.CommandContext(ctx, name, args...))
	return string(out), err
}

// drainPoll is how often restart re-reads /api/status while a turn runs;
// drainTimeout is a cron run's ceiling, after which restart gives up.
var drainPoll = 5 * time.Second

const drainTimeout = 15 * time.Minute

const serviceUsage = "usage: tenant service install [--print] [--system] | uninstall | status | start | stop | restart [--now]"

func cmdService(ctx context.Context, args []string) error {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return errors.New(serviceUsage)
	}
	verb, args := args[0], args[1:]
	fs := flag.NewFlagSet("service "+verb, flag.ContinueOnError)
	c := bindCommon(fs)
	print := fs.Bool("print", false, "install: print the unit instead of installing it")
	system := fs.Bool("system", false, "Windows: a service that runs as SYSTEM (headless boxes; needs an elevated terminal)")
	now := fs.Bool("now", false, "restart: don't wait for the running turn to finish")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := c.resolveDirs(); err != nil {
		return err
	}
	// The config gives the dashboard address and token, which restart and
	// status ask for. Stopping and removing the unit need neither, and a
	// config.json that no longer loads is when the operator most needs them:
	// serve will not start on it, and the unit keeps trying.
	if err := c.resolveConfig(); err != nil {
		if !serviceWorksWithoutConfig(verb) {
			return err
		}
		fmt.Printf("warning: %v\n(%s does not need the config; carrying on)\n", err, verb)
	}
	// Without --system, the verbs that act on what is there act on a
	// --system install when that is what this account has (actsOnSystem).
	spec, err := newServiceSpec(c, *system || verb != "install" && actsOnSystem(ctx))
	if err != nil {
		return err
	}
	// A process protection this system cannot apply is asked about here, at
	// the terminal the command was typed in: the service has nobody to ask,
	// and does not start until someone has said yes (TEN-535).
	if verb == "start" || verb == "restart" || verb == "install" && !*print {
		in, out, interactive := ackConsole()
		if err := acknowledgeProtection(c.cfgDir, c.agent, protection, version.Version, in, out, interactive); err != nil {
			return err
		}
	}
	base := attachBaseURL("", c.lc)
	token, _ := dashboardClientToken(c.cfgDir, c.lc, true) // "" when none yet; the hub then just isn't reachable
	switch verb {
	case "install":
		if *print {
			fmt.Print(spec.unitText())
			return nil
		}
		began := time.Now()
		if err := installService(ctx, spec); err != nil {
			return err
		}
		sayStarted(ctx, os.Stdout, c, began)
		return nil
	case "uninstall":
		return spec.uninstall(ctx)
	case "start":
		return spec.start(ctx)
	case "stop":
		return spec.stop(ctx)
	case "restart":
		return serviceRestart(ctx, spec, base, token, *now)
	case "status":
		if err := serviceStatus(ctx, os.Stdout, c, spec, base, token); err != nil {
			return err
		}
		if !spec.System && systemServiceInstalled(ctx) {
			fmt.Println("also:      Windows service Tenant is installed (`tenant service status --system` shows it)")
		}
		return nil
	}
	return fmt.Errorf("unknown service command %q\n%s", verb, serviceUsage)
}

// serviceWorksWithoutConfig names the verbs that act on the unit alone.
func serviceWorksWithoutConfig(verb string) bool { return verb == "uninstall" || verb == "stop" }

// newServiceSpec is the unit for this binary and this command's dirs.
func newServiceSpec(c *commonFlags, system bool) (serviceSpec, error) {
	exe, err := selfExe()
	if err != nil {
		return serviceSpec{}, err
	}
	if exe, err = resolveExe(exe); err != nil {
		return serviceSpec{}, err
	}
	return specFor(runtime.GOOS, exe, c.cfgDir, c.dataDir, system)
}

// selfExe is os.Executable, with a fallback for a system that cannot answer
// it: on Linux the answer is read from /proc/self/exe, and VMware ESXi (which
// runs static Linux binaries) has no /proc. There the path this process was
// started with is used: as given when it names a file, else found on PATH.
// selfExeVia is its testable half.
func selfExe() (string, error) { return selfExeVia(os.Executable, os.Args[0]) }

func selfExeVia(osExe func() (string, error), arg0 string) (string, error) {
	exe, err := osExe()
	if err == nil {
		return exe, nil
	}
	p := arg0
	if !strings.ContainsRune(p, filepath.Separator) {
		if p, _ = exec.LookPath(arg0); p == "" {
			return "", err
		}
	}
	if p, absErr := filepath.Abs(p); absErr == nil {
		if st, statErr := os.Stat(p); statErr == nil && st.Mode().IsRegular() {
			return p, nil
		}
	}
	return "", err
}

// resolveExe is the binary the unit will run: symlinks resolved, so the
// file an upgrade replaces (PR B) is the file the supervisor starts.
func resolveExe(p string) (string, error) {
	p, err := filepath.EvalSymlinks(p)
	if err != nil {
		return "", err
	}
	return filepath.Abs(p)
}

// specFor is newServiceSpec's pure half: the label, stop budget and log
// location each OS and mode gets, so one test covers every row.
func specFor(goos, exe, cfgDir, dataDir string, system bool) (serviceSpec, error) {
	cfg, err := filepath.Abs(expandPath(cfgDir))
	if err != nil {
		return serviceSpec{}, err
	}
	data, err := filepath.Abs(expandPath(dataDir))
	if err != nil {
		return serviceSpec{}, err
	}
	s := serviceSpec{Exe: exe, CfgDir: cfg, DataDir: data, System: system, StopBudget: 90 * time.Second, Label: "tenant"}
	switch goos {
	case "darwin":
		if system {
			return s, errors.New("--system is not supported yet on macOS (a LaunchDaemon is a later ticket)")
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return s, err
		}
		s.Label, s.LogDir = "com.tenant.serve", filepath.Join(home, "Library", "Logs", "tenant")
	case "windows":
		// 4 s: a logoff gives a window about five (sessionend_windows.go).
		s.Label, s.StopBudget = `\Tenant\Serve`, 4*time.Second
		if system {
			s.Label, s.StopBudget = "Tenant", 120*time.Second
		}
	default:
		if system {
			return s, errors.New("--system is not supported yet on Linux (a system unit is a later ticket)")
		}
	}
	return s, nil
}

// systemServiceInstalled reports a Windows `--system` install. False
// elsewhere.
func systemServiceInstalled(ctx context.Context) bool {
	if runtime.GOOS != "windows" {
		return false
	}
	_, err := runCmd(ctx, "sc", "query", "Tenant") // the --system label (specFor)
	return err == nil
}

// actsOnSystem reports whether a command given without --system acts on the
// Windows `--system` service: status, stop, restart, uninstall, doctor and
// update do when that service is what this account has. An account with a
// logon task of its own acts on its task, and --system names the service.
//
// The task used to lose: on a machine where an administrator had installed
// the service, a standard user's `tenant service status` described the
// service and their `uninstall` tried to stop it ("OpenService FAILED 5:
// Access is denied") and left their task in place (Windows Server 2025,
// 2026-11-17).
func actsOnSystem(ctx context.Context) bool {
	return systemServiceInstalled(ctx) && !ownTaskInstalled(ctx)
}

// installService installs and starts the unit and says where it went; setup
// calls it after a successful interactive run.
func installService(ctx context.Context, spec serviceSpec) error {
	// macOS: the binary the service runs gets the hardened-runtime flag
	// first (codesign.go). A failure is said, and the binary stays as it
	// was: what it can apply at its start decides whether it runs.
	if signsBinaries {
		if err := installHardened(ctx, spec.Exe); err != nil {
			fmt.Println(unsignedNote(spec.Exe, err)) // stdout, as this command's other notes
		}
	}
	if err := spec.install(ctx); err != nil {
		return err
	}
	_, where := spec.installed(ctx)
	fmt.Printf("installed %s; `tenant service status` shows it\n", where)
	return nil
}

// serviceStartWait is how long an install gives the unit it has just started
// to answer on its dashboard or to record why it did not start. Tests
// shorten it.
var serviceStartWait = 20 * time.Second

// sayStarted says whether the Tenant an install started at began came up. A
// unit that is installed and a Tenant that runs are two things, and
// "installed" was all a service that refused to start got (Windows Server
// 2025, 2026-12-07). It answers on its dashboard, or its log book has the
// reason it did not start, or, after serviceStartWait, neither yet.
func sayStarted(ctx context.Context, w io.Writer, c *commonFlags, began time.Time) {
	addr := defaultDashboardAddr
	if c.lc != nil {
		if on := c.lc.Dashboard.Enabled; on != nil && !*on {
			return // no dashboard to ask
		}
		addr = cmp.Or(c.lc.Dashboard.Addr, addr)
	}
	deadline := time.Now().Add(serviceStartWait)
	for try := 0; ; try++ {
		if tenantAt(addr) {
			fmt.Fprintf(w, "running:   it answers at http://%s\n", hereAddr(addr))
			return
		}
		last := !time.Now().Before(deadline)
		// The log book is opened to be asked, so it is asked once a second.
		if try%5 == 4 || last {
			if _, why, ok := lastNotStarted(ctx, c, began); ok {
				fmt.Fprintf(w, "not running: %s\nonce that is fixed: tenant service start\n", why)
				return
			}
		}
		if last {
			fmt.Fprintf(w, "not answering yet at http://%s after %s; `tenant service status` says whether it came up, and why if it did not\n",
				hereAddr(addr), serviceStartWait)
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(listenRetryEvery):
		}
	}
}

// lastNotStarted is the newest record of a serve that did not start (system
// 3011, or 3030 for a process protection) in the log book this account can
// read: when, and the line. Only one written at or after since counts, and
// only when no start is recorded after it. Tests swap it.
var lastNotStarted = func(ctx context.Context, c *commonFlags, since time.Time) (time.Time, string, bool) {
	lb, err := openLocalLogbook(c)
	if err != nil {
		return time.Time{}, "", false
	}
	defer lb.close()
	failed, _, err := logsNewest(ctx, lb, "provider:system id:3011,3030", 1)
	if err != nil || len(failed) == 0 || failed[0].Time.Before(since) {
		return time.Time{}, "", false
	}
	if started, _, err := logsNewest(ctx, lb, "provider:system id:1", 1); err == nil && len(started) > 0 && started[0].Time.After(failed[0].Time) {
		return time.Time{}, "", false
	}
	return failed[0].Time, failed[0].Msg, true
}

// serviceRestart drains first: a restart mid-turn throws the turn away, and
// a cron run can take minutes. --now skips the wait.
func serviceRestart(ctx context.Context, spec serviceSpec, base, token string, now bool) error {
	if !now {
		if err := waitDrained(ctx, base, token, drainTimeout); err != nil {
			return err
		}
	}
	return spec.restart(ctx)
}

// errStillBusy is waitDrained's answer when a turn ran past the wait.
var errStillBusy = errors.New("still busy; use --now")

// errNotStopped marks a restart that stopped nothing, because its wait for
// the running turn ended first: the turn ran past it, or the wait was
// interrupted. The version that runs still runs.
var errNotStopped = errors.New("nothing was stopped")

// notStopped is err, as a restart that stopped nothing; its text is err's.
type notStopped struct{ error }

func (e notStopped) Unwrap() []error { return []error{e.error, errNotStopped} }

// waitDrained polls /api/status until no turn is active. A hub that does
// not answer has nothing to drain, so that returns at once.
func waitDrained(ctx context.Context, base, token string, timeout time.Duration) error {
	httpc := &http.Client{Timeout: 10 * time.Second}
	deadline := time.Now().Add(timeout)
	told := false
	for {
		st, err := attachFetchStatus(ctx, httpc, base, token)
		if err != nil || !st.TurnActive {
			return nil
		}
		if !told {
			fmt.Println("a turn is running; waiting for it to finish (--now skips the wait)")
			told = true
		}
		if !time.Now().Before(deadline) {
			return notStopped{errStillBusy}
		}
		select {
		case <-ctx.Done():
			return notStopped{ctx.Err()}
		case <-time.After(drainPoll):
		}
	}
}

func serviceStatus(ctx context.Context, w io.Writer, c *commonFlags, spec serviceSpec, base, token string) error {
	if ok, where := spec.installed(ctx); ok {
		fmt.Fprintf(w, "installed: yes (%s)\n", where)
	} else {
		fmt.Fprintln(w, "installed: no (tenant service install)")
	}
	st, err := attachFetchStatus(ctx, &http.Client{Timeout: 5 * time.Second}, base, token)
	if err != nil {
		fmt.Fprintf(w, "running:   not reachable at %s (%v)\n", base, err)
		// Why, when the last thing it did was not start (reportNotStarted).
		if at, why, ok := lastNotStarted(ctx, c, time.Time{}); ok {
			fmt.Fprintf(w, "last start: %s, %s\n", at.Local().Format("2006-01-02 15:04:05"), why)
		}
	} else {
		fmt.Fprintf(w, "running:   version %s, turn_active=%v\n", firstNonEmpty(st.Version, "unknown"), st.TurnActive)
	}
	fmt.Fprintf(w, "logs:      %s\n", spec.logs())
	return nil
}

// tccRefused is the macOS rule: a launchd-spawned process is silently
// denied files under Desktop, Documents and Downloads (TCC), so a unit must
// not point into them. Pure, with home injected, so the rule is tested on
// every OS.
func tccRefused(home string, paths ...string) error {
	for _, p := range paths {
		for _, d := range []string{"Desktop", "Documents", "Downloads"} {
			dir := filepath.Join(home, d)
			if p == dir || strings.HasPrefix(p, dir+string(filepath.Separator)) {
				return fmt.Errorf("%s is under ~/%s, which macOS denies to background services (TCC); move it "+
					"(good homes: ~/.local/bin for the binary, ~/.config/tenant for config, ~/Library/Application Support/tenant for data)", p, d)
			}
		}
	}
	return nil
}

// secs renders a budget the way the units pass it: "90s", not "1m30s".
func secs(d time.Duration) string { return fmt.Sprintf("%ds", int(d/time.Second)) }

// cmdErr is a failed manager command with what it said.
func cmdErr(what, out string, err error) error {
	if s := strings.TrimSpace(out); s != "" {
		return fmt.Errorf("%s: %s", what, s)
	}
	return fmt.Errorf("%s: %w", what, err)
}
