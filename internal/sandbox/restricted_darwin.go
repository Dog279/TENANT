//go:build darwin

package sandbox

import (
	"context"
	"errors"
	"fmt"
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
	profile, err := confine(pol)
	if err != nil {
		return nil, err
	}
	argv = posixLimitArgv(argv, pol.Limits)
	c := exec.CommandContext(ctx, "/usr/bin/sandbox-exec", append([]string{"-p", profile}, argv...)...)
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

	profile, err := confine(pol)
	if err != nil {
		return Result{}, err
	}

	shell, sargs := shellArgs(cmd)
	argv := append([]string{"-p", profile, shell}, sargs...)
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
	res.Violations = append(res.Violations, attributeDenial(res.Output, pol)...)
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

func confine(pol Policy) (profile string, err error) {
	f, err := resolveFolders(pol)
	if err != nil {
		return "", err
	}
	opens, err := seatbeltOpens(pol, f.writes)
	return seatbeltProfile(pol, f) + opens, err
}

func seatbeltOpens(pol Policy, writes []string) (string, error) {
	if pol.Network == NetNone || pol.Network == NetAllowlist {
		return "", nil
	}
	var b strings.Builder
	for _, p := range pol.Opens {
		if fi, err := os.Stat(p); err == nil && fi.Mode()&os.ModeSocket != 0 {
			real, links, err := followLinks(p)
			if err != nil {
				return "", err
			}
			if slices.ContainsFunc(links, func(l string) bool { return withinAny(l, writes) }) {
				continue
			}
			for _, l := range links {
				b.WriteString("(allow file-read-metadata (literal " + sbplStr(l) + "))\n")
			}
			p = real
		}
		dir, _, err := followLinks(filepath.Dir(p))
		if err != nil {
			return "", err
		}
		b.WriteString("(allow file-read* file-read-metadata network-outbound (literal " + sbplStr(filepath.Join(dir, filepath.Base(p))) + "))\n")
	}
	return b.String(), nil
}

func seatbeltProfile(pol Policy, f seatbeltFolders) string {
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
	w(`(allow file-write* (subpath "/dev/fd"))`)

	if len(f.reads) == 0 {
		w(`(allow file-read* (subpath "/"))`)
	} else {
		for _, p := range f.reads {
			w("(allow file-read* (subpath " + sbplStr(p) + "))")
		}
	}

	for _, p := range f.writes {
		w("(allow file-write* (subpath " + sbplStr(p) + "))")
	}
	for _, p := range f.own {
		w("(allow file-read* (subpath " + sbplStr(p) + "))")
	}
	w(`(deny file-read-data file-write* (regex #"^/dev/(tty|cu\.|pty|ptmx|console)"))`)

	for _, p := range f.denies {
		w("(deny file-read* file-read-metadata file-write* (subpath " + sbplStr(p) + "))")
	}
	for _, p := range f.own {
		for _, d := range f.denies {
			if p != d && under(p, d) {
				for _, a := range ancestorsBetween(d, p) {
					w("(allow file-read-metadata (literal " + sbplStr(a) + "))")
				}
				w("(allow file-read* file-write* (subpath " + sbplStr(p) + "))")
				w("(allow file-read-metadata (subpath " + sbplStr(p) + "))")
				break
			}
		}
	}
	for _, d := range f.denies {
		for _, p := range f.own {
			if within(d, p) {
				w("(deny file-read* file-write* (subpath " + sbplStr(d) + "))")
				w("(deny file-read-metadata (subpath " + sbplStr(d) + "))")
				break
			}
		}
	}

	seatbeltOwnProcess(w)
	seatbeltNetwork(w, pol.Network, f.denies)
	seatbeltHostPrograms(w)
	seatbeltHoldFolders(w, slices.Concat(f.denies, f.links), f.writes)
	seatbeltHoldRoots(w, f)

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

func seatbeltHostPrograms(w func(string)) {
	w("(deny network-outbound")
	w(`  (remote tcp "localhost:22")`)
	for _, port := range BrowserPorts() {
		w(`  (remote tcp "*:` + strconv.Itoa(port) + `")`)
	}
	w(")")
	w(`(deny file-read-data file-write* network-outbound (regex #"/(\.screen|tmux-[0-9]+)(/|$)" #"^/private/tmp/u?screens(/|$)" #"/SingletonSocket$"))`)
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
			if withinAny(a, writes) {
				w("(deny file-write-unlink (literal " + sbplStr(a) + "))")
			}
		}
	}
}

func seatbeltHoldRoots(w func(string), f seatbeltFolders) {
	for _, l := range f.links {
		w("(deny file-write* (literal " + sbplStr(l) + "))")
	}
	held := map[string]bool{}
	for _, root := range f.writes {
		for _, a := range append(ancestorsBetween("/", root), root) {
			if held[a] || !withinAny(a, f.writes) {
				continue
			}
			held[a] = true
			w("(deny file-write-unlink file-write-mode file-write-owner file-write-acl file-write-flags (literal " + sbplStr(a) + "))")
			w("(deny file-write-create (require-all (literal " + sbplStr(a) + ") (vnode-type SYMLINK)))")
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

func attributeDenial(output string, pol Policy) []Violation {
	low := strings.ToLower(output)
	cut := pol.Network == NetNone || pol.Network == NetAllowlist
	network := Violation{Kind: "network", Detail: "sandbox blocked a network operation (network disabled for this profile)"}
	files := Violation{Kind: "filesystem", Detail: "sandbox blocked access outside the policy's read/write roots"}
	netRefused, fileRefused := cut && containsAny(low, netCutSignatures), false
	for line := range strings.Lines(low) {
		if !strings.Contains(line, "operation not permitted") || containsAny(line, notSaved) {
			continue
		}
		if strings.Contains(line, ".config/gh/") {
			files.Detail = ghLoginClosed.detail(pol.Logins)
		}
		if cut && containsAny(line, []string{"/dev/tcp", "connect", "network", "socket"}) {
			netRefused = true
		} else {
			fileRefused = true
		}
	}
	if !netRefused {
		for _, g := range loginRefusals {
			if strings.Contains(low, g.said) {
				files.Detail, fileRefused = g.text.detail(pol.Logins), true
				break
			}
		}
	}
	switch {
	case netRefused && fileRefused:
		return []Violation{files, network}
	case fileRefused:
		return []Violation{files}
	case netRefused:
		return []Violation{network}
	}
	return nil
}

func containsAny(s string, subs []string) bool {
	return slices.ContainsFunc(subs, func(sub string) bool { return strings.Contains(s, sub) })
}

var netCutSignatures = []string{
	"could not resolve host", "could not resolve hostname", "nodename nor servname provided",
	"couldn't connect to server", "failed to connect to", "unable to resolve host",
	"cannot resolve", "no such host", "network is unreachable", "no route to host",
}

var notSaved = []string{"update_known_hosts: known hosts file", "unable to get credential storage lock", "unable to write credential store"}

type loginText struct{ closed, offered, given string }

func (t loginText) detail(a LoginAccess) string {
	switch a {
	case LoginsOffered:
		return t.closed + t.offered
	case LoginsGiven:
		return t.closed + t.given
	}
	return t.closed
}

var (
	ghLoginClosed = loginText{"gh's login is closed in the sandbox",
		". A command of only gh and git can use it when gh keeps it in a file, not in the keychain (gh auth login --insecure-storage)",
		". This command can use one that gh keeps in a file, not in the keychain (gh auth login --insecure-storage), and that deny_roots does not close"}
	gitLoginClosed = loginText{"git could not reach a saved login: the keychain is closed in the sandbox",
		". A command of only git and gh can use a login kept in a file (~/.git-credentials, or gh's with gh auth setup-git)",
		". This command can use a login kept in a file (~/.git-credentials, or gh's with gh auth setup-git) that deny_roots does not close"}
	gitSSHClosed = loginText{"git could not log in to the remote, or could not reach it: key files are closed in the sandbox",
		". A command of only git and gh can use the ssh agent, once the key is in it (ssh-add)",
		". This command can use a key only through the ssh agent, once the key is in it (ssh-add) and when SSH_AUTH_SOCK " +
			"does not lead through a link in a folder commands may write"}
	gitSigningClosed = loginText{closed: "git could not sign: signing keys are closed in the sandbox"}
)

var loginRefusals = []struct {
	said string
	text loginText
}{
	{"could not read from remote repository", gitSSHClosed},
	{"could not read username for", gitLoginClosed},
	{"could not read password for", gitLoginClosed},
	{"failed to write commit object", gitSigningClosed},
	{"unable to sign the tag", gitSigningClosed},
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

const maxLinks = 255

func followLinks(p string) (real string, links []string, err error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		abs = filepath.Clean(p)
	}
	at, rest, followed := "/", strings.Split(abs, "/"), 0
	for len(rest) > 0 {
		next := filepath.Join(at, rest[0])
		rest = rest[1:]
		target, err := os.Readlink(next)
		if err != nil {
			if !plainPath(at, err) {
				return "", nil, fmt.Errorf("the sandbox cannot tell whether %s is a symbolic link (%w), so nothing was run; "+
					"make the folder %s searchable again (chmod u+x), or take the entry out of the settings", next, err, at)
			}
			at = next
			continue
		}
		if followed++; followed > maxLinks {
			return "", nil, fmt.Errorf("the sandbox does not open %s: it leads through more than %d symbolic links, so nothing was run", p, maxLinks)
		}
		if at != "/" {
			links = append(links, next)
		}
		if filepath.IsAbs(target) {
			at = "/"
		}
		rest = append(strings.Split(target, "/"), rest...)
	}
	for i, l := range links {
		links[i] = shortName(l)
	}
	return shortName(at), links, nil
}

const dataVolume = "/System/Volumes/Data"

func shortName(p string) string {
	if len(p) <= len(dataVolume) || !strings.EqualFold(p[:len(dataVolume)], dataVolume) || p[len(dataVolume)] != '/' {
		return p
	}
	short := p[len(dataVolume):]
	for at := short; at != "/"; at = filepath.Dir(at) {
		long, err := os.Lstat(dataVolume + at)
		if err != nil {
			continue
		}
		if fi, err := os.Lstat(at); err == nil && os.SameFile(long, fi) {
			return short
		}
		return p
	}
	return p
}

func plainPath(folder string, err error) bool {
	for _, known := range []error{syscall.EINVAL, syscall.ENOENT, syscall.ENOTDIR, syscall.EPERM} {
		if errors.Is(err, known) {
			return true
		}
	}
	if !errors.Is(err, syscall.EACCES) {
		return false
	}
	fi, serr := os.Stat(folder)
	if serr != nil {
		return true
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) != os.Geteuid()
}

type seatbeltFolders struct {
	reads, writes, own, denies, links []string
}

func resolveFolders(pol Policy) (seatbeltFolders, error) {
	var f seatbeltFolders
	for _, p := range append(slices.Clone(pol.WriteRoots), pol.WorkDir) {
		if p == "" {
			continue
		}
		real, links, err := followLinks(p)
		if err != nil {
			return f, err
		}
		if len(links) > 0 {
			return f, linkedFolderError(p, links[0])
		}
		f.writes = append(f.writes, real)
		if p == pol.WorkDir {
			f.own = append(f.own, real)
		}
	}
	f.writes, f.own = dedupPaths(f.writes), dedupPaths(f.own)
	for _, p := range pol.ReadRoots {
		if p == "" {
			continue
		}
		real, links, err := followLinks(p)
		if err != nil {
			return f, err
		}
		for _, l := range links {
			if withinAny(l, f.writes) {
				return f, linkedFolderError(p, l)
			}
		}
		f.reads = append(f.reads, real)
	}
	for _, p := range slices.Concat(MachineSecretRoots(), pol.DenyRoots) {
		if p == "" {
			continue
		}
		real, links, err := followLinks(p)
		if err != nil {
			return f, err
		}
		f.denies, f.links = append(f.denies, real), append(f.links, links...)
	}
	f.links = dedupPaths(f.links)
	return f, nil
}

func linkedFolderError(folder, link string) error {
	at := "it is a symbolic link"
	if link != folder {
		at = "it is reached through the symbolic link " + link
	}
	return fmt.Errorf("the sandbox does not open %s: %s, which a sandboxed command could have put there, so nothing was run; "+
		"put a real folder in its place, or name the real folder in the settings", folder, at)
}

func withinAny(p string, roots []string) bool {
	return slices.ContainsFunc(roots, func(root string) bool { return within(p, root) })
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
