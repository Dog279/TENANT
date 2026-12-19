package main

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

type serviceSpec struct {
	Exe, CfgDir, DataDir, LogDir string
	System                       bool
	StopBudget                   time.Duration
	Label                        string
	Child                        string
}

func (s serviceSpec) what() string {
	if s.Child != "" {
		return "Tenant fleet child (tenant child run)"
	}
	return "Tenant agent (tenant serve)"
}

func childSpecFor(goos, exe, dir string, system bool) (serviceSpec, error) {
	dir, err := filepath.Abs(expandPath(dir))
	if err != nil {
		return serviceSpec{}, err
	}
	s := serviceSpec{Exe: exe, Child: dir, CfgDir: dir, DataDir: childDataDir(dir), System: system, StopBudget: 30 * time.Second, Label: "tenant-child"}
	switch goos {
	case "darwin":
		s.Label, s.LogDir = "com.tenant.child", filepath.Join(s.DataDir, "logs")
	case "windows":
		if s.Label = `\Tenant\Child`; system {
			s.Label = "TenantChild"
		}
	}
	return s, nil
}

var runCmd = func(ctx context.Context, name string, args ...string) (string, error) {
	out, err := procprotect.CombinedOutput(exec.CommandContext(ctx, name, args...))
	return string(out), err
}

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
	if err := c.resolveConfig(); err != nil {
		if !serviceWorksWithoutConfig(verb) {
			return err
		}
		fmt.Printf("warning: %v\n(%s does not need the config; carrying on)\n", err, verb)
	}
	spec, err := newServiceSpec(c, *system || verb != "install" && actsOnSystem(ctx))
	if err != nil {
		return err
	}
	if verb == "start" || verb == "restart" || verb == "install" && !*print {
		in, out, interactive := ackConsole()
		if err := acknowledgeProtection(c.cfgDir, c.agent, protection, version.Version, in, out, interactive); err != nil {
			return err
		}
	}
	base := attachBaseURL("", c.lc)
	token, _ := dashboardClientToken(c.cfgDir, c.lc, true)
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

func serviceWorksWithoutConfig(verb string) bool { return verb == "uninstall" || verb == "stop" }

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

func resolveExe(p string) (string, error) {
	p, err := filepath.EvalSymlinks(p)
	if err != nil {
		return "", err
	}
	return filepath.Abs(p)
}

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

func systemServiceInstalled(ctx context.Context) bool {
	if runtime.GOOS != "windows" {
		return false
	}
	_, err := runCmd(ctx, "sc", "query", "Tenant")
	return err == nil
}

func actsOnSystem(ctx context.Context) bool {
	return systemServiceInstalled(ctx) && !ownTaskInstalled(ctx)
}

func installService(ctx context.Context, spec serviceSpec) error {
	if signsBinaries {
		if err := installHardened(ctx, spec.Exe); err != nil {
			fmt.Println(unsignedNote(spec.Exe, err))
		}
	}
	if err := spec.install(ctx); err != nil {
		return err
	}
	_, where := spec.installed(ctx)
	fmt.Printf("installed %s; `tenant service status` shows it\n", where)
	return nil
}

var serviceStartWait = 20 * time.Second

func sayStarted(ctx context.Context, w io.Writer, c *commonFlags, began time.Time) {
	addr := defaultDashboardAddr
	if c.lc != nil {
		if on := c.lc.Dashboard.Enabled; on != nil && !*on {
			return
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

func serviceRestart(ctx context.Context, spec serviceSpec, base, token string, now bool) error {
	if !now {
		if err := waitDrained(ctx, base, token, drainTimeout); err != nil {
			return err
		}
	}
	return spec.restart(ctx)
}

var errStillBusy = errors.New("still busy; use --now")

var errNotStopped = errors.New("nothing was stopped")

type notStopped struct{ error }

func (e notStopped) Unwrap() []error { return []error{e.error, errNotStopped} }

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
		if at, why, ok := lastNotStarted(ctx, c, time.Time{}); ok {
			fmt.Fprintf(w, "last start: %s, %s\n", at.Local().Format("2006-01-02 15:04:05"), why)
		}
	} else {
		fmt.Fprintf(w, "running:   version %s, turn_active=%v\n", firstNonEmpty(st.Version, "unknown"), st.TurnActive)
	}
	fmt.Fprintf(w, "logs:      %s\n", spec.logs())
	return nil
}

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

func secs(d time.Duration) string { return fmt.Sprintf("%ds", int(d/time.Second)) }

func cmdErr(what, out string, err error) error {
	if s := strings.TrimSpace(out); s != "" {
		return fmt.Errorf("%s: %s", what, s)
	}
	return fmt.Errorf("%s: %w", what, err)
}
