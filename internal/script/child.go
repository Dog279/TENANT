package script

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"runtime"
	"runtime/debug"
	"runtime/metrics"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	starjson "go.starlark.net/lib/json"
	starmath "go.starlark.net/lib/math"
	"go.starlark.net/starlark"
	"go.starlark.net/syntax"
)

const (
	RunnerArg    = "__script-runner"
	KindLanguage = "language"
	KindMemory   = "memory"

	maxSteps   = 500_000_000
	memLimit   = 512 << 20
	hardLimit  = 1 << 30
	collectAt  = 256 << 20
	stackLimit = 256 << 20
	ArgsCap    = 64 << 10
	printCap   = 256 << 10
	errorCap   = 2 << 10
	memoryText = "the script used more than 512 MB of memory and was stopped"
)

type request struct {
	Code  string          `json:"code"`
	Tools map[string]bool `json:"tools"`
}

type callLine struct {
	N    int             `json:"n"`
	Name string          `json:"name"`
	Args json.RawMessage `json:"args"`
}

type final struct {
	Output string `json:"output"`
	Error  string `json:"error,omitempty"`
	Kind   string `json:"kind,omitempty"`
}

type line struct {
	Call *callLine `json:"call,omitempty"`
	Done *final    `json:"done,omitempty"`
}

type reply struct {
	Reply  int    `json:"reply"`
	Result string `json:"result"`
	Failed bool   `json:"failed"`
}

type writer struct {
	mu  sync.Mutex
	enc *json.Encoder
}

func (w *writer) send(l line) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.enc.Encode(l)
}

func Serve(in io.Reader, out io.Writer) int {
	debug.SetMaxStack(stackLimit)
	debug.SetGCPercent(-1)
	w := &writer{enc: json.NewEncoder(out)}
	stop := make(chan struct{})
	defer close(stop)
	go watchMemory(stop, w)
	return serve(in, w, maxSteps)
}

func watchMemory(stop <-chan struct{}, w *writer) {
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	busy := make(chan struct{}, 1)
	for {
		select {
		case <-stop:
			return
		case <-tick.C:
		}
		heap := heapMetric("/memory/classes/heap/objects:bytes")
		if heap > hardLimit {
			w.overMemory()
		}
		if heap <= collectAt {
			continue
		}
		select {
		case busy <- struct{}{}:
			go confirmMemory(w, busy)
		default:
		}
	}
}

func confirmMemory(w *writer, busy <-chan struct{}) {
	for range 2 {
		runtime.GC()
		if heapMetric("/gc/heap/live:bytes") <= memLimit {
			<-busy
			return
		}
	}
	w.overMemory()
}

func heapMetric(name string) uint64 {
	sample := []metrics.Sample{{Name: name}}
	metrics.Read(sample)
	return sample[0].Value.Uint64()
}

func (w *writer) overMemory() {
	w.mu.Lock()
	_ = w.enc.Encode(line{Done: &final{Error: memoryText, Kind: KindMemory}})
	os.Exit(3)
}

func serve(in io.Reader, w *writer, steps uint64) int {
	dec := json.NewDecoder(in)
	var req request
	if err := dec.Decode(&req); err != nil {
		_ = w.send(line{Done: &final{Error: "the script runner got no request: " + err.Error()}})
		return 1
	}
	s := &session{dec: dec, w: w}
	done := s.run(req, steps)
	if err := w.send(line{Done: &done}); err != nil {
		return 1
	}
	return 0
}

type session struct {
	dec        *json.Decoder
	w          *writer
	n          int
	out        strings.Builder
	cut        bool
	structured map[string]bool
}

func fileOptions() *syntax.FileOptions {
	return &syntax.FileOptions{Set: true, While: true, TopLevelControl: true, GlobalReassign: true, Recursion: true}
}

func (s *session) run(req request, steps uint64) final {
	s.structured = req.Tools
	pre := s.predeclared(req.Tools)
	_, prog, err := starlark.SourceProgramOptions(fileOptions(), "script", req.Code, pre.Has)
	if err != nil {
		return final{Error: clipError(err.Error()), Kind: KindLanguage}
	}
	thread := &starlark.Thread{Name: "script", Print: s.print}
	thread.SetMaxExecutionSteps(steps)
	_, err = prog.Init(thread, pre)
	out := s.output()
	switch {
	case err == nil:
		return final{Output: out}
	case thread.ExecutionSteps() >= steps:
		return final{Output: out, Error: fmt.Sprintf("the script ran more than %d steps and was stopped: does a loop never end?", steps)}
	}
	var ev *starlark.EvalError
	if errors.As(err, &ev) {
		return final{Output: out, Error: clipError(ev.Backtrace())}
	}
	return final{Output: out, Error: clipError(err.Error())}
}

func clipError(text string) string {
	if len(text) <= errorCap {
		return text
	}
	cut := len(text) - errorCap
	for cut < len(text) && !utf8.RuneStart(text[cut]) {
		cut++
	}
	return "[start cut]\n" + text[cut:]
}

func argsTooLarge(name string, n int) error {
	return fmt.Errorf("the arguments of %s are %d bytes; a tool call from a script takes at most 64 KiB of arguments: pass a path or a smaller value", name, n)
}

func (s *session) print(_ *starlark.Thread, msg string) {
	if s.cut || s.out.Len()+len(msg)+1 > printCap {
		s.cut = true
		return
	}
	s.out.WriteString(msg)
	s.out.WriteByte('\n')
}

func (s *session) output() string {
	out := strings.TrimSuffix(s.out.String(), "\n")
	if s.cut {
		out += "\n[output cut at 256 KiB: print less]"
	}
	return out
}

var identifier = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func (s *session) predeclared(tools map[string]bool) starlark.StringDict {
	pre := starlark.StringDict{"json": starjson.Module, "math": starmath.Module}
	for name := range tools {
		if pre.Has(name) || starlark.Universe.Has(name) || !identifier.MatchString(name) {
			continue
		}
		pre[name] = starlark.NewBuiltin(name, s.callTool)
	}
	return pre
}

func (s *session) callTool(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if len(args) > 0 {
		return nil, fmt.Errorf("pass arguments by name, as %s(name=value, ...)", b.Name())
	}
	dict := starlark.NewDict(len(kwargs))
	for _, kv := range kwargs {
		if _, found, _ := dict.Get(kv[0]); found {
			return nil, fmt.Errorf("%s got the argument %s twice", b.Name(), kv[0])
		}
		if err := dict.SetKey(kv[0], kv[1]); err != nil {
			return nil, err
		}
	}
	raw, err := starlark.Call(thread, starjson.Module.Members["encode"], starlark.Tuple{dict}, nil)
	if err != nil {
		return nil, err
	}
	if n := len(raw.(starlark.String)); n > ArgsCap {
		return nil, argsTooLarge(b.Name(), n)
	}
	result, failed, err := s.ask(b.Name(), string(raw.(starlark.String)))
	if err != nil {
		return nil, err
	}
	if failed {
		return nil, errors.New(result)
	}
	if !s.structured[b.Name()] {
		return starlark.String(result), nil
	}
	if v, err := starlark.Call(thread, starjson.Module.Members["decode"], starlark.Tuple{starlark.String(result)}, nil); err == nil {
		return v, nil
	}
	return starlark.String(result), nil
}

func (s *session) ask(name, args string) (string, bool, error) {
	s.n++
	if err := s.w.send(line{Call: &callLine{N: s.n, Name: name, Args: json.RawMessage(args)}}); err != nil {
		return "", false, fmt.Errorf("the script runner lost Tenant: %w", err)
	}
	var r reply
	if err := s.dec.Decode(&r); err != nil {
		return "", false, fmt.Errorf("the script runner lost Tenant: %w", err)
	}
	if r.Reply != s.n {
		return "", false, fmt.Errorf("the script runner got reply %d to call %d", r.Reply, s.n)
	}
	return r.Result, r.Failed, nil
}
