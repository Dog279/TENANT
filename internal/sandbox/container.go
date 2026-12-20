package sandbox

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"tenant/internal/procprotect"
)

const (
	labelSandbox  = "tenant.sandbox"
	labelTrace    = "tenant.trace"
	labelInstance = "tenant.instance"
	labelRun      = "tenant.run"
)

var processRun = sync.OnceValue(func() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return hex.EncodeToString(b)
})

const defaultImage = "tenant-sandbox:latest"

type containerBackend struct {
	cli        string
	image      string
	instance   string
	run        string
	imageSeen  atomic.Value
	explicitEP string
	tlsVerify  bool
	tlsCertDir string

	epMu  sync.Mutex
	ep    string
	cache *probeCache

	lookPath      func(string) (string, error)
	contextHostFn func(context.Context) string
	hostExists    func(string) bool
}

type ContainerOptions struct {
	CLI        string
	Image      string
	Instance   string
	Endpoint   string
	TLSVerify  bool
	TLSCertDir string
}

var (
	containerDefaultsMu sync.Mutex
	containerDefaultOpt ContainerOptions
)

func SetContainerDefaults(o ContainerOptions) {
	containerDefaultsMu.Lock()
	defer containerDefaultsMu.Unlock()
	containerDefaultOpt = o
}

func containerDefaults() ContainerOptions {
	containerDefaultsMu.Lock()
	defer containerDefaultsMu.Unlock()
	return containerDefaultOpt
}

func InstanceID(dataDir string) string {
	abs, err := filepath.Abs(dataDir)
	if err != nil {
		abs = dataDir
	}
	if runtime.GOOS == "windows" {
		abs = strings.ToLower(abs)
	}
	sum := sha256.Sum256([]byte(filepath.Clean(abs)))
	return "inst-" + hex.EncodeToString(sum[:6])
}

var processInstance = sync.OnceValue(func() string {
	return "proc-" + strconv.FormatInt(time.Now().UnixNano(), 36) + "-" + strconv.Itoa(os.Getpid())
})

var (
	probeCachesMu sync.Mutex
	probeCaches   = map[string]*probeCache{}
)

func sharedProbeCache(key string) *probeCache {
	probeCachesMu.Lock()
	defer probeCachesMu.Unlock()
	c, ok := probeCaches[key]
	if !ok {
		c = &probeCache{}
		probeCaches[key] = c
	}
	return c
}

func Container(opts ContainerOptions) *containerBackend {
	b := &containerBackend{
		cli:        firstNonEmptyStr(opts.CLI, "docker"),
		image:      firstNonEmptyStr(opts.Image, defaultImage),
		instance:   firstNonEmptyStr(opts.Instance, processInstance()),
		run:        processRun(),
		explicitEP: opts.Endpoint,
		tlsVerify:  opts.TLSVerify || opts.TLSCertDir != "",
		tlsCertDir: opts.TLSCertDir,
	}
	b.cache = sharedProbeCache(b.cli + "\x00" + b.explicitEP)
	return b
}

func SweepContainers(ctx context.Context) (int, error) {
	b := Container(containerDefaults())
	if _, err := b.resolvedBin(); err != nil {
		return 0, nil
	}
	ctx, cancel := context.WithTimeout(ctx, sweepTimeout)
	defer cancel()
	n, err := b.SweepLeftovers(ctx)
	if err != nil && ctx.Err() == nil && !errors.Is(err, context.DeadlineExceeded) {
		if _, perr := b.facts(ctx); engineNotRunning(perr) {
			return 0, nil
		}
	}
	return n, stalled(ctx, "the start-up sweep", err)
}

func engineNotRunning(err error) bool {
	var u *Unavailable
	return errors.As(err, &u) && u.Fix == fixStartEngine && !errors.Is(err, context.DeadlineExceeded)
}

var sweepTimeout = 20 * time.Second

func (b *containerBackend) Name() string         { return "container" }
func (b *containerBackend) Isolation() Isolation { return IsolationContainer }

func (b *containerBackend) CommandShell() string { return "sh" }

func (b *containerBackend) ContainerPath(hostPath string) string {
	m, err := containerMount(hostPath, false)
	if err != nil {
		return hostPath
	}
	return m.ctr
}

func (b *containerBackend) bin() string {
	if b.cli == "" {
		return "docker"
	}
	return b.cli
}

func (b *containerBackend) resolvedBin() (string, error) {
	lp := b.lookPath
	if lp == nil {
		lp = exec.LookPath
	}
	if strings.ContainsAny(b.bin(), `/\`) {
		return b.bin(), nil
	}
	return lp(b.bin())
}

func (b *containerBackend) Available(ctx context.Context) error {
	if _, err := b.resolvedBin(); err != nil {
		return unavailable(fmt.Errorf("the %s CLI was not found on PATH", b.bin()), fixInstallEngine)
	}
	if _, err := b.facts(ctx); err != nil {
		return err
	}
	id, err := b.imageID(ctx)
	if err != nil {
		var u *Unavailable
		switch {
		case errors.Is(err, context.DeadlineExceeded):
			return unavailable(err, fixStuckEngine)
		case errors.As(err, &u):
			return err
		}
		return unavailable(fmt.Errorf("the sandbox image %s is not built (run `tenant sandbox image build`)", b.image), fixBuildImage)
	}
	b.imageSeen.Store(id)
	f, _ := b.facts(ctx)
	if _, err := b.containerCheck(ctx, f); err != nil {
		return err
	}
	return nil
}

func (b *containerBackend) Probe(ctx context.Context) Capabilities {
	caps := Capabilities{
		Backend:   "container",
		Isolation: IsolationContainer,
		Shell:     "sh",
	}
	if _, err := b.resolvedBin(); err != nil {
		caps.Detail = "the " + b.bin() + " CLI was not found on PATH; install Docker (or set container.cli)"
		return caps
	}
	f, err := b.facts(ctx)
	if err != nil {
		caps.Detail = oneLine(err.Error())
		return caps
	}
	ic, done, err := b.control(ctx, "an image check", "image", "inspect", b.image)
	if err != nil {
		caps.Detail = oneLine(err.Error())
		return caps
	}
	if imgErr := done(imagePresent(ic)); imgErr != nil {
		if errors.Is(imgErr, context.DeadlineExceeded) {
			caps.Detail = oneLine(imgErr.Error())
			return caps
		}
		caps.Detail = "the sandbox image " + b.image + " is not built (run `tenant sandbox image build`): " + oneLine(imgErr.Error())
		return caps
	}
	caps.Filesystem = EnforceFull
	caps.Network = EnforceFull
	caps.Limits = EnforcePartial
	caps.Env = EnforceFull
	detail := "read-only rootfs, non-root user, all capabilities dropped, no-new-privileges, seccomp, " +
		"per-run pids/memory caps and an in-container deadline; filesystem is deny-by-default (only mounts exist). " +
		"Limits is partial: --cpus is a rate, not a CPU-time budget. Probe: " + f.summary() + "."
	if c := b.cache.lastCheck(); c != nil {
		detail += " " + c.summary() + "."
	} else {
		detail += " Container check: not run yet (it runs before the first command)."
	}
	if w := f.gates.warning(); w != "" {
		detail += " NOTE: " + w
	}
	caps.Detail = detail
	return caps
}

func (b *containerBackend) Run(ctx context.Context, cmd Command, pol Policy) (Result, error) {
	return b.runAs(ctx, cmd, pol, b.settledIdentity(ctx))
}

func (b *containerBackend) runAs(ctx context.Context, cmd Command, pol Policy, id runIdentity) (Result, error) {
	if pol.WorkDir == "" {
		dir, err := scratchWorkDir()
		if err != nil {
			return Result{}, err
		}
		defer os.RemoveAll(dir)
		pol.WorkDir = dir
	}

	spec, err := b.specFor(cmd, pol)
	if err != nil {
		return Result{Violations: []Violation{{Kind: "policy", Detail: oneLine(err.Error())}}}, err
	}
	id.apply(&spec)
	return b.runSpec(ctx, cmd, pol, spec)
}

func scratchWorkDir() (string, error) {
	dir, err := os.MkdirTemp("", "tenant-sbx-work-")
	if err != nil {
		return "", fmt.Errorf("container: scratch work dir: %w", err)
	}
	_ = ShareWithSandboxUser(dir)
	return dir, nil
}

func ShareWithSandboxUser(dir string) error {
	if os.Geteuid() != 0 {
		return nil
	}
	return os.Chown(dir, sandboxUID, sandboxUID)
}

func (b *containerBackend) runSpec(ctx context.Context, cmd Command, pol Policy, spec containerSpec) (Result, error) {
	if pol.Limits.Wall > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, pol.Limits.Wall)
		defer cancel()
	}

	argv, err := buildRunArgv(spec)
	if err != nil {
		return Result{Violations: []Violation{{Kind: "policy", Detail: oneLine(err.Error())}}}, err
	}
	if spec.network == sandboxNetwork {
		if err := b.ensureNetwork(ctx); err != nil {
			return Result{Violations: []Violation{{Kind: "policy", Detail: oneLine(err.Error())}}}, err
		}
	}

	c, err := b.command(ctx, argv...)
	if err != nil {
		return Result{}, err
	}
	if strings.TrimSpace(cmd.Stdin) != "" {
		c.Stdin = strings.NewReader(cmd.Stdin)
	}
	c.Cancel = func() error { return b.reap(spec.name) }
	c.WaitDelay = 3 * time.Second
	defer b.reap(spec.name)

	out := &cappedBuffer{max: pol.Limits.MaxOutputBytes, onCap: func() { go b.reap(spec.name) }}
	wit := &refusalWitness{}
	merged := io.MultiWriter(out, wit)
	c.Stdout = merged
	c.Stderr = merged
	if pol.Stderr != nil {
		c.Stderr = io.MultiWriter(out, wit, pol.Stderr)
	}

	started := time.Now()
	runErr := procprotect.Run(c)
	wit.flush()
	spec.witness = wit
	res := Result{Output: out.String(), PID: pidOf(c)}
	res.Confinement = b.confinement(spec, out, time.Since(started))
	if out.Truncated() {
		res.Violations = append(res.Violations, Violation{Kind: "limit", Detail: "output exceeded the cap and was truncated; the container was killed"})
	}

	if ctx.Err() == context.DeadlineExceeded {
		res.TimedOut = true
		res.ExitCode = -1
		res.Violations = append(res.Violations, Violation{Kind: "limit", Detail: "wall-clock deadline exceeded"})
		return res, nil
	}

	var ee *exec.ExitError
	if errors.As(runErr, &ee) {
		res.ExitCode = ee.ExitCode()
		res.ExitStatus = ee.Error()
		if res.ExitCode == 125 {
			return res, fmt.Errorf("container: the engine refused to start the container: %s", oneLine(res.Output))
		}
		if spec.root != nil && res.ExitCode == mappedRootExit && wit.guardRefused {
			b.cache.forgetCheck()
			return res, fmt.Errorf("container: the command was not started: uid 0 in a container of this engine is no longer the account that runs Tenant (was the engine replaced?); run it again")
		}
		if v, ok := attributeContainer(res, spec); ok {
			res.Violations = append(res.Violations, v)
		}
		if wit.eacces {
			if n := b.ownerNote(spec); n != "" {
				res.Notes = append(res.Notes, n)
			}
		}
	} else if runErr != nil {
		return res, fmt.Errorf("container: could not run %s: %w", b.bin(), runErr)
	}
	return res, nil
}

func (b *containerBackend) confinement(spec containerSpec, out *cappedBuffer, elapsed time.Duration) *Confinement {
	describe := func(m mount) string {
		return m.host + " -> " + m.ctr + " (" + boolWord(m.ro, "ro", "rw") + ")"
	}
	mounts := []string{describe(spec.work)}
	for _, m := range spec.mounts {
		mounts = append(mounts, describe(m))
	}
	for _, m := range spec.aliases {
		mounts = append(mounts, describe(m))
	}
	for _, m := range spec.idFiles {
		mounts = append(mounts, describe(m))
	}
	pids, memMB := spec.limits.MaxPIDs, spec.limits.MemoryBytes>>20
	if pids <= 0 {
		pids = defaultMaxPIDs
	}
	if memMB <= 0 {
		memMB = defaultMemoryMB
	}
	limits := fmt.Sprintf("pids=%d memory=%dMB cpus=%s", pids, memMB, defaultCPUs)
	if spec.limits.CPU > 0 {
		limits += " cpu=" + spec.limits.CPU.String() + "/process"
	}
	if spec.limits.Wall > 0 {
		limits += " wall=" + spec.limits.Wall.String()
	}
	if spec.limits.MaxOutputBytes > 0 {
		limits += fmt.Sprintf(" output=%dB", spec.limits.MaxOutputBytes)
	}
	id, _ := b.imageSeen.Load().(string)
	if spec.image != b.image {
		id = spec.image
	}
	user, hostUser := spec.user, ""
	switch {
	case spec.root != nil:
		user, hostUser = rootUser, spec.root.outside()
	case user == "":
		user = sandboxUser
	}
	return &Confinement{
		Image: b.image, ImageID: id, User: user, HostUser: hostUser, Mounts: mounts, Network: spec.network, Limits: limits,
		Env:         append([]string(nil), spec.envNames...),
		OutputBytes: out.Total(), Capped: out.Truncated(), Elapsed: elapsed,
	}
}

func (b *containerBackend) RunGranted(ctx context.Context, cmd Command, pol Policy, refused Result) (Result, error) {
	granted, err := grantedPolicy(pol, refused)
	if err != nil {
		return refused, err
	}
	return b.Run(ctx, cmd, granted)
}

func grantedPolicy(pol Policy, refused Result) (Policy, error) {
	granted := false
	for _, v := range refused.Violations {
		switch v.Kind {
		case "network":
			pol.Network = NetFull
			granted = true
		case "filesystem":
			if v.Path == "" {
				continue
			}
			scope := v.Path
			if fi, err := os.Stat(scope); err != nil || !fi.IsDir() {
				scope = filepath.Dir(scope)
			}
			pol.WriteRoots = append(append([]string(nil), pol.WriteRoots...), scope)
			granted = true
		}
	}
	if !granted {
		return pol, errors.New("container: the refusal names nothing the sandbox can grant for one command (no path, or a limit)")
	}
	return pol, nil
}

func (b *containerBackend) GrantedRunHash(ctx context.Context, cmd Command, pol Policy, refused Result) (string, error) {
	run, err := b.grantedRun(ctx, cmd, pol, refused)
	if err != nil {
		return "", err
	}
	run.cleanup()
	return run.digest, nil
}

func (b *containerBackend) RunGrantedAs(ctx context.Context, cmd Command, pol Policy, refused Result, approved string) (Result, error) {
	run, err := b.grantedRun(ctx, cmd, pol, refused)
	if err != nil {
		return refused, err
	}
	defer run.cleanup()
	if approved == "" || run.digest != approved {
		return refused, errApprovalStale
	}
	run.spec.image = run.imageID
	return b.runSpec(ctx, cmd, run.pol, run.spec)
}

type grantedRunPlan struct {
	pol     Policy
	spec    containerSpec
	imageID string
	digest  string
	cleanup func()
}

func (b *containerBackend) grantedRun(ctx context.Context, cmd Command, pol Policy, refused Result) (grantedRunPlan, error) {
	granted, err := grantedPolicy(pol, refused)
	if err != nil {
		return grantedRunPlan{}, err
	}
	cleanup := func() {}
	scratch := granted.WorkDir == ""
	if scratch {
		dir, derr := scratchWorkDir()
		if derr != nil {
			return grantedRunPlan{}, derr
		}
		cleanup = func() { os.RemoveAll(dir) }
		granted.WorkDir = dir
	}
	spec, err := b.specFor(cmd, granted)
	if err != nil {
		cleanup()
		return grantedRunPlan{}, err
	}
	b.settledIdentity(ctx).apply(&spec)
	describe := func(m mount) string {
		return m.host + "\x00" + m.ctr + "\x00" + boolWord(m.ro, "ro", "rw")
	}
	mounts := []string{"work\x00" + describe(spec.work)}
	if scratch {
		mounts[0] = "work\x00<scratch>"
	}
	for _, m := range spec.mounts {
		mounts = append(mounts, describe(m))
	}
	for _, m := range spec.aliases {
		if scratch && m.host == spec.work.host {
			continue
		}
		mounts = append(mounts, "alias\x00"+describe(m))
	}
	if spec.user != "" || spec.root != nil {
		user := spec.user
		if spec.root != nil {
			user = rootUser + "\x00" + spec.root.outside()
		}
		mounts = append(mounts, "user\x00"+user)
		for _, m := range spec.idFiles {
			mounts = append(mounts, describe(m))
		}
	}
	id, err := b.imageID(ctx)
	if err != nil {
		cleanup()
		return grantedRunPlan{}, err
	}
	return grantedRunPlan{
		pol: granted, spec: spec, imageID: id, cleanup: cleanup,
		digest: EscalationHash("sh", []string{spec.command}, mounts, spec.network, id),
	}, nil
}

func (b *containerBackend) imageID(ctx context.Context) (string, error) {
	c, done, err := b.control(ctx, "an image check", "image", "inspect", "--format", "{{.Id}}", b.image)
	if err != nil {
		return "", unavailable(err, fixEndpoint)
	}
	out, err := procprotect.Output(c)
	if err = done(err); err != nil {
		return "", fmt.Errorf("container: could not read the id of image %s: %w", b.image, err)
	}
	id := strings.TrimSpace(string(out))
	if id == "" {
		return "", fmt.Errorf("container: the engine reported no id for image %s", b.image)
	}
	return id, nil
}

func (b *containerBackend) specFor(cmd Command, pol Policy) (containerSpec, error) {
	if pol.WorkDir == "" {
		return containerSpec{}, errors.New("container: a work dir is required (the backend never uses its own cwd)")
	}
	work, err := containerMount(pol.WorkDir, false)
	if err != nil {
		return containerSpec{}, fmt.Errorf("work dir: %w", err)
	}
	held := map[string]mount{work.ctr: work}
	type named struct{ as, at string }
	given := []named{{pol.WorkDir, work.ctr}}
	var writes []mount
	for _, r := range dedupPathList(pol.WriteRoots) {
		m, err := containerMount(r, false)
		if err != nil {
			return containerSpec{}, fmt.Errorf("write root %s: %w", r, err)
		}
		given = append(given, named{r, m.ctr})
		if _, taken := held[m.ctr]; !taken {
			held[m.ctr] = m
			writes = append(writes, m)
		}
	}
	var mounts []mount
	for _, r := range dedupPathList(pol.ReadRoots) {
		m, err := containerMount(r, true)
		if err != nil {
			return containerSpec{}, fmt.Errorf("read root %s: %w", r, err)
		}
		given = append(given, named{r, m.ctr})
		if _, taken := held[m.ctr]; !taken {
			held[m.ctr] = m
			mounts = append(mounts, m)
		}
	}
	mounts = append(mounts, writes...)
	var aliases []mount
	for _, g := range given {
		a, ok := containerAlias(g.as, held[g.at])
		if !ok || !aliasAllowed(a) {
			continue
		}
		if _, taken := held[a.ctr]; !taken {
			held[a.ctr] = a
			aliases = append(aliases, a)
		}
	}
	if err := grantsClearDenyRoots(work, mounts, pol.DenyRoots); err != nil {
		return containerSpec{}, err
	}
	for _, m := range append([]mount{work}, mounts...) {
		if !m.ro && bareRepoLayout(m.host) {
			return containerSpec{}, fmt.Errorf("container: %s is laid out as a bare git repository, so it cannot be a writable folder of a sandboxed command: its hooks and its config would be the command's to write, and git runs them on the host the next time it is used there. Use a folder that holds a checkout, or grant this one read-only", m.host)
		}
	}
	sh := cmd.Shell
	if sh == "" {
		sh = strings.Join(cmd.Args, " ")
	}
	exists := b.hostExists
	if exists == nil {
		exists = func(p string) bool { _, err := os.Lstat(p); return err == nil }
	}
	return containerSpec{
		image:      b.image,
		name:       containerName(),
		trace:      cmd.Origin,
		instance:   b.instance,
		run:        b.run,
		work:       work,
		mounts:     mounts,
		aliases:    aliases,
		network:    dockerNetwork(pol.Network),
		envNames:   envNamesFor(pol.Env),
		limits:     pol.Limits,
		command:    sh,
		hostExists: exists,
	}, nil
}

func grantsClearDenyRoots(work mount, mounts []mount, deny []string) error {
	dwork := canonForCompare(work.host)
	for _, d := range deny {
		if d == "" {
			continue
		}
		dc := canonForCompare(d)
		if withinHost(dc, dwork) {
			return fmt.Errorf("work dir %s is or contains the deny root %s", work.host, d)
		}
		for _, m := range mounts {
			mc := canonForCompare(m.host)
			if withinHost(mc, dc) || withinHost(dc, mc) {
				return fmt.Errorf("mount %s overlaps the deny root %s", m.host, d)
			}
		}
	}
	return nil
}

func GrantOverlapsDeny(grants, deny []string) (grant, denied string, overlaps bool) {
	for _, d := range deny {
		if d == "" {
			continue
		}
		dc := canonForCompare(d)
		for _, g := range grants {
			if g == "" {
				continue
			}
			gc := canonForCompare(g)
			if withinHost(gc, dc) || withinHost(dc, gc) {
				return g, d, true
			}
		}
	}
	return "", "", false
}

func (b *containerBackend) reap(name string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, err := b.command(ctx, "kill", name)
	if err != nil {
		return err
	}
	return procprotect.Run(c)
}

func (b *containerBackend) SweepLeftovers(ctx context.Context) (int, error) {
	ids, err := b.leftoverContainers(ctx)
	if err != nil {
		return 0, err
	}
	for _, id := range ids {
		if rc, done, err := b.control(ctx, "a container removal", "rm", "-f", id); err == nil {
			_ = done(procprotect.Run(rc))
		}
	}
	return len(ids), nil
}

func (b *containerBackend) leftoverContainers(ctx context.Context) ([]string, error) {
	if b.instance == "" {
		return nil, nil
	}
	lc, done, err := b.control(ctx, "a container listing", "ps", "-a", "--no-trunc", "--format",
		`{{.ID}}`+"\t"+`{{.Label "`+labelInstance+`"}}`+"\t"+`{{.Label "`+labelRun+`"}}`)
	if err != nil {
		return nil, err
	}
	list, err := procprotect.Output(lc)
	if err = done(err); err != nil {
		return nil, err
	}
	var ids []string
	for _, line := range strings.Split(string(list), "\n") {
		f := strings.Split(strings.TrimRight(line, "\r"), "\t")
		for len(f) < 3 {
			f = append(f, "")
		}
		id, instance, run := strings.TrimSpace(f[0]), strings.TrimSpace(f[1]), strings.TrimSpace(f[2])
		if id != "" && instance == b.instance && (run == "" || run != b.run) {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

func (b *containerBackend) labelledContainers(ctx context.Context, label, want string) ([]string, error) {
	lc, done, err := b.control(ctx, "a container listing", "ps", "-a", "--no-trunc", "--format", `{{.ID}}`+"\t"+`{{.Label "`+label+`"}}`)
	if err != nil {
		return nil, err
	}
	list, err := procprotect.Output(lc)
	if err = done(err); err != nil {
		return nil, err
	}
	var ids []string
	for _, line := range strings.Split(string(list), "\n") {
		id, value, _ := strings.Cut(strings.TrimRight(line, "\r"), "\t")
		if id = strings.TrimSpace(id); id != "" && strings.TrimSpace(value) == want {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

func StopAllContainers(ctx context.Context) (found, failed int, err error) {
	b := Container(containerDefaults())
	if _, err := b.resolvedBin(); err != nil {
		return 0, 0, unavailable(fmt.Errorf("the %s CLI was not found on PATH", b.bin()), fixInstallEngine)
	}
	ctx, cancel := context.WithTimeout(ctx, stopAllTimeout)
	defer cancel()
	ids, err := b.labelledContainers(ctx, labelSandbox, "1")
	if err != nil {
		return 0, 0, stalled(ctx, "the stop", err)
	}
	for _, id := range ids {
		rc, done, cerr := b.control(ctx, "a container removal", "rm", "-f", id)
		if cerr == nil {
			cerr = done(procprotect.Run(rc))
		}
		if cerr != nil {
			failed++
		}
	}
	return len(ids), failed, nil
}

var stopAllTimeout = 60 * time.Second

func windowsProgramInvoked(command string) (string, bool) {
	tok := strings.TrimSpace(command)
	if i := strings.IndexAny(tok, " \t"); i >= 0 {
		tok = tok[:i]
	}
	low := strings.ToLower(tok)
	switch low {
	case "cmd", "cmd.exe", "powershell", "powershell.exe", "pwsh", "pwsh.exe":
		return tok, true
	}
	for _, suf := range []string{".exe", ".cmd", ".bat", ".ps1"} {
		if strings.HasSuffix(low, suf) {
			return tok, true
		}
	}
	return "", false
}

func dockerNetwork(n NetworkMode) string {
	switch n {
	case NetFull:
		return sandboxNetwork
	default:
		return "none"
	}
}

func envNamesFor(e EnvPolicy) []string {
	skip := map[string]bool{
		"PATH": true, "HOME": true, "SHELL": true, "TMPDIR": true, "TEMP": true, "TMP": true,
		"SYSTEMROOT": true, "SYSTEMDRIVE": true, "WINDIR": true, "COMSPEC": true, "PATHEXT": true,
		"PSMODULEPATH": true, "USERPROFILE": true, "HOMEDRIVE": true, "HOMEPATH": true, "APPDATA": true,
		"LOCALAPPDATA": true, "PROGRAMDATA": true, "ALLUSERSPROFILE": true, "PUBLIC": true,
		"USERNAME": true, "USERDOMAIN": true, "COMPUTERNAME": true, "OS": true,
		"USER": true, "LOGNAME": true,
	}
	var names []string
	seen := map[string]bool{}
	for _, n := range e.Pass {
		up := strings.ToUpper(n)
		if skip[up] || strings.HasPrefix(up, "DOCKER") || strings.HasPrefix(up, "NVIDIA") {
			continue
		}
		if !validEnvName(n) || seen[n] {
			continue
		}
		seen[n] = true
		names = append(names, n)
	}
	for _, kv := range e.Add {
		if name, _, ok := cut(kv, '='); ok && validEnvName(name) && !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	}
	return names
}

type dockerVersionInfo struct {
	Client struct {
		Version string
	}
	Server struct {
		Version    string
		Platform   struct{ Name string }
		Components []struct {
			Name    string
			Version string
		}
	}
}

func (v dockerVersionInfo) component(name string) string {
	for _, c := range v.Server.Components {
		if strings.EqualFold(c.Name, name) {
			return c.Version
		}
	}
	return ""
}

func dockerVersion(c *exec.Cmd) (dockerVersionInfo, error) {
	out, err := procprotect.Output(c)
	if err != nil {
		return dockerVersionInfo{}, err
	}
	var info dockerVersionInfo
	if err := json.Unmarshal(out, &info); err != nil {
		return dockerVersionInfo{}, fmt.Errorf("parse docker version: %w", err)
	}
	if info.Server.Version == "" {
		return dockerVersionInfo{}, errors.New("the engine reported no server version (is the daemon running?)")
	}
	return info, nil
}

func imagePresent(c *exec.Cmd) error { return procprotect.Run(c) }

func attributeContainer(res Result, spec containerSpec) (Violation, bool) {
	var erofs, enoent, limitSig, netCut, notFound bool
	erofsLine, enoentLine := res.Output, res.Output
	if w := spec.witness; w != nil {
		erofs, erofsLine = w.erofs, w.erofsLine
		enoent, enoentLine = w.enoent, w.enoentLine
		limitSig, netCut, notFound = w.limit, w.netCut, w.notFound
	} else {
		low := strings.ToLower(res.Output)
		erofs = strings.Contains(low, "read-only file system")
		enoent = strings.Contains(low, "no such file or directory")
		limitSig = strings.Contains(low, "out of memory") || strings.Contains(low, "cannot fork") ||
			strings.Contains(low, "resource temporarily unavailable")
		notFound = strings.Contains(low, "not found")
		for _, sig := range netCutSigns {
			if strings.Contains(low, sig) {
				netCut = true
				break
			}
		}
	}

	if res.ExitCode == 127 && notFound {
		if prog, ok := windowsProgramInvoked(spec.command); ok {
			return Violation{Kind: "program", Detail: "a Windows program (" + prog + ") cannot run in a Linux container"}, true
		}
	}
	if res.ExitCode == 137 || limitSig {
		return Violation{Kind: "limit", Detail: "the container hit a resource cap (memory, pids or CPU)"}, true
	}
	if erofs {
		v := Violation{Kind: "filesystem", Detail: "wrote outside the writable roots (read-only file system)"}
		if p := refusedPathIn(erofsLine); p != "" {
			v.Path = spec.hostPathOf(p)
		}
		return v, true
	}
	if enoent {
		if p := refusedPathIn(enoentLine); p != "" && spec.hostExists != nil {
			host := spec.hostPathOf(p)
			if host != "" && spec.hostExists(host) && !spec.mounted(host) {
				return Violation{Kind: "filesystem", Detail: "read outside the readable roots (" + host + " exists on the host but is not mounted)", Path: host}, true
			}
		}
	}
	if spec.network == "none" && netCut {
		return Violation{Kind: "network", Detail: "the container has no network (network disabled for this profile)"}, true
	}
	return Violation{}, false
}

var netCutSigns = []string{
	"network is unreachable", "could not resolve host", "temporary failure in name resolution",
	"no such host", "name or service not known", "connection refused", "no route to host",
}

var instanceCounter atomic.Uint64

func containerName() string {
	return fmt.Sprintf("tenant-sbx-%s-%d", strconv.FormatInt(time.Now().UnixNano(), 36), instanceCounter.Add(1))
}

func firstNonEmptyStr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func oneLine(s string) string {
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\r", " "), "\n", " ")
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 300 {
		s = s[:300] + "…"
	}
	return s
}

func goosOf() string { return runtime.GOOS }

func bareRepoLayout(dir string) bool {
	isDir := func(name string) bool {
		fi, err := os.Stat(filepath.Join(dir, name))
		return err == nil && fi.IsDir()
	}
	head, err := os.Stat(filepath.Join(dir, "HEAD"))
	return err == nil && head.Mode().IsRegular() && isDir("objects") && isDir("refs")
}

func canonForCompare(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		abs = p
	}
	abs = filepath.Clean(abs)
	probe, tail := abs, ""
	for {
		if r, err := filepath.EvalSymlinks(probe); err == nil {
			return filepath.Join(r, tail)
		}
		parent := filepath.Dir(probe)
		if parent == probe {
			return abs
		}
		tail = filepath.Join(filepath.Base(probe), tail)
		probe = parent
	}
}

func dedupPathList(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, p := range in {
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	return out
}

var envNameRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func validEnvName(n string) bool { return envNameRe.MatchString(n) }

func compareVersions(a, b string) (int, bool) {
	pa, oka := numericParts(a)
	pb, okb := numericParts(b)
	if !oka || !okb {
		return 0, false
	}
	for i := 0; i < len(pa) || i < len(pb); i++ {
		var x, y int
		if i < len(pa) {
			x = pa[i]
		}
		if i < len(pb) {
			y = pb[i]
		}
		if x != y {
			if x < y {
				return -1, true
			}
			return 1, true
		}
	}
	return 0, true
}

func numericParts(s string) ([]int, bool) {
	s = strings.TrimPrefix(strings.TrimSpace(s), "v")
	var parts []int
	for _, f := range strings.Split(s, ".") {
		n := 0
		i := 0
		for i < len(f) && f[i] >= '0' && f[i] <= '9' {
			n = n*10 + int(f[i]-'0')
			i++
		}
		if i == 0 {
			break
		}
		parts = append(parts, n)
		if i < len(f) {
			break
		}
	}
	return parts, len(parts) > 0
}
