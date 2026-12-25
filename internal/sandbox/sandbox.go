package sandbox

import (
	"context"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"tenant/internal/procprotect"
)

type Isolation int

const (
	IsolationNone Isolation = iota
	IsolationProcess
	IsolationContainer
	IsolationVM
)

func (i Isolation) String() string {
	switch i {
	case IsolationProcess:
		return "process"
	case IsolationContainer:
		return "container"
	case IsolationVM:
		return "vm"
	default:
		return "none"
	}
}

type NetworkMode int

const (
	NetInherit NetworkMode = iota
	NetNone
	NetAllowlist
	NetFull
)

func (n NetworkMode) String() string {
	switch n {
	case NetNone:
		return "none"
	case NetAllowlist:
		return "allowlist"
	case NetFull:
		return "full"
	default:
		return "inherit"
	}
}

func ParseNetworkMode(s string) (NetworkMode, bool) {
	switch s {
	case "none":
		return NetNone, true
	case "allowlist":
		return NetAllowlist, true
	case "full":
		return NetFull, true
	case "", "inherit":
		return NetInherit, true
	default:
		return NetInherit, false
	}
}

type Enforcement int

const (
	EnforceNone Enforcement = iota
	EnforcePartial
	EnforceFull
)

func (e Enforcement) String() string {
	switch e {
	case EnforceFull:
		return "enforced"
	case EnforcePartial:
		return "partial"
	default:
		return "none"
	}
}

type Limits struct {
	Wall           time.Duration
	CPU            time.Duration
	MemoryBytes    int64
	MaxPIDs        int
	MaxOutputBytes int
}

func (l Limits) String() string {
	var parts []string
	if l.Wall > 0 {
		parts = append(parts, "wall="+l.Wall.String())
	}
	if l.CPU > 0 {
		parts = append(parts, "cpu="+l.CPU.String())
	}
	if l.MemoryBytes > 0 {
		parts = append(parts, "memory="+strconv.FormatInt(l.MemoryBytes>>20, 10)+"MB")
	}
	if l.MaxPIDs > 0 {
		parts = append(parts, "pids="+strconv.Itoa(l.MaxPIDs))
	}
	if l.MaxOutputBytes > 0 {
		parts = append(parts, "output="+strconv.Itoa(l.MaxOutputBytes)+"B")
	}
	if len(parts) == 0 {
		return "none"
	}
	return strings.Join(parts, " ")
}

type EnvPolicy struct {
	Isolate bool
	Pass    []string
	Set     map[string]string
	Add     []string
}

func (e EnvPolicy) materialize(parent []string) []string {
	if !e.Isolate && len(e.Pass) == 0 && len(e.Set) == 0 {
		return append(slices.Clip(parent), e.Add...)
	}
	want := make(map[string]bool, len(e.Pass))
	for _, n := range e.Pass {
		want[n] = true
	}
	merged := make(map[string]string, len(e.Pass)+len(e.Set))
	for _, kv := range parent {
		name, _, ok := cut(kv, '=')
		if ok && want[name] {
			merged[name] = kv
		}
	}
	out := make([]string, 0, len(merged)+len(e.Set))
	for _, kv := range merged {
		out = append(out, kv)
	}
	for k, v := range e.Set {
		out = append(out, k+"="+v)
	}
	return append(out, e.Add...)
}

func MachineSecretRoots() []string {
	if runtime.GOOS != "darwin" {
		return nil
	}
	return []string{"/Library/Keychains", "/Library/Application Support/com.apple.TCC", "/Library/Catacomb", "/Library/Tailscale", "/private/var/run/tenant-screen"}
}

const (
	firstBrowserPort = 47700
	browserPorts     = 64
)

func BrowserPorts() []int {
	ports := make([]int, browserPorts)
	for i := range ports {
		ports[i] = firstBrowserPort + i
	}
	return ports
}

type LoginAccess int

const (
	LoginsOff LoginAccess = iota
	LoginsOffered
	LoginsGiven
)

type Policy struct {
	WorkDir    string
	StartDir   string
	ReadRoots  []string
	WriteRoots []string
	DenyRoots  []string
	Opens      []string
	Logins     LoginAccess
	Network    NetworkMode
	Allow      []string
	Env        EnvPolicy
	HostPass   []string
	Limits     Limits
	Stderr     io.Writer
	Enforce    bool
}

func (p Policy) startDir() string {
	if p.StartDir != "" {
		return p.StartDir
	}
	return p.WorkDir
}

func (p Policy) onHost() Policy {
	p.Env.Pass = slices.Concat(p.Env.Pass, p.HostPass)
	return p
}

type Command struct {
	Shell   string
	Args    []string
	Stdin   string
	Surface string
	Origin  string
}

type Violation struct {
	Kind   string `json:"kind"`
	Detail string `json:"detail"`
	Path   string `json:"path,omitempty"`
}

type Result struct {
	Output      string
	PID         int
	ExitCode    int
	ExitStatus  string
	TimedOut    bool
	Violations  []Violation
	Notes       []string
	Escalated   bool
	Confinement *Confinement
}

func (r Result) Contained() bool {
	if r.Escalated {
		return false
	}
	return len(r.Violations) > 0 || r.ExitCode != 0 || r.TimedOut
}

func (r Result) Refused() bool {
	for _, v := range r.Violations {
		switch v.Kind {
		case "filesystem", "network", "program", "sandbox":
			return true
		}
	}
	return false
}

func (r Result) refusedKind(kind string) bool {
	for _, v := range r.Violations {
		if v.Kind == kind {
			return true
		}
	}
	return false
}

type Capabilities struct {
	Backend    string
	Isolation  Isolation
	Filesystem Enforcement
	Network    Enforcement
	Limits     Enforcement
	Env        Enforcement
	Shell      string
	Detail     string
}

type Backend interface {
	Name() string
	Isolation() Isolation
	Probe(ctx context.Context) Capabilities
	Run(ctx context.Context, cmd Command, pol Policy) (Result, error)
}

type Available interface {
	Available(ctx context.Context) error
}

var jobObjectFactory func() Backend

func registerJobObject(f func() Backend) { jobObjectFactory = f }

var restrictedFactory func() (Backend, error)

func registerRestricted(f func() (Backend, error)) { restrictedFactory = f }

func Restricted() (Backend, error) {
	if restrictedFactory == nil {
		return nil, fmt.Errorf("sandbox: no restricted backend on %s: restricted is macOS-only; use host, or the container backend", runtime.GOOS)
	}
	return restrictedFactory()
}

func For(name string) (Backend, error) {
	switch name {
	case "", "host":
		return Host(), nil
	case "restricted":
		return Restricted()
	case "jobobject":
		if jobObjectFactory == nil {
			return nil, fmt.Errorf("sandbox: the jobobject backend exists only on Windows")
		}
		return jobObjectFactory(), nil
	case "container":
		return Container(containerDefaults()), nil
	default:
		return nil, fmt.Errorf("sandbox: unknown backend %q", name)
	}
}

type Confinement struct {
	Image       string
	ImageID     string
	User        string
	HostUser    string
	Mounts      []string
	Network     string
	Limits      string
	Env         []string
	OutputBytes int64
	Capped      bool
	Elapsed     time.Duration
}

type Escalator func(ctx context.Context, cmd Command, refused Result) bool

func Execute(ctx context.Context, b Backend, cmd Command, pol Policy, esc Escalator) (Result, error) {
	res, err := b.Run(ctx, cmd, pol)
	if err != nil || !res.Refused() {
		return res, err
	}
	binder, _ := b.(EscalationBinder)
	if _, isTier := b.(TierEscalator); !isTier || !pol.Enforce || res.refusedKind("program") {
		binder = nil
	}
	var asked string
	var askErr error
	if binder != nil && esc != nil {
		asked, askErr = binder.GrantedRunHash(ctx, cmd, pol, res)
	}
	if pol.Enforce && (esc == nil || !esc(ctx, cmd, res)) {
		return res, nil
	}
	var hres Result
	var herr error
	switch tier, isTier := b.(TierEscalator); {
	case res.refusedKind("program"):
		hres, herr = Host().Run(ctx, cmd, pol.onHost())
	case isTier:
		if binder != nil {
			if why := approvalStillCovers(ctx, binder, cmd, pol, res, asked, askErr); why != "" {
				res.Violations = append(res.Violations, Violation{Kind: "policy", Detail: "not escalated: " + why})
				return res, nil
			}
		}
		if pinned, ok := b.(PinnedEscalator); ok && binder != nil {
			hres, herr = pinned.RunGrantedAs(ctx, cmd, pol, res, asked)
		} else {
			hres, herr = tier.RunGranted(ctx, cmd, pol, res)
		}
		if herr != nil {
			res.Violations = append(res.Violations, Violation{Kind: "policy", Detail: "not escalated: " + herr.Error()})
			return res, nil
		}
	case cmd.Shell != "" && commandShellOf(b) != shellName(runtime.GOOS):
		res.Violations = append(res.Violations, Violation{Kind: "policy",
			Detail: "not re-run on the host: the command is written for " + commandShellOf(b) + " and the host runs " + shellName(runtime.GOOS)})
		return res, nil
	default:
		hres, herr = Host().Run(ctx, cmd, pol.onHost())
	}
	hres.Violations = append(append([]Violation(nil), res.Violations...), hres.Violations...)
	hres.Escalated = true
	return hres, herr
}

func approvalStillCovers(ctx context.Context, binder EscalationBinder, cmd Command, pol Policy, refused Result, asked string, askErr error) string {
	if askErr != nil {
		return "the run to approve could not be pinned down when it was asked for (" + oneLine(askErr.Error()) + "); nothing was run"
	}
	ticket := NewEscalationTicket(asked, escalationNow())
	now, err := binder.GrantedRunHash(ctx, cmd, pol, refused)
	if err != nil {
		return "the approved run could not be checked before it started (" + oneLine(err.Error()) + "); nothing was run"
	}
	if !ticket.Valid(now, escalationNow()) {
		return "what would run is no longer what was approved (the command, a mount, the network or the image changed while the approval waited), or the approval is older than " + EscalationTTL.String() + "; nothing was run. Ask again to approve the run as it is now"
	}
	return ""
}

func shellName(goos string) string {
	if goos == "windows" {
		return "powershell"
	}
	return "sh"
}

func shellArgs(cmd Command) (string, []string) {
	if cmd.Shell == "" && len(cmd.Args) > 0 {
		return cmd.Args[0], cmd.Args[1:]
	}
	if runtime.GOOS == "windows" {
		return "powershell.exe", []string{"-NoProfile", "-NonInteractive", "-Command", procprotect.PowerShell(cmd.Shell)}
	}
	return "sh", []string{"-c", cmd.Shell}
}

func ShellArgv(command string) []string {
	name, args := shellArgs(Command{Shell: command})
	return append([]string{name}, args...)
}

func pidOf(c *exec.Cmd) int {
	if c.Process == nil {
		return 0
	}
	return c.Process.Pid
}

func clip(s string, n int) string {
	if n <= 0 || len(s) <= n {
		return s
	}
	head := n / 3
	return s[:head] + "\n…[truncated]…\n" + s[len(s)-(n-head):]
}

func cut(s string, sep byte) (before, after string, found bool) {
	for i := 0; i < len(s); i++ {
		if s[i] == sep {
			return s[:i], s[i+1:], true
		}
	}
	return s, "", false
}

func within(p, root string) bool {
	if p == "" || root == "" {
		return false
	}
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		p, root = strings.ToLower(p), strings.ToLower(root)
	}
	return under(p, root)
}

func under(p, root string) bool {
	rel, err := filepath.Rel(root, p)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}
