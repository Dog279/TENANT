//go:build darwin

package sandbox

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"tenant/internal/procprotect"
)

type seatbelt struct{}

func init() {
	registerRestricted(func() (Backend, error) { return seatbelt{}, nil })
}

func (seatbelt) Name() string         { return "restricted" }
func (seatbelt) Isolation() Isolation { return IsolationProcess }

func (seatbelt) Probe(context.Context) Capabilities {
	return Capabilities{
		Backend:    "seatbelt",
		Isolation:  IsolationProcess,
		Filesystem: EnforceFull,
		Network:    EnforceFull,
		Limits:     EnforcePartial,
		Env:        EnforceFull,
		Shell:      "sh",
		Detail: "macOS Seatbelt (sandbox-exec): filesystem read/write roots and full " +
			"network-deny are kernel-enforced; wall-clock timeout is enforced but " +
			"memory and PID caps are NOT (no cgroups on macOS without a container) — " +
			"Limits is wall-only; network allowlist-by-host is best-effort (outbound is " +
			"all-or-nothing at the Seatbelt layer, so NetAllowlist fails closed to no " +
			"network; no backend enforces a host allowlist yet)",
	}
}

func (seatbelt) Start(ctx context.Context, argv []string, pol Policy) (*Process, error) {
	scratch, err := os.MkdirTemp("", "tenant-sbx-")
	if err != nil {
		return nil, err
	}
	argv = posixLimitArgv(argv, pol.Limits)
	c := exec.CommandContext(ctx, "/usr/bin/sandbox-exec", append([]string{"-p", seatbeltProfile(pol, scratch)}, argv...)...)
	c.Dir = pol.startDir()
	env := pol.Env.materialize(os.Environ())
	if envScoped(pol.Env) && pol.WorkDir != "" {
		env = setEnv(env, "HOME", pol.WorkDir)
		env = setEnv(env, "TMPDIR", pol.WorkDir)
	}
	c.Env = env
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	c.Cancel = func() error { return syscall.Kill(-c.Process.Pid, syscall.SIGKILL) }
	var pid int
	release := func() {
		if pid != 0 {
			reapGroup(pid)
		}
		os.RemoveAll(scratch)
	}
	var stopWatch func()
	p, err := startProcess(c, pol.Stderr, func(p int) error {
		pid = p
		var err error
		stopWatch, err = deathWatch(`kill -s KILL -- "-$1"`, []string{strconv.Itoa(p)}, nil)
		return err
	}, nil, func() {
		if stopWatch != nil {
			stopWatch()
		}
		release()
	})
	if err != nil {
		return nil, err
	}
	p.kill = func() error { return killGroup(pid) }
	return p, nil
}

func (seatbelt) Run(ctx context.Context, cmd Command, pol Policy) (Result, error) {
	if pol.Limits.Wall > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, pol.Limits.Wall)
		defer cancel()
	}

	scratch, err := os.MkdirTemp("", "tenant-sbx-")
	if err != nil {
		return Result{}, err
	}
	defer os.RemoveAll(scratch)

	shell, sargs := shellArgs(cmd)
	argv := append([]string{"-p", seatbeltProfile(pol, scratch), shell}, sargs...)
	c := exec.CommandContext(ctx, "/usr/bin/sandbox-exec", argv...)
	if strings.TrimSpace(cmd.Stdin) != "" {
		c.Stdin = strings.NewReader(cmd.Stdin)
	}
	c.Dir = pol.startDir()
	env := pol.Env.materialize(os.Environ())
	if envScoped(pol.Env) && pol.WorkDir != "" && pol.Enforce {
		if _, own := pol.Env.Set["HOME"]; !own {
			env = setEnv(env, "HOME", pol.WorkDir)
		}
		env = setEnv(env, "TMPDIR", pol.WorkDir)
	}
	c.Env = env

	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	c.Cancel = func() error { return syscall.Kill(-c.Process.Pid, syscall.SIGKILL) }
	c.WaitDelay = 500 * time.Millisecond

	out := &headTailBuffer{max: pol.Limits.MaxOutputBytes}
	c.Stdout, c.Stderr = out, out
	err = procprotect.Run(c)
	res := Result{Output: out.String(), PID: pidOf(c)}
	if c.Process != nil && reapGroup(c.Process.Pid) {
		res.Violations = append(res.Violations, Violation{Kind: "limit",
			Detail: "terminated background process(es) that outlived the command"})
	}
	if errors.Is(err, exec.ErrWaitDelay) {
		err = nil
	}

	var ee *exec.ExitError
	if errors.As(err, &ee) {
		res.ExitCode = ee.ExitCode()
		res.ExitStatus = ee.Error()
	}
	if ctx.Err() == context.DeadlineExceeded {
		res.TimedOut = true
		if res.ExitCode == 0 {
			res.ExitCode = -1
		}
		res.Violations = append(res.Violations, Violation{Kind: "limit", Detail: "wall-clock deadline exceeded"})
		return res, nil
	}
	if err != nil && ee == nil {
		return res, err
	}
	if v, ok := attributeDenial(res.Output, pol); ok {
		res.Violations = append(res.Violations, v)
	}
	return res, nil
}

func reapGroup(pid int) bool {
	if pid <= 0 || syscall.Kill(-pid, 0) != nil {
		return false
	}
	_ = syscall.Kill(-pid, syscall.SIGKILL)
	return true
}

var systemReadRoots = []string{
	"/usr",
	"/System",
	"/bin",
	"/sbin",
	"/Library",
	"/private/var/db/dyld",
	"/System/Volumes/Preboot/Cryptexes",
	"/private/var/db/timezone",
	"/private/etc",
	"/etc",
}

func seatbeltProfile(pol Policy, scratch string) string {
	var b strings.Builder
	w := func(s string) { b.WriteString(s); b.WriteByte('\n') }

	w("(version 1)")
	w(";; Tenant restricted backend — generated per run, do not edit.")
	w("(deny default)")

	w("(allow process-fork)")
	w("(allow process-exec)")
	w("(allow sysctl-read)")

	w("(allow file-read-metadata)")

	w(`(allow file-read* (literal "/"))`)

	w("(allow file-read*")
	for _, p := range systemReadRoots {
		w("  (subpath " + sbplStr(p) + ")")
	}
	w(")")

	w(`(allow file-read* file-write* (literal "/dev/null"))`)
	w(`(allow file-read* (literal "/dev/zero"))`)
	w(`(allow file-read* (literal "/dev/random"))`)
	w(`(allow file-read* (literal "/dev/urandom"))`)
	w(`(allow file-read* file-write* (literal "/dev/dtracehelper"))`)
	w(`(allow file-read* file-write* (literal "/dev/tty"))`)
	w(`(allow file-write* (subpath "/dev/fd"))`)

	reads := resolveAll(pol.ReadRoots)
	if len(reads) == 0 {
		w(`(allow file-read* (subpath "/"))`)
	} else {
		for _, p := range reads {
			w("(allow file-read* (subpath " + sbplStr(p) + "))")
		}
	}

	writes := resolveAll(pol.WriteRoots)
	rw := dedupPaths([]string{resolvePath(pol.WorkDir), resolvePath(scratch)})
	writes = append(writes, rw...)
	for _, p := range dedupPaths(writes) {
		w("(allow file-write* (subpath " + sbplStr(p) + "))")
	}
	for _, p := range rw {
		w("(allow file-read* (subpath " + sbplStr(p) + "))")
	}

	denies := resolveAll(append(MachineSecretRoots(), pol.DenyRoots...))
	for _, p := range denies {
		w("(deny file-read* file-read-metadata file-write* (subpath " + sbplStr(p) + "))")
	}
	for _, p := range rw {
		for _, d := range denies {
			if p != "" && p != d && within(p, d) {
				for _, a := range ancestorsBetween(d, p) {
					w("(allow file-read-metadata (literal " + sbplStr(a) + "))")
				}
				w("(allow file-read* file-write* (subpath " + sbplStr(p) + "))")
				w("(allow file-read-metadata (subpath " + sbplStr(p) + "))")
				break
			}
		}
	}
	for _, d := range denies {
		for _, p := range rw {
			if p != "" && within(d, p) {
				w("(deny file-read* file-write* (subpath " + sbplStr(d) + "))")
				w("(deny file-read-metadata (subpath " + sbplStr(d) + "))")
				break
			}
		}
	}

	seatbeltOwnProcess(w)
	seatbeltNetwork(w, pol.Network, denies)
	seatbeltHoldFolders(w, denies, dedupPaths(writes))

	return b.String()
}

func seatbeltOwnProcess(w func(string)) {
	w("(allow signal (target same-sandbox))")
	w(`(allow mach-lookup (global-name "com.apple.system.opendirectoryd.libinfo"))`)
}

func seatbeltNetwork(w func(string), n NetworkMode, denies []string) {
	if n == NetNone || n == NetAllowlist {
		w("(deny network*)")
		return
	}
	w("(allow network*)")
	for _, d := range denies {
		w("(deny network-outbound (subpath " + sbplStr(d) + "))")
	}
	w(`(allow mach-lookup (global-name "com.apple.trustd.agent") (global-name "com.apple.TrustEvaluationAgent"))`)
}

func seatbeltHoldFolders(w func(string), denies, writes []string) {
	held := map[string]bool{}
	for _, d := range denies {
		for _, a := range ancestorsBetween("/", d) {
			if held[a] {
				continue
			}
			held[a] = true
			w("(when (defined? 'file-clone) (deny file-clone (literal " + sbplStr(a) + ")))")
			if slices.ContainsFunc(writes, func(root string) bool { return within(a, root) }) {
				w("(deny file-write-unlink (literal " + sbplStr(a) + "))")
			}
		}
	}
}

func envScoped(e EnvPolicy) bool {
	return e.Isolate || len(e.Pass) > 0 || len(e.Set) > 0
}

func setEnv(env []string, key, val string) []string {
	prefix := key + "="
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if !strings.HasPrefix(kv, prefix) {
			out = append(out, kv)
		}
	}
	return append(out, prefix+val)
}

func attributeDenial(output string, pol Policy) (Violation, bool) {
	low := strings.ToLower(output)
	network := Violation{Kind: "network", Detail: "sandbox blocked a network operation"}
	if strings.Contains(low, "operation not permitted") {
		if strings.Contains(low, "/dev/tcp") || strings.Contains(low, "connect") ||
			strings.Contains(low, "network") || strings.Contains(low, "socket") {
			return network, true
		}
		return Violation{Kind: "filesystem", Detail: "sandbox blocked access outside the policy's read/write roots"}, true
	}
	if pol.Network == NetNone || pol.Network == NetAllowlist {
		for _, sig := range netCutSignatures {
			if strings.Contains(low, sig) {
				network.Detail = "sandbox blocked a network operation (network disabled for this profile)"
				return network, true
			}
		}
	}
	if strings.Contains(low, "could not read username for") || strings.Contains(low, "could not read password for") {
		return Violation{Kind: "filesystem", Detail: "git could not reach a saved login (the keychain and the credential files are closed in the sandbox)"}, true
	}
	return Violation{}, false
}

var netCutSignatures = []string{
	"could not resolve host", "could not resolve hostname", "nodename nor servname provided",
	"couldn't connect to server", "failed to connect to", "unable to resolve host",
	"cannot resolve", "no such host", "network is unreachable", "no route to host",
}

func ancestorsBetween(root, p string) []string {
	var out []string
	for dir := filepath.Dir(p); within(dir, root); dir = filepath.Dir(dir) {
		out = append(out, dir)
		if dir == root {
			break
		}
	}
	return out
}

func sbplStr(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`)
	return `"` + r.Replace(s) + `"`
}

func resolvePath(p string) string {
	if p == "" {
		return ""
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		abs = p
	}
	abs = filepath.Clean(abs)
	if r, err := filepath.EvalSymlinks(abs); err == nil {
		return r
	}
	var tail []string
	cur := abs
	for {
		parent := filepath.Dir(cur)
		tail = append([]string{filepath.Base(cur)}, tail...)
		if parent == cur {
			return abs
		}
		if r, err := filepath.EvalSymlinks(parent); err == nil {
			return filepath.Join(append([]string{r}, tail...)...)
		}
		cur = parent
	}
}

func resolveAll(ps []string) []string {
	out := make([]string, 0, len(ps))
	for _, p := range ps {
		if r := resolvePath(p); r != "" {
			out = append(out, r)
		}
	}
	return out
}

func dedupPaths(ps []string) []string {
	seen := make(map[string]bool, len(ps))
	out := make([]string, 0, len(ps))
	for _, p := range ps {
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	return out
}
