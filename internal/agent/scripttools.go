package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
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
	scriptTool       = "tool_script"
	scriptGate       = "script_tools"
	scriptMark       = "[from a script] "
	scriptCallLimit  = 50
	scriptStubTokens = 1500
	scriptStubChars  = scriptStubTokens * toolResultCharsPerToken
)

var scriptNever = []string{scriptTool, loadToolName, toolSearchName, "ui_render"}

func IsScriptCall(id string) bool { return strings.Contains(id, ".script-") }

func scriptMay(name string) bool {
	return !slices.Contains(scriptNever, name)
}

func ScriptDetail(ctx context.Context, detail string) string {
	if FromScript(ctx) && !strings.HasPrefix(detail, scriptMark) {
		return scriptMark + detail
	}
	return detail
}

func AskNote(ctx context.Context) string { return model.AskNote(ctx) }

func KeptNote(ctx context.Context) string { return model.KeptNote(ctx) }

func (a *Agent) EgressBlocked() int64 { return a.egressBlocked.Load() }

type fromScriptKey struct{}

func MarkFromScript(ctx context.Context) context.Context {
	return context.WithValue(model.MarkScriptCall(ctx), fromScriptKey{}, true)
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
	ctx = event.WithToolCall(ctx, call.ID)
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
	if a.cfg.StaysInternal != nil && a.cfg.StaysInternal(call) {
		return admission{flow: Flow{results: a.infoFlow.quotedByArgs(leaving)}}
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
		why := fmt.Sprintf("blocked: %s arguments contain %s data from %s and outbound egress was not approved", call.Name, label.Sensitivity, label.Provenance)
		span.AddTool(runtrace.ToolCall{ID: call.ID, Name: call.Name, Host: callHost(call), Arguments: string(call.Arguments), Result: why, Outcome: "denied", Via: via})
		return admission{blocked: &ToolCallResult{Call: call, IsError: true, Result: why}}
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
	ctx = event.WithToolCall(ctx, br.Call.ID)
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
	span.AddTool(runtrace.ToolCall{ID: br.Call.ID, Name: br.Call.Name, Host: host, Arguments: string(br.Call.Arguments), Result: text, Outcome: outcome, Via: via, TookMS: br.Duration.Milliseconds()})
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

func (a *Agent) logNotRun(ctx context.Context, iter int, call model.ToolCall, via string) {
	kv := []any{"agent", a.cfg.AgentID, "iter", iter, "tool", call.Name, "duration", time.Duration(0)}
	if via != "" {
		kv = append(kv, "via", via)
	}
	if host := callHost(call); host != "" {
		kv = append(kv, "host", host)
	}
	ToolFailed.Log(a.ev(event.WithToolCall(ctx, call.ID)), kv...)
}

func (a *Agent) feedBlocked(ctx context.Context, iter int, br ToolCallResult, profile model.Profile) {
	a.logNotRun(ctx, iter, br.Call, "")
	a.feedToolResult(ctx, br, profile.ToolResultCap(), a.canReadOn(profile))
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
	if !profile.AllowsTool(scriptGate) {
		return ctx, nil
	}
	h := &scriptHost{a: a, iter: iter, span: span, profile: profile}
	all := a.cfg.Tools.All()
	names := make(map[string]bool, len(all)+len(scriptNever))
	for _, n := range scriptNever {
		names[n] = false
	}
	for _, t := range all {
		names[t.Name] = len(t.Returns) > 0
	}
	return model.WithScriptCalls(ctx, h.open, names), h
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
	if !scriptMay(name) {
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
	a.emit(Event{Kind: EventToolResult, Iter: h.iter, Tool: br.Call.Name, Host: callHost(br.Call), ToolCallID: br.Call.ID, Result: br.Result, IsErr: true})
	a.logNotRun(ctx, h.iter, br.Call, viaScript)
	br.NotRun = true
	r.keep(ctx, br)
	return br.Result, true
}

func (r *scriptRun) keep(ctx context.Context, br ToolCallResult) {
	a := r.host.a
	a.archiveEvent(ctx, archive.Event{
		Timestamp: time.Now().UTC(), AgentID: a.cfg.AgentID, SessionID: a.SessionID(), Role: "tool",
		Metadata: map[string]any{"via": viaScript, "script_of": r.parent, "tool": br.Call.Name, "arguments": string(br.Call.Arguments)},
		ToolResult: &archive.ToolResult{CallID: br.Call.ID, Content: resultText(br), IsError: br.IsError || br.Err != nil,
			Labels: append([]model.InfoFlowLabel(nil), br.Labels...), Read: a.archivedRead(br)},
	})
	r.host.mu.Lock()
	r.host.done = append(r.host.done, br)
	r.host.mu.Unlock()
}

func (a *Agent) scriptStubs(tools []model.ToolSpec, profile model.Profile) []model.ToolSpec {
	if !profile.AllowsTool(scriptGate) {
		return tools
	}
	for i, t := range tools {
		if t.Name == scriptTool {
			note := scriptCallNote(a.cfg.Tools.All(), profile)
			if note == "" {
				return tools
			}
			out := append([]model.ToolSpec(nil), tools...)
			out[i].Description = t.Description + "\n\n" + note
			return out
		}
	}
	return tools
}

func scriptCallNote(all []model.ToolSpec, profile model.Profile) string {
	var b strings.Builder
	for _, t := range all {
		if len(t.Returns) == 0 || !scriptMay(t.Name) || (t.Gate != "" && !profile.AllowsTool(t.Gate)) {
			continue
		}
		stub := "\n" + scriptStub(t)
		if b.Len()+len(stub) > scriptStubChars {
			break
		}
		b.WriteString(stub)
	}
	if b.Len() == 0 {
		return ""
	}
	return "Except these, which return dicts and lists:" + b.String()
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
		return stub + " -> " + pyType(t.Returns)
	}
	return stub + " -> text"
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
