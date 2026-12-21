package script

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"
)

func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == RunnerArg {
		os.Exit(Serve(os.Stdin, os.Stdout))
	}
	if len(os.Args) == 2 && os.Args[1] == "__script-steps" {
		os.Exit(serve(os.Stdin, newWriter(os.Stdout), 10_000))
	}
	if len(os.Args) == 2 && os.Args[1] == "__script-crash" {
		fmt.Fprintln(os.Stderr, "panic: the runner broke")
		os.Exit(2)
	}
	if len(os.Args) == 2 && os.Args[1] == "__script-env" {
		fmt.Fprintf(os.Stderr, "env: %q\n", os.Environ())
		os.Exit(2)
	}
	os.Exit(m.Run())
}

type fakeTools struct {
	mu    sync.Mutex
	calls []string
	reply func(ctx context.Context, name string, args json.RawMessage) (string, bool)
}

func (f *fakeTools) call(ctx context.Context, name string, args json.RawMessage) (string, bool) {
	f.mu.Lock()
	f.calls = append(f.calls, name+" "+string(args))
	f.mu.Unlock()
	if f.reply == nil {
		return "ok", false
	}
	return f.reply(ctx, name, args)
}

func (f *fakeTools) answer(ctx context.Context, l *callLine) (string, bool, error) {
	result, failed := f.call(ctx, l.Name, l.Args)
	return result, failed, nil
}

func (f *fakeTools) seen() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.calls, "\n")
}

func plain(names ...string) map[string]bool {
	m := map[string]bool{}
	for _, n := range names {
		m[n] = false
	}
	return m
}

func inProcess(t *testing.T, steps uint64, code string, tools map[string]bool, f *fakeTools) final {
	t.Helper()
	if f == nil {
		f = &fakeTools{}
	}
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	exit := make(chan int, 1)
	go func() {
		if steps == 0 {
			steps = maxSteps
		}
		exit <- serve(inR, newWriter(outW), steps)
		_ = outW.Close()
	}()
	done, err := talk(context.Background(), inW, outR, request{Code: code, Tools: tools}, f.answer)
	_ = inW.Close()
	if code := <-exit; code != 0 {
		t.Fatalf("the runner exited %d", code)
	}
	if err != nil {
		t.Fatal(err)
	}
	return *done
}

func TestTheLanguageIsCloseToPython(t *testing.T) {
	code := `
n = 0
while n < 5:
    n += 1
def fib(k):
    return k if k < 2 else fib(k - 1) + fib(k - 2)
seen = set([1, 2, 2, 3])
total = 0
for x in [1, 2, 3]:
    total += x
data = json.decode('{"a": [1, 2]}')
print(n, fib(10), len(seen), total, data["a"][1], math.floor(2.7))
print("%s and {}".format("b") % "a")
`
	got := inProcess(t, 0, code, nil, nil)
	if got.Error != "" || got.Output != "5 55 3 6 2 2\na and b" {
		t.Fatalf("%+v", got)
	}
}

func TestToolCallsRoundTrip(t *testing.T) {
	f := &fakeTools{reply: func(_ context.Context, name string, _ json.RawMessage) (string, bool) {
		if name == "read_json" {
			return `{"rows": [{"k": 5}]}`, false
		}
		return "plain text", false
	}}
	code := "a = read_json(path='/x', n=2, deep={'k': [1, True, None]})\nb = read_text()\nprint(a['rows'][0]['k'], b)"
	got := inProcess(t, 0, code, map[string]bool{"read_json": true, "read_text": false}, f)
	if got.Error != "" || got.Output != "5 plain text" {
		t.Fatalf("%+v", got)
	}
	want := `read_json {"deep":{"k":[1,true,null]},"n":2,"path":"/x"}` + "\nread_text {}"
	if f.seen() != want {
		t.Fatalf("the tools saw\n%s\nwant\n%s", f.seen(), want)
	}
}

func TestAFailedCallStopsTheScriptAndKeepsTheOutput(t *testing.T) {
	f := &fakeTools{reply: func(context.Context, string, json.RawMessage) (string, bool) {
		return "no such file", true
	}}
	got := inProcess(t, 0, "print('before')\nos_read_file(path='/nope')\nprint('after')", plain("os_read_file"), f)
	if got.Output != "before" || !strings.Contains(got.Error, "os_read_file: no such file") || got.Kind != "" {
		t.Fatalf("%+v", got)
	}
	text, failed := got.text()
	if !failed || !strings.HasPrefix(text, "before\n\n") {
		t.Fatalf("the tool's result: %q %v", text, failed)
	}
}

func TestPositionalArgumentsAreRefused(t *testing.T) {
	f := &fakeTools{}
	got := inProcess(t, 0, "os_read_file('/x')", plain("os_read_file"), f)
	if !strings.Contains(got.Error, "pass arguments by name, as os_read_file(name=value, ...)") || f.seen() != "" {
		t.Fatalf("%+v, calls %q", got, f.seen())
	}
}

func TestPrintIsCapped(t *testing.T) {
	got := inProcess(t, 0, "line = 'x' * 1000\nfor i in range(1000):\n    print(line)", nil, nil)
	if got.Error != "" || len(got.Output) > printCap+100 || !strings.HasSuffix(got.Output, "[output cut at 256 KiB: print less]") {
		t.Fatalf("%d bytes, ends %q", len(got.Output), got.Output[len(got.Output)-60:])
	}
}

func TestLanguageErrorsAreReportedAsSuch(t *testing.T) {
	syntaxErr := inProcess(t, 0, "for x in [1]\n    print(x)", nil, nil)
	if syntaxErr.Kind != KindLanguage || !strings.Contains(syntaxErr.Error, "want ':'") {
		t.Fatalf("syntax: %+v", syntaxErr)
	}
	undefined := inProcess(t, 0, "print(nope)", nil, nil)
	if undefined.Kind != KindLanguage || !strings.Contains(undefined.Error, "undefined: nope") {
		t.Fatalf("undefined: %+v", undefined)
	}
	if text, failed := undefined.text(); !failed || !strings.HasPrefix(text, LanguageError) {
		t.Fatalf("the tool's result: %q", text)
	}
	runtime := inProcess(t, 0, "x = {}\nprint(x['k'])", nil, nil)
	if runtime.Kind != "" || !strings.Contains(runtime.Error, "key \"k\" not in dict") || !strings.Contains(runtime.Error, "script:2") {
		t.Fatalf("runtime: %+v", runtime)
	}
}

func TestTheStepLimitStopsALoop(t *testing.T) {
	got := inProcess(t, 10_000, "while True:\n    pass", nil, nil)
	if !strings.Contains(got.Error, "ran more than 10000 steps") || !strings.Contains(got.Error, "does a loop never end?") {
		t.Fatalf("%+v", got)
	}
}

func TestToolNamesThatCannotBeFunctionsAreSkipped(t *testing.T) {
	f := &fakeTools{}
	got := inProcess(t, 0, "print(json.encode([1]), len('ab'))\nfine()", plain("bad-name", "json", "len", "print", "fine"), f)
	if got.Error != "" || got.Output != "[1] 2" || f.seen() != "fine {}" {
		t.Fatalf("%+v, calls %q", got, f.seen())
	}
}

func TestLargeArgumentsAreRefusedInTheRunner(t *testing.T) {
	f := &fakeTools{}
	got := inProcess(t, 0, "os_read_file(path='x' * 70000)", plain("os_read_file"), f)
	if !strings.Contains(got.Error, "at most 64 KiB of arguments: pass a path or a smaller value") || f.seen() != "" {
		t.Fatalf("%+v, calls %q", got, f.seen())
	}
}

func TestADuplicateArgumentIsAnError(t *testing.T) {
	f := &fakeTools{}
	got := inProcess(t, 0, "t(a=1, **{'a': 2})", plain("t"), f)
	if !strings.Contains(got.Error, "t got the argument \"a\" twice") || f.seen() != "" {
		t.Fatalf("%+v, calls %q", got, f.seen())
	}
}

func TestTheWorstCaseOutputFitsTheLine(t *testing.T) {
	got := inProcess(t, 0, "s = '\\x01' * 1000\nfor i in range(300):\n    print(s)", nil, nil)
	if got.Error != "" || !strings.HasSuffix(got.Output, "print less]") {
		t.Fatalf("%d bytes, error %q", len(got.Output), got.Error)
	}
}

func TestClipErrorCutsOnARune(t *testing.T) {
	got := clipError(strings.Repeat("é", errorCap) + "a")
	if !utf8.ValidString(got) || !strings.HasSuffix(got, "éa") {
		t.Fatalf("not valid UTF-8 after the cut: %q", got[:20])
	}
}

func TestOnlyAToolWithAShapeReturnsDecodedJSON(t *testing.T) {
	f := &fakeTools{reply: func(context.Context, string, json.RawMessage) (string, bool) { return "123", false }}
	got := inProcess(t, 0, "a = shaped()\nb = text()\nprint(type(a), type(b), json.decode(b) + 1)", map[string]bool{"shaped": true, "text": false}, f)
	if got.Error != "" || got.Output != "int string 124" {
		t.Fatalf("%+v", got)
	}
	f.reply = func(context.Context, string, json.RawMessage) (string, bool) { return "not {json", false }
	if got := inProcess(t, 0, "print(type(shaped()))", map[string]bool{"shaped": true}, f); got.Output != "string" {
		t.Fatalf("a shaped result that is not JSON: %+v", got)
	}
}

func TestErrorPartKeepsTheErrorAndClips(t *testing.T) {
	text, _ := final{Output: "a\n\nb", Error: strings.Repeat("é", 400)}.text()
	got := ErrorPart(text, 300)
	if !strings.HasPrefix(got, ErrorMark) || utf8.RuneCountInString(got) != 300 || strings.Contains(got, "a\n\nb") {
		t.Fatalf("%q", got[:40])
	}
	if got := ErrorPart("the script ran longer than 2m0s and was stopped", 300); got != "the script ran longer than 2m0s and was stopped" {
		t.Fatalf("%q", got)
	}
}

func TestAngleBracketsCountOnceAgainstTheArgumentCap(t *testing.T) {
	f := &fakeTools{}
	got := inProcess(t, 0, "t(x='<' * 20000)", plain("t"), f)
	if got.Error != "" || len(f.seen()) != len(`t {"x":""}`)+20000 {
		t.Fatalf("%+v, %d bytes reached the tool", got, len(f.seen()))
	}
}

func TestTheRunnerAlwaysHasTwoProcs(t *testing.T) {
	if runnerProcs(1) != 2 || runnerProcs(8) != 8 {
		t.Fatal("the watchdog may share its only P with a long copy")
	}
}

func TestRoundingWithoutAFormatWidth(t *testing.T) {
	got := inProcess(t, 0, "print(str(math.round(221.934 * 100) / 100))", nil, nil)
	if got.Error != "" || got.Output != "221.93" {
		t.Fatalf("%+v", got)
	}
	if got := inProcess(t, 0, "for n in [7, 12]:\n    print((\"00\" + str(n))[-2:])", nil, nil); got.Error != "" || got.Output != "07\n12" {
		t.Fatalf("padding: %+v", got)
	}
	for _, code := range []string{`"%.2f" % 1.5`, `"%05d" % 3`, `"{:.2f}".format(1.5)`} {
		if got := inProcess(t, 0, "print("+code+")", nil, nil); got.Error == "" {
			t.Fatalf("%s works in Starlark after all: %q", code, got.Output)
		}
	}
}

func TestCallReachesAnyToolByName(t *testing.T) {
	f := &fakeTools{}
	got := inProcess(t, 0, "print(call('fleet:host.list', a=1), call('len', b=2), plain_tool(c=3))\ncall('nope')", plain("fleet:host.list", "len", "plain_tool"), f)
	want := "fleet:host.list {\"a\":1}\nlen {\"b\":2}\nplain_tool {\"c\":3}"
	if got.Output != "ok ok ok" || f.seen() != want || !strings.Contains(got.Error, `there is no tool named "nope"`) {
		t.Fatalf("%+v, calls %q", got, f.seen())
	}
	if bad := inProcess(t, 0, "call(1)", nil, nil); !strings.Contains(bad.Error, `call("name", key=value)`) {
		t.Fatalf("%+v", bad)
	}
}
