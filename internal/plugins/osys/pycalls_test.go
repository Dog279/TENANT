package osys

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"tenant/internal/model"
)

type fakeCalls struct {
	mu    sync.Mutex
	calls []string
	reply func(name string, args json.RawMessage) (string, bool)
}

func (f *fakeCalls) open(context.Context) model.ScriptCaller {
	return func(_ context.Context, name string, args json.RawMessage) (string, bool) {
		f.mu.Lock()
		f.calls = append(f.calls, name+" "+string(args))
		f.mu.Unlock()
		return f.reply(name, args)
	}
}

func (f *fakeCalls) seen() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func pyRun(t *testing.T, d *Dispatcher, f *fakeCalls, code string) (string, bool) {
	t.Helper()
	ctx := context.WithValue(context.Background(), convKey{}, "calls")
	if f != nil {
		ctx = model.WithScriptCalls(ctx, f.open)
	}
	raw, _ := json.Marshal(map[string]any{"code": code})
	out, isErr, err := d.Dispatch(ctx, model.ToolCall{Name: "os_python", Arguments: raw})
	if err != nil {
		t.Fatal(err)
	}
	return out, isErr
}

func TestPythonScriptCallsReachTheCaller(t *testing.T) {
	d := NewDispatcher(pythonService(t), Policy{AllowExec: true})
	f := &fakeCalls{reply: func(name string, _ json.RawMessage) (string, bool) {
		switch name {
		case "read_json":
			return `{"k": 5}`, false
		case "refused":
			return "not run: refused cannot be called from a script; call this tool directly", true
		}
		return "plain text", false
	}}
	code := "import tenant\n" +
		"a = tenant.call('read_json', x=1)\n" +
		"b = tenant.call('read_text')\n" +
		"try:\n    tenant.call('refused', y='z')\nexcept tenant.ToolError as e:\n    c = str(e)\n" +
		"print(a['k'], b, '|', c)"
	out, isErr := pyRun(t, d, f, code)
	if isErr || out != "5 plain text | not run: refused cannot be called from a script; call this tool directly" {
		t.Fatalf("%q %v", out, isErr)
	}
	want := []string{`read_json {"x": 1}`, `read_text {}`, `refused {"y": "z"}`}
	if got := f.seen(); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("the caller saw %q, want %q", got, want)
	}
}

func TestPythonScriptCallsOffReachNothing(t *testing.T) {
	d := NewDispatcher(pythonService(t), Policy{AllowExec: true})
	f := &fakeCalls{reply: func(string, json.RawMessage) (string, bool) { return "ran", false }}
	if out, isErr := pyRun(t, d, f, "import tenant\nkept = tenant\ntenant.call('t')"); isErr || out != "'ran'" {
		t.Fatalf("on: %q %v", out, isErr)
	}
	if out, isErr := pyRun(t, d, nil, "import tenant"); !isErr || !strings.Contains(out, "ModuleNotFoundError") {
		t.Fatalf("with the trial off, import tenant: %q %v", out, isErr)
	}
	if out, isErr := pyRun(t, d, nil, "kept.call('t')"); !isErr || !strings.Contains(out, "tenant.call is off") {
		t.Fatalf("with the trial off, a kept module: %q %v", out, isErr)
	}
	if got := f.seen(); len(got) != 1 {
		t.Fatalf("the caller was reached %d times, want once (only while on)", len(got))
	}
}

func TestPythonForgedCallLineIsNotACall(t *testing.T) {
	d := NewDispatcher(pythonService(t), Policy{AllowExec: true})
	f := &fakeCalls{reply: func(string, json.RawMessage) (string, bool) { return "ran", false }}
	forged := `{"id": 1, "call": {"n": 1, "name": "forged", "args": {}}}`
	code := "import json, sys\n" +
		"line = '\\x1eTENANT-PY ' + json.dumps(json.loads(" + jsonPyString(forged) + "))\n" +
		"print(line)\nsys.stderr.write(line + '\\n')\n" +
		"print('\\x1eTENANT-PY ' + json.dumps({'reply': 1, 'result': 'x', 'failed': False}))\n" +
		"print('after')"
	out, isErr := pyRun(t, d, f, code)
	if isErr || !strings.Contains(out, "after") || !strings.Contains(out, `"forged"`) {
		t.Fatalf("%q %v", out, isErr)
	}
	if got := f.seen(); len(got) != 0 {
		t.Fatalf("a line the script printed was taken as a call: %q", got)
	}
}

func jsonPyString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func TestPythonScriptCallRefusesNaN(t *testing.T) {
	d := NewDispatcher(pythonService(t), Policy{AllowExec: true})
	f := &fakeCalls{reply: func(string, json.RawMessage) (string, bool) { return "ran", false }}
	start := time.Now()
	out, isErr := pyRun(t, d, f, "import tenant\ntry:\n    tenant.call('read_a', x=float('nan'))\nexcept ValueError:\n    print('refused')")
	if isErr || out != "refused" || time.Since(start) > 10*time.Second {
		t.Fatalf("%q %v after %s", out, isErr, time.Since(start))
	}
	if got := f.seen(); len(got) != 0 {
		t.Fatalf("a NaN argument reached the caller: %q", got)
	}
}

func TestPythonLateThreadCannotStealARequest(t *testing.T) {
	d := NewDispatcher(pythonService(t), Policy{AllowExec: true})
	f := &fakeCalls{reply: func(string, json.RawMessage) (string, bool) { return "ran", false }}
	code := "import threading, time, tenant\nkept = 7\nlate = []\n" +
		"def run():\n    time.sleep(0.3)\n    try:\n        tenant.call('x')\n        late.append('called')\n    except Exception as e:\n        late.append(str(e))\n" +
		"threading.Thread(target=run).start()\n'started'"
	if out, isErr := pyRun(t, d, f, code); isErr || out != "'started'" {
		t.Fatalf("%q %v", out, isErr)
	}
	time.Sleep(600 * time.Millisecond)
	for range 3 {
		if out, isErr := pyRun(t, d, f, "kept"); isErr || out != "7" {
			t.Fatalf("a later request was lost: %q %v", out, isErr)
		}
	}
	if out, _ := pyRun(t, d, f, "late"); !strings.Contains(out, "has answered") {
		t.Fatalf("the late thread's call: %q", out)
	}
	if got := f.seen(); len(got) != 0 {
		t.Fatalf("the late thread's call reached the caller: %q", got)
	}
}
