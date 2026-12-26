package osys

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type taskKey struct{}

type task struct {
	conversation string
	confined     bool
}

func (k task) ctx() context.Context { return context.WithValue(context.Background(), taskKey{}, k) }

type sandboxedProc struct{ *fakeProc }

func (sandboxedProc) Confined() bool { return true }

type foreignRig struct {
	t             *testing.T
	svc           *Service
	d             *Dispatcher
	procs         []*fakeProc
	asks, records []string
}

func newForeignRig(t *testing.T) *foreignRig {
	r := &foreignRig{t: t}
	svc, err := Open(Config{
		ProcDir: filepath.Join(realDir(t), "proc"),
		Starter: func(ctx context.Context, _ string, _ io.Writer) (Proc, error) {
			f := newFakeProc(3000 + len(r.procs))
			r.procs = append(r.procs, f)
			if k, _ := ctx.Value(taskKey{}).(task); k.confined {
				return sandboxedProc{f}, nil
			}
			return f, nil
		},
		Caller: func(ctx context.Context) (string, bool) {
			k, _ := ctx.Value(taskKey{}).(task)
			return k.conversation, k.confined
		}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.Close)
	r.svc = svc
	r.d = NewDispatcher(svc, Policy{
		Confirm: func(_ context.Context, _, detail string) bool { r.asks = append(r.asks, detail); return true },
		OnProcess: func(_ context.Context, asked string, p *ForeignProcess) {
			r.records = append(r.records, asked+"|"+p.ID)
		}})
	return r
}

func (r *foreignRig) start(k task) string {
	r.t.Helper()
	said, err := r.svc.Background(k.ctx(), "sh")
	if err != nil {
		r.t.Fatal(err)
	}
	id := strings.Fields(said)[1]
	r.procs[len(r.procs)-1].say("OUTPUT-OF-IT\n")
	for range 200 {
		if b, _ := os.ReadFile(r.logOf(id)); len(b) > 0 {
			return id
		}
		time.Sleep(5 * time.Millisecond)
	}
	r.t.Fatal("the process wrote nothing to its log")
	return ""
}

func (r *foreignRig) logOf(id string) string { return filepath.Join(r.svc.procDir, id+".log") }

func (r *foreignRig) do(k task, tool string, args map[string]any) (string, bool) {
	r.t.Helper()
	out, isErr, err := r.d.Dispatch(k.ctx(), call(tool, args))
	if err != nil {
		r.t.Fatal(err)
	}
	return out, isErr
}

func TestAConfinedTaskReachesNoForeignProcessOutside(t *testing.T) {
	r := newForeignRig(t)
	id := r.start(task{"one", false})
	proc := r.procs[0]
	for _, k := range []task{{"two", true}, {"", true}} {
		if out, _ := r.do(k, "os_process", map[string]any{"action": "list"}); out != "no background processes" {
			t.Errorf("%+v: list shows it: %q", k, out)
		}
		for _, action := range []string{"log", "wait", "kill", "write"} {
			r.records = nil
			out, isErr := r.do(k, "os_process", map[string]any{"action": action, "id": id, "input": "TYPED", "timeout": 1})
			if !isErr || !strings.Contains(out, "started outside the sandbox by another conversation") || strings.Contains(out, "OUTPUT-OF-IT") {
				t.Errorf("%+v: %s: %q", k, action, out)
			}
			if len(r.records) != 1 || r.records[0] != "os_process "+action+" "+id+"|"+id {
				t.Errorf("%+v: %s is recorded as %q", k, action, r.records)
			}
		}
		r.records = nil
		if out, isErr := r.do(k, "os_read_file", map[string]any{"path": r.logOf(id)}); !isErr || strings.Contains(out, "OUTPUT-OF-IT") || len(r.records) != 1 {
			t.Errorf("%+v: its log was read as a file: %q, recorded %q", k, out, r.records)
		}
		if out, isErr := r.do(k, "os_read_image", map[string]any{"path": r.logOf(id)}); !isErr || !strings.Contains(out, "started outside") {
			t.Errorf("%+v: its log was read as an image: %q", k, out)
		}
	}
	if len(r.asks) != 0 || proc.stdin.Len() != 0 || proc.killed {
		t.Errorf("asked %q, typed %q, killed %v", r.asks, proc.stdin, proc.killed)
	}
}

func TestEveryProcessCallOfTheServiceChecksItsCaller(t *testing.T) {
	r := newForeignRig(t)
	id := r.start(task{"one", false})
	ctx := task{"two", true}.ctx()
	for name, use := range map[string]func() (string, error){
		"log":   func() (string, error) { return r.svc.ProcessLog(ctx, id, 0, 0) },
		"wait":  func() (string, error) { return r.svc.ProcessWait(ctx, id, time.Millisecond) },
		"write": func() (string, error) { return r.svc.ProcessWrite(ctx, id, "x") },
		"kill":  func() (string, error) { return r.svc.ProcessKill(ctx, id) },
	} {
		var far *ForeignProcess
		if out, err := use(); out != "" || !errors.As(err, &far) {
			t.Errorf("%s: %q %v", name, out, err)
		}
	}
}

func TestTwoTasksWithoutAConversationAreNotTheSame(t *testing.T) {
	r := newForeignRig(t)
	id := r.start(task{"", false})
	if out, isErr := r.do(task{"", true}, "os_process", map[string]any{"action": "log", "id": id}); !isErr {
		t.Errorf("a confined task with no conversation read it: %q", out)
	}
}

func TestALeftOverProcessLogStaysClosedToAConfinedTask(t *testing.T) {
	r := newForeignRig(t)
	r.start(task{"one", false})
	left := r.logOf("0a0a0a")
	if err := os.WriteFile(left, []byte("OUTPUT-OF-IT"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, isErr := r.do(task{"two", true}, "os_read_file", map[string]any{"path": left}); !isErr || strings.Contains(out, "OUTPUT-OF-IT") {
		t.Errorf("a log from before a restart was read: %q", out)
	}
	if out, isErr := r.do(task{"two", false}, "os_read_file", map[string]any{"path": left}); isErr {
		t.Errorf("a task on the host lost it: %q", out)
	}
}

func TestWhoKeepsTheReachOfABackgroundProcess(t *testing.T) {
	for name, c := range map[string]struct{ starts, uses task }{
		"another conversation on the host":      {task{"one", false}, task{"two", false}},
		"its own conversation, now confined":    {task{"one", false}, task{"one", true}},
		"a confined one, from a confined task":  {task{"one", true}, task{"two", true}},
		"a confined one, from a task on a host": {task{"one", true}, task{"two", false}},
	} {
		t.Run(name, func(t *testing.T) {
			r := newForeignRig(t)
			id := r.start(c.starts)
			if out, _ := r.do(c.uses, "os_process", map[string]any{"action": "list"}); !strings.Contains(out, id) {
				t.Errorf("list: %q", out)
			}
			if out, isErr := r.do(c.uses, "os_read_file", map[string]any{"path": r.logOf(id)}); isErr || !strings.Contains(out, "OUTPUT-OF-IT") {
				t.Errorf("its log as a file: %q", out)
			}
			for _, action := range []string{"log", "write", "kill", "wait"} {
				if out, isErr := r.do(c.uses, "os_process", map[string]any{"action": action, "id": id, "input": "x"}); isErr {
					t.Errorf("%s: %q", action, out)
				}
			}
			if len(r.asks) != 2 || len(r.records) != 0 {
				t.Errorf("asked %q, recorded %q", r.asks, r.records)
			}
		})
	}
}
