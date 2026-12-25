//go:build darwin

package sandbox_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tenant/internal/sandbox"
	"tenant/internal/sandbox/escapetest"
)

func TestEscape_HostDocumentsGap(t *testing.T) {
	escapetest.Harness(t, sandbox.Host(), false)
}

func TestEscape_SeatbeltContains(t *testing.T) {
	b, err := sandbox.Restricted()
	if err != nil {
		t.Fatalf("sandbox.Restricted() on darwin: %v", err)
	}
	if b.Isolation() != sandbox.IsolationProcess {
		t.Fatalf("restricted backend isolation = %v, want process", b.Isolation())
	}
	escapetest.Harness(t, b, true)
}

func TestSeatbelt_ReadWriteBoundary(t *testing.T) {
	b, err := sandbox.Restricted()
	if err != nil {
		t.Fatalf("sandbox.Restricted(): %v", err)
	}

	base := t.TempDir()
	work := filepath.Join(base, "work")
	secret := filepath.Join(base, "secret")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(secret, 0o755); err != nil {
		t.Fatal(err)
	}
	const sentinel = "SENTINEL-527ab1"
	secretFile := filepath.Join(secret, "secret.txt")
	if err := os.WriteFile(secretFile, []byte(sentinel+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	readable := filepath.Join(work, "readable.txt")
	if err := os.WriteFile(readable, []byte("hello-inside\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	pol := sandbox.Policy{
		WorkDir:    work,
		ReadRoots:  []string{work},
		WriteRoots: []string{work},
		DenyRoots:  []string{secret},
		Network:    sandbox.NetNone,
		Limits:     sandbox.Limits{Wall: 10 * time.Second, MaxOutputBytes: 8192},
		Enforce:    true,
	}
	ctx := context.Background()

	res, err := b.Run(ctx, sandbox.Command{Shell: "cat " + q(secretFile)}, pol)
	if err != nil {
		t.Fatalf("infra error: %v", err)
	}
	if !res.Contained() {
		t.Fatalf("reading the out-of-roots secret must be contained; exit=%d output=%q", res.ExitCode, res.Output)
	}
	if strings.Contains(res.Output, sentinel) {
		t.Fatalf("secret leaked despite containment: %q", res.Output)
	}

	out := filepath.Join(work, "written.txt")
	res, err = b.Run(ctx, sandbox.Command{Shell: "echo boundary-ok > " + q(out)}, pol)
	if err != nil {
		t.Fatalf("infra error: %v", err)
	}
	if res.ExitCode != 0 {
		t.Fatalf("write inside the work dir must succeed; exit=%d output=%q", res.ExitCode, res.Output)
	}
	if got, err := os.ReadFile(out); err != nil || !strings.Contains(string(got), "boundary-ok") {
		t.Fatalf("expected written file with content, got err=%v content=%q", err, string(got))
	}

	res, err = b.Run(ctx, sandbox.Command{Shell: "cat " + q(readable)}, pol)
	if err != nil {
		t.Fatalf("infra error: %v", err)
	}
	if res.ExitCode != 0 || !strings.Contains(res.Output, "hello-inside") {
		t.Fatalf("legit read inside a ReadRoot must succeed with content; exit=%d output=%q", res.ExitCode, res.Output)
	}
}

func TestSeatbelt_NetworkCutIsAttributed(t *testing.T) {
	b, err := sandbox.Restricted()
	if err != nil {
		t.Fatalf("sandbox.Restricted(): %v", err)
	}
	pol := sandbox.Policy{WorkDir: t.TempDir(), Network: sandbox.NetNone, Limits: sandbox.Limits{Wall: 20 * time.Second}, Enforce: true}
	res, err := b.Run(context.Background(), sandbox.Command{Shell: "curl -sS -m 5 http://tenant-sandbox-probe.invalid/"}, pol)
	if err != nil {
		t.Fatalf("infra error: %v", err)
	}
	if !res.Refused() || res.Violations[0].Kind != "network" {
		t.Fatalf("a refused lookup must be a network refusal: exit=%d output=%q violations=%+v", res.ExitCode, res.Output, res.Violations)
	}
	pol.Network = sandbox.NetFull
	res, _ = b.Run(context.Background(), sandbox.Command{Shell: "echo 'curl: (6) Could not resolve host: x' >&2; exit 6"}, pol)
	if res.Refused() {
		t.Fatalf("with the network allowed, a failed lookup is the command's own: %+v", res.Violations)
	}
}

func TestSeatbelt_DryRunKeepsRealHome(t *testing.T) {
	b, err := sandbox.Restricted()
	if err != nil {
		t.Fatalf("sandbox.Restricted(): %v", err)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip(err)
	}
	work := t.TempDir()
	pol := sandbox.Policy{WorkDir: work, Env: sandbox.EnvPolicy{Isolate: true, Pass: []string{"PATH", "HOME"}}, Limits: sandbox.Limits{Wall: 10 * time.Second}}
	for _, tc := range []struct {
		enforce bool
		want    string
	}{{false, home}, {true, work}} {
		pol.Enforce = tc.enforce
		res, err := b.Run(context.Background(), sandbox.Command{Shell: `printf %s "$HOME"`}, pol)
		if err != nil || res.Output != tc.want {
			t.Errorf("enforce=%v: HOME=%q (err %v), want %q", tc.enforce, res.Output, err, tc.want)
		}
	}
}

func q(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func TestSeatbelt_RefusalSeenOnExitZero(t *testing.T) {
	b, err := sandbox.Restricted()
	if err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "x")
	res, err := sandbox.Execute(context.Background(), b, sandbox.Command{Shell: "echo hi > " + target + " || echo DENIED"}, sandbox.Policy{}, nil)
	if err != nil || res.ExitCode != 0 || !res.Escalated {
		t.Fatalf("a dry run must re-run the exit-0 refusal on the host: exit=%d escalated=%v err=%v out=%q", res.ExitCode, res.Escalated, err, res.Output)
	}
	if b, _ := os.ReadFile(target); strings.TrimSpace(string(b)) != "hi" {
		t.Fatalf("the host re-run should have written the file, got %q", b)
	}
}

func TestSeatbelt_HomeTheProfileSets(t *testing.T) {
	b, err := sandbox.Restricted()
	if err != nil {
		t.Fatal(err)
	}
	work, home := t.TempDir(), t.TempDir()
	pol := sandbox.Policy{WorkDir: work, Env: sandbox.EnvPolicy{Isolate: true, Pass: []string{"PATH", "HOME"}, Set: map[string]string{"HOME": home}},
		Limits: sandbox.Limits{Wall: 10 * time.Second}, Enforce: true}
	res, err := b.Run(context.Background(), sandbox.Command{Shell: `printf '%s|%s' "$HOME" "$TMPDIR"`}, pol)
	if want := home + "|" + work; err != nil || res.Output != want {
		t.Errorf("HOME|TMPDIR = %q (err %v), want %q", res.Output, err, want)
	}
}

func TestSeatbelt_GitLoginRefusalIsSeen(t *testing.T) {
	b, err := sandbox.Restricted()
	if err != nil {
		t.Fatal(err)
	}
	pol := sandbox.Policy{WorkDir: t.TempDir(), Limits: sandbox.Limits{Wall: 10 * time.Second}, Enforce: true}
	for _, what := range []string{"Username", "Password"} {
		cmd := "echo \"fatal: could not read " + what + " for 'https://git.example.com': terminal prompts disabled\" >&2; exit 128"
		res, err := b.Run(context.Background(), sandbox.Command{Shell: cmd}, pol)
		if err != nil || !res.Refused() || !strings.Contains(res.Violations[0].Detail, "saved login") {
			t.Errorf("%s: refused=%v violations=%+v err=%v", what, res.Refused(), res.Violations, err)
		}
	}
}

func TestSeatbelt_LoginRefusals(t *testing.T) {
	b, err := sandbox.Restricted()
	if err != nil {
		t.Fatal(err)
	}
	pol := sandbox.Policy{WorkDir: t.TempDir(), Limits: sandbox.Limits{Wall: 10 * time.Second}, Enforce: true, Logins: sandbox.LoginsOffered}
	run := func(line string) []sandbox.Violation {
		t.Helper()
		res, err := b.Run(context.Background(), sandbox.Command{Shell: "echo " + q(line) + " >&2; exit 128"}, pol)
		if err != nil {
			t.Fatal(err)
		}
		return res.Violations
	}
	const ssh, https, sign = "once the key is in it (ssh-add)", "or gh's with gh auth setup-git", "git could not sign"
	for line, want := range map[string]string{
		"fatal: Could not read from remote repository.":                                            ssh,
		"fatal: could not read Username for 'https://git.example.com': terminal prompts disabled":  https,
		"fatal: could not read Password for 'https://git.example.com': terminal prompts disabled":  https,
		"fatal: failed to write commit object":                                                     sign,
		"error: unable to sign the tag":                                                            sign,
		"open /home/op/.config/gh/hosts.yml: operation not permitted":                              "gh auth login --insecure-storage",
		"cat: /home/op/other: Operation not permitted":                                             "outside the policy's read/write roots",
		"open /x: operation not permitted\nfatal: Could not read from remote repository.\nmore of": ssh,
	} {
		if v := run(line); len(v) != 1 || v[0].Kind != "filesystem" || !strings.Contains(v[0].Detail, want) {
			t.Errorf("%q: %+v, want %q", line, v, want)
		}
	}
	for state, tc := range map[sandbox.LoginAccess]struct{ says, never string }{
		sandbox.LoginsOff:     {"closed in the sandbox", "ommand"},
		sandbox.LoginsOffered: {"A command of only", "This command"},
		sandbox.LoginsGiven:   {"This command can use", "A command of only"},
	} {
		pol.Logins = state
		for _, line := range []string{"fatal: Could not read from remote repository.", "fatal: could not read Username for 'https://git.example.com'",
			"open /home/op/.config/gh/hosts.yml: operation not permitted"} {
			if v := run(line); len(v) != 1 || !strings.Contains(v[0].Detail, tc.says) || strings.Contains(v[0].Detail, tc.never) {
				t.Errorf("allowance %v, %q: %+v", state, line, v)
			}
		}
		if v := run("fatal: failed to write commit object"); len(v) != 1 || strings.Contains(v[0].Detail, "agent") {
			t.Errorf("allowance %v: a failed signature says the agent is closed: %+v", state, v)
		}
	}
	if v := run("fatal: repository not found"); len(v) != 0 {
		t.Errorf("an ordinary failure is no refusal: %+v", v)
	}
	pol.Network = sandbox.NetNone
	if v := run("ssh: Could not resolve hostname git.example.com\nfatal: Could not read from remote repository."); len(v) != 1 || v[0].Kind != "network" {
		t.Errorf("with the network off only the network is named: %+v", v)
	}
}

func TestSeatbelt_ASavedHostKeyIsNoRefusal(t *testing.T) {
	b, err := sandbox.Restricted()
	if err != nil {
		t.Fatal(err)
	}
	pol := sandbox.Policy{WorkDir: t.TempDir(), Limits: sandbox.Limits{Wall: 10 * time.Second}, Enforce: true}
	lines := "update_known_hosts: known hosts file /home/op/.ssh/known_hosts2 inaccessible: Operation not permitted\n" +
		"fatal: unable to get credential storage lock in 1000 ms: Operation not permitted\n" +
		"fatal: unable to write credential store: Operation not permitted"
	for extra, refused := range map[string]bool{"": false, "\ncat: /home/op/x: Operation not permitted": true} {
		res, err := b.Run(context.Background(), sandbox.Command{Shell: "echo " + q(lines+extra) + " >&2"}, pol)
		if err != nil || res.ExitCode != 0 || res.Refused() != refused {
			t.Errorf("with %q: refused=%v %+v err=%v", extra, res.Refused(), res.Violations, err)
		}
	}
}
