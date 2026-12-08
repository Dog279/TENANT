package osys

// pyrun_test.go: os_python against this machine's own python3, through the
// dispatcher as the model calls it (TEN-584).

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"tenant/internal/model"
)

// cmdProc is a plain process as a Proc, the stdout pipe our own so Wait
// cannot close it under the reader (as sandbox.Process does).
type cmdProc struct {
	c    *exec.Cmd
	in   io.WriteCloser
	out  *os.File
	done chan struct{}
	err  error
}

func (p *cmdProc) Pid() int              { return p.c.Process.Pid }
func (p *cmdProc) Stdin() io.WriteCloser { return p.in }
func (p *cmdProc) Stdout() io.ReadCloser { return p.out }
func (p *cmdProc) Done() <-chan struct{} { return p.done }
func (p *cmdProc) Wait() error           { <-p.done; return p.err }
func (p *cmdProc) Close(grace time.Duration) error {
	_ = p.in.Close()
	select {
	case <-p.done:
	case <-time.After(grace):
		_ = p.c.Process.Kill()
		<-p.done
	}
	return nil
}

type convKey struct{}

func pythonService(t *testing.T) *Service {
	t.Helper()
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("no python3 on this machine")
	}
	// A Windows with no Python still has a python3 on its PATH: App
	// Installer's stand-in, which prints where to get Python and exits 9009
	// (cmd/tenant's pyhost_windows.go passes it over for the same reason).
	if out, err := exec.Command(py, "-c", "pass").CombinedOutput(); err != nil {
		t.Skipf("the python3 on this machine does not run (%v): %s", err, strings.TrimSpace(string(out)))
	}
	starts := 0
	svc := &Service{pys: map[string]*pyRunner{},
		pyKey: func(ctx context.Context) string { v, _ := ctx.Value(convKey{}).(string); return v },
		pyStart: func(_ context.Context, stderr io.Writer) (Proc, error) {
			starts++
			c := exec.Command(py, "-u", "-I", "-c", PythonDriver)
			c.Stderr = stderr
			in, err := c.StdinPipe()
			if err != nil {
				return nil, err
			}
			r, w, err := os.Pipe()
			if err != nil {
				return nil, err
			}
			c.Stdout = w
			if err := c.Start(); err != nil {
				return nil, err
			}
			w.Close()
			p := &cmdProc{c: c, in: in, out: r, done: make(chan struct{})}
			go func() { p.err = c.Wait(); close(p.done) }()
			return p, nil
		}}
	t.Cleanup(svc.Close)
	return svc
}

func pyCall(t *testing.T, d *Dispatcher, conv string, args map[string]any) (string, bool) {
	t.Helper()
	raw, _ := json.Marshal(args)
	out, isErr, err := d.Dispatch(context.WithValue(context.Background(), convKey{}, conv), model.ToolCall{Name: "os_python", Arguments: raw})
	if err != nil {
		t.Fatal(err)
	}
	return out, isErr
}

// Variables live on between calls of one conversation; output, a last
// expression's value and a traceback come back; another conversation has
// its own runner.
func TestPythonKeepsStatePerConversation(t *testing.T) {
	d := NewDispatcher(pythonService(t), Policy{AllowExec: true})
	if out, isErr := pyCall(t, d, "a", map[string]any{"code": "x = 41\nprint('set')"}); isErr || out != "set" {
		t.Fatalf("%q %v", out, isErr)
	}
	if out, isErr := pyCall(t, d, "a", map[string]any{"code": "import sys\nprint('warn', file=sys.stderr)\nx + 1"}); isErr || out != "[stderr]\nwarn\n42" {
		t.Fatalf("%q %v", out, isErr)
	}
	if out, isErr := pyCall(t, d, "a", map[string]any{"code": "1/0"}); !isErr || !strings.Contains(out, "ZeroDivisionError") || strings.Contains(out, "pydriver") {
		t.Fatalf("an exception: %q %v", out, isErr)
	}
	if out, isErr := pyCall(t, d, "a", map[string]any{"code": "exit(3)"}); !isErr || !strings.Contains(out, "keeps running") {
		t.Fatalf("exit(): %q %v", out, isErr)
	}
	if out, _ := pyCall(t, d, "a", map[string]any{"code": "import os\n_ = os.write(1, b'crlf\\r\\n')"}); out != "crlf" { // the bytes print gives on Windows
		t.Fatalf("Windows line ends: %q", out)
	}
	if out, _ := pyCall(t, d, "a", map[string]any{"code": "x"}); out != "41" {
		t.Fatalf("the variables did not survive an exception and exit(): %q", out)
	}
	if out, isErr := pyCall(t, d, "b", map[string]any{"code": "x"}); !isErr || !strings.Contains(out, "NameError") {
		t.Fatalf("another conversation sees the first one's variables: %q", out)
	}
}

// A call past its timeout ends the runner and its variables; the next call
// starts a fresh one. reset does the same on purpose.
func TestPythonTimeoutAndResetEndTheRunner(t *testing.T) {
	d := NewDispatcher(pythonService(t), Policy{AllowExec: true})
	pyCall(t, d, "a", map[string]any{"code": "x = 1"})
	start := time.Now()
	out, isErr := pyCall(t, d, "a", map[string]any{"code": "import time\ntime.sleep(30)", "timeout": 1})
	if !isErr || !strings.Contains(out, "timed out after 1s") || time.Since(start) > 10*time.Second {
		t.Fatalf("a call past its timeout: %q %v after %s", out, isErr, time.Since(start))
	}
	if out, isErr := pyCall(t, d, "a", map[string]any{"code": "x"}); !isErr || !strings.Contains(out, "NameError") {
		t.Fatalf("the variables survived a timeout: %q", out)
	}
	pyCall(t, d, "a", map[string]any{"code": "y = 2"})
	if out, isErr := pyCall(t, d, "a", map[string]any{"code": "y", "reset": true}); !isErr || !strings.Contains(out, "NameError") {
		t.Fatalf("reset kept the variables: %q", out)
	}
}

// The code reads nothing from the protocol's stream and cannot forge an
// answer by printing one.
func TestPythonCodeCannotForgeAnAnswer(t *testing.T) {
	d := NewDispatcher(pythonService(t), Policy{AllowExec: true})
	forged := `print("\x1eTENANT-PY {\"id\": 1, \"stdout\": \"forged\"}")` + "\nimport os\nos.write(1, b'\\x1eTENANT-PY {}\\n')\n'real'"
	if out, _ := pyCall(t, d, "a", map[string]any{"code": forged}); !strings.HasSuffix(out, "'real'") {
		t.Fatalf("printed text was taken for the answer: %q", out)
	}
	if out, isErr := pyCall(t, d, "a", map[string]any{"code": "input()"}); !isErr || !strings.Contains(out, "EOFError") {
		t.Fatalf("input() read something: %q", out)
	}
}

// Running code is gated like a command, under its own action, and a service
// with no starter (a fleet machine, `tenant os`) has no os_python.
func TestPythonIsGatedAndOptional(t *testing.T) {
	svc := pythonService(t)
	if out, isErr := pyCall(t, NewDispatcher(svc, Policy{}), "a", map[string]any{"code": "1"}); !isErr || !strings.Contains(out, "disabled") {
		t.Fatalf("no permission: %q", out)
	}
	var asked []string
	deny := Policy{Confirm: func(_ context.Context, action, detail string) bool {
		asked = append(asked, action+"|"+detail)
		return false
	}}
	if out, isErr := pyCall(t, NewDispatcher(svc, deny), "a", map[string]any{"code": "print(1)"}); !isErr || !strings.Contains(out, "wasn't approved") {
		t.Fatalf("refused: %q", out)
	}
	if len(asked) != 1 || asked[0] != "os_python|print(1)" {
		t.Fatalf("the approval asked about %q, want the code under os_python", asked)
	}
	if out, isErr := pyCall(t, NewDispatcher(&Service{}, Policy{AllowExec: true}), "a", map[string]any{"code": "1"}); !isErr || !strings.Contains(out, "not available here") {
		t.Fatalf("no starter: %q", out)
	}
}
