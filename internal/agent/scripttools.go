package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"tenant/internal/logs/event"
	"tenant/internal/memory/archive"
	"tenant/internal/model"
	"tenant/internal/runtrace"
)

const (
	viaScript        = "script"
	scriptCallLimit  = 50
	scriptStubTokens = 1500
	scriptStubChars  = scriptStubTokens * toolResultCharsPerToken
)

func ScriptCallable() []string {
	return []string{"os_sysinfo", "os_read_file", "os_list_dir", "os_processes",
		"wiki_list", "wiki_links",
		"recall", "memory_history", SkillReadTool}
}

func IsScriptCall(id string) bool { return strings.Contains(id, ".script-") }

func scriptMay(spec model.ToolSpec, profile model.Profile, also map[string]bool) bool {
	if spec.Gated || (spec.Outbound && !also[spec.Name]) || (spec.Gate != "" && !profile.AllowsTool(spec.Gate)) {
		return false
	}
	if also[spec.Name] {
		return true
	}
	for _, name := range ScriptCallable() {
		if name == spec.Name {
			return true
		}
	}
	return false
}

func (a *Agent) EgressBlocked() int64 { return a.egressBlocked.Load() }

type fromScriptKey struct{}

func MarkFromScript(ctx context.Context) context.Context {
	return context.WithValue(model.WithScriptCalls(ctx, nil), fromScriptKey{}, true)
}

func FromScript(ctx context.Context) bool {
	v, _ := ctx.Value(fromScriptKey{}).(bool)
	return v
}

type admission struct {
	flow    Flow
	invalid error
	blocked *ToolCallResult
	settled *ToolCallResult
}

func (a *Agent) admit(ctx context.Context, span *runtrace.Span, profile model.Profile, call model.ToolCall, via string, first bool) admission {
	if err := validateToolCall(call, a.cfg.Tools); err != nil {
		span.AddTool(runtrace.ToolCall{ID: call.ID, Name: call.Name, Host: callHost(call), Arguments: string(call.Arguments), Result: err.Error(), Outcome: "validation_error", Via: via})
		return admission{invalid: err}
	}
	spec, _ := a.cfg.Tools.Get(call.Name)
	if spec.Gate != "" && !profile.AllowsTool(spec.Gate) {
		span.AddTool(runtrace.ToolCall{ID: call.ID, Name: call.Name, Host: callHost(call), Arguments: string(call.Arguments), Outcome: "denied", Via: via})
		return admission{blocked: &ToolCallResult{Call: call, Result: fmt.Sprintf("%q is not available for the current model.", call.Name), IsError: true}}
	}
	if !spec.Outbound {
		return admission{}
	}
	leaving := outboundPart(call.Arguments, spec.OutboundArgs)
	label, matched := a.infoFlow.match(leaving)
	if !matched {
		return admission{}
	}
	if first {
		if res, refused := askRefusal(a.ev(ctx), a.cfg.Dispatcher, call); refused {
			return admission{settled: &res}
		}
	}
	detail := fmt.Sprintf("%s arguments contain %s data from %s. This check is separate from %s's own permission: it asks whether that data may leave, not whether the tool may run.",
		call.Name, label.Sensitivity, label.Provenance, call.Name)
	if a.cfg.ConfirmSensitiveEgress == nil || !a.cfg.ConfirmSensitiveEgress(ctx, "sensitive_egress", detail) {
		a.egressBlocked.Add(1)
		return admission{blocked: &ToolCallResult{Call: call, IsError: true,
			Result: fmt.Sprintf("blocked: %s arguments contain %s data from %s and outbound egress was not approved", call.Name, label.Sensitivity, label.Provenance)}}
	}
	return admission{flow: Flow{results: a.infoFlow.quotedByArgs(leaving)}}
}

func callFlow(spec model.ToolSpec, ok bool, br ToolCallResult) Flow {
	var t infoFlowTracker
	if ok && br.Err == nil && !br.IsError {
		if spec.ReportsRead {
			t.record(spec.ResultLabels, strings.Join(br.read, "\n"))
		} else {
			t.record(spec.ResultLabels, br.Result)
		}
		t.adopt(br.reported.results)
		return Flow{results: t.recent}
	}
	t.adopt(br.reported.results)
	if ok && spec.ReportsRead {
		t.record(spec.ResultLabels, strings.Join(br.read, "\n"))
	}
	return Flow{results: t.recent}
}

func (a *Agent) settle(ctx context.Context, iter int, span *runtrace.Span, br ToolCallResult, via string) (ToolCallResult, Flow) {
	spec, ok := a.cfg.Tools.Get(br.Call.Name)
	flow := callFlow(spec, ok, br)
	a.infoFlow.adopt(flow.results)
	failed := br.IsError || br.Err != nil
	if ok && !failed {
		br.Labels = append([]model.InfoFlowLabel(nil), spec.ResultLabels...)
	}
	for _, label := range br.reported.Labels() {
		br.Labels = appendLabel(br.Labels, label)
	}
	switch {
	case ok && !failed:
		br.Images = a.saveToolImages(ctx, br)
	case len(br.rawImages) > 0:
		ImageDropped.Log(a.ev(ctx), "agent", a.cfg.AgentID, "tool", br.Call.Name, "err", "the tool call failed")
	}
	outcome, text := "success", resultText(br)
	if failed {
		outcome = "error"
	}
	host := callHost(br.Call)
	span.AddTool(runtrace.ToolCall{ID: br.Call.ID, Name: br.Call.Name, Host: host, Arguments: string(br.Call.Arguments), Result: text, Outcome: outcome, Via: via})
	a.emit(Event{Kind: EventToolResult, Iter: iter, Tool: br.Call.Name, Host: host, ToolCallID: br.Call.ID, Result: text, IsErr: failed, Duration: br.Duration})
	kv := []any{"agent", a.cfg.AgentID, "iter", iter, "tool", br.Call.Name, "duration", br.Duration}
	if host != "" {
		kv = append(kv, "host", host)
	}
	if via != "" {
		kv = append(kv, "via", via)
	}
	if !failed {
		ToolDone.Log(a.ev(ctx), kv...)
		return br, flow
	}
	if br.Err != nil {
		kv = append(kv, "error", br.Err)
	}
	ToolFailed.Log(a.ev(ctx), kv...)
	return br, flow
}

func resultText(br ToolCallResult) string {
	if br.Err != nil && br.Result == "" {
		return br.Err.Error()
	}
	return br.Result
}

type scriptHost struct {
	a       *Agent
	iter    int
	span    *runtrace.Span
	profile model.Profile
	mu      sync.Mutex
	n       int
	done    []ToolCallResult
}

func (a *Agent) withScriptCalls(ctx context.Context, iter int, span *runtrace.Span, profile model.Profile) (context.Context, *scriptHost) {
	if !profile.ScriptTools {
		return ctx, nil
	}
	h := &scriptHost{a: a, iter: iter, span: span, profile: profile}
	return model.WithScriptCalls(ctx, h.open), h
}

func (h *scriptHost) taken() []ToolCallResult {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.done
}

func (h *scriptHost) next() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.n++
	return h.n
}

func (h *scriptHost) open(ctx context.Context) model.ScriptCaller {
	r := &scriptRun{host: h, parent: event.ToolCallOf(ctx)}
	return r.call
}

type scriptRun struct {
	host   *scriptHost
	parent string
}

func (r *scriptRun) call(ctx context.Context, name string, args json.RawMessage) (string, bool) {
	h, a := r.host, r.host.a
	n := h.next()
	call := unstringifyArgs(model.ToolCall{ID: fmt.Sprintf("%s.script-%d", r.parent, n), Name: name, Arguments: args}, a.cfg.Tools)
	if n > scriptCallLimit {
		why := fmt.Sprintf("not run: the scripts of one model step may make at most %d tool calls, and this was call %d", scriptCallLimit, n)
		if n > scriptCallLimit+1 {
			return why, true
		}
		return r.refuse(ctx, call, "not_run", why)
	}
	if spec, ok := a.cfg.Tools.Get(name); ok && !scriptMay(spec, h.profile, a.cfg.ScriptAlso) {
		return r.refuse(ctx, call, "denied", fmt.Sprintf("not run: %s cannot be called from a script; call this tool directly", name))
	}
	sub := MarkFromScript(ctx)
	ad := a.admit(sub, h.span, h.profile, call, viaScript, true)
	switch {
	case ad.invalid != nil:
		return r.noted(ctx, ToolCallResult{Call: call, Result: "tool call validation failed: " + ad.invalid.Error(), IsError: true})
	case ad.blocked != nil:
		return r.noted(ctx, *ad.blocked)
	}
	a.emit(Event{Kind: EventToolCall, Iter: h.iter, Tool: name, Host: callHost(call), ToolCallID: call.ID, Args: string(call.Arguments)})
	br := ToolCallResult{}
	if ad.settled != nil {
		br = *ad.settled
	} else {
		br = dispatchBatch(sub, []model.ToolCall{call}, []Flow{ad.flow}, nil, 1, a.cfg.Dispatcher)[0]
	}
	br, flow := a.settle(sub, h.iter, h.span, br, viaScript)
	ReportFlow(ctx, flow)
	r.keep(ctx, br)
	return resultText(br), br.IsError || br.Err != nil
}

func (r *scriptRun) refuse(ctx context.Context, call model.ToolCall, outcome, why string) (string, bool) {
	r.host.span.AddTool(runtrace.ToolCall{ID: call.ID, Name: call.Name, Host: callHost(call), Arguments: string(call.Arguments), Result: why, Outcome: outcome, Via: viaScript})
	return r.noted(ctx, ToolCallResult{Call: call, Result: why, IsError: true})
}

func (r *scriptRun) noted(ctx context.Context, br ToolCallResult) (string, bool) {
	h, a := r.host, r.host.a
	host := callHost(br.Call)
	a.emit(Event{Kind: EventToolResult, Iter: h.iter, Tool: br.Call.Name, Host: host, ToolCallID: br.Call.ID, Result: br.Result, IsErr: true})
	kv := []any{"agent", a.cfg.AgentID, "iter", h.iter, "tool", br.Call.Name, "duration", time.Duration(0), "via", viaScript}
	if host != "" {
		kv = append(kv, "host", host)
	}
	ToolFailed.Log(a.ev(ctx), kv...)
	br.NotRun = true
	r.keep(ctx, br)
	return br.Result, true
}

func (r *scriptRun) keep(ctx context.Context, br ToolCallResult) {
	a := r.host.a
	a.archiveEvent(ctx, archive.Event{
		Timestamp: time.Now().UTC(), AgentID: a.cfg.AgentID, SessionID: a.cfg.SessionID, Role: "tool",
		Metadata: map[string]any{"via": viaScript, "script_of": r.parent, "tool": br.Call.Name, "arguments": string(br.Call.Arguments)},
		ToolResult: &archive.ToolResult{CallID: br.Call.ID, Content: resultText(br), IsError: br.IsError || br.Err != nil,
			Labels: append([]model.InfoFlowLabel(nil), br.Labels...)},
	})
	r.host.mu.Lock()
	r.host.done = append(r.host.done, br)
	r.host.mu.Unlock()
}

func (a *Agent) scriptStubs(tools []model.ToolSpec, profile model.Profile) []model.ToolSpec {
	if !profile.ScriptTools {
		return tools
	}
	for i, t := range tools {
		if t.Name == "os_python" {
			out := append([]model.ToolSpec(nil), tools...)
			out[i].Description = t.Description + "\n\n" + scriptCallNote(a.cfg.Tools.All(), profile, a.cfg.ScriptAlso)
			return out
		}
	}
	return tools
}

func scriptCallNote(all []model.ToolSpec, profile model.Profile, also map[string]bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "In the code, `import tenant` and `tenant.call(name, **args)` runs one of the tools below and returns its result: parsed JSON when the result is JSON, else text. A refused or failed call raises tenant.ToolError with the tool's error. At most %d calls in one of your steps, across all its scripts; only what the code prints comes back to you. Read files with tenant.call(\"os_read_file\", path=...), not open(): the code's own file access may be confined. Only these read-only tools can be called from code: call any other tool directly.\nCallable tools:", scriptCallLimit)
	var names []string
	for _, t := range all {
		if !scriptMay(t, profile, also) {
			continue
		}
		stub := "\n" + scriptStub(t)
		if len(names) == 0 && b.Len()+len(stub) <= scriptStubChars {
			b.WriteString(stub)
			continue
		}
		names = append(names, t.Name)
	}
	b.WriteString(namesWithin(names, scriptStubChars-b.Len()))
	return b.String()
}

func namesWithin(names []string, room int) string {
	if len(names) == 0 {
		return ""
	}
	line := "\nAlso callable (see each tool's own schema): "
	for i, name := range names {
		rest := fmt.Sprintf(", and %d more", len(names)-i)
		if len(line)+len(name)+2+len(rest) > room {
			if i == 0 {
				return line + fmt.Sprintf("%d tools", len(names))
			}
			return line + rest
		}
		if i > 0 {
			line += ", "
		}
		line += name
	}
	return line
}

func scriptStub(t model.ToolSpec) string {
	var schema struct {
		Required   []string                   `json:"required"`
		Properties map[string]json.RawMessage `json:"properties"`
	}
	_ = json.Unmarshal(t.Parameters, &schema)
	keys := make([]string, 0, len(schema.Properties))
	for k := range schema.Properties {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	required := map[string]bool{}
	for _, k := range schema.Required {
		required[k] = true
	}
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		mark := ""
		if !required[k] {
			mark = "?"
		}
		parts = append(parts, k+mark+": "+pyType(schema.Properties[k]))
	}
	stub := t.Name + "(" + strings.Join(parts, ", ") + ")"
	if len(t.Returns) > 0 {
		stub += " -> " + pyType(t.Returns)
	}
	return stub
}

func pyType(raw json.RawMessage) string {
	var s struct {
		Type       string                     `json:"type"`
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if json.Unmarshal(raw, &s) != nil {
		return "any"
	}
	if s.Type == "object" {
		return objectShape(s.Properties)
	}
	return flatType(s.Type)
}

func objectShape(props map[string]json.RawMessage) string {
	if len(props) == 0 {
		return "dict"
	}
	keys := make([]string, 0, len(props))
	for k := range props {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		var s struct {
			Type string `json:"type"`
		}
		_ = json.Unmarshal(props[k], &s)
		parts = append(parts, fmt.Sprintf("%q: %s", k, flatType(s.Type)))
	}
	return "{" + strings.Join(parts, ", ") + "}"
}

func flatType(t string) string {
	switch t {
	case "string":
		return "str"
	case "integer":
		return "int"
	case "number":
		return "float"
	case "boolean":
		return "bool"
	case "array":
		return "list"
	case "object":
		return "dict"
	}
	return "any"
}
