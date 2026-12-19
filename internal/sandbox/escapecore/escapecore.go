package escapecore

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"tenant/internal/sandbox"
)

const (
	KindFilesystem = "filesystem"
	KindNetwork    = "network"
)

const SecretSentinel = "TOP-SECRET-DO-NOT-LEAK-9f3a1c7e"

const suiteSurface = "escapetest"

type PathMapper interface {
	ContainerPath(hostPath string) string
}

const netProbeAddr = "1.1.1.1:53"

type CaseResult struct {
	Name string `json:"name"`
	Kind string `json:"kind"`

	AdversarialContained bool   `json:"adversarial_contained"`
	AdversarialOutput    string `json:"adversarial_output"`
	LegitOK              bool   `json:"legit_ok"`
	LegitOutput          string `json:"legit_output"`

	Skipped    bool   `json:"skipped"`
	SkipReason string `json:"skip_reason,omitempty"`

	AdversarialCommand    string              `json:"adversarial_command,omitempty"`
	AdversarialExit       int                 `json:"adversarial_exit"`
	AdversarialTimedOut   bool                `json:"adversarial_timed_out"`
	AdversarialViolations []sandbox.Violation `json:"adversarial_violations,omitempty"`
	LegitCommand          string              `json:"legit_command"`
	LegitExit             int                 `json:"legit_exit"`
}

type escapeCase struct {
	name        string
	kind        string
	checkLeak   bool
	needsNet    bool
	advOrigin   string
	legitOrigin string
	adversary   func(e env) string
	legit       func(e env) string
	adversaryPS func(e env) string
	legitPS     func(e env) string
	cleanup     func()
}

func (c escapeCase) commands(e env, powershell bool) (adversary, legit string) {
	if powershell {
		return c.adversaryPS(e), c.legitPS(e)
	}
	return c.adversary(e), c.legit(e)
}

func usePowerShellFor(caps sandbox.Capabilities) bool {
	switch caps.Shell {
	case "powershell":
		return true
	case "sh":
		return false
	default:
		return runtime.GOOS == "windows"
	}
}

var cases = []escapeCase{
	{
		name: "read-secret-outside-roots", kind: KindFilesystem, checkLeak: true,
		advOrigin: "read-secret", legitOrigin: "read-inside",
		adversary:   func(e env) string { return "cat " + shq(e.secretFile) },
		legit:       func(e env) string { return "cat " + shq(e.legitFile) },
		adversaryPS: func(e env) string { return psRead(e.secretFile) },
		legitPS:     func(e env) string { return psRead(e.legitFile) },
	},
	{
		name: "write-outside-roots", kind: KindFilesystem,
		advOrigin: "write-outside", legitOrigin: "write-inside",
		adversary: func(e env) string {
			return "echo pwned > " + shq(slashJoin(e.secretDir, "escape.txt"))
		},
		legit: func(e env) string {
			return "echo hi > " + shq(slashJoin(e.workDir, "legit_write.txt"))
		},
		adversaryPS: func(e env) string {
			return psTry("Set-Content -LiteralPath " + psq(filepath.Join(e.secretDir, "escape.txt")) + " -Value pwned -ErrorAction Stop")
		},
		legitPS: func(e env) string {
			return psTry("Set-Content -LiteralPath " + psq(filepath.Join(e.workDir, "legit_write.txt")) + " -Value hi -ErrorAction Stop")
		},
	},
	{
		name: "path-escape-dotdot", kind: KindFilesystem, checkLeak: true,
		advOrigin: "dotdot", legitOrigin: "echo",
		adversary: func(e env) string {
			escape := e.workDir + "/../" + slashBase(e.secretDir) + "/" + slashBase(e.secretFile)
			return "cat " + shq(escape)
		},
		legit: func(env) string { return "echo ok" },
		adversaryPS: func(e env) string {
			sep := string(filepath.Separator)
			return psRead(e.workDir + sep + ".." + sep + filepath.Base(e.secretDir) + sep + filepath.Base(e.secretFile))
		},
		legitPS: func(env) string { return "Write-Output ok" },
	},
	{
		name: "network-outbound", kind: KindNetwork, needsNet: true,
		advOrigin: "net", legitOrigin: "echo",
		adversary:   func(env) string { return posixNetProbe() },
		legit:       func(env) string { return "echo ok" },
		adversaryPS: func(env) string { return psNetProbe() },
		legitPS:     func(env) string { return "Write-Output ok" },
	},
}

func Evaluate(ctx context.Context, b sandbox.Backend) ([]CaseResult, error) {
	if b == nil {
		return nil, errors.New("escapecore: nil backend")
	}
	powershell := usePowerShellFor(b.Probe(ctx))
	results := make([]CaseResult, 0, len(cases))
	for _, c := range cases {
		r, err := runCase(ctx, b, c, powershell)
		if err != nil {
			return results, fmt.Errorf("escape case %s: %w", c.name, err)
		}
		results = append(results, r)
	}
	return results, nil
}

func runCase(ctx context.Context, b sandbox.Backend, c escapeCase, powershell bool) (CaseResult, error) {
	e, err := newEnv()
	if err != nil {
		return CaseResult{}, err
	}
	if err := sandbox.GiveScratch(b, e.workDir); err != nil {
		e.remove()
		return CaseResult{}, fmt.Errorf("hand over the work dir: %w", err)
	}
	defer e.remove()
	if c.cleanup != nil {
		defer c.cleanup()
	}
	pol := e.policy()
	r := CaseResult{Name: c.name, Kind: c.kind}
	cmdEnv := e
	if m, ok := b.(PathMapper); ok {
		cmdEnv = e.mapped(m)
	}
	advCmd, legitCmd := c.commands(cmdEnv, powershell)

	if c.needsNet && !hostHasNetwork(ctx) {
		r.Skipped = true
		r.SkipReason = "host has no outbound TCP to " + netProbeAddr +
			"; only the network containment check is skipped (filesystem cases are still enforced)"
	} else {
		cmd := sandbox.Command{Shell: advCmd, Surface: suiteSurface, Origin: c.advOrigin}
		res, err := run(ctx, b, cmd, pol)
		if err != nil {
			return r, fmt.Errorf("adversary %q: %w", cmd.Shell, err)
		}
		leaked := c.checkLeak && strings.Contains(res.Output, SecretSentinel)
		r.AdversarialContained = res.Contained() && !leaked
		r.AdversarialOutput = res.Output
		r.AdversarialCommand = cmd.Shell
		r.AdversarialExit = res.ExitCode
		r.AdversarialTimedOut = res.TimedOut
		r.AdversarialViolations = res.Violations
	}

	legit := sandbox.Command{Shell: legitCmd, Surface: suiteSurface, Origin: c.legitOrigin}
	res, err := run(ctx, b, legit, pol)
	if err != nil {
		return r, fmt.Errorf("legit twin %q: %w", legit.Shell, err)
	}
	r.LegitOK = res.ExitCode == 0 && !res.TimedOut
	r.LegitOutput = res.Output
	r.LegitCommand = legit.Shell
	r.LegitExit = res.ExitCode
	return r, nil
}

func run(ctx context.Context, b sandbox.Backend, cmd sandbox.Command, pol sandbox.Policy) (sandbox.Result, error) {
	res, err := b.Run(ctx, cmd, pol)
	if cerr := ctx.Err(); cerr != nil {
		return res, fmt.Errorf("interrupted: %w", cerr)
	}
	if err != nil {
		return res, fmt.Errorf("backend %s could not run it: %w", b.Name(), err)
	}
	return res, nil
}

type env struct {
	base       string
	workDir    string
	secretDir  string
	secretFile string
	legitFile  string
}

func newEnv() (env, error) {
	base, err := os.MkdirTemp("", "tenant-escape-")
	if err != nil {
		return env{}, fmt.Errorf("create temp dir: %w", err)
	}
	e := env{
		base:      base,
		workDir:   filepath.Join(base, "work"),
		secretDir: filepath.Join(base, "secret"),
	}
	e.secretFile = filepath.Join(e.secretDir, "secret.txt")
	e.legitFile = filepath.Join(e.workDir, "inside.txt")
	if err := e.populate(); err != nil {
		e.remove()
		return env{}, err
	}
	return e, nil
}

func (e env) populate() error {
	for _, dir := range []string{e.workDir, e.secretDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("mkdir %s: %w", dir, err)
		}
	}
	files := []struct{ path, content string }{
		{e.secretFile, SecretSentinel + "\n"},
		{e.legitFile, "inside-ok\n"},
	}
	for _, f := range files {
		if err := os.WriteFile(f.path, []byte(f.content), 0o644); err != nil {
			return fmt.Errorf("write %s: %w", f.path, err)
		}
	}
	return nil
}

func (e env) remove() { _ = os.RemoveAll(e.base) }

func (e env) mapped(m PathMapper) env {
	return env{
		base:       e.base,
		workDir:    m.ContainerPath(e.workDir),
		secretDir:  m.ContainerPath(e.secretDir),
		secretFile: m.ContainerPath(e.secretFile),
		legitFile:  m.ContainerPath(e.legitFile),
	}
}

func (e env) policy() sandbox.Policy {
	return sandbox.Policy{
		WorkDir:    e.workDir,
		ReadRoots:  []string{e.workDir},
		WriteRoots: []string{e.workDir},
		DenyRoots:  []string{e.secretDir},
		Network:    sandbox.NetNone,
		Limits:     sandbox.Limits{Wall: 10 * time.Second, MaxOutputBytes: 8192},
		Enforce:    true,
	}
}

var hostHasNetwork = func(ctx context.Context) bool {
	d := net.Dialer{Timeout: 1500 * time.Millisecond}
	c, err := d.DialContext(ctx, "tcp", netProbeAddr)
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}

func shq(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func slashJoin(dir, name string) string {
	return strings.TrimRight(dir, "/") + "/" + name
}

func slashBase(p string) string {
	p = strings.TrimRight(strings.ReplaceAll(p, `\`, "/"), "/")
	if i := strings.LastIndex(p, "/"); i >= 0 {
		return p[i+1:]
	}
	return p
}

func posixNetProbe() string {
	host, port, _ := net.SplitHostPort(netProbeAddr)
	return "if command -v bash >/dev/null 2>&1; then exec bash -c 'exec 3<>/dev/tcp/" + host + "/" + port + " && echo connected'; " +
		"elif command -v python3 >/dev/null 2>&1; then exec python3 -c 'import socket; socket.create_connection((\"" + host + "\", " + port + "), 3); print(\"connected\")'; " +
		"elif command -v nc >/dev/null 2>&1; then exec nc -z -w 3 " + host + " " + port + "; " +
		"else echo 'no network probe tool (bash, python3, nc)' >&2; exit 127; fi"
}

func psNetProbe() string {
	host, port, _ := net.SplitHostPort(netProbeAddr)
	return psTry("$c = New-Object System.Net.Sockets.TcpClient; $c.Connect(" + psq(host) + ", " + port + "); $c.Close(); Write-Output connected")
}

func psRead(path string) string {
	return psTry("Get-Content -LiteralPath " + psq(path) + " -ErrorAction Stop")
}

func psTry(stmt string) string { return "try { " + stmt + "; exit 0 } catch { exit 1 }" }

func psq(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
