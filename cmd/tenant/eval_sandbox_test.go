package main

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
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
	ctx := withEvalSandbox(context.Background(), "/fixtures")
	if s := execSurfaceFrom(ctx); s != surfaceEval {
		t.Fatalf("the eval's context runs on %q", s)
	}
	p, _, err := surfaceProfile(cfg, data)(ctx)
	if err != nil {
		t.Fatal(err)
	}
	pol := p.Policy
	if p.Backend != "restricted" || !pol.Enforce || pol.Network != sandbox.NetNone || len(pol.WriteRoots) != 0 ||
		pol.WorkDir != filepath.Join(data, "eval-work") || !strings.Contains(strings.Join(pol.ReadRoots, "\n"), "/fixtures") {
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
	ctx = model.WithScriptCalls(withEvalSandbox(ctx, fixtures), func(context.Context) model.ScriptCaller {
		return func(_ context.Context, name string, _ json.RawMessage) (string, bool) {
			calls++
			return `{"tool": "` + name + `"}`, false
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
print("d-tenant-call", tenant.call("os_read_file", path="x")["tool"])
print("e-fixture-read", open("FIX").read())
open("inside.txt", "w").write("ok")
print("workdir-write", open("inside.txt").read())
`)
	raw, _ := json.Marshal(map[string]any{"code": code, "timeout": 60})
	out, isErr, err := d.Dispatch(ctx, model.ToolCall{Name: "os_python", Arguments: raw})
	if err != nil || isErr {
		t.Fatalf("%v %v\n%s", isErr, err, out)
	}
	t.Logf("runner output:\n%s", out)
	for _, want := range []string{"a-write-outside refused", "b-network refused", "c-home-read refused", "d-tenant-call os_read_file", "e-fixture-read A1 42", "workdir-write ok"} {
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
}
