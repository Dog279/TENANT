package script

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"tenant/internal/agent"
	"tenant/internal/logs/event/eventtest"
	"tenant/internal/model"
)

func testRunner(t *testing.T, arg string, limit time.Duration) runner {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return runner{exe: exe, arg: arg, limit: limit}
}

func noChildLeft(t *testing.T, goroutines int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for runtime.NumGoroutine() > goroutines && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if n := runtime.NumGoroutine(); n > goroutines {
		t.Errorf("%d goroutines after the run, %d before", n, goroutines)
	}
	if runtime.GOOS == "windows" {
		return
	}
	out, err := exec.Command("pgrep", "-P", itoa(os.Getpid())).Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return
	}
	if err != nil {
		t.Skipf("pgrep: %v", err)
	}
	t.Errorf("a child process is left: %s", out)
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func stoppedReasons(rec *eventtest.Recorder) []string {
	var out []string
	for _, e := range rec.Events() {
		if e.Provider != agent.ScriptRunnerStopped.Spec().Provider || e.ID != agent.ScriptRunnerStopped.Spec().ID {
			continue
		}
		for _, f := range e.Data {
			if f.Key == "reason" {
				out = append(out, f.Value.(string))
			}
		}
	}
	return out
}

func TestARealRunnerRunsAScript(t *testing.T) {
	before := runtime.NumGoroutine()
	f := &fakeTools{reply: func(context.Context, string, json.RawMessage) (string, bool) { return `[1, 2, 3]`, false }}
	got, err := testRunner(t, RunnerArg, time.Minute).run(context.Background(), "t = 0\nfor n in os_list_dir(path='.'):\n    t += n\nprint(t)", map[string]bool{"os_list_dir": true}, f.call)
	if err != nil || got.Output != "6" || got.Error != "" {
		t.Fatalf("%+v %v", got, err)
	}
	noChildLeft(t, before)
}

func TestTheMemoryWatchdogStopsTheRunner(t *testing.T) {
	for _, code := range []string{
		"x = [0] * (1 << 26)\nprint(len(x))",
		"s = 'x'\nwhile True:\n    s = s + s",
		"for i in range(40):\n    s = 'y' * (100 << 20)\nprint('done')",
	} {
		rec := eventtest.Capture(t)
		before := runtime.NumGoroutine()
		got, err := testRunner(t, RunnerArg, time.Minute).run(context.Background(), code, nil, (&fakeTools{}).call)
		if err != nil || got.Kind != KindMemory || got.Error != memoryText {
			t.Fatalf("%q: %+v %v", code, got, err)
		}
		if text, failed := got.text(); !failed || !strings.Contains(text, "1 GB in total") || !strings.Contains(text, "smaller pieces") || !strings.Contains(text, "collect lines in a list") {
			t.Fatalf("the tool's result: %q", text)
		}
		if r := stoppedReasons(rec); len(r) != 1 || r[0] != "memory limit" {
			t.Fatalf("logged %q", r)
		}
		noChildLeft(t, before)
	}
}

func TestAScriptUnderTheAllocationLimitFinishes(t *testing.T) {
	got, err := testRunner(t, RunnerArg, time.Minute).run(context.Background(), "s = 'y' * (300 << 20)\nt = [0] * (1 << 20)\nprint(len(s) + len(t))", nil, (&fakeTools{}).call)
	if err != nil || got.Kind != "" || got.Output != "315621376" {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestTheTimeLimitStopsALoop(t *testing.T) {
	rec := eventtest.Capture(t)
	before := runtime.NumGoroutine()
	f := &fakeTools{}
	_, err := testRunner(t, RunnerArg, 300*time.Millisecond).run(context.Background(), "started()\nwhile True:\n    pass", plain("started"), f.call)
	if err == nil || !strings.Contains(err.Error(), "ran longer than 300ms, not counting time in tool calls") || f.seen() != "started {}" {
		t.Fatalf("%v, calls %q", err, f.seen())
	}
	if r := stoppedReasons(rec); len(r) != 1 || r[0] != "time limit" {
		t.Fatalf("logged %q", r)
	}
	noChildLeft(t, before)
}

func TestTheStepLimitIsLogged(t *testing.T) {
	rec := eventtest.Capture(t)
	got, err := testRunner(t, "__script-steps", time.Minute).run(context.Background(), "while True:\n    pass", nil, (&fakeTools{}).call)
	want := "the script ran more than 10000 steps and was stopped: does a loop never end?"
	if err != nil || got.Kind != KindSteps || got.Error != want {
		t.Fatalf("%+v %v", got, err)
	}
	if text, failed := got.text(); !failed || text != ErrorMark+want {
		t.Fatalf("the tool's result: %q", text)
	}
	if r := stoppedReasons(rec); len(r) != 1 || r[0] != "step limit" {
		t.Fatalf("logged %q", r)
	}
}

func TestTheClockRestartsAfterACall(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	f := &fakeTools{reply: func(context.Context, string, json.RawMessage) (string, bool) {
		time.Sleep(600 * time.Millisecond)
		return "ok", false
	}}
	_, err := testRunner(t, RunnerArg, 300*time.Millisecond).run(ctx, "slow()\nwhile True:\n    pass", plain("slow"), f.call)
	if err == nil || !strings.Contains(err.Error(), "ran longer than 300ms, not counting time in tool calls") {
		t.Fatalf("a loop after a slow call was not stopped by the limit: %v", err)
	}
}

func TestTheClockAddsUpTheTimeBetweenCalls(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var first time.Time
	f := &fakeTools{reply: func(context.Context, string, json.RawMessage) (string, bool) {
		if first.IsZero() {
			first = time.Now()
		}
		if time.Since(first) > 5*time.Second {
			return "stop", false
		}
		return "go", false
	}}
	code := "while tick() == 'go':\n    for i in range(20000):\n        pass\nprint('finished')"
	got, err := testRunner(t, RunnerArg, 300*time.Millisecond).run(ctx, code, plain("tick"), f.call)
	if err == nil || !strings.Contains(err.Error(), "ran longer than 300ms, not counting time in tool calls") {
		t.Fatalf("5 s of looping between quick calls, with 300 ms of its own: %+v %v", got, err)
	}
}

func TestACallLineAfterTheStopIsNotAnswered(t *testing.T) {
	ctx, cancel := context.WithCancelCause(context.Background())
	cancel(errTimeLimit)
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	go func() {
		dec := json.NewDecoder(inR)
		_ = dec.Decode(&request{})
		_, _ = io.WriteString(outW, `{"call":{"n":1,"name":"write","args":{}}}`+"\n")
		_ = outW.Close()
		_ = dec.Decode(&reply{})
	}()
	f := &fakeTools{}
	_, err := talk(ctx, inW, outR, request{}, f.answer)
	if !errors.Is(err, errTimeLimit) || f.seen() != "" {
		t.Fatalf("%v, calls %q", err, f.seen())
	}
}

func TestATimedOutScriptNamesTheCallsThatRan(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeTools{}
	ctx := model.WithScriptCalls(context.Background(), func(context.Context) model.ScriptCaller { return f.call }, plain("write"))
	out, isErr, _ := (Dispatcher{Exe: exe, Limit: 300 * time.Millisecond}).Dispatch(ctx, model.ToolCall{Name: ToolName, Arguments: json.RawMessage(`{"code":"write(n=1)\nwhile True:\n    pass"}`)})
	if !isErr || !strings.Contains(out, "ran longer than 300ms") || !strings.HasSuffix(out, "\nCalls that ran before it stopped, not undone: write ×1.") {
		t.Fatalf("%q", out)
	}
}

func TestTimeInAToolCallDoesNotCount(t *testing.T) {
	f := &fakeTools{reply: func(context.Context, string, json.RawMessage) (string, bool) {
		time.Sleep(1500 * time.Millisecond)
		return "ok", false
	}}
	got, err := testRunner(t, RunnerArg, time.Second).run(context.Background(), "print(slow())", plain("slow"), f.call)
	if err != nil || got.Output != "ok" {
		t.Fatalf("a script waiting 1.5 s in a tool, with 1 s of its own: %+v %v", got, err)
	}
}

func TestCancelStopsTheRunner(t *testing.T) {
	rec := eventtest.Capture(t)
	before := runtime.NumGoroutine()
	ctx, cancel := context.WithCancel(context.Background())
	f := &fakeTools{reply: func(context.Context, string, json.RawMessage) (string, bool) {
		cancel()
		return "ok", false
	}}
	_, err := testRunner(t, RunnerArg, time.Minute).run(ctx, "started()\nwhile True:\n    pass", plain("started"), f.call)
	if err == nil || !strings.Contains(err.Error(), "the script was stopped: context canceled") || f.seen() != "started {}" {
		t.Fatalf("%v, calls %q", err, f.seen())
	}
	if r := stoppedReasons(rec); len(r) != 0 {
		t.Fatalf("a cancel is not a runner failure, logged %q", r)
	}
	noChildLeft(t, before)
}

func TestARunnerThatEndsWithoutAnAnswerIsAnError(t *testing.T) {
	rec := eventtest.Capture(t)
	before := runtime.NumGoroutine()
	_, err := testRunner(t, "__script-crash", time.Minute).run(context.Background(), "print(1)", nil, (&fakeTools{}).call)
	if err == nil || !strings.Contains(err.Error(), "runner ended without an answer") || !strings.Contains(err.Error(), "panic: the runner broke") {
		t.Fatalf("%v", err)
	}
	if r := stoppedReasons(rec); len(r) != 1 || r[0] != "crash" {
		t.Fatalf("logged %q", r)
	}
	noChildLeft(t, before)
}

func TestTheRunnerGetsAnEmptyEnvironment(t *testing.T) {
	t.Setenv("TENANT_SCRIPT_SECRET", "s3cret")
	_, err := testRunner(t, "__script-env", time.Minute).run(context.Background(), "print(1)", nil, (&fakeTools{}).call)
	if err == nil || !strings.Contains(err.Error(), "env:") {
		t.Fatalf("%v", err)
	}
	env := err.Error()[strings.Index(err.Error(), "env:"):]
	if runtime.GOOS != "windows" && env != "env: []" || strings.Contains(env, "s3cret") {
		t.Fatalf("the runner's environment: %s", env)
	}
}

func TestTheToolNeedsAScriptCaller(t *testing.T) {
	call := model.ToolCall{Name: ToolName, Arguments: json.RawMessage(`{"code":"print(1)"}`)}
	if out, isErr, err := (Dispatcher{}).Dispatch(context.Background(), call); err != nil || !isErr || !strings.Contains(out, "tool_script is off") {
		t.Fatalf("%q %v %v", out, isErr, err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeTools{}
	ctx := model.WithScriptCalls(context.Background(), func(context.Context) model.ScriptCaller { return f.call }, plain("ping"))
	out, isErr, err := (Dispatcher{Exe: exe}).Dispatch(ctx, model.ToolCall{Name: ToolName, Arguments: json.RawMessage(`{"code":"print(ping(n=1))"}`)})
	if err != nil || isErr || out != "ok" || f.seen() != `ping {"n":1}` {
		t.Fatalf("%q %v %v, calls %q", out, isErr, err, f.seen())
	}
	out, isErr, _ = (Dispatcher{Exe: exe}).Dispatch(ctx, model.ToolCall{Name: ToolName, Arguments: json.RawMessage(`{"code":"x = 1"}`)})
	if isErr || !strings.Contains(out, "printed nothing") {
		t.Fatalf("%q %v", out, isErr)
	}
}

func fakeChild(t *testing.T, lines ...string) (*final, *fakeTools, error) {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	go func() {
		dec := json.NewDecoder(inR)
		var req request
		_ = dec.Decode(&req)
		for _, l := range lines {
			if _, err := io.WriteString(outW, l+"\n"); err != nil {
				return
			}
			if strings.HasPrefix(l, `{"call"`) {
				var r reply
				_ = dec.Decode(&r)
				b, _ := json.Marshal(r)
				_, _ = io.WriteString(outW, `{"done":{"output":`+strconv.Quote(string(b))+`}}`+"\n")
			}
		}
		_ = outW.Close()
	}()
	f := &fakeTools{}
	done, err := talk(context.Background(), inW, outR, request{}, f.answer)
	_ = inW.Close()
	_ = outR.Close()
	return done, f, err
}

func TestTheParentRefusesLargeArgumentsFromTheRunner(t *testing.T) {
	big := `{"call":{"n":1,"name":"t","args":{"x":"` + strings.Repeat("y", ArgsCap) + `"}}}`
	done, f, err := fakeChild(t, big)
	if err != nil || done == nil || !strings.Contains(done.Output, "at most 64 KiB") || !strings.Contains(done.Output, `"failed":true`) || f.seen() != "" {
		t.Fatalf("%+v %v, calls %q", done, err, f.seen())
	}
}

func TestALineOverTheCapIsAClearError(t *testing.T) {
	_, _, err := fakeChild(t, `{"done":{"output":"`+strings.Repeat("y", lineCap)+`"}}`)
	if !errors.Is(err, errLineTooLong) {
		t.Fatalf("%v", err)
	}
	if got := stopped(context.Background(), 0, time.Minute, nil, errors.Join(err, errors.New("exit 1")), ""); got.Error() != errLineTooLong.Error() {
		t.Fatalf("the model is told %q", got)
	}
}

func TestOnLinuxTheRunnerIsTheRunningImage(t *testing.T) {
	exe, err := executable()
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "linux" && exe != "/proc/self/exe" {
		t.Fatalf("on Linux the runner is %s", exe)
	}
	if runtime.GOOS != "linux" && exe == "/proc/self/exe" {
		t.Fatalf("off Linux the runner is %s", exe)
	}
}

func TestAStoppedScriptNamesTheCallsThatRan(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeTools{reply: func(_ context.Context, name string, _ json.RawMessage) (string, bool) {
		if name == "broken" {
			return "disk full", true
		}
		return "ok", false
	}}
	ctx := model.WithScriptCalls(context.Background(), func(context.Context) model.ScriptCaller { return f.call }, plain("write", "note", "broken"))
	code := `{"code":"for i in range(3):\n    write(n=i)\nnote()\nbroken()\nwrite(n=9)"}`
	out, isErr, _ := (Dispatcher{Exe: exe}).Dispatch(ctx, model.ToolCall{Name: ToolName, Arguments: json.RawMessage(code)})
	if !isErr || !strings.HasSuffix(out, "\nCalls that ran before it stopped, not undone: write ×3, note ×1.") || !strings.Contains(out, "disk full") {
		t.Fatalf("%q", out)
	}
	out, _, _ = (Dispatcher{Exe: exe}).Dispatch(ctx, model.ToolCall{Name: ToolName, Arguments: json.RawMessage(`{"code":"write(n=1)\nprint('fine')"}`)})
	if out != "fine" {
		t.Fatalf("a script that finished: %q", out)
	}
}

func TestATimerThatFiredBeforeThePauseStopsTheCall(t *testing.T) {
	ctx, cancel := context.WithCancelCause(context.Background())
	clk := startClock(time.Hour, func() {})
	defer clk.t.Stop()
	cancel(errTimeLimit)
	f := &fakeTools{}
	_, failed, err := (&tally{}).answering(clk, f.call)(ctx, &callLine{N: 1, Name: "write"})
	if !failed || !errors.Is(err, errTimeLimit) || f.seen() != "" {
		t.Fatalf("%v %v, calls %q", failed, err, f.seen())
	}
}
