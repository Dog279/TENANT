package procprotect_test

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"tenant/internal/plugins/web"
	"tenant/internal/procprotect"
	"tenant/internal/sandbox"
	"tenant/internal/secrets"
)

// What Tenant starts must still start, and still work, from a process that
// has called Protect: the agent's commands and a local tool server, on the
// code that runs them (internal/sandbox), and the browser
// (internal/plugins/web). Each test runs itself again as a process that
// calls Protect first, as main does.

const envProtected = "PROCPROTECT_PROTECTED"

// protected reports whether this is the second run, after calling Protect in
// it; the first run starts the second and reports how it went.
func protected(t *testing.T) bool {
	t.Helper()
	if procprotect.Disabled {
		t.Skip("built with -tags debugattach")
	}
	if os.Getenv(envProtected) != "" {
		if m := procprotect.Protect().Missing(); len(m) > 0 {
			t.Fatalf("controls not in force: %+v", m)
		}
		return true
	}
	c := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$", "-test.v")
	c.Env = append(os.Environ(), envProtected+"=1")
	out, err := procprotect.CombinedOutput(c)
	if err != nil || !strings.Contains(string(out), "--- PASS: "+t.Name()) {
		t.Fatalf("in a protected process: %v\n%s", err, out)
	}
	return false
}

func TestAgentCommandsRunFromAProtectedProcess(t *testing.T) {
	if !protected(t) {
		return
	}
	// A command that makes a pipe of its own: on Windows that is what a
	// process started without the user's ordinary token cannot do.
	pipeline, want := "echo hi | cat", "hi"
	backends := []string{"host"}
	if runtime.GOOS == "windows" {
		pipeline = "cmd /c 'echo hi | findstr hi'"
		// The Job Object backend opens the process it started, and its first
		// thread, by id: the restricted access list would refuse both.
		backends = append(backends, "jobobject")
	}
	for _, name := range backends {
		be, err := sandbox.For(name)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		res, err := be.Run(context.Background(), sandbox.Command{Shell: pipeline}, sandbox.Policy{Limits: sandbox.Limits{Wall: time.Minute}})
		if err != nil || res.ExitCode != 0 || strings.TrimSpace(res.Output) != want {
			t.Errorf("%s: Run = %q, exit %d, %v; want %q", name, res.Output, res.ExitCode, err, want)
		}
		// A long-lived process with open pipes, as a local MCP server is.
		p, err := sandbox.Start(context.Background(), be, sandbox.ShellArgv(pipeline), sandbox.Policy{})
		if err != nil {
			t.Errorf("%s: Start: %v", name, err)
			continue
		}
		p.Stdin().Close()
		out, _ := io.ReadAll(p.Stdout())
		if err := p.Wait(); err != nil || strings.TrimSpace(string(out)) != want {
			t.Errorf("%s: Start = %q, %v; want %q", name, out, err, want)
		}
	}
}

// A program installed from the Microsoft Store (an app execution alias: this
// machine's python3, winget) starts from a process that has called Protect,
// and its output comes back. Windows refuses to start one for a process that
// names a token for it once Protect has run, so it goes through the relay
// (relay_windows.go); before that, os_python had no Python to run on a
// machine whose Python is the Store's, and a tool server installed from the
// Store did not start. The test runs whichever such program starts here
// without Protect, so a machine where none does is skipped, not failed.
func TestAStoreProgramStartsFromAProtectedProcess(t *testing.T) {
	const envProgram = "PROCPROTECT_STORE_PROGRAM"
	if runtime.GOOS != "windows" {
		t.Skip("app execution aliases are a Windows thing")
	}
	if os.Getenv(envProtected) == "" {
		argv := storeProgramThatRuns()
		if argv == nil {
			t.Skip("no Microsoft Store program that runs unattended on this machine")
		}
		t.Setenv(envProgram, strings.Join(argv, "\n"))
	}
	if !protected(t) {
		return
	}
	argv := strings.Split(os.Getenv(envProgram), "\n")
	out, err := procprotect.CombinedOutput(exec.Command(argv[0], argv[1:]...))
	if err != nil || !strings.Contains(string(out), "store-program-ran") && !strings.HasPrefix(strings.TrimSpace(string(out)), "v") {
		t.Fatalf("%q from a protected process: %q, %v", argv, out, err)
	}
}

// storeProgramThatRuns is a command line for one of this machine's app
// execution aliases that exits 0 by itself, nil when there is none.
func storeProgramThatRuns() []string {
	apps := filepath.Join(os.Getenv("LOCALAPPDATA"), "Microsoft", "WindowsApps")
	for _, argv := range [][]string{
		{"python3.exe", "-I", "-c", "print('store-program-ran')"},
		{"python.exe", "-I", "-c", "print('store-program-ran')"},
		{"winget.exe", "--version"},
	} {
		argv[0] = filepath.Join(apps, argv[0])
		if _, err := os.Lstat(argv[0]); err != nil {
			continue
		}
		if exec.Command(argv[0], argv[1:]...).Run() == nil {
			return argv
		}
	}
	return nil
}

// Tenant's own secret files: written owner-only, verified, and read back, by
// a process that has called Protect. On Windows the verification asks the
// system whether the user is an administrator, which the system answers by
// copying the process's token: the one right on it the owner must keep.
func TestSecretFilesWorkFromAProtectedProcess(t *testing.T) {
	if !protected(t) {
		return
	}
	path := filepath.Join(t.TempDir(), "secrets", "token.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := secrets.WriteFile(path, []byte(`{"token":"x"}`)); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if p := secrets.Probe(path); !p.Protected {
		t.Errorf("Probe: %+v", p)
	}
	if b, err := secrets.ReadFile(path); err != nil || string(b) != `{"token":"x"}` {
		t.Errorf("ReadFile: %q, %v", b, err)
	}
	if err := secrets.WriteFile(path, []byte(`{"token":"y"}`)); err != nil { // a rewrite replaces the file
		t.Errorf("WriteFile again: %v", err)
	}
}

// Needs a local Chrome or Edge, so it is gated like the browser's own test:
//
//	TENANT_CHROME=1 go test ./internal/procprotect -run TestBrowserStartsFromAProtectedProcess -v
func TestBrowserStartsFromAProtectedProcess(t *testing.T) {
	if os.Getenv("TENANT_CHROME") == "" {
		t.Skip("set TENANT_CHROME=1 to start a real Chrome")
	}
	if !protected(t) {
		return
	}
	// The browser must not outlive this process, however it ends.
	endTreeWithThisProcess(t)
	// NewSession reads Chrome's address from its output, through the pipe,
	// and runs its first commands in it.
	sess, err := web.NewSession(web.Config{Headless: true})
	if err != nil {
		t.Fatalf("start chrome: %v", err)
	}
	t.Cleanup(func() { _ = sess.Close() })
}
