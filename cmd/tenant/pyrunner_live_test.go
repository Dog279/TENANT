package main

// pyrunner_live_test.go: os_python end to end in the container sandbox
// (TEN-584), the pipeline as the agent uses it: the dispatcher, the gate, the
// runner started under a container exec profile, its supervisor, the engine.
// Gated like the sandbox's live tests on TENANT_SANDBOX_LIVE=1.

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"tenant/internal/model"
	"tenant/internal/plugins/osys"
	"tenant/internal/sandbox"
)

func TestLivePythonRunnerInTheContainer(t *testing.T) {
	if os.Getenv("TENANT_SANDBOX_LIVE") != "1" {
		t.Skip("set TENANT_SANDBOX_LIVE=1 (needs Docker, the built sandbox image and `go generate ./internal/sandbox`)")
	}
	p := execProfile{Backend: "container", Policy: sandbox.Policy{Enforce: true, WorkDir: t.TempDir()}}
	svc, err := osys.Open(osys.Config{
		Python:    profilePython(func(context.Context) (execProfile, string, error) { return p, "local", nil }),
		PythonKey: pythonRunnerKey,
	})
	if err != nil {
		t.Fatal(err)
	}
	d := osys.NewDispatcher(svc, osys.Policy{AllowExec: true})
	call := func(code string) (string, bool) {
		t.Helper()
		raw, _ := json.Marshal(map[string]any{"code": code, "timeout": 120})
		out, isErr, err := d.Dispatch(context.Background(), model.ToolCall{Name: "os_python", Arguments: raw})
		if err != nil {
			t.Fatal(err)
		}
		return out, isErr
	}
	start := time.Now()
	// The image's user, or on a Docker Engine running on this machine itself
	// (where that user cannot write the work folder) the person's own; never
	// root.
	out, isErr := call("import os\nx = 41\nos.getuid()")
	own := runtime.GOOS == "linux" && os.Getuid() > 0 && out == strconv.Itoa(os.Getuid())
	// On a rootless engine it is uid 0 in the container, which is this account
	// and nothing more there: the container's own id map has to say so.
	if runtime.GOOS == "linux" && os.Getuid() > 0 && out == "0" {
		m, _ := call("open('/proc/self/uid_map').read().split()[:3]")
		own = m == "['0', '"+strconv.Itoa(os.Getuid())+"', '1']"
	}
	if isErr || out != "65532" && !own {
		t.Fatalf("the runner is not the sandbox's user: %q %v", out, isErr)
	}
	t.Logf("first call (starts the container): %s", time.Since(start).Round(time.Millisecond))
	start = time.Now()
	if out, isErr := call("x + 1"); isErr || out != "42" {
		t.Fatalf("the variables did not live on: %q %v", out, isErr)
	}
	t.Logf("second call: %s", time.Since(start).Round(time.Millisecond))
	if out, isErr := call("import socket\ns = socket.socket()\ns.settimeout(3)\ns.connect(('1.1.1.1', 53))"); !isErr || !strings.Contains(out, "OSError") && !strings.Contains(out, "unreachable") {
		t.Fatalf("the runner reached the network from a profile with none: %q", out)
	}
	// The host's folders as each system would show them: macOS's, Linux's, and
	// a Windows drive as Docker Desktop would mount it (/mnt/c itself is there: the
	// work folder is mounted under it, and only that).
	if out, _ := call("import os\n[os.path.exists(p) for p in ('/Users', '/home/dylan', '/mnt/c/Windows', '/etc/passwd')]"); out != "[False, False, False, True]" {
		t.Fatalf("the runner sees the host's folders: %q", out)
	}
	if out, isErr := call("open('/etc/tenant-was-here', 'w')"); !isErr || !strings.Contains(out, "Read-only file system") && !strings.Contains(out, "Permission denied") {
		t.Fatalf("the runner wrote outside its work folder: %q", out)
	}
	ps := func() string {
		out, _ := exec.Command("docker", "ps", "--filter", "label=tenant.sandbox=1", "--format", "{{.Names}}").Output()
		return strings.TrimSpace(string(out))
	}
	if ps() == "" {
		t.Fatal("no sandbox container runs while the runner is alive")
	}
	svc.Close() // Tenant shutting down
	deadline := time.Now().Add(15 * time.Second)
	for ps() != "" && time.Now().Before(deadline) {
		time.Sleep(250 * time.Millisecond)
	}
	if left := ps(); left != "" {
		t.Fatalf("the runner's container outlived the service: %s", left)
	}
}
