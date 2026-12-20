package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"tenant/internal/procprotect"
)

const (
	windowsDesktopPipe  = "npipe:////./pipe/dockerDesktopLinuxEngine"
	unixDefaultSocket   = "unix:///var/run/docker.sock"
	plaintextDaemonAddr = "127.0.0.1:2375"
)

const (
	minEngineVersion    = "29.4.3"
	latestEngineVersion = "29.8.0"
	minDesktopVersion   = "4.44.3"
	warnDesktopVersion  = "4.76.0"
	latestDesktop       = "4.93.0"
)

var (
	runcFloors       = lineFloors{oldest: "1.2", floors: map[string]string{"1.2": "1.2.8", "1.3": "1.3.3", "1.4": "1.4.0"}}
	containerdFloors = lineFloors{oldest: "1.6", floors: map[string]string{"1.6": "1.6.38", "1.7": "1.7.27", "2.0": "2.0.4"}}
)

func resolveEndpoint(explicit, envHost, contextHost string, tlsVerify bool, goos string) (string, error) {
	for _, c := range []struct{ ep, source string }{
		{explicit, "container.endpoint"},
		{envHost, "DOCKER_HOST"},
		{contextHost, "the docker context"},
	} {
		if strings.TrimSpace(c.ep) == "" {
			continue
		}
		return vetEndpoint(strings.TrimSpace(c.ep), tlsVerify, c.source)
	}
	if goos == "windows" {
		return windowsDesktopPipe, nil
	}
	return unixDefaultSocket, nil
}

func vetEndpoint(ep string, tlsVerify bool, source string) (string, error) {
	u, err := url.Parse(ep)
	if err != nil || u.Scheme == "" {
		return "", fmt.Errorf("container: %s names an endpoint that is not a URL: %q", source, ep)
	}
	switch strings.ToLower(u.Scheme) {
	case "npipe", "unix", "ssh":
		return ep, nil
	case "tcp":
		if !tlsVerify {
			return "", fmt.Errorf("container: %s is %s, a tcp:// endpoint without TLS; the engine API is root on that host, so only ssh:// or mutual TLS (container.tls_cert_dir, or DOCKER_TLS_VERIFY=1) is allowed", source, ep)
		}
		return ep, nil
	default:
		return "", fmt.Errorf("container: %s is %s; only npipe://, unix://, ssh:// or a mutual-TLS tcp:// endpoint is allowed", source, ep)
	}
}

func cliEnv(parent []string) []string {
	out := make([]string, 0, len(parent))
	for _, kv := range parent {
		name, _, ok := cut(kv, '=')
		if !ok || name == "" {
			continue
		}
		up := strings.ToUpper(name)
		if strings.HasPrefix(up, "DOCKER_") || strings.HasPrefix(up, "NVIDIA_") {
			continue
		}
		out = append(out, kv)
	}
	return withHostZone(out)
}

var plaintextDaemonAnswers = func(ctx context.Context) bool {
	d := net.Dialer{Timeout: 300 * time.Millisecond}
	c, err := d.DialContext(ctx, "tcp", plaintextDaemonAddr)
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}

func (b *containerBackend) endpoint(ctx context.Context) (string, error) {
	b.epMu.Lock()
	defer b.epMu.Unlock()
	if b.ep != "" {
		return b.ep, nil
	}
	envHost := os.Getenv("DOCKER_HOST")
	tls := b.tlsVerify || os.Getenv("DOCKER_TLS_VERIFY") != ""
	var contextHost string
	if b.explicitEP == "" && envHost == "" {
		contextHost = b.contextHost(ctx)
	}
	ep, err := resolveEndpoint(b.explicitEP, envHost, contextHost, tls, goosOf())
	if err != nil {
		return "", err
	}
	b.ep = ep
	return ep, nil
}

func (b *containerBackend) contextHost(ctx context.Context) string {
	if b.contextHostFn != nil {
		return b.contextHostFn(ctx)
	}
	bin, err := b.resolvedBin()
	if err != nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	c := exec.CommandContext(ctx, bin, "context", "inspect", "--format", "{{.Endpoints.docker.Host}}")
	c.Env = cliEnv(os.Environ())
	out, err := procprotect.Output(c)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func (b *containerBackend) command(ctx context.Context, args ...string) (*exec.Cmd, error) {
	bin, err := b.resolvedBin()
	if err != nil {
		return nil, fmt.Errorf("container: %s CLI not found: %w", b.bin(), err)
	}
	ep, err := b.endpoint(ctx)
	if err != nil {
		return nil, err
	}
	full := []string{"-H", ep}
	tls, err := b.tlsArgs(ep)
	if err != nil {
		return nil, err
	}
	full = append(append(full, tls...), args...)
	c := exec.CommandContext(ctx, bin, full...)
	c.Env = cliEnv(os.Environ())
	return c, nil
}

func (b *containerBackend) tlsArgs(ep string) ([]string, error) {
	u, err := url.Parse(ep)
	if err != nil || !strings.EqualFold(u.Scheme, "tcp") {
		return nil, nil
	}
	dir := b.tlsCertDir
	if dir == "" {
		dir = os.Getenv("DOCKER_CERT_PATH")
	}
	if dir == "" {
		if home, herr := os.UserHomeDir(); herr == nil {
			dir = filepath.Join(home, ".docker")
		}
	}
	ca, cert, key := filepath.Join(dir, "ca.pem"), filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	for _, f := range []string{ca, cert, key} {
		if fi, serr := os.Stat(f); serr != nil || fi.IsDir() {
			return nil, fmt.Errorf("container: the tcp:// endpoint %s needs mutual TLS, and %s is missing: put ca.pem, cert.pem and key.pem in %s (container.tls_cert_dir), or use ssh://", ep, f, dir)
		}
	}
	return []string{"--tlsverify", "--tlscacert", ca, "--tlscert", cert, "--tlskey", key}, nil
}

var controlTimeout = 15 * time.Second

func (b *containerBackend) control(ctx context.Context, what string, args ...string) (c *exec.Cmd, done func(error) error, err error) {
	ctx, cancel := context.WithTimeout(ctx, controlTimeout)
	c, err = b.command(ctx, args...)
	if err != nil {
		cancel()
		return nil, nil, err
	}
	c.WaitDelay = 2 * time.Second
	return c, func(runErr error) error {
		defer cancel()
		return stalled(ctx, what, runErr)
	}, nil
}

func stalled(ctx context.Context, what string, err error) error {
	if err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("the docker CLI did not answer %s in time (is Docker Desktop stuck?): %w", what, context.DeadlineExceeded)
	}
	return err
}

type gateReport struct {
	refuse []string
	warn   []string
}

func (g *gateReport) add(o gateReport) {
	g.refuse = append(g.refuse, o.refuse...)
	g.warn = append(g.warn, o.warn...)
}

func (g gateReport) refused() error {
	if len(g.refuse) == 0 {
		return nil
	}
	return errors.New(strings.Join(g.refuse, "; "))
}

func (g gateReport) warning() string { return strings.Join(g.warn, "; ") }

type lineFloors struct {
	oldest string
	floors map[string]string
}

func (lf lineFloors) check(component, v string) (refuse string, parsed bool) {
	parts, ok := numericParts(v)
	if !ok || len(parts) < 2 {
		return "", false
	}
	line := fmt.Sprintf("%d.%d", parts[0], parts[1])
	if cmp, ok := compareVersions(line, lf.oldest); ok && cmp < 0 {
		return fmt.Sprintf("%s %s is older than every fixed release line (needs %s or later)", component, v, lf.floors[lf.oldest]), true
	}
	floor, listed := lf.floors[line]
	if !listed {
		return "", true
	}
	if cmp, ok := compareVersions(v, floor); ok && cmp < 0 {
		return fmt.Sprintf("%s %s is below the floor %s for its line", component, v, floor), true
	}
	return "", true
}

func checkFloors(info dockerVersionInfo) gateReport {
	var g gateReport
	ev := info.Server.Version
	if cmp, ok := compareVersions(ev, minEngineVersion); !ok {
		g.warn = append(g.warn, fmt.Sprintf("engine version %q could not be parsed; the floor %s was not checked", ev, minEngineVersion))
	} else if cmp < 0 {
		g.refuse = append(g.refuse, fmt.Sprintf("engine %s is below the floor %s (CVE-2026-31431 Copy Fail)", ev, minEngineVersion))
	} else if cmp, _ := compareVersions(ev, latestEngineVersion); cmp < 0 {
		g.warn = append(g.warn, fmt.Sprintf("engine %s is below the latest known release %s", ev, latestEngineVersion))
	}
	if rv := info.component("runc"); rv != "" {
		if r, parsed := runcFloors.check("runc", rv); r != "" {
			g.refuse = append(g.refuse, r+" (the Nov 2025 runc trio)")
		} else if !parsed {
			g.warn = append(g.warn, fmt.Sprintf("runc version %q could not be parsed; its floor was not checked", rv))
		}
	} else {
		g.warn = append(g.warn, "the engine did not report a runc component; its floor was not checked")
	}
	if cv := info.component("containerd"); cv != "" {
		if r, parsed := containerdFloors.check("containerd", cv); r != "" {
			g.refuse = append(g.refuse, r)
		} else if !parsed {
			g.warn = append(g.warn, fmt.Sprintf("containerd version %q could not be parsed; its floor was not checked", cv))
		}
	}
	return g
}

func checkDesktopFloor(ver string) gateReport {
	var g gateReport
	if ver == "" {
		return g
	}
	cmp, ok := compareVersions(ver, minDesktopVersion)
	switch {
	case !ok:
		g.warn = append(g.warn, fmt.Sprintf("Docker Desktop version %q could not be parsed; the floor %s was not checked", ver, minDesktopVersion))
	case cmp < 0:
		g.refuse = append(g.refuse, fmt.Sprintf("Docker Desktop %s is below the floor %s (CVE-2025-9074: a networked container could take over the host)", ver, minDesktopVersion))
	default:
		if c, _ := compareVersions(ver, warnDesktopVersion); c < 0 {
			g.warn = append(g.warn, fmt.Sprintf("Docker Desktop %s is below %s; update it", ver, warnDesktopVersion))
		} else if c, _ := compareVersions(ver, latestDesktop); c < 0 {
			g.warn = append(g.warn, fmt.Sprintf("Docker Desktop %s is below the latest known release %s", ver, latestDesktop))
		}
	}
	return g
}

type engineFacts struct {
	SecurityOptions []string                   `json:"SecurityOptions"`
	Runtimes        map[string]json.RawMessage `json:"Runtimes"`
	DefaultRuntime  string                     `json:"DefaultRuntime"`
	Driver          string                     `json:"Driver"`
	DriverStatus    [][2]string                `json:"DriverStatus"`
	KernelVersion   string                     `json:"KernelVersion"`
	OperatingSystem string                     `json:"OperatingSystem"`
	OSType          string                     `json:"OSType"`
	Architecture    string                     `json:"Architecture"`
}

func (f engineFacts) hasSecurityOption(name string) bool {
	for _, o := range f.SecurityOptions {
		if o == "name="+name || strings.HasPrefix(o, "name="+name+",") {
			return true
		}
	}
	return false
}

func (f engineFacts) seccompProfile() string {
	for _, o := range f.SecurityOptions {
		if !strings.HasPrefix(o, "name=seccomp") {
			continue
		}
		for _, kv := range strings.Split(o, ",") {
			if v, ok := strings.CutPrefix(kv, "profile="); ok {
				return v
			}
		}
		return "on"
	}
	return ""
}

func (f engineFacts) lsm() string {
	switch {
	case f.hasSecurityOption("apparmor"):
		return "apparmor"
	case f.hasSecurityOption("selinux"):
		return "selinux"
	}
	return "none"
}

func (f engineFacts) imageStore() string {
	for _, kv := range f.DriverStatus {
		if kv[0] == "driver-type" && strings.Contains(kv[1], "containerd") {
			return "containerd (" + f.Driver + ")"
		}
	}
	if f.Driver == "" {
		return "unknown"
	}
	return f.Driver
}

func (f engineFacts) runtimeNames() []string {
	names := make([]string, 0, len(f.Runtimes))
	for n := range f.Runtimes {
		names = append(names, n)
	}
	slices.Sort(names)
	return names
}

func checkFacts(f engineFacts) gateReport {
	var g gateReport
	if f.OSType != "" && !strings.EqualFold(f.OSType, "linux") {
		g.refuse = append(g.refuse, fmt.Sprintf("the engine runs %s containers; the sandbox needs a Linux engine (switch Docker Desktop to Linux containers)", f.OSType))
	}
	if !f.hasSecurityOption("seccomp") {
		g.refuse = append(g.refuse, "the engine does not enforce seccomp (SecurityOptions lacks name=seccomp)")
	}
	if _, ok := f.Runtimes["nvidia"]; ok {
		g.warn = append(g.warn, "the nvidia runtime is registered; the sandbox pins --runtime runc and never passes --gpus or NVIDIA_* variables")
	}
	return g
}

func dockerInfo(c *exec.Cmd) (engineFacts, error) {
	out, err := procprotect.Output(c)
	if err != nil {
		return engineFacts{}, err
	}
	var f engineFacts
	if err := json.Unmarshal(out, &f); err != nil {
		return engineFacts{}, fmt.Errorf("parse docker info: %w", err)
	}
	return f, nil
}

type probeFacts struct {
	version    dockerVersionInfo
	engine     engineFacts
	desktop    string
	wsl        string
	wslKernel  string
	gates      gateReport
	probedAt   time.Time
	endpoint   string
	userns     bool
	lsm        string
	seccomp    string
	imageStore string
}

func (f probeFacts) summary() string {
	parts := []string{
		"engine " + f.version.Server.Version,
		"runc " + orUnknown(f.version.component("runc")),
		"containerd " + orUnknown(f.version.component("containerd")),
	}
	if f.desktop != "" {
		parts = append(parts, "Docker Desktop "+f.desktop)
	}
	if f.wsl != "" {
		parts = append(parts, "WSL "+f.wsl+" kernel "+orUnknown(f.wslKernel))
	}
	if f.engine.KernelVersion != "" {
		parts = append(parts, "engine kernel "+f.engine.KernelVersion)
	}
	parts = append(parts,
		"userns "+boolWord(f.userns, "on", "off (no ECI)"),
		"LSM "+f.lsm,
		"seccomp "+orUnknown(f.seccomp),
		"image store "+f.imageStore,
		"endpoint "+f.endpoint,
	)
	return strings.Join(parts, ", ")
}

const (
	probeSuccessTTL  = 60 * time.Second
	probeBackoffBase = 2 * time.Second
	probeBackoffMax  = 60 * time.Second
)

type probeCache struct {
	mu       sync.Mutex
	facts    *probeFacts
	okAt     time.Time
	lastErr  error
	failAt   time.Time
	failures int
	now      func() time.Time

	check         *containerCheckFacts
	checkAt       time.Time
	checkErr      error
	checkFailAt   time.Time
	checkFailures int

	networkAt time.Time
}

func (c *probeCache) clock() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

func (c *probeCache) cached() (*probeFacts, error, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.clock()
	if c.facts != nil && now.Sub(c.okAt) < probeSuccessTTL {
		return c.facts, nil, true
	}
	if c.lastErr != nil && now.Before(c.failAt.Add(c.backoff())) {
		return nil, c.lastErr, true
	}
	return nil, nil, false
}

func (c *probeCache) backoff() time.Duration {
	d := probeBackoffBase
	for i := 1; i < c.failures && d < probeBackoffMax; i++ {
		d *= 2
	}
	return min(d, probeBackoffMax)
}

func (c *probeCache) recordOK(f *probeFacts) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.facts, c.okAt = f, c.clock()
	c.lastErr, c.failures = nil, 0
}

func (c *probeCache) recordErr(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.facts = nil
	c.lastErr, c.failAt = err, c.clock()
	c.failures++
}

func (b *containerBackend) facts(ctx context.Context) (*probeFacts, error) {
	if f, err, ok := b.cache.cached(); ok {
		return f, err
	}
	f, err := b.probeOnce(ctx)
	if err != nil {
		b.cache.recordErr(err)
		return nil, err
	}
	b.cache.recordOK(f)
	return f, nil
}

func (b *containerBackend) probeOnce(ctx context.Context) (*probeFacts, error) {
	if plaintextDaemonAnswers(ctx) {
		return nil, unavailable(errors.New("a Docker daemon answers on "+plaintextDaemonAddr+" without TLS; turn off \"Expose daemon on tcp://localhost:2375 without TLS\" in Docker Desktop's settings (the engine API is root on this machine)"), fixPlaintext)
	}
	vc, done, err := b.control(ctx, "a version check", "version", "--format", "{{json .}}")
	if err != nil {
		return nil, unavailable(err, fixEndpoint)
	}
	info, err := dockerVersion(vc)
	if err = done(err); errors.Is(err, context.DeadlineExceeded) {
		return nil, unavailable(err, fixStuckEngine)
	} else if err != nil {
		return nil, unavailable(fmt.Errorf("the container engine is not reachable (%s); is Docker running?", oneLine(err.Error())), fixStartEngine)
	}
	ic, done, err := b.control(ctx, "an info request", "info", "--format", "{{json .}}")
	if err != nil {
		return nil, unavailable(err, fixEndpoint)
	}
	eng, err := dockerInfo(ic)
	if err = done(err); errors.Is(err, context.DeadlineExceeded) {
		return nil, unavailable(err, fixStuckEngine)
	} else if err != nil {
		return nil, unavailable(fmt.Errorf("docker info failed (%s)", oneLine(err.Error())), fixStartEngine)
	}
	ep, _ := b.endpoint(ctx)
	f := &probeFacts{
		version:    info,
		engine:     eng,
		desktop:    desktopVersionProbe(),
		probedAt:   b.cache.clock(),
		endpoint:   ep,
		userns:     eng.hasSecurityOption("userns"),
		lsm:        eng.lsm(),
		seccomp:    eng.seccompProfile(),
		imageStore: eng.imageStore(),
	}
	f.wsl, f.wslKernel = probeWSL(ctx)
	f.gates.add(checkFloors(info))
	f.gates.add(checkDesktopFloor(f.desktop))
	f.gates.add(checkFacts(eng))
	if f.wsl != "" {
		f.gates.add(checkWSLFloors(f.wsl, f.wslKernel))
		f.gates.add(checkRunningKernel(f.wslKernel, eng.KernelVersion))
	}
	if err := f.gates.refused(); err != nil {
		return nil, unavailable(fmt.Errorf("the engine does not meet the sandbox's floors: %w", err), fixFloors)
	}
	return f, nil
}

type Unavailable struct {
	Err error
	Fix string
}

func (u *Unavailable) Error() string { return u.Err.Error() }
func (u *Unavailable) Unwrap() error { return u.Err }

func unavailable(err error, fix string) error {
	var have *Unavailable
	if err == nil || errors.As(err, &have) {
		return err
	}
	return &Unavailable{Err: err, Fix: fix}
}

const (
	fixInstallEngine = "install Docker Desktop (Windows, macOS) or Docker Engine (Linux), or name another backend for the surface in exec_profiles"
	fixPlaintext     = "in Docker Desktop's settings, turn off \"Expose daemon on tcp://localhost:2375 without TLS\""
	fixEndpoint      = "use the local engine, or a remote one over ssh:// or mutual TLS; a tcp:// endpoint without TLS is never used"
	fixStartEngine   = "start Docker Desktop (or the docker service), wait until `docker info` answers, and check again"
	fixFloors        = "update what the reason names: Docker Desktop or Docker Engine, and on Windows `wsl --update` then `wsl --shutdown`; then start Docker Desktop again"
	fixBuildImage    = "run `tenant sandbox image build`"
	fixStuckEngine   = "restart Docker Desktop and wait until `docker desktop status` says running; `tenant sandbox run --surface local --backend container -- id` should then print an id"
)

var containerCheckTimeout = 20 * time.Second

const containerCheckTTL = 10 * time.Minute

const containerCheckCommand = "if (: > .tenant-check) 2>/dev/null; then rm -f .tenant-check; echo work=writable; else echo work=refused; fi; " +
	"cat /proc/self/uid_map && uname -r"

const containerIDFilesCommand = containerCheckCommand +
	" && echo " + idFilesPasswdMarker + " && cat " + passwdInContainer +
	" && echo " + idFilesGroupMarker + " && cat " + groupInContainer +
	" && echo " + idFilesGIDMapMarker + " && cat /proc/self/gid_map"

type containerCheckFacts struct {
	userns         bool
	kernel         string
	workRefused    bool
	runAs          string
	idFiles        []mount
	idNote         string
	passwd, group  string
	uidMap, gidMap []idMapRow
	root           *mappedRoot
	note           string
}

func (c containerCheckFacts) summary() string {
	s := "container check: userns " + boolWord(c.userns, "on", "off (no ECI)") + ", kernel " + orUnknown(c.kernel)
	switch {
	case c.root != nil:
		s += ", commands run as uid:gid " + rootUser + " inside the container, which on this rootless engine is the account that runs Tenant (" + c.root.outside() + " on this machine) and nothing more: never root on the machine"
		if c.idNote != "" {
			s += "; " + c.idNote
		}
	case c.runAs != "":
		s += ", commands run as uid:gid " + c.runAs + " (Tenant's own: on this engine a file keeps its owner inside a container, so the image's user " + sandboxUser + " cannot write the folders a command is given)"
		if c.idNote != "" {
			s += "; " + c.idNote
		}
	case c.note != "":
		s += ", " + c.note
	}
	return s
}

var ownRunUser = func() string {
	uid, gid := os.Geteuid(), os.Getegid()
	if uid <= 0 || gid <= 0 {
		return ""
	}
	return strconv.Itoa(uid) + ":" + strconv.Itoa(gid)
}

func (b *containerBackend) runUser() string {
	if c := b.cache.lastCheck(); c != nil {
		return c.runAs
	}
	return ""
}

func (b *containerBackend) settledRunUser(ctx context.Context) string {
	return b.settledIdentity(ctx).user
}

type runIdentity struct {
	user    string
	root    *mappedRoot
	idFiles []mount
}

func (id runIdentity) apply(spec *containerSpec) {
	spec.user, spec.root, spec.idFiles = id.user, id.root, id.idFiles
}

func (id runIdentity) ids() (uid, gid string, err error) {
	if id.root == nil {
		return runUserIDs(id.user)
	}
	user, ok := mappedRootUser(id.root)
	if !ok || id.user != "" {
		return "", "", fmt.Errorf("run user: uid 0 needs the evidence that it is Tenant's own account, and no other run user")
	}
	uid, gid, _ = strings.Cut(user, ":")
	return uid, gid, nil
}

func (b *containerBackend) settledIdentity(ctx context.Context) runIdentity {
	if b.cache.lastCheck() == nil {
		if f, err := b.facts(ctx); err == nil {
			_, _ = b.containerCheck(ctx, f)
		}
	}
	switch c := b.cache.lastCheck(); {
	case c == nil:
	case c.root != nil:
		return runIdentity{root: c.root, idFiles: c.idFiles}
	case c.runAs != "":
		return runIdentity{user: c.runAs, idFiles: c.idFiles}
	}
	return runIdentity{}
}

func (b *containerBackend) containerCheck(ctx context.Context, f *probeFacts) (*containerCheckFacts, error) {
	if c, err, ok := b.cache.cachedCheck(); ok {
		return c, err
	}
	c, err := b.containerCheckOnce(ctx, f)
	err = unavailable(err, fixStuckEngine)
	b.cache.recordCheck(c, err)
	return c, err
}

func (b *containerBackend) containerCheckOnce(ctx context.Context, f *probeFacts) (*containerCheckFacts, error) {
	c, err := b.checkContainer(ctx, runIdentity{})
	if err != nil {
		return nil, err
	}
	if f != nil && f.wsl != "" {
		if cmp, ok := compareVersions(c.kernel, minWSLKernel); ok && cmp < 0 {
			return nil, fmt.Errorf("containers run on kernel %s, which predates the CVE-2026-53362 fix (%s); "+
				"run `wsl --update`, then `wsl --shutdown`, and start Docker Desktop again", c.kernel, minWSLKernel)
		}
	}
	if c.workRefused {
		if err := b.settleRunUser(ctx, c, f); err != nil {
			return nil, err
		}
	}
	return c, nil
}

func (b *containerBackend) checkContainer(ctx context.Context, id runIdentity) (*containerCheckFacts, error) {
	shell, maxOut := containerCheckCommand, 4096
	if id.user != "" || id.root != nil {
		shell, maxOut = containerIDFilesCommand, 4*maxIDFileBytes
	}
	res, err := b.runAs(ctx, Command{Shell: shell, Surface: "probe"}, Policy{
		Network: NetNone,
		Enforce: true,
		Limits:  Limits{Wall: containerCheckTimeout, MaxOutputBytes: maxOut},
	}, id)
	switch {
	case res.TimedOut:
		return nil, fmt.Errorf("the engine answers, but it did not start and finish a container within %s; "+
			"is Docker Desktop still starting? (`docker desktop status`; restart Docker Desktop if it stays there)", containerCheckTimeout)
	case err != nil:
		return nil, fmt.Errorf("the engine could not run a container: %s", oneLine(err.Error()))
	case res.ExitCode != 0:
		return nil, fmt.Errorf("the check container exited %d: %s", res.ExitCode, oneLine(res.Output))
	}
	out, passwd, group, gidMap := splitIDFiles(res.Output)
	c, err := parseContainerCheck(out)
	if err != nil {
		return nil, err
	}
	c.passwd, c.group = passwd, group
	c.gidMap, _ = parseIDMap(gidMap)
	return c, nil
}

func (b *containerBackend) settleRunUser(ctx context.Context, c *containerCheckFacts, f *probeFacts) error {
	own := ownRunUser()
	if own == "" {
		c.note = "the image's user " + sandboxUser + " cannot write a folder of Tenant's on this engine, and Tenant has no user of its own a command may run as (it runs as root): a command can write only where that user can"
		return nil
	}
	as, err := b.checkContainer(ctx, runIdentity{user: own})
	if err != nil {
		return err
	}
	id := runIdentity{user: own}
	if as.workRefused {
		root, why := b.settleMappedRoot(ctx, as, f, own)
		if root == nil {
			c.note = "neither the image's user " + sandboxUser + " nor Tenant's own (" + own + ") can write a folder of Tenant's on this engine (" + why + "): a command cannot write its work folder"
			return nil
		}
		c.root, id = root, runIdentity{root: root}
	} else {
		c.runAs = own
	}
	if c.idFiles, err = idFileMounts(as.passwd, as.group, id); err != nil {
		c.idFiles = nil
		c.idNote = "that user id is not named `sandbox` inside the container (`whoami` does not say so there), because " + oneLine(err.Error())
	}
	return nil
}

func (b *containerBackend) settleMappedRoot(ctx context.Context, as *containerCheckFacts, f *probeFacts, own string) (*mappedRoot, string) {
	const other = "a remapped engine, or one on another machine"
	if f == nil || !f.engine.hasSecurityOption("rootless") {
		return nil, other
	}
	uid, gid, err := runUserIDs(own)
	if err != nil {
		return nil, other
	}
	ownUID, _ := strconv.Atoi(uid)
	ownGID, _ := strconv.Atoi(gid)
	root := proveMappedRoot(as.uidMap, as.gidMap, ownUID, ownGID)
	if root == nil {
		return nil, "a rootless engine whose user ids do not map uid 0 to this account alone"
	}
	rc, err := b.checkContainer(ctx, runIdentity{root: root})
	switch {
	case err != nil:
		return nil, "a rootless engine, where uid 0 could not be used either: " + oneLine(err.Error())
	case rc.workRefused:
		return nil, "a rootless engine, where uid 0 cannot write it either"
	}
	return root, ""
}

func parseContainerCheck(out string) (*containerCheckFacts, error) {
	var lines []string
	workRefused := false
	for _, l := range strings.Split(out, "\n") {
		l = strings.TrimSpace(l)
		if v, ok := strings.CutPrefix(l, "work="); ok {
			workRefused = v == "refused"
			continue
		}
		if l != "" {
			lines = append(lines, l)
		}
	}
	if len(lines) < 2 {
		return nil, fmt.Errorf("the check container printed %q, not a uid map and a kernel", oneLine(out))
	}
	c := &containerCheckFacts{kernel: lines[len(lines)-1], workRefused: workRefused}
	rows := lines[:len(lines)-1]
	identity := len(rows) == 1
	for _, row := range rows {
		cols := strings.Fields(row)
		if len(cols) != 3 {
			return nil, fmt.Errorf("the check container's uid map has a row %q, not three numbers", row)
		}
		if cols[0] != "0" || cols[1] != "0" || cols[2] != "4294967295" {
			identity = false
		}
	}
	c.userns = !identity
	c.uidMap, _ = parseIDMap(strings.Join(rows, "\n"))
	return c, nil
}

func (c *probeCache) cachedCheck() (*containerCheckFacts, error, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.clock()
	if c.check != nil && now.Sub(c.checkAt) < containerCheckTTL {
		return c.check, nil, true
	}
	if c.checkErr != nil {
		d := probeBackoffBase
		for i := 1; i < c.checkFailures && d < probeBackoffMax; i++ {
			d *= 2
		}
		if now.Before(c.checkFailAt.Add(min(d, probeBackoffMax))) {
			return nil, c.checkErr, true
		}
	}
	return nil, nil, false
}

func (c *probeCache) recordCheck(facts *containerCheckFacts, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err != nil {
		c.check, c.checkErr, c.checkFailAt = nil, err, c.clock()
		c.checkFailures++
		return
	}
	c.check, c.checkAt = facts, c.clock()
	c.checkErr, c.checkFailures = nil, 0
}

func (c *probeCache) forgetCheck() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.check = nil
}

func (c *probeCache) lastCheck() *containerCheckFacts {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.check
}

func orUnknown(s string) string {
	if s == "" {
		return "unknown"
	}
	return s
}

func boolWord(b bool, yes, no string) string {
	if b {
		return yes
	}
	return no
}
