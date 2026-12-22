package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"runtime/debug"
	"sort"
	"strings"
	"sync"
	"tenant/internal/logs/event"
	"time"

	"tenant/internal/model"
)

type ToolRegistry interface {
	Get(name string) (model.ToolSpec, bool)
	Search(ctx context.Context, embedding []float32, k int) ([]model.ToolSpec, error)
	All() []model.ToolSpec
}

type RankingReporter interface {
	RankingStatus() (ranked bool, surfaced, catalog int, reason string, ok bool)
}

type CoreToolLister interface {
	CoreTools() []model.ToolSpec
}

type StaticRegistry struct {
	mu    sync.RWMutex
	tools map[string]model.ToolSpec
	order []string
}

func NewStaticRegistry() *StaticRegistry {
	return &StaticRegistry{tools: make(map[string]model.ToolSpec)}
}

func (r *StaticRegistry) Register(t model.ToolSpec) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.tools[t.Name]; !exists {
		r.order = append(r.order, t.Name)
	}
	r.tools[t.Name] = t
}

func (r *StaticRegistry) Get(name string) (model.ToolSpec, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	t, ok := r.tools[name]
	return t, ok
}

func (r *StaticRegistry) Search(_ context.Context, _ []float32, k int) ([]model.ToolSpec, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if k <= 0 || k > len(r.order) {
		k = len(r.order)
	}
	out := make([]model.ToolSpec, 0, k)
	for i := 0; i < k; i++ {
		out = append(out, r.tools[r.order[i]])
	}
	return out, nil
}

func (r *StaticRegistry) All() []model.ToolSpec {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]model.ToolSpec, 0, len(r.order))
	for _, name := range r.order {
		out = append(out, r.tools[name])
	}
	return out
}

type ToolRefuser interface {
	Refuses(ctx context.Context, call model.ToolCall) (words string, refused bool)
}

func Refusal(ctx context.Context, d ToolDispatcher, call model.ToolCall) (words string, refused bool) {
	if r, ok := d.(ToolRefuser); ok {
		return r.Refuses(ctx, call)
	}
	return "", false
}

func askRefusal(ctx context.Context, d ToolDispatcher, call model.ToolCall) (ToolCallResult, bool) {
	start := time.Now()
	var read []string
	callCtx := model.WithReadSink(event.WithToolCall(ctx, call.ID), func(text string) { read = append(read, text) })
	words, refused := Refusal(callCtx, d, call)
	if !refused {
		return ToolCallResult{}, false
	}
	if words == "" {
		words = fmt.Sprintf("%s was refused by its tool", call.Name)
	}
	return ToolCallResult{Call: call, Result: words, IsError: true, read: read, Duration: time.Since(start).Round(time.Millisecond)}, true
}

type ToolDispatcher interface {
	Dispatch(ctx context.Context, call model.ToolCall) (result string, isError bool, err error)
}

type DispatcherFunc func(ctx context.Context, call model.ToolCall) (string, bool, error)

func (f DispatcherFunc) Dispatch(ctx context.Context, call model.ToolCall) (string, bool, error) {
	return f(ctx, call)
}

func callHost(c model.ToolCall) string {
	if !strings.HasPrefix(c.Name, "fleet_") {
		return ""
	}
	var a struct {
		Host string `json:"host"`
	}
	if json.Unmarshal(c.Arguments, &a) != nil {
		return ""
	}
	h := strings.TrimSpace(a.Host)
	if len(h) > 64 {
		h = strings.ToValidUTF8(h[:64], "")
	}
	return h
}

type ToolCallResult struct {
	Call      model.ToolCall
	Result    string
	IsError   bool
	NotRun    bool
	Err       error
	Duration  time.Duration
	Labels    []model.InfoFlowLabel
	Images    []model.Image
	reported  Flow
	rawImages []rawImage
	read      []string
}

type rawImage struct {
	data []byte
	name string
}

func dispatchBatch(ctx context.Context, calls []model.ToolCall, flows []Flow, settled map[int]ToolCallResult, maxParallel int, d ToolDispatcher) []ToolCallResult {
	if maxParallel < 1 {
		maxParallel = 1
	}
	results := make([]ToolCallResult, len(calls))
	sem := make(chan struct{}, maxParallel)
	var wg sync.WaitGroup
	for i, call := range calls {
		if r, ok := settled[i]; ok {
			results[i] = r
			continue
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(i int, call model.ToolCall) {
			defer wg.Done()
			defer func() { <-sem }()
			start := time.Now()
			defer func() {
				if v := recover(); v != nil {
					ToolPanicked.Log(ctx, "tool", call.Name, "panic", v, "stack", string(debug.Stack()))
					results[i] = ToolCallResult{Call: call, Err: fmt.Errorf("tool %s panicked: %v", call.Name, v)}
				}
				results[i].Duration = time.Since(start).Round(time.Millisecond)
			}()
			report := &flowReport{}
			var imgMu sync.Mutex
			var imgs []rawImage
			var read []string
			callCtx := context.WithValue(event.WithToolCall(ctx, call.ID), flowReportKey{}, report)
			callCtx = model.WithImageSink(callCtx, func(data []byte, name string) {
				imgMu.Lock()
				imgs = append(imgs, rawImage{data: data, name: name})
				imgMu.Unlock()
			})
			callCtx = model.WithReadSink(callCtx, func(text string) {
				imgMu.Lock()
				read = append(read, text)
				imgMu.Unlock()
			})
			if i < len(flows) && !flows[i].Empty() {
				callCtx = context.WithValue(callCtx, dispatchFlowKey{}, flows[i])
			}
			out, isErr, err := d.Dispatch(callCtx, call)
			imgMu.Lock()
			results[i] = ToolCallResult{Call: call, Result: out, IsError: isErr, Err: err, reported: report.get(), rawImages: imgs, read: read}
			imgMu.Unlock()
		}(i, call)
	}
	wg.Wait()
	return results
}

func validateToolCall(call model.ToolCall, reg ToolRegistry) error {
	if call.Name == "" {
		return errors.New("tool call missing name")
	}
	spec, ok := reg.Get(call.Name)
	if !ok {
		return fmt.Errorf("unknown tool %q", call.Name)
	}
	var argMap map[string]any
	if len(call.Arguments) > 0 {
		if err := json.Unmarshal(call.Arguments, &argMap); err != nil {
			return fmt.Errorf("tool %q: arguments are not valid JSON: %w", call.Name, err)
		}
	}
	if len(spec.Parameters) == 0 {
		return nil
	}
	var schema struct {
		Required   []string `json:"required"`
		Properties map[string]struct {
			Type string `json:"type"`
		} `json:"properties"`
	}
	_ = json.Unmarshal(spec.Parameters, &schema)

	sort.Strings(schema.Required)
	for _, r := range schema.Required {
		if _, ok := argMap[r]; !ok {
			return fmt.Errorf("tool %q: missing required argument %q", call.Name, r)
		}
	}
	for name, val := range argMap {
		p, declared := schema.Properties[name]
		if !declared || p.Type == "" || val == nil {
			continue
		}
		if want, got, ok := jsonTypeMismatch(p.Type, val); !ok {
			return fmt.Errorf("tool %q: argument %q should be a %s, got %s", call.Name, name, want, got)
		}
	}
	return nil
}

func unstringifyArgs(call model.ToolCall, reg ToolRegistry) model.ToolCall {
	spec, ok := reg.Get(call.Name)
	if !ok || len(spec.Parameters) == 0 {
		return call
	}
	call = dropEnvelope(call, spec.Parameters)
	var args map[string]any
	var schema struct {
		Properties map[string]struct {
			Type string `json:"type"`
		} `json:"properties"`
	}
	if json.Unmarshal(call.Arguments, &args) != nil || json.Unmarshal(spec.Parameters, &schema) != nil {
		return call
	}
	changed := false
	for name, val := range args {
		s, isStr := val.(string)
		want := schema.Properties[name].Type
		if !isStr || (want != "object" && want != "array") {
			continue
		}
		var v any
		if json.Unmarshal([]byte(s), &v) == nil && jsonKind(v) == want {
			args[name], changed = v, true
		}
	}
	if changed {
		call.Arguments, _ = json.Marshal(args)
	}
	return call
}

func dropEnvelope(call model.ToolCall, parameters json.RawMessage) model.ToolCall {
	var args map[string]json.RawMessage
	var schema struct {
		Properties        map[string]json.RawMessage `json:"properties"`
		PatternProperties map[string]json.RawMessage `json:"patternProperties"`
		Additional        any                        `json:"additionalProperties"`
	}
	if !call.ArgsBesideName || json.Unmarshal(call.Arguments, &args) != nil || json.Unmarshal(parameters, &schema) != nil {
		return call
	}
	_, typeDeclared := schema.Properties["type"]
	if schema.Additional != false || len(schema.PatternProperties) > 0 || typeDeclared || string(args["type"]) != `"function"` {
		return call
	}
	delete(args, "type")
	if _, declared := schema.Properties["id"]; !declared {
		delete(args, "id")
	}
	call.Arguments, _ = json.Marshal(args)
	return call
}

func jsonTypeMismatch(want string, val any) (string, string, bool) {
	got := jsonKind(val)
	switch want {
	case "string":
		return want, got, got == "string"
	case "number":
		return want, got, got == "number"
	case "integer":
		f, isNum := val.(float64)
		return want, got, isNum && f == float64(int64(f))
	case "boolean":
		return want, got, got == "boolean"
	case "object":
		return want, got, got == "object"
	case "array":
		return want, got, got == "array"
	default:
		return want, got, true
	}
}

func jsonKind(v any) string {
	switch v.(type) {
	case string:
		return "string"
	case float64:
		return "number"
	case bool:
		return "boolean"
	case map[string]any:
		return "object"
	case []any:
		return "array"
	case nil:
		return "null"
	default:
		return "unknown"
	}
}
