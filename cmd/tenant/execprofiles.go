package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	stdreflect "reflect"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"tenant/internal/agent"
	"tenant/internal/approval"
	croneng "tenant/internal/cron"
	"tenant/internal/dashboard"
	"tenant/internal/logs"
	"tenant/internal/logs/capture"
	"tenant/internal/logs/event"
	"tenant/internal/model"
	"tenant/internal/plugins/osys"
	"tenant/internal/sandbox"
	"tenant/internal/selfupdate"
)

var execSurfaces = []string{surfaceLocal, surfaceDiscord, surfaceTelegram, surfaceIMessage, surfaceCronExec, surfaceCronShell}

const actionExecUnsandboxed = "os_exec_unsandboxed"

type execSurfaceKey struct{}

func withExecSurface(ctx context.Context, surface string) context.Context {
	return context.WithValue(ctx, execSurfaceKey{}, surface)
}

func execSurfaceFrom(ctx context.Context) string {
	if s, _ := ctx.Value(execSurfaceKey{}).(string); s != "" {
		return s
	}
	return surfaceLocal
}

func inheritExecSurface(to, from context.Context) context.Context {
	if agent.FromOperator(from) {
		to = agent.ByOperator(to)
	}
	if dashboard.FromScript(from) {
		to = dashboard.ScriptTurn(to)
	}
	if c := offsiteConfirmFrom(from); c != nil {
		to = withOffsiteConfirm(to, c)
	}
	if modes := cronModesFrom(from); modes != nil {
		to = withCronModes(to, modes)
	}
	if startsOutside(from) {
		to = withStartsOutside(to)
	}
	if l, _ := from.Value(offsiteLockKey{}).(func(string) bool); l != nil {
		to = withOffsiteLock(to, l)
	}
	if ids, ok := from.Value(fleetMachinesKey{}).([]string); ok {
		to = withFleetMachines(to, ids)
	}
	to = fleetInherit(to, from)
	if s, _ := from.Value(execSurfaceKey{}).(string); s != "" {
		return withExecSurface(to, s)
	}
	return to
}

type execProfile struct {
	Backend  string
	Policy   sandbox.Policy
	Fallback string
	Builtin  bool
}

type execProfileStore struct {
	mu              sync.RWMutex
	m               map[string]execProfileSetting
	ex              map[string][]string
	secrets         []string
	cfgDir, dataDir string
}

func (s *execProfileStore) SetDirs(cfgDir, dataDir string) {
	s.mu.Lock()
	s.cfgDir, s.dataDir = cfgDir, dataDir
	s.mu.Unlock()
}

func (s *execProfileStore) SetSecrets(entries []string) {
	s.mu.Lock()
	s.secrets = slices.Clone(entries)
	s.mu.Unlock()
}

func (s *execProfileStore) secretRoots() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return slices.Clone(s.secrets)
}

func (s *execProfileStore) dirs() (cfgDir, dataDir string) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfgDir, s.dataDir
}

var defaultExecProfiles = &execProfileStore{m: map[string]execProfileSetting{}}

func (s *execProfileStore) Load(in map[string]execProfileSetting) (int, []string) {
	valid, skipped := validExecProfiles(in)
	s.mu.Lock()
	s.m = valid
	s.mu.Unlock()
	return len(valid), skipped
}

func (s *execProfileStore) Snapshot() map[string]execProfileSetting {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(map[string]execProfileSetting, len(s.m))
	for k, v := range s.m {
		out[k] = v
	}
	return out
}

func (s *execProfileStore) lookup(surface string) (execProfileSetting, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if p, ok := s.m[surface]; ok {
		return p, true
	}
	p, ok := s.m["default"]
	return p, ok
}

func (s *execProfileStore) defaultEnforce() *bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	d := s.m["default"]
	if d.Enforce == nil && d.Backend != "" {
		on := true
		return &on
	}
	return d.Enforce
}

func (s *execProfileStore) LoadExceptions(in map[string][]string) (int, []string) {
	valid, skipped := validExecExceptions(in)
	n := 0
	for surface, paths := range valid {
		valid[surface] = expandRoots(paths)
		n += len(paths)
	}
	s.mu.Lock()
	s.ex = valid
	s.mu.Unlock()
	return n, skipped
}

func (s *execProfileStore) exceptions(surface string) []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return slices.Clone(s.ex[surface])
}

func (s *execProfileStore) ExceptionsSnapshot() map[string][]string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(map[string][]string, len(s.ex))
	for k, v := range s.ex {
		out[k] = slices.Clone(v)
	}
	return out
}

func validExecExceptions(in map[string][]string) (map[string][]string, []string) {
	valid := make(map[string][]string, len(in))
	var skipped []string
	for surface, paths := range in {
		if !slices.Contains(execSurfaces, surface) {
			skipped = append(skipped, fmt.Sprintf("exec_exceptions.%s: unknown surface (want %s)", surface, strings.Join(execSurfaces, ", ")))
			continue
		}
		for _, p := range paths {
			if !filepath.IsAbs(expandHome(p)) {
				skipped = append(skipped, fmt.Sprintf("exec_exceptions.%s: %q must be absolute (or start with ~)", surface, p))
				continue
			}
			valid[surface] = append(valid[surface], p)
		}
	}
	sort.Strings(skipped)
	return valid, skipped
}

func validExecProfiles(in map[string]execProfileSetting) (map[string]execProfileSetting, []string) {
	valid := make(map[string]execProfileSetting, len(in))
	var skipped []string
	for surface, p := range in {
		if err := validateExecProfileSetting(surface, p); err != nil {
			skipped = append(skipped, err.Error())
			continue
		}
		if err := containerGrantError(surface, p); err != nil {
			skipped = append(skipped, err.Error())
			continue
		}
		valid[surface] = p
	}
	sort.Strings(skipped)
	return valid, skipped
}

func validateExecProfileSetting(surface string, p execProfileSetting) error {
	known := surface == "default"
	for _, s := range execSurfaces {
		known = known || s == surface
	}
	if !known {
		return fmt.Errorf("exec_profiles.%s: unknown surface (want default, %s)", surface, strings.Join(execSurfaces, ", "))
	}
	switch p.Backend {
	case "", "host", "restricted", "container":
	default:
		return fmt.Errorf("exec_profiles.%s: unknown backend %q (want host, restricted or container)", surface, p.Backend)
	}
	if p.Backend == "container" && p.Enforce != nil && !*p.Enforce {
		return fmt.Errorf("exec_profiles.%s: the container backend has no dry run (\"enforce\": false); leave enforce unset or true", surface)
	}
	n, ok := sandbox.ParseNetworkMode(p.Network)
	if !ok {
		return fmt.Errorf("exec_profiles.%s: unknown network %q (want inherit, none, full)", surface, p.Network)
	}
	if n == sandbox.NetAllowlist || len(p.Allow) > 0 {
		return fmt.Errorf("exec_profiles.%s: a network allowlist is not enforced yet (the egress proxy is W3-5/Phase 4); use \"none\" or \"full\"", surface)
	}
	if p.CPUSeconds < 0 || p.MemoryMB < 0 || p.MaxPIDs < 0 {
		return fmt.Errorf("exec_profiles.%s: limits must not be negative", surface)
	}
	for _, group := range [][]string{p.ReadRoots, p.WriteRoots, p.DenyRoots} {
		for _, r := range group {
			if !filepath.IsAbs(expandHome(r)) {
				return fmt.Errorf("exec_profiles.%s: root %q must be absolute (or start with ~)", surface, r)
			}
		}
	}
	return nil
}

func containerGrantError(surface string, p execProfileSetting) error {
	if p.Backend != "container" {
		return nil
	}
	cfgDir, dataDir := defaultExecProfiles.dirs()
	deny := append(tenantDenyRoots(cfgDir, dataDir), homeCredentialStores()...)
	deny = append(deny, expandRoots(p.DenyRoots)...)
	for _, group := range []struct {
		key   string
		roots []string
	}{{"read_roots", p.ReadRoots}, {"write_roots", p.WriteRoots}} {
		if grant, denied, bad := sandbox.GrantOverlapsDeny(expandRoots(group.roots), deny); bad {
			return fmt.Errorf("exec_profiles.%s: %s entry %s overlaps %s, which a container may never mount "+
				"(it cannot mount a folder and hide part of it); name folders that neither contain it nor sit inside it",
				surface, group.key, grant, denied)
		}
	}
	return nil
}

func resolveExecProfile(surface, cfgDir, dataDir, workDir string) execProfile {
	o, _ := defaultExecProfiles.lookup(surface)
	return execProfileOf(o, surface, cfgDir, dataDir, workDir)
}

type startsOutsideKey struct{}

func withStartsOutside(ctx context.Context) context.Context {
	return context.WithValue(ctx, startsOutsideKey{}, true)
}

func startsOutside(ctx context.Context) bool {
	on, _ := ctx.Value(startsOutsideKey{}).(bool)
	return on
}

func runExecProfile(ctx context.Context, surface, cfgDir, dataDir string) execProfile {
	o, _ := defaultExecProfiles.lookup(surface)
	if startsOutside(ctx) {
		o.Backend = "host"
	}
	return execProfileOf(o, surface, cfgDir, dataDir, "")
}

func turnExecProfile(ctx context.Context, cfgDir, dataDir string) (p execProfile, surface string) {
	surface = execSurfaceFrom(ctx)
	return runExecProfile(ctx, surface, cfgDir, dataDir), surface
}

func execProfileOf(o execProfileSetting, surface, cfgDir, dataDir, workDir string) execProfile {
	backend, why := builtinExec()
	if backend != "host" {
		why = ""
	}
	p := execProfile{
		Backend:  backend,
		Fallback: why,
		Policy: sandbox.Policy{
			WorkDir:   workDir,
			DenyRoots: tenantDenyRoots(cfgDir, dataDir),
		},
	}
	if surface == surfaceCronShell {
		p.Policy.Network = sandbox.NetNone
	}
	if o.Backend != "" {
		p.Backend, p.Fallback = o.Backend, ""
		p.Policy.Enforce, p.Policy.Network = true, sandbox.NetInherit
	}
	on := o.Enforce
	if on == nil && o.Backend == "" {
		on = defaultExecProfiles.defaultEnforce()
	}
	if on != nil {
		p.Policy.Enforce = *on
	}
	envSet := o.EnvSet
	if p.Backend == "restricted" && o.Backend == "" && (on == nil || !*on) {
		envSet = applyBuiltinProfile(&p, surface, on == nil, o.EnvSet)
	}
	if o.Network != "" {
		p.Policy.Network, _ = sandbox.ParseNetworkMode(o.Network)
	}
	p.Policy.Allow = o.Allow
	p.Policy.ReadRoots = expandRoots(o.ReadRoots)
	p.Policy.WriteRoots = slices.Concat(p.Policy.WriteRoots, expandRoots(o.WriteRoots), liveExceptions(surface))
	p.Policy.DenyRoots = dedupeNonEmpty(append(p.Policy.DenyRoots, expandRoots(o.DenyRoots)...)...)
	pass := o.EnvPass
	if p.Backend == "host" {
		pass = append([]string{"SSH_AUTH_SOCK"}, pass...)
	}
	p.Policy.Env = envAllowlist(pass, envSet)
	p.Policy.Limits.CPU = time.Duration(o.CPUSeconds) * time.Second
	p.Policy.Limits.MemoryBytes = int64(o.MemoryMB) << 20
	p.Policy.Limits.MaxPIDs = o.MaxPIDs
	if p.Backend != "host" {
		applyConfinedDefaults(&p)
	}
	return p
}

func applyBuiltinProfile(p *execProfile, surface string, enforce bool, set map[string]string) map[string]string {
	p.Builtin, p.Policy.Enforce, p.Policy.Network = true, enforce, sandbox.NetInherit
	p.Policy.WriteRoots = builtinWriteRoots()
	if surface != surfaceCronExec && surface != surfaceCronShell {
		p.Policy.HostPass = []string{"SSH_AUTH_SOCK"}
	}
	out := map[string]string{}
	if home, err := os.UserHomeDir(); err == nil {
		out["HOME"] = home
	}
	maps.Copy(out, set)
	return out
}

func builtinWriteRoots() []string {
	home, _ := os.UserHomeDir()
	if home != "" {
		home = resolvedPath(home)
	}
	return append(userWriteRoots(home), "/tmp")
}

const (
	sandboxCheckKept  = time.Minute
	sandboxCheckRetry = 5 * time.Second
)

var builtinExec = recheckedExec(func() (backend, why string) { return chooseBuiltinExec(sandbox.Restricted) }, time.Now)

func recheckedExec(check func() (backend, why string), now func() time.Time) func() (backend, why string) {
	var mu sync.Mutex
	var backend, why string
	var until time.Time
	return func() (string, string) {
		mu.Lock()
		defer mu.Unlock()
		if backend == "" || !now().Before(until) {
			backend, why = check()
			keep := sandboxCheckKept
			if why != "" {
				keep = sandboxCheckRetry
			}
			until = now().Add(keep)
		}
		return backend, why
	}
}

type sandboxDownError struct{ why string }

func (e sandboxDownError) Error() string { return "the sandbox could not start: " + e.why }

func sandboxDown(backend string) error {
	if backend != "restricted" {
		return nil
	}
	if builtin, why := builtinExec(); builtin == backend && why != "" {
		return sandboxDownError{why}
	}
	return nil
}

type downBackend struct {
	sandbox.Backend
	down error
}

func (b downBackend) Run(context.Context, sandbox.Command, sandbox.Policy) (sandbox.Result, error) {
	return sandbox.Result{ExitCode: 126, ExitStatus: "the command was not run",
		Violations: []sandbox.Violation{{Kind: "sandbox", Detail: b.down.Error()}}}, nil
}

func commandBackend(ctx context.Context, p execProfile, surface string) (sandbox.Backend, error) {
	if down := sandboxDown(p.Backend); down != nil && p.Policy.Enforce {
		if be, err := sandbox.For(p.Backend); err == nil {
			return downBackend{be, down}, nil
		}
	}
	return profileBackend(ctx, p, surface)
}

func chooseBuiltinExec(restricted func() (sandbox.Backend, error)) (backend, why string) {
	be, err := restricted()
	if err != nil {
		return "host", err.Error()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	res, err := be.Run(ctx, sandbox.Command{Shell: "exit 0"}, sandbox.Policy{Enforce: true})
	if err == nil && res.ExitCode != 0 {
		err = fmt.Errorf("%s: %s", exitText(res), strings.TrimSpace(res.Output))
	}
	if err != nil {
		return "restricted", "a test command failed: " + err.Error()
	}
	return "restricted", ""
}

func osExecConfig(cfgDir, dataDir string, confirm confirmFunc) osys.Config {
	return osys.Config{Runner: sandboxRunner(cfgDir, dataDir, confirm), Starter: sandboxStarter(cfgDir, dataDir),
		ProcDir: filepath.Join(dataDir, "proc"),
		Python:  profilePython(surfaceProfile(cfgDir, dataDir)), PythonKey: pythonRunnerKey, PythonProfile: pythonProfile(cfgDir, dataDir),
		Shell: surfaceShell(cfgDir, dataDir), RunDir: surfaceRunDir(cfgDir, dataDir), Caller: processCaller(cfgDir, dataDir)}
}

func processCaller(cfgDir, dataDir string) func(context.Context) (conversation string, confined bool) {
	return func(ctx context.Context) (string, bool) {
		p, _ := turnExecProfile(ctx, cfgDir, dataDir)
		return agent.Conversation(ctx), p.Backend != "host"
	}
}

func surfaceRunDir(cfgDir, dataDir string) func(context.Context) (string, error) {
	return func(ctx context.Context) (string, error) {
		p, _ := turnExecProfile(ctx, cfgDir, dataDir)
		be, err := readyBackend(ctx, p.Backend)
		if err != nil || be.Isolation() == sandbox.IsolationNone {
			return "", nil
		}
		return newRunDir(filepath.Join(resolvedPath(dataDir), "skill-runs"), be.Name() == "container")
	}
}

const runDirsKeptFor = 7 * 24 * time.Hour

func newRunDir(parent string, container bool) (string, error) {
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return "", err
	}
	if old, err := os.ReadDir(parent); err == nil {
		for _, e := range old {
			if info, err := e.Info(); err == nil && time.Since(info.ModTime()) > runDirsKeptFor {
				_ = os.RemoveAll(filepath.Join(parent, e.Name()))
			}
		}
	}
	dir, err := os.MkdirTemp(parent, "run-")
	if err == nil && container {
		if err = sandbox.ShareWithSandboxUser(dir); err != nil {
			_ = os.Remove(dir)
		}
	}
	return dir, err
}

func commandWorkDir(ctx context.Context, be sandbox.Backend, surface, profileDir string) (string, error) {
	switch {
	case osys.RunDir(ctx) != "":
		return osys.RunDir(ctx), nil
	case be.Isolation() == sandbox.IsolationNone || be.Name() == "restricted":
		if dir := osys.WorkDir(ctx); dir != "" {
			return dir, nil
		}
		if be.Name() == "restricted" && profileDir != "" {
			return profileDir, nil
		}
		home, _ := os.UserHomeDir()
		return home, nil
	case osys.WorkDir(ctx) != "":
		return "", fmt.Errorf("workdir is not used in the %[2]s sandbox, where the %[1]s surface's commands run; cd inside the command instead", surface, be.Name())
	}
	return profileDir, nil
}

func placeCommand(ctx context.Context, be sandbox.Backend, surface string, pol *sandbox.Policy) error {
	dir, err := commandWorkDir(ctx, be, surface, pol.WorkDir)
	if err != nil {
		return err
	}
	if be.Name() == "restricted" && osys.RunDir(ctx) == "" {
		pol.StartDir = dir
	} else {
		pol.WorkDir = dir
	}
	return nil
}

func commandStart(ctx context.Context, cfgDir, dataDir string) (string, error) {
	p, surface := turnExecProfile(ctx, cfgDir, dataDir)
	be, err := readyBackend(ctx, p.Backend)
	if err != nil {
		if p.Policy.Enforce {
			return "", err
		}
		be = sandbox.Host()
	}
	dir, err := commandWorkDir(ctx, be, surface, p.Policy.WorkDir)
	if err == nil && dir == "" {
		return os.Getwd()
	}
	return dir, err
}

func surfaceShell(cfgDir, dataDir string) func(context.Context) string {
	return func(ctx context.Context) string {
		if p, _ := turnExecProfile(ctx, cfgDir, dataDir); p.Backend == "container" || runtime.GOOS != "windows" {
			return "sh"
		}
		return "powershell"
	}
}

func surfaceProfile(cfgDir, dataDir string) func(ctx context.Context) (execProfile, string, error) {
	return func(ctx context.Context) (execProfile, string, error) {
		p, surface := turnExecProfile(ctx, cfgDir, dataDir)
		return p, surface, nil
	}
}

func pythonRunnerKey(ctx context.Context) string {
	return execSurfaceFrom(ctx) + "\x00" + agent.Conversation(ctx)
}

func pythonProfile(cfgDir, dataDir string) func(context.Context) string {
	return func(ctx context.Context) string {
		p, surface := turnExecProfile(ctx, cfgDir, dataDir)
		o, _ := defaultExecProfiles.lookup(surface)
		p.Policy.DenyRoots = slices.Concat(o.DenyRoots, defaultExecProfiles.secretRoots())
		return fmt.Sprintf("%+v", p)
	}
}

func profilePython(resolve func(ctx context.Context) (execProfile, string, error)) func(ctx context.Context, stderr io.Writer) (osys.Proc, error) {
	return func(ctx context.Context, stderr io.Writer) (osys.Proc, error) {
		p, surface, err := resolve(ctx)
		if err != nil {
			return nil, err
		}
		be, err := profileBackend(ctx, p, surface)
		if err != nil {
			return nil, fmt.Errorf("the %s surface's sandbox (%s) is unavailable, so the Python runner was not started: %w", surface, p.Backend, err)
		}
		pol := p.Policy
		pol.Stderr = stderr
		py := []string{"python3"}
		if be.Name() != "container" {
			if py, err = hostPython(); err != nil {
				return nil, err
			}
			home, _ := os.UserHomeDir()
			switch {
			case pol.WorkDir != "":
			case be.Name() == "restricted":
				pol.StartDir = home
			case be.Isolation() == sandbox.IsolationNone:
				pol.WorkDir = home
			}
		}
		argv := append(py, "-u", "-I", "-c", osys.PythonDriver)
		return startExec(ctx, be, sandbox.Command{Shell: "python3 (the os_python runner)", Args: argv, Surface: surface}, pol)
	}
}

func hostPython() ([]string, error) {
	if argv := pickPython(hostPythonCandidates, exec.LookPath, notPython); argv != nil {
		return argv, nil
	}
	return nil, errors.New("os_python needs Python, and this machine has none on its PATH. Tenant installs nothing: install Python here, or run this surface's commands in the container sandbox, whose image has it")
}

func pickPython(candidates [][]string, look func(string) (string, error), standIn func(string) bool) []string {
	for _, c := range candidates {
		if p, err := look(c[0]); err == nil && !standIn(p) {
			return append([]string{p}, c[1:]...)
		}
	}
	return nil
}

func sandboxStarter(cfgDir, dataDir string) func(ctx context.Context, command string, log io.Writer) (osys.Proc, error) {
	return func(ctx context.Context, command string, log io.Writer) (osys.Proc, error) {
		return profileStarter(func(ctx context.Context) (execProfile, string, error) {
			p, surface := turnExecProfile(ctx, cfgDir, dataDir)
			return withLogins(p, surface, command), surface, nil
		})(ctx, command, log)
	}
}

func profileStarter(resolve func(ctx context.Context) (execProfile, string, error)) func(ctx context.Context, command string, log io.Writer) (osys.Proc, error) {
	return func(ctx context.Context, command string, log io.Writer) (osys.Proc, error) {
		p, surface, err := resolve(ctx)
		if err != nil {
			return nil, err
		}
		down := sandboxDown(p.Backend)
		if down != nil && p.Policy.Enforce && !osys.IsBackground(ctx) {
			return nil, osys.ErrNoBackground
		}
		be, err := profileBackend(ctx, p, surface)
		if err != nil {
			if down != nil {
				return nil, fmt.Errorf("the command was not started in the background: %w", err)
			}
			return nil, osys.ErrNoBackground
		}
		confined := be.Isolation() != sandbox.IsolationNone
		if confined && !osys.IsBackground(ctx) {
			return nil, osys.ErrNoBackground
		}
		pol := p.Policy
		pol.Stderr = log
		if err := placeCommand(ctx, be, surface, &pol); err != nil {
			return nil, err
		}
		return startExec(ctx, be, sandbox.Command{Shell: command, Surface: surface}, pol)
	}
}

func startExec(ctx context.Context, be sandbox.Backend, cmd sandbox.Command, pol sandbox.Policy) (osys.Proc, error) {
	ctx, act := event.Start(ctx, sandbox.Run, "surface", cmd.Surface, "backend", be.Name(),
		"command", clipLog(commandText(cmd)), "background", true)
	pol.Env.Add = capture.New(ctx, "sandbox").Env()
	p, err := sandbox.StartJob(ctx, be, cmd, pol)
	if err != nil {
		act.End(&err)
		auditExec(ctx, be.Name(), cmd, pol.Enforce, sandbox.Result{}, err)
		return nil, err
	}
	return &loggedProc{Process: p, confined: be.Isolation() != sandbox.IsolationNone, log: func(werr error) {
		res := sandbox.Result{PID: p.Pid()}
		var ee *exec.ExitError
		if errors.As(werr, &ee) {
			res.ExitCode, res.ExitStatus = ee.ExitCode(), ee.Error()
		} else if werr != nil {
			res.ExitCode, res.ExitStatus = -1, werr.Error()
		}
		sandbox.Exited.Log(ctx, "surface", cmd.Surface, "backend", be.Name(), "pid", res.PID, "exit", res.ExitCode, "status", exitText(res), "timed_out", false)
		logSandboxRun(ctx, cmd.Surface, be.Name(), pol.Enforce, cmd, res)
		auditExec(ctx, be.Name(), cmd, pol.Enforce, res, nil)
		var none error
		act.End(&none)
	}}, nil
}

type loggedProc struct {
	*sandbox.Process
	confined bool
	once     sync.Once
	log      func(err error)
}

func (p *loggedProc) Confined() bool { return p.confined }

func (p *loggedProc) Wait() error {
	err := p.Process.Wait()
	p.once.Do(func() { p.log(err) })
	if why := sandbox.JobEndedWhy(err, p.Process.Asked()); why != "" {
		return fmt.Errorf("%w: %s", err, why)
	}
	return err
}

func tenantDenyRoots(cfgDir, dataDir string, more ...string) []string {
	roots := append([]string{cfgDir, dataDir}, programFiles(exePath())...)
	if cfgDir != "" {
		roots = append(roots, chainKeyPath(cfgDir), chainAnchorPath(cfgDir))
	}
	return dedupeNonEmpty(append(roots, more...)...)
}

func withBackend(p execProfile, backend string) execProfile {
	p.Backend = backend
	if p.Builtin && backend == "container" {
		p.Builtin, p.Policy.WriteRoots = false, p.Policy.WriteRoots[len(builtinWriteRoots()):]
	}
	if backend != "host" {
		applyConfinedDefaults(&p)
	}
	return p
}

func applyConfinedDefaults(p *execProfile) {
	p.Policy.DenyRoots = dedupeNonEmpty(append(p.Policy.DenyRoots, confinedDenyRoots()...)...)
	if !envScoped(p.Policy.Env) {
		p.Policy.Env = envAllowlist(nil, nil)
	}
	if p.Builtin && p.Backend == "restricted" && !givesAgent(p.Policy.Env) {
		p.Policy.DenyRoots = dedupeNonEmpty(append(p.Policy.DenyRoots, agentPath())...)
	}
}

var safeEnv = []string{"PATH", "HOME", "USER", "LOGNAME", "USERNAME", "SHELL", "LANG", "LANGUAGE", "TZ", "TERM", "TMPDIR", "TEMP", "TMP"}

var safeEnvWindows = []string{"SystemRoot", "SystemDrive", "windir", "ComSpec", "PATHEXT", "PSModulePath",
	"USERPROFILE", "HOMEDRIVE", "HOMEPATH", "APPDATA", "LOCALAPPDATA", "ProgramData", "ALLUSERSPROFILE", "PUBLIC",
	"ProgramFiles", "ProgramFiles(x86)", "ProgramW6432", "CommonProgramFiles", "CommonProgramFiles(x86)", "CommonProgramW6432",
	"USERDOMAIN", "COMPUTERNAME", "NUMBER_OF_PROCESSORS", "PROCESSOR_ARCHITECTURE", "OS"}

const envSecretNote = "a sandboxed command can read every variable it is passed, and with the network on can send it anywhere; pass a credential only to a surface whose commands you would trust with it"

func secretLookingEnv(pass []string) []string {
	var out []string
	for _, n := range pass {
		up := strings.ToUpper(n)
		looks := false
		for _, part := range []string{"TOKEN", "SECRET", "PASSW", "CREDENTIAL", "APIKEY", "PRIVATE"} {
			looks = looks || strings.Contains(up, part)
		}
		for _, word := range strings.FieldsFunc(up, func(r rune) bool { return r == '_' || r == '-' || r == '.' }) {
			switch word {
			case "KEY", "KEYS", "AUTH", "PAT", "PASS", "COOKIE", "CREDS", "DSN":
				looks = true
			}
		}
		if looks && !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out
}

func envSecretLines(ps []surfaceProbe) []string {
	var order []string
	groups := map[string][]string{}
	for _, p := range ps {
		if len(p.EnvSecretLooking) == 0 {
			continue
		}
		names := strings.Join(p.EnvSecretLooking, ", ")
		if _, ok := groups[names]; !ok {
			order = append(order, names)
		}
		groups[names] = append(groups[names], p.Surface)
	}
	out := make([]string, 0, len(order))
	for _, names := range order {
		out = append(out, strings.Join(groups[names], ", ")+": env_pass forwards "+names+", named like a credential ("+envSecretNote+")")
	}
	return out
}

func envAllowlist(pass []string, set map[string]string) sandbox.EnvPolicy {
	return envAllowlistFrom(runtime.GOOS, os.Environ(), pass, set)
}

func envAllowlistFrom(goos string, parent, pass []string, set map[string]string) sandbox.EnvPolicy {
	key := func(n string) string {
		if goos == "windows" {
			return strings.ToUpper(n)
		}
		return n
	}
	want := map[string]bool{}
	for _, n := range slices.Concat(safeEnv, pass) {
		want[key(n)] = true
	}
	if goos == "windows" {
		for _, n := range safeEnvWindows {
			want[key(n)] = true
		}
	}
	var names []string
	for _, kv := range parent {
		if n, _, ok := strings.Cut(kv, "="); ok && n != "" && (want[key(n)] || strings.HasPrefix(n, "LC_")) {
			names = append(names, n)
		}
	}
	if !slices.ContainsFunc(names, func(n string) bool { return key(n) == "TZ" }) {
		names = append(names, "TZ")
	}
	return sandbox.EnvPolicy{Isolate: true, Pass: names, Set: set}
}

func credentialStoreRoots() []string {
	return append(sandbox.MachineSecretRoots(), homeCredentialStores()...)
}

func confinedDenyRoots() []string {
	return append(credentialStoreRoots(), namedNow(defaultExecProfiles.secretRoots())...)
}

func namedNow(entries []string) []string {
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		if strings.Contains(e, "*") {
			out = append(out, osys.NamedPaths([]string{e})...)
		} else {
			out = append(out, e)
		}
	}
	return out
}

func homeCredentialStores() []string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil
	}
	return credentialStoresIn(home, os.Getenv("APPDATA"), os.Getenv("LOCALAPPDATA"))
}

func credentialStoresIn(home, roaming, local string) []string {
	rel := []string{".ssh", ".aws", ".gnupg", ".netrc", ".git-credentials", ".config/gh", ".config/gcloud",
		".azure", ".kube", ".docker", ".npmrc", ".pypirc",
		".mozilla", ".config/google-chrome", ".config/chromium", ".config/BraveSoftware", ".config/microsoft-edge",
		"Library/Keychains", "Library/Cookies", "Library/Safari",
		"Library/Application Support/Google/Chrome", "Library/Application Support/Firefox",
		"Library/Application Support/Microsoft Edge", "Library/Application Support/BraveSoftware"}
	out := make([]string, 0, len(rel)+3)
	for _, r := range rel {
		out = append(out, filepath.Join(home, filepath.FromSlash(r)))
	}
	if runtime.GOOS == "windows" {
		for _, dir := range []string{roaming, local} {
			if dir != "" {
				out = append(out, filepath.Join(dir, "Microsoft", "Credentials"))
			}
		}
		if dir := roaming; dir != "" {
			out = append(out, filepath.Join(dir, "gcloud"), filepath.Join(dir, "Mozilla", "Firefox"))
		}
		if dir := local; dir != "" {
			out = append(out,
				filepath.Join(dir, "Google", "Chrome", "User Data"),
				filepath.Join(dir, "Microsoft", "Edge", "User Data"),
				filepath.Join(dir, "BraveSoftware", "Brave-Browser", "User Data"))
		}
	}
	return out
}

func expandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(resolvedPath(home), p[1:])
		}
	}
	return p
}

func expandRoots(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, 0, len(in))
	for _, r := range in {
		out = append(out, expandHome(r))
	}
	return out
}

type (
	runnerFunc  = func(ctx context.Context, command string, timeout time.Duration) (string, error)
	confirmFunc = func(ctx context.Context, action, detail string) bool
)

func sandboxRunner(cfgDir, dataDir string, confirm confirmFunc) runnerFunc {
	return func(ctx context.Context, command string, timeout time.Duration) (string, error) {
		p, surface := turnExecProfile(ctx, cfgDir, dataDir)
		return profileRunner(withLogins(p, surface, command), surface, confirm)(ctx, command, timeout)
	}
}

func profileRunner(p execProfile, surface string, confirm confirmFunc) runnerFunc {
	return func(ctx context.Context, command string, timeout time.Duration) (string, error) {
		be, err := commandBackend(ctx, p, surface)
		if err != nil {
			return "", fmt.Errorf("sandbox: the %s exec profile's backend %q is unavailable, so the command was not run (fail closed): %w",
				surface, p.Backend, err)
		}
		pol := p.Policy
		pol.Limits.Wall = timeout
		if err := placeCommand(ctx, be, surface, &pol); err != nil {
			return "", err
		}
		cmd := sandbox.Command{Shell: command, Surface: surface}
		res, err := execute(ctx, be, cmd, pol, execEscalator(confirm, pol, be))
		if err != nil {
			if be.Isolation() == sandbox.IsolationNone {
				return res.Output, err
			}
			return res.Output, fmt.Errorf("sandbox: the %s backend could not start the command: %w", be.Name(), err)
		}
		out := res.Output
		if res.Escalated {
			out += "\n[" + escalationNote(res, pol.Enforce) + "]"
		}
		out += runNotes(res)
		var msg string
		switch {
		case res.TimedOut:
			msg = fmt.Sprintf("command timed out after %s", timeout)
		case res.ExitCode != 0:
			msg = exitText(res)
		}
		if res.Refused() && !res.Escalated {
			msg = strings.TrimSpace(msg + " " + refusalNote(res))
		}
		if msg == "" {
			return out, nil
		}
		return out, errors.New(msg)
	}
}

func profileBackend(ctx context.Context, p execProfile, surface string) (sandbox.Backend, error) {
	be, err := readyBackend(ctx, p.Backend)
	switch {
	case err == nil:
		return be, nil
	case p.Policy.Enforce:
		sandbox.BackendUnavailable.Log(ctx, "surface", surface, "backend", p.Backend, "err", err)
		return nil, err
	}
	sandbox.DryRunOnHost.Log(ctx, "surface", surface, "backend", p.Backend, "err", err)
	return sandbox.Host(), nil
}

func readyBackend(ctx context.Context, name string) (sandbox.Backend, error) {
	be, err := sandbox.For(name)
	if err == nil {
		err = sandboxDown(name)
	}
	if err == nil {
		if a, ok := be.(sandbox.Available); ok {
			err = a.Available(ctx)
		}
	}
	return be, err
}

func execEscalator(confirm confirmFunc, pol sandbox.Policy, be sandbox.Backend) sandbox.Escalator {
	if confirm == nil {
		return nil
	}
	return func(ctx context.Context, cmd sandbox.Command, refused sandbox.Result) bool {
		ctx = model.WithAskNote(ctx, rerunNote(be, pol, refused))
		always := "\"always\" approves this time only: "
		scope, why := exceptionScope(refused, pol.DenyRoots)
		if scope != "" {
			ctx = context.WithValue(ctx, execExceptionKey{}, execException{surface: cmd.Surface, path: scope})
			why = "\"always\" also lets " + cmd.Surface + " commands write under " + scope + " from now on"
			always = ""
		}
		return confirm(ctx, actionExecUnsandboxed, sandbox.EscapeControl(commandText(cmd))+
			"  [SANDBOX REFUSED: "+describeViolations(refused)+" — "+sandbox.RiskSummary(be, cmd, refused)+"; "+always+why+"]")
	}
}

func rerunNote(be sandbox.Backend, pol sandbox.Policy, refused sandbox.Result) string {
	_, inside := be.(sandbox.TierEscalator)
	inside = inside && !slices.ContainsFunc(refused.Violations, func(v sandbox.Violation) bool { return v.Kind == "program" })
	dir := pol.StartDir
	if dir == "" {
		dir = pol.WorkDir
	}
	if dir == "" && inside {
		return "In a new empty folder inside the sandbox"
	}
	if dir == "" {
		dir, _ = os.Getwd()
	}
	if dir == "" {
		return "In the folder Tenant itself runs in"
	}
	return osys.FolderNote(dir)
}

func init() { approval.OnAlways(actionExecUnsandboxed, saveExecException) }

type execExceptionKey struct{}

type execException struct{ surface, path string }

var persistExecException func(surface, path string) error

func saveExecException(ctx context.Context) {
	ex, ok := ctx.Value(execExceptionKey{}).(execException)
	if ok && persistExecException != nil && persistExecException(ex.surface, ex.path) == nil {
		sandbox.ExceptionSaved.Log(ctx, "surface", ex.surface, "path", ex.path)
	}
}

func exceptionScope(res sandbox.Result, deny []string) (scope, why string) {
	kind := func(k string) func(sandbox.Violation) bool {
		return func(v sandbox.Violation) bool { return v.Kind == k }
	}
	if !slices.ContainsFunc(res.Violations, kind("filesystem")) {
		return "", "only a refused folder can be saved, and no backend limits the network to one host yet"
	}
	path := refusedPath(res.Output)
	if path == "" {
		return "", "the refusal names no absolute path to save"
	}
	scope = path
	if fi, err := os.Stat(path); err != nil || !fi.IsDir() {
		scope = filepath.Dir(path)
	}
	if fi, err := os.Stat(scope); err != nil || !fi.IsDir() {
		return "", scope + " does not exist yet; create it, or add it to exec_exceptions by hand"
	}
	if r, err := filepath.EvalSymlinks(scope); err == nil {
		scope = r
	}
	if slices.ContainsFunc(deny, func(d string) bool { return inside(scope, d) }) {
		return "", scope + " is Tenant's own or a credential store, which no exception opens"
	}
	if systemScope(runtime.GOOS, scope, resolvedPath) {
		return "", scope + " is a system folder, a drive or volume root, or above one, which no exception opens"
	}
	if home, err := os.UserHomeDir(); err == nil && inside(home, scope) {
		return "", scope + " would open your whole home folder; add a narrower write root by hand if you mean it"
	}
	return scope, ""
}

var systemDirs = map[string][]string{
	"posix": {"/etc", "/usr", "/bin", "/sbin", "/lib", "/lib32", "/lib64", "/libx32", "/opt", "/var", "/tmp",
		"/private", "/private/etc", "/private/var", "/private/tmp", "/System", "/Library", "/Applications",
		"/Users", "/home", "/root", "/dev", "/proc", "/sys", "/run", "/boot", "/srv", "/mnt", "/Volumes"},
	"windows": {`C:\Windows`, `C:\Program Files`, `C:\Program Files (x86)`, `C:\ProgramData`, `C:\Users`},
}

func systemScope(goos, dir string, resolve func(string) string) bool {
	sep, dirs := "/", systemDirs["posix"]
	if goos == "windows" {
		sep, dirs = `\`, slices.Clone(systemDirs["windows"])
		for _, env := range []string{"SystemRoot", "ProgramFiles", "ProgramFiles(x86)", "ProgramData"} {
			if v := os.Getenv(env); v != "" {
				dirs = append(dirs, v)
			}
		}
		if pub := os.Getenv("PUBLIC"); strings.LastIndex(pub, `\`) > 0 {
			dirs = append(dirs, pub[:strings.LastIndex(pub, `\`)])
		}
	}
	norm := func(p string) string {
		p = strings.TrimRight(resolve(p), sep)
		if goos == "windows" || goos == "darwin" {
			p = strings.ToLower(p)
		}
		return p
	}
	d := norm(dir)
	if d == "" || (goos == "windows" && len(d) == 2 && d[1] == ':') {
		return true
	}
	if i := strings.LastIndex(d, "/"); goos != "windows" && i > 0 && (strings.EqualFold(d[:i], "/mnt") || strings.EqualFold(d[:i], "/volumes")) {
		return true
	}
	if goos == "darwin" && (d == "/system/volumes/data" || strings.HasPrefix(d, "/system/volumes/data/")) {
		return true
	}
	for _, s := range dirs {
		s = norm(s)
		if s != "" && (d == s || strings.HasPrefix(s, d+sep)) {
			return true
		}
	}
	return false
}

func liveExceptions(surface string) []string {
	var out []string
	for _, p := range defaultExecProfiles.exceptions(surface) {
		if why := exceptionDrift(runtime.GOOS, p, filepath.EvalSymlinks, os.Stat); why != "" {
			if _, said := skippedExceptions.LoadOrStore(surface+"\x00"+p+"\x00"+why, true); !said {
				sandbox.ExceptionSkipped.Log(context.Background(), "surface", surface, "path", p, "why", why)
			}
			continue
		}
		out = append(out, p)
	}
	return out
}

var skippedExceptions sync.Map

func exceptionDrift(goos, p string, eval func(string) (string, error), stat func(string) (os.FileInfo, error)) string {
	r, err := eval(p)
	if err != nil {
		return "it no longer exists"
	}
	same := r == p
	if goos == "windows" || goos == "darwin" {
		same = strings.EqualFold(r, p)
	}
	if !same {
		return "it now resolves to " + r + "; save that real path instead if it is meant"
	}
	if fi, err := stat(r); err != nil || !fi.IsDir() {
		return "it is no longer a folder"
	}
	return ""
}

func resolvedPath(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return filepath.Clean(p)
}

func inside(p, root string) bool { return osys.Roots{Deny: []string{root}}.Check(p, false) != nil }

func refusedPath(output string) string {
	for _, line := range strings.Split(output, "\n") {
		low := strings.ToLower(line)
		if !strings.Contains(low, "operation not permitted") && !strings.Contains(low, "read-only file system") {
			continue
		}
		var cands []string
		for _, q := range []string{"'", `"`} {
			parts := strings.Split(line, q)
			for i := 1; i < len(parts)-1; i += 2 {
				cands = append(cands, parts[i])
			}
		}
		cands = append(cands, strings.Split(line, ": ")...)
		cands = append(cands, strings.Fields(line)...)
		for _, c := range cands {
			if c = strings.Trim(strings.TrimSpace(c), "'\"`,:;()"); strings.HasPrefix(c, "/") || filepath.IsAbs(c) {
				return filepath.Clean(c)
			}
		}
	}
	return ""
}

func runSandboxShell(ctx context.Context, command string, p execProfile) (string, error) {
	be, err := commandBackend(ctx, p, surfaceCronShell)
	if err != nil {
		return "", fmt.Errorf("sandbox: the cron-shell exec profile's backend %q is unavailable, so the job was not run (fail closed): %w",
			p.Backend, err)
	}
	pol := p.Policy
	if !envScoped(pol.Env) {
		pol.Env = envAllowlist(nil, nil)
	}
	cmd := sandbox.Command{Args: cronShellArgv(command), Surface: surfaceCronShell}
	res, err := execute(ctx, be, cmd, pol, cronShellEscalator(ctx, pol, be))
	s := strings.TrimSpace(res.Output)
	if len(s) > cronShellOutputCap {
		s = s[:cronShellOutputCap] + "\n…[truncated]"
	}
	if err != nil {
		return s, fmt.Errorf("command failed: %v", err)
	}
	if res.Escalated {
		s += "\n[" + escalationNote(res, pol.Enforce) + "]"
	}
	s += runNotes(res)
	if res.ExitCode != 0 || res.TimedOut {
		status := exitText(res)
		if res.Refused() && !res.Escalated {
			status += " " + refusalNote(res)
		}
		return s, fmt.Errorf("command failed: %s", status)
	}
	return s, nil
}

func cronShellEscalator(ctx context.Context, pol sandbox.Policy, be sandbox.Backend) sandbox.Escalator {
	if cronModesFrom(ctx)[catSandbox] != croneng.ModeAllow {
		return nil
	}
	return execEscalator(confirmFunc(offsiteConfirmFrom(ctx)), pol, be)
}

func cronShellArgv(command string) []string { return cronShellArgvFor(runtime.GOOS, command) }

func cronShellArgvFor(goos, command string) []string {
	if goos == "windows" {
		return []string{"cmd", "/C", command}
	}
	return []string{"sh", "-c", command}
}

func scrubbedEnvPolicy() sandbox.EnvPolicy {
	kept := scrubbedEnv()
	pass := make([]string, 0, len(kept))
	for _, kv := range kept {
		if i := strings.IndexByte(kv, '='); i >= 0 {
			pass = append(pass, kv[:i])
		}
	}
	return sandbox.EnvPolicy{Isolate: true, Pass: pass}
}

func envScoped(e sandbox.EnvPolicy) bool {
	return e.Isolate || len(e.Pass) > 0 || len(e.Set) > 0
}

func execute(ctx context.Context, be sandbox.Backend, cmd sandbox.Command, pol sandbox.Policy, esc sandbox.Escalator) (res sandbox.Result, err error) {
	ctx, act := event.Start(ctx, sandbox.Run, "surface", cmd.Surface, "backend", be.Name(),
		"command", clipLog(commandText(cmd)), "limits", pol.Limits.String())
	defer act.End(&err)
	pol.Env.Add = capture.New(ctx, "sandbox").Env()
	res, err = sandbox.Execute(ctx, be, cmd, pol, esc)
	if err == nil {
		kv := []any{"surface", cmd.Surface, "backend", be.Name(), "pid", res.PID, "exit", res.ExitCode, "status", exitText(res), "timed_out", res.TimedOut}
		if len(res.Violations) > 0 {
			kv = append(kv, "violations", describeViolations(res))
		}
		if tail := outputTail(res.Output); tail != "" {
			kv = append(kv, "tail", tail)
		}
		sandbox.Exited.Log(ctx, kv...)
	}
	logSandboxRun(ctx, cmd.Surface, be.Name(), pol.Enforce, cmd, res)
	auditExec(ctx, be.Name(), cmd, pol.Enforce, res, err)
	return res, err
}

func outputTail(s string) string {
	tail, clipped := clipTail(s, 512)
	if clipped {
		return "…" + tail
	}
	return tail
}

func clipTail(s string, n int) (tail string, clipped bool) {
	const window = 8 << 10
	if clipped = len(s) > n+window; clipped {
		s = s[len(s)-(n+window):]
	}
	s = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return ' '
		}
		return r
	}, logs.Scrub(s)))
	if len(s) <= n {
		return s, clipped
	}
	i := len(s) - n
	for i < len(s) && !utf8.RuneStart(s[i]) {
		i++
	}
	return s[i:], true
}

func logSandboxRun(ctx context.Context, surface, backend string, enforce bool, cmd sandbox.Command, res sandbox.Result) {
	if !res.Escalated && !res.Refused() {
		return
	}
	kv := []any{"surface", surface, "backend", backend, "command", clipLog(commandText(cmd)), "exit", res.ExitCode,
		"violations", describeViolations(res)}
	switch {
	case res.Escalated && !enforce:
		sandbox.WouldRefuse.Log(ctx, kv...)
	case res.Escalated:
		sandbox.Escalated.Log(ctx, kv...)
	default:
		sandbox.Refused.Log(ctx, kv...)
		if res.ExitCode != 0 || res.TimedOut {
			noteRunRefusal(ctx, refusedBySandbox)
		}
	}
}

func commandText(cmd sandbox.Command) string {
	if cmd.Shell != "" {
		return cmd.Shell
	}
	return strings.Join(cmd.Args, " ")
}

func describeViolations(res sandbox.Result) string {
	parts := make([]string, 0, len(res.Violations))
	for _, v := range res.Violations {
		parts = append(parts, v.Kind+": "+v.Detail)
	}
	return strings.Join(parts, "; ")
}

func refusalNote(res sandbox.Result) string {
	return "(sandbox refused: " + describeViolations(res) + ")"
}

func runNotes(res sandbox.Result) string {
	var s string
	for _, n := range res.Notes {
		s += "\n[note: " + n + "]"
	}
	return s
}

func escalationNote(res sandbox.Result, enforce bool) string {
	if !enforce {
		return "sandbox dry-run: this would have been refused (" + describeViolations(res) + "); it ran outside the sandbox"
	}
	return "ran OUTSIDE the sandbox after approval; the sandbox had refused: " + describeViolations(res)
}

func exitText(res sandbox.Result) string {
	if res.ExitStatus != "" {
		return res.ExitStatus
	}
	return fmt.Sprintf("exit status %d", res.ExitCode)
}

func clipLog(s string) string {
	s = logs.Scrub(s)
	if len(s) > 300 {
		return s[:300] + "…"
	}
	return s
}

func execProfilesEqual(a, b map[string]execProfileSetting) bool { return stdreflect.DeepEqual(a, b) }

func execExceptionsEqual(file, live map[string][]string) bool {
	if len(file) != len(live) {
		return false
	}
	for s, ps := range file {
		if !slices.Equal(expandRoots(ps), live[s]) {
			return false
		}
	}
	return true
}

func execSecretRoots(c *commonFlags, pf *pluginFlags, lc *launchConfig) []string {
	cc := *c
	cc.lc = lc
	logsRoot := cc.logsRoot()
	_, secret := fileToolGuards(c.cfgDir, c.dataDir, logsRoot, pf, lc)
	return append(append(secret, logsRoot), splitRoots(osFlagsOf(pf).denyRoots)...)
}

func loadExecSettings(c *commonFlags, pf *pluginFlags, stg *settings, mu *sync.Mutex, notify func(string)) {
	cfgDir, agentID := c.cfgDir, c.agent
	defaultExecProfiles.SetDirs(c.cfgDir, c.dataDir)
	defaultExecProfiles.SetSecrets(execSecretRoots(c, pf, c.lc))
	n, skipped := defaultExecProfiles.Load(stg.ExecProfiles)
	ne, skippedEx := defaultExecProfiles.LoadExceptions(stg.ExecExceptions)
	if skipped = append(skipped, skippedEx...); n > 0 || ne > 0 || len(skipped) > 0 {
		msg := fmt.Sprintf("sandbox: %d exec profile(s), %d exception(s) active", n, ne)
		if len(skipped) > 0 {
			msg += fmt.Sprintf(", %d invalid skipped: %s", len(skipped), strings.Join(skipped, "; "))
		}
		notify(msg)
	}
	probes := probeExecSurfaces(context.Background(), cfgDir, "")
	for _, ln := range execProfileLines(probes) {
		notify("sandbox: " + ln)
	}
	persistExecException = func(surface, path string) error {
		mu.Lock()
		defer mu.Unlock()
		prev := stg.ExecExceptions[surface]
		if slices.Contains(prev, path) {
			return nil
		}
		if stg.ExecExceptions == nil {
			stg.ExecExceptions = map[string][]string{}
		}
		stg.ExecExceptions[surface] = append(slices.Clone(prev), path)
		if err := stg.Save(cfgDir, agentID); err != nil {
			stg.ExecExceptions[surface] = prev
			sysNotSaved.Log(context.Background(), "what", "the sandbox exception for "+path, "path", settingsPath(cfgDir, agentID), "err", err)
			notify(errNotSaved("sandbox: the exception for "+path, err).Error())
			return err
		}
		defaultExecProfiles.LoadExceptions(stg.ExecExceptions)
		notify("sandbox: exception saved: " + surface + " commands may now write under " + path + " (exec_exceptions)")
		return nil
	}
}

func loadExecProfilesFromSettings(c *commonFlags, pf *pluginFlags) (int, []string, error) {
	lc := c.lc
	var lcErr error
	if lc == nil {
		if lc, lcErr = loadLaunchConfig(c.cfgDir); lcErr != nil {
			lc, lcErr = nil, fmt.Errorf("config.json could not be read, so files it points at are missing from the deny list: %w", lcErr)
		}
	}
	defaultExecProfiles.SetDirs(c.cfgDir, c.dataDir)
	defaultExecProfiles.SetSecrets(execSecretRoots(c, pf, lc))
	stg, err := loadSettings(c.cfgDir, c.agent)
	if err != nil {
		return 0, nil, errors.Join(lcErr, err)
	}
	n, skipped := defaultExecProfiles.Load(stg.ExecProfiles)
	_, skippedEx := defaultExecProfiles.LoadExceptions(stg.ExecExceptions)
	return n, append(skipped, skippedEx...), lcErr
}

func ensureExecProfiles(e *pluginEnv) {
	if cfgDir, _ := defaultExecProfiles.dirs(); cfgDir == e.c.cfgDir {
		return
	}
	_, skipped, err := loadExecProfilesFromSettings(e.c, e.pf)
	if e.log != nil && (err != nil || len(skipped) > 0) {
		e.log.Warn("exec profiles were not all loaded", "err", err, "skipped", strings.Join(skipped, "; "))
	}
}

func exePath() string {
	exe, err := selfExe()
	if err != nil {
		return ""
	}
	return exe
}

func programFiles(exe string) []string {
	if exe == "" {
		return nil
	}
	real := resolvedPath(exe)
	return []string{exe, selfupdate.PrevPath(real), updateStageDir(real), childStageDir(real)}
}

func exeDir() string {
	exe, err := selfExe()
	if err != nil {
		return ""
	}
	return filepath.Dir(exe)
}

func dedupeNonEmpty(vals ...string) []string {
	seen := make(map[string]bool, len(vals))
	out := make([]string, 0, len(vals))
	for _, v := range vals {
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
}
