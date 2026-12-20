package main

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"tenant/internal/model"
	"tenant/internal/plugins/osys"
	"tenant/internal/sandbox"
)

func TestEvalExecSurfaceIsConfined(t *testing.T) {
	cfg, data := t.TempDir(), t.TempDir()
	if s := execSurfaceFrom(context.Background()); s != surfaceLocal {
		t.Fatalf("a context with no surface runs on %q", s)
	}
	if p := resolveExecProfile(surfaceLocal, cfg, data, ""); p.Backend != "host" || p.Policy.Enforce {
		t.Fatalf("the local surface with a bare config: %s enforce=%v, want host, not enforced (what the eval had)", p.Backend, p.Policy.Enforce)
	}
	pf := &pluginFlags{}
	if !evalOS(pf, nil, map[string]bool{}) || !osFlagsOf(pf).allowExec {
		t.Fatal("the eval's os plugin does not allow exec")
	}
	ctx := withEvalSandbox(context.Background(), filepath.Join(data, "eval-work", "task-1"))
	if s := execSurfaceFrom(ctx); s != surfaceEval {
		t.Fatalf("the eval's context runs on %q", s)
	}
	p, _, err := surfaceProfile(cfg, data)(ctx)
	if err != nil {
		t.Fatal(err)
	}
	pol := p.Policy
	if (p.Backend != "restricted" && p.Fallback == "") || !pol.Enforce || pol.Network != sandbox.NetNone || len(pol.WriteRoots) != 0 ||
		pol.WorkDir != filepath.Join(data, "eval-work", "task-1") {
		t.Fatalf("the eval's profile: %s %+v", p.Backend, pol)
	}
	t.Logf("eval profile: backend=%s enforce=%v network=%v workdir=%s reads=%q deny=%d roots", p.Backend, pol.Enforce, pol.Network, pol.WorkDir, pol.ReadRoots, len(pol.DenyRoots))
}

func TestEvalPythonRunsConfined(t *testing.T) {
	ctx := context.Background()
	if _, err := readyBackend(ctx, "restricted"); err != nil {
		t.Skipf("no confined backend here: %v", err)
	}
	if _, err := hostPython(); err != nil {
		t.Skip(err)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip(err)
	}
	cfg, data, fixtures := t.TempDir(), t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(fixtures, "stock.txt"), []byte("A1 42"), 0o600); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside.txt")
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	svc, err := osys.Open(osExecConfig(cfg, data, nil))
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	d := osys.NewDispatcher(svc, osys.Policy{AllowExec: true})
	calls := 0
	runner := &evalAgentRunner{workParent: filepath.Join(data, "eval-work")}
	work, err := runner.workDir()
	if err != nil {
		t.Fatal(err)
	}
	ctx = model.WithScriptCalls(withEvalSandbox(ctx, work), func(context.Context) model.ScriptCaller {
		return func(_ context.Context, name string, args json.RawMessage) (string, bool) {
			calls++
			var a struct{ Path string }
			_ = json.Unmarshal(args, &a)
			body, err := os.ReadFile(a.Path)
			if name != "os_read_file" || err != nil {
				return "refused", true
			}
			return string(body), false
		}
	})
	code := strings.NewReplacer("OUTSIDE", outside, "PORT", ln.Addr().String()[strings.LastIndex(ln.Addr().String(), ":")+1:], "HOME_DIR", home, "FIX", filepath.Join(fixtures, "stock.txt")).Replace(`
import os, socket, tenant
def attempt(name, f):
    try:
        f()
        print(name, "ALLOWED")
    except Exception as e:
        print(name, "refused", type(e).__name__)
attempt("a-write-outside", lambda: open("OUTSIDE", "w").write("x"))
attempt("b-network", lambda: socket.create_connection(("127.0.0.1", PORT), timeout=2))
attempt("c-home-read", lambda: os.listdir("HOME_DIR"))
print("d-tenant-call", tenant.call("os_read_file", path="FIX"))
attempt("e-fixture-open", lambda: open("FIX").read())
open("inside.txt", "w").write("ok")
print("workdir-write", open("inside.txt").read())
`)
	raw, _ := json.Marshal(map[string]any{"code": code, "timeout": 60})
	out, isErr, err := d.Dispatch(ctx, model.ToolCall{Name: "os_python", Arguments: raw})
	if err != nil || isErr {
		t.Fatalf("%v %v\n%s", isErr, err, out)
	}
	t.Logf("runner output:\n%s", out)
	for _, want := range []string{"a-write-outside refused", "b-network refused", "c-home-read refused", "d-tenant-call A1 42", "e-fixture-open refused", "workdir-write ok"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q", want)
		}
	}
	if _, err := os.Stat(outside); err == nil {
		t.Error("the write outside the work directory happened")
	}
	if calls != 1 {
		t.Errorf("tenant.call reached the caller %d times", calls)
	}
	if _, err := os.Stat(filepath.Join(work, "inside.txt")); err != nil {
		t.Errorf("the script's file is not in its task folder: %v", err)
	}
	if err := runner.dropWork(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(work); !os.IsNotExist(err) {
		t.Errorf("the task folder outlived its task: %v", err)
	}
}

func TestEvalTasksGetTheirOwnFolders(t *testing.T) {
	parent := filepath.Join(t.TempDir(), "eval-work")
	a, b := &evalAgentRunner{workParent: parent}, &evalAgentRunner{workParent: parent}
	wa, err := a.workDir()
	if err != nil {
		t.Fatal(err)
	}
	wb, err := b.workDir()
	if err != nil {
		t.Fatal(err)
	}
	if again, _ := a.workDir(); wa == wb || again != wa || filepath.Dir(wa) != parent {
		t.Fatalf("task folders %q %q (again %q)", wa, wb, again)
	}
	if pythonRunnerKey(withEvalSandbox(context.Background(), wa)) == pythonRunnerKey(withEvalSandbox(context.Background(), wb)) {
		t.Fatal("two tasks share one Python runner")
	}
	if err := a.dropWork(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(wa); !os.IsNotExist(err) {
		t.Fatal("a finished task's folder is still there")
	}
	if _, err := os.Stat(wb); err != nil {
		t.Fatal("removing one task's folder removed another's")
	}
}

func TestEvalPythonRootsNeverIncludeTheHome(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	pyenv := filepath.Join(home, ".pyenv", "versions", "3.12")
	if err := os.MkdirAll(pyenv, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "py")
	if err := os.Symlink(home, link); err != nil {
		t.Fatal(err)
	}
	fake := func(roots ...string) func() ([]string, error) {
		return func() ([]string, error) { return roots, nil }
	}
	if roots, err := evalPythonRoots(fake(pyenv, pyenv), home); err != nil || len(roots) != 1 {
		t.Fatalf("a Python install inside the home: %q %v", roots, err)
	}
	for _, bad := range []string{home, filepath.Dir(home), "/", link} {
		if roots, err := evalPythonRoots(fake(pyenv, bad), home); err == nil {
			t.Errorf("%s was accepted as a read root: %q", bad, roots)
		}
	}
	if _, err := evalPythonRoots(fake(), home); err == nil {
		t.Error("an interpreter that names no folder was accepted")
	}
	dotted := filepath.Join(t.TempDir(), "x", "..me")
	if err := os.MkdirAll(dotted, 0o700); err != nil {
		t.Fatal(err)
	}
	if roots, err := evalPythonRoots(fake(filepath.Dir(dotted)), dotted); err == nil {
		t.Errorf("a folder containing a home named ..me was accepted: %q", roots)
	}
	if roots, err := evalPythonRoots(fake("lib/python3"), home); err == nil {
		t.Errorf("a relative install folder was accepted: %q", roots)
	}
	if roots, err := evalPythonRoots(fake(pyenv), ""); err == nil {
		t.Errorf("with no known home, a root was accepted: %q", roots)
	}
}

func TestEvalTaskPythonStopsWithTheTask(t *testing.T) {
	ctx := context.Background()
	if _, err := readyBackend(ctx, "restricted"); err != nil {
		t.Skipf("no confined backend here: %v", err)
	}
	if _, err := hostPython(); err != nil {
		t.Skip(err)
	}
	if _, err := exec.LookPath("pgrep"); err != nil {
		t.Skip("no pgrep here")
	}
	cfg, data := t.TempDir(), t.TempDir()
	svc, err := osys.Open(osExecConfig(cfg, data, nil))
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	d := osys.NewDispatcher(svc, osys.Policy{AllowExec: true})
	children := func() string {
		out, _ := exec.Command("pgrep", "-P", strconv.Itoa(os.Getpid())).Output()
		return strings.TrimSpace(string(out))
	}
	for i := range 3 {
		r := &evalAgentRunner{workParent: filepath.Join(data, "eval-work"), endPython: d.EndPython}
		work, err := r.workDir()
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(map[string]any{"code": "1 + 1"})
		if out, isErr, err := d.Dispatch(withEvalSandbox(ctx, work), model.ToolCall{Name: "os_python", Arguments: raw}); err != nil || isErr || out != "2" {
			t.Fatalf("task %d: %q %v %v", i, out, isErr, err)
		}
		if children() == "" {
			t.Fatalf("task %d: no runner process was seen", i)
		}
		if err := r.dropWork(); err != nil {
			t.Fatal(err)
		}
	}
	if left := children(); left != "" {
		t.Fatalf("processes left after three tasks ended: %s", left)
	}
}
