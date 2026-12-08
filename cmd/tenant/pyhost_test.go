package main

// pyhost_test.go: os_python on the host (TEN-584), as the agent uses it: the
// dispatcher, the runner started under a host-side exec profile with this
// machine's own Python. The container sandbox's is pyrunner_live_test.go.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"tenant/internal/model"
	"tenant/internal/plugins/osys"
	"tenant/internal/sandbox"
)

// The first candidate found and not ruled out is taken, with what follows its
// name kept: a Windows whose python and python3 are App Installer's stand-ins
// gets the launcher's Python.
func TestPickPython(t *testing.T) {
	found := map[string]string{"python": "/apps/python", "py": "/win/py"}
	look := func(name string) (string, error) {
		if p, ok := found[name]; ok {
			return p, nil
		}
		return "", errors.New("not found")
	}
	candidates := [][]string{{"python3"}, {"python"}, {"py", "-3"}}
	none := func(string) bool { return false }
	if got := pickPython(candidates, look, none); !slices.Equal(got, []string{"/apps/python"}) {
		t.Errorf("the first one found: %v", got)
	}
	standIn := func(p string) bool { return p == "/apps/python" }
	if got := pickPython(candidates, look, standIn); !slices.Equal(got, []string{"/win/py", "-3"}) {
		t.Errorf("a stand-in was not passed over for the launcher: %v", got)
	}
	if got := pickPython(candidates, look, func(string) bool { return true }); got != nil {
		t.Errorf("nothing is Python, and yet: %v", got)
	}
}

// The runner keeps its variables, and it ends whole (TEN-575): when the
// service closes, as at Tenant's shutdown, a process the code started ends
// with it. A closed runner ends by itself, since its input has closed, so
// nothing has to kill it, and what it started is ended as it goes: on Windows
// by the Job Object it started in, on the host and on a surface that caps its
// commands; elsewhere by a kill of its process group before the runner is
// reaped (groupEnd in internal/sandbox/host_unix.go).
func TestPythonRunnerOnTheHostEndsWhole(t *testing.T) {
	if _, err := hostPython(); err != nil {
		t.Skip("no Python on this machine")
	}
	backends := []string{"host"}
	if runtime.GOOS == "windows" {
		backends = append(backends, "jobobject")
	}
	for _, backend := range backends {
		t.Run(backend, func(t *testing.T) {
			p := execProfile{Backend: backend, Policy: sandbox.Policy{WorkDir: t.TempDir()}}
			start := profilePython(func(context.Context) (execProfile, string, error) { return p, "local", nil })
			var runner osys.Proc
			svc, err := osys.Open(osys.Config{PythonKey: pythonRunnerKey,
				Python: func(ctx context.Context, stderr io.Writer) (osys.Proc, error) {
					proc, err := start(ctx, stderr)
					runner = proc
					return proc, err
				}})
			if err != nil {
				t.Fatal(err)
			}
			closed := false
			t.Cleanup(func() {
				if !closed {
					svc.Close()
				}
			})
			d := osys.NewDispatcher(svc, osys.Policy{AllowExec: true})
			call := func(code string) string {
				t.Helper()
				raw, _ := json.Marshal(map[string]any{"code": code, "timeout": 60})
				out, isErr, err := d.Dispatch(context.Background(), model.ToolCall{Name: "os_python", Arguments: raw})
				if err != nil || isErr {
					t.Fatalf("os_python %q: %q %v", code, out, err)
				}
				return out
			}
			// The code starts a process of its own that writes to a file for
			// as long as it lives, a minute at most.
			beat := filepath.Join(t.TempDir(), "beat")
			call(fmt.Sprintf(`import subprocess, sys
x = 41
ticker = "import sys, time\nfor _ in range(1200):\n    open(sys.argv[1], 'a').write('x')\n    time.sleep(0.05)"
child = subprocess.Popen([sys.executable, "-c", ticker, %q])`, filepath.ToSlash(beat)))
			if out := call("x + 1"); out != "42" {
				t.Fatalf("the variables did not live on: %q", out)
			}
			size := func() int64 {
				fi, err := os.Stat(beat)
				if err != nil {
					return 0
				}
				return fi.Size()
			}
			grows := func(within time.Duration) bool {
				was := size()
				for deadline := time.Now().Add(within); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
					if size() > was {
						return true
					}
				}
				return false
			}
			if !grows(10 * time.Second) {
				t.Fatal("the process the code started is not running")
			}
			svc.Close()
			closed = true
			select {
			case <-runner.Done():
			case <-time.After(10 * time.Second):
				t.Fatal("the runner outlived the service")
			}
			// A write already under way may land; after that the file is still.
			time.Sleep(300 * time.Millisecond)
			if grows(time.Second) {
				t.Fatal("the process the code started outlived the runner")
			}
		})
	}
}
