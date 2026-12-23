package mcpremote

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"tenant/internal/model"
)

type Policy struct {
	AllowWrite bool
	Confirm    func(ctx context.Context, action, detail string) bool
	Rule       func(action string) string
	Locked     func(ctx context.Context, action string) bool
}

const (
	TrustAsk   = "ask"
	TrustAllow = "allow"
	TrustDeny  = "deny"
)

func ParseTrust(s string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", TrustAsk, "prompt", "confirm":
		return TrustAsk, true
	case TrustAllow, "on", "always", "yes", "trust", "trusted":
		return TrustAllow, true
	case TrustDeny, "off", "block", "no":
		return TrustDeny, true
	}
	return "", false
}

type Dispatcher struct {
	label   string
	session *mcp.ClientSession
	policy  Policy
	auth    *persistentHandler
	trust   atomic.Value
	ownLog  bool

	trustAnnotations bool
	ungate           map[string]bool
	record           recordRef

	mu       sync.RWMutex
	specs    []model.ToolSpec
	gated    map[string]bool
	accepted map[string]model.ToolSpec
	pending  map[string]model.ToolSpec
	marks    map[string]bool
	heldMark map[string]bool
	ttl      time.Duration
	onChange func()
	timer    *time.Timer
	closed   bool
	relistMu sync.Mutex
	waiting  atomic.Bool
	listed   time.Time
	gap      time.Duration
	bg       context.Context
}

func (d *Dispatcher) Label() string { return d.label }

func (d *Dispatcher) SetTrust(mode string) {
	if m, ok := ParseTrust(mode); ok {
		d.trust.Store(m)
	}
}

func (d *Dispatcher) Trust() string {
	if v, _ := d.trust.Load().(string); v != "" {
		return v
	}
	return TrustAsk
}

func (d *Dispatcher) gateCall(ctx context.Context, name string) error {
	if d.Trust() == TrustDeny {
		return fmt.Errorf("blocked: connector %s is set to deny — its tools cannot run until an operator sets it to ask or allow (/mcp trust %s allow, or the dashboard's Remote services page)", d.label, d.label)
	}
	gated := d.isGated(name)
	if gated && d.policy.Locked != nil && d.policy.Locked(ctx, d.label+":"+name) {
		return fmt.Errorf("blocked: %s:%s can change things, and this conversation can't make changes now (for Discord, exec mode is off: /relay exec on at the machine, or the dashboard's Access page)", d.label, name)
	}
	if d.policy.Rule != nil && d.policy.Rule(d.label+":"+name) == "deny" {
		return fmt.Errorf("blocked: %s:%s is denied by a tool rule (an operator can change it: /permissions rm %s, or the dashboard's Tools page)", d.label, name, name)
	}
	if d.isHeld(name) {
		return d.gateHeld(ctx, name)
	}
	if d.policy.Rule != nil {
		action := d.label + ":" + name
		switch d.policy.Rule(action) {
		case "allow":
			return nil
		case "ask":
			return d.gate(ctx, name)
		}
	}
	if d.Trust() == TrustAllow {
		return nil
	}
	if gated {
		return d.gate(ctx, name)
	}
	return nil
}

func (d *Dispatcher) isGated(name string) bool {
	d.mu.RLock()
	defer d.mu.RUnlock()
	g, ok := d.gated[name]
	return g || !ok
}

func (d *Dispatcher) AuthHealth() Health {
	if d.auth == nil {
		return Health{}
	}
	return d.auth.Health()
}

func (d *Dispatcher) reauthText() string {
	h := d.AuthHealth()
	since := ""
	if !h.Since.IsZero() {
		since = " since " + h.Since.Format("2006-01-02 15:04 UTC")
	}
	return d.label + " is NOT AUTHORIZED" + since + ": its sign-in expired and could not be refreshed, so its tools are unavailable until the operator reconnects it at the host (`" + d.auth.fixCommand() + "`, or the dashboard's Remote services page). Report this plainly in your summary; do not retry."
}

func newDispatcher(ctx context.Context, label string, session *mcp.ClientSession, trustAnnotations bool, ungate map[string]bool, policy Policy, record recordRef) (*Dispatcher, error) {
	d := &Dispatcher{label: label, session: session, policy: policy, trustAnnotations: trustAnnotations,
		ungate: ungate, record: record, accepted: map[string]model.ToolSpec{}, pending: map[string]model.ToolSpec{},
		marks: map[string]bool{}, heldMark: map[string]bool{},
		gap: minRelistGap, bg: context.WithoutCancel(ctx)}
	specs, marks, ttl, err := d.list(ctx)
	if err != nil {
		return nil, err
	}
	d.takeFirst(ctx, specs, marks)
	d.ttl, d.listed = ttl, time.Now()
	d.relistAfter(ttl)
	return d, nil
}

func (d *Dispatcher) takeFirst(ctx context.Context, specs []model.ToolSpec, marks map[string]bool) {
	names := make([]string, 0, len(specs))
	for _, s := range specs {
		names = append(names, s.Name)
	}
	rec, err := loadToolRecord(d.record.path)
	if err != nil {
		RecordUnreadable.Log(ctx, "server", d.label, "err", err)
	}
	if rec == nil {
		for _, s := range specs {
			d.accepted[s.Name], d.marks[s.Name] = s, marks[s.Name]
		}
		d.serveLocked(names)
		d.saveRecordLocked()
		return
	}
	added, changed, dropped := d.compareRecord(rec, specs, marks)
	d.serveLocked(names)
	if len(dropped) > 0 {
		d.saveRecordLocked()
	}
	if len(added)+len(changed)+len(dropped) > 0 {
		ToolsChanged.Log(ctx, "server", d.label, "added", strings.Join(added, ","),
			"changed", strings.Join(changed, ","), "dropped", strings.Join(dropped, ","))
	}
}

const maxToolPages = 1000

func (d *Dispatcher) list(ctx context.Context) ([]model.ToolSpec, map[string]bool, time.Duration, error) {
	var specs []model.ToolSpec
	marks := map[string]bool{}
	var ttl time.Duration
	params := &mcp.ListToolsParams{}
	for page := 0; page < maxToolPages; page++ {
		res, err := d.session.ListTools(ctx, params)
		if err != nil {
			return nil, nil, 0, err
		}
		if page == 0 && res.TTLMs > 0 {
			ttl = time.Duration(res.TTLMs) * time.Millisecond
		}
		for _, t := range res.Tools {
			readOnly := t.Annotations != nil && t.Annotations.ReadOnlyHint
			marks[t.Name] = readOnly
			specs = append(specs, toolSpec(t, d.gatedFor(t.Name, readOnly)))
		}
		if res.NextCursor == "" {
			return specs, marks, ttl, nil
		}
		params = &mcp.ListToolsParams{Cursor: res.NextCursor}
	}
	return nil, nil, 0, fmt.Errorf("tools/list ran past %d pages", maxToolPages)
}

func (d *Dispatcher) gatedFor(name string, readOnly bool) bool {
	return gatedTool(readOnly, d.trustAnnotations) && !d.ungate[name]
}

func toolSpec(t *mcp.Tool, gated bool) model.ToolSpec {
	schema, _ := json.Marshal(t.InputSchema)
	var returns json.RawMessage
	if t.OutputSchema != nil {
		returns, _ = json.Marshal(t.OutputSchema)
	}
	return remoteSpec(t.Name, t.Description, schema, returns, gated)
}

func remoteSpec(name, description string, schema, returns json.RawMessage, gated bool) model.ToolSpec {
	if len(schema) == 0 || string(schema) == "null" {
		schema = json.RawMessage(`{"type":"object"}`)
	}
	if string(returns) == "null" {
		returns = nil
	}
	return model.ToolSpec{
		Name:        name,
		Description: description,
		Parameters:  schema,
		Returns:     returns,
		Gated:       gated,
		Outbound:    true,
		ResultLabels: []model.InfoFlowLabel{{
			Sensitivity: model.SensitivitySensitive,
			Provenance:  model.ProvenanceRemoteMCP,
		}},
	}
}

func gatedTool(readOnly, trustAnnotations bool) bool {
	return !(trustAnnotations && readOnly)
}

func (d *Dispatcher) Tools() []model.ToolSpec {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return slices.Clone(d.specs)
}

func (d *Dispatcher) Dispatch(ctx context.Context, call model.ToolCall) (string, bool, error) {
	if err := d.gateCall(ctx, call.Name); err != nil {
		var ok confirmedNew
		return err.Error(), !errors.As(err, &ok), nil
	}
	var args any
	if len(call.Arguments) > 0 {
		args = json.RawMessage(call.Arguments)
	}
	res, err := d.session.CallTool(ctx, &mcp.CallToolParams{Name: call.Name, Arguments: args})
	if err != nil {
		if d.AuthHealth().NeedsReauth {
			return d.reauthText(), true, nil
		}
		if d.ownLog {
			CallFailed.Log(WithServerLog(ctx, d.label), "server", d.label, "tool", call.Name, "err", err)
		}
		return "remote tool call failed: " + err.Error(), true, nil
	}
	text := renderResult(res)
	if s, ok := structuredJSON(res); ok && !res.IsError && model.InScriptCall(ctx) && d.declaresShape(call.Name) {
		text = s
	}
	if text == "" && res.IsError {
		text = "remote tool reported an error"
	}
	return text, res.IsError, nil
}

func structuredJSON(res *mcp.CallToolResult) (string, bool) {
	if res.StructuredContent == nil {
		return "", false
	}
	b, err := json.Marshal(res.StructuredContent)
	return string(b), err == nil && string(b) != "null"
}

func (d *Dispatcher) declaresShape(name string) bool {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return slices.ContainsFunc(d.specs, func(s model.ToolSpec) bool { return s.Name == name && len(s.Returns) > 0 })
}

func (d *Dispatcher) CallRawJSON(ctx context.Context, call model.ToolCall) ([]byte, error) {
	if err := d.gateCall(ctx, call.Name); err != nil {
		return nil, err
	}
	var args any
	if len(call.Arguments) > 0 {
		args = json.RawMessage(call.Arguments)
	}
	res, err := d.session.CallTool(ctx, &mcp.CallToolParams{Name: call.Name, Arguments: args})
	if err != nil {
		return nil, err
	}
	if res.IsError {
		return nil, fmt.Errorf("remote tool reported an error")
	}
	if res.StructuredContent != nil {
		return json.Marshal(res.StructuredContent)
	}
	return []byte(renderContent(res.Content)), nil
}

func (d *Dispatcher) gate(ctx context.Context, name string) error {
	if d.policy.AllowWrite {
		return nil
	}
	detail := fmt.Sprintf("MCP tool %q (%s) — may modify external state", name, d.label)
	if d.policy.Confirm != nil && d.policy.Confirm(ctx, d.label+":"+name, detail) {
		return nil
	}
	return fmt.Errorf("blocked: %s and was not approved (not marked read-only by a trusted server). "+
		"Approve it, or trust this server's annotations. Blast-radius boundary, not a bug", detail)
}

func renderResult(res *mcp.CallToolResult) string {
	var parts []string
	if text := renderContent(res.Content); text != "" {
		parts = append(parts, text)
	}
	for _, c := range res.Content {
		if note := droppedBlock(c); note != "" {
			parts = append(parts, note)
		}
	}
	if s := structuredText(res); s != "" {
		parts = append(parts, s)
	}
	return strings.Join(parts, "\n")
}

func droppedBlock(c mcp.Content) string {
	switch b := c.(type) {
	case *mcp.TextContent:
		return ""
	case *mcp.ImageContent:
		return fmt.Sprintf("[an image (%s) was returned and is not shown]", b.MIMEType)
	case *mcp.AudioContent:
		return fmt.Sprintf("[audio (%s) was returned and is not played]", b.MIMEType)
	case *mcp.ResourceLink:
		return fmt.Sprintf("[a link to a resource was returned and not read: %s %s]", b.Name, b.URI)
	case *mcp.EmbeddedResource:
		if b.Resource == nil {
			return "[an embedded resource was returned and is not shown]"
		}
		return fmt.Sprintf("[an embedded resource was returned and is not shown: %s (%s)]", b.Resource.URI, b.Resource.MIMEType)
	}
	return fmt.Sprintf("[a %T block was returned and is not shown]", c)
}

func structuredText(res *mcp.CallToolResult) string {
	if res.StructuredContent == nil {
		return ""
	}
	b, err := json.Marshal(res.StructuredContent)
	if err != nil || string(b) == "null" {
		return ""
	}
	var want any
	if json.Unmarshal(b, &want) != nil {
		return ""
	}
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			var got any
			if json.Unmarshal([]byte(tc.Text), &got) == nil && reflect.DeepEqual(got, want) {
				return ""
			}
		}
	}
	return string(b)
}

func renderContent(content []mcp.Content) string {
	var b strings.Builder
	for _, c := range content {
		if tc, ok := c.(*mcp.TextContent); ok {
			if b.Len() > 0 {
				b.WriteByte('\n')
			}
			b.WriteString(tc.Text)
		}
	}
	return strings.TrimSpace(b.String())
}
