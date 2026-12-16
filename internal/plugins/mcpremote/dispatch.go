package mcpremote

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"tenant/internal/model"
)

// Policy gates remote writes by blast radius (same shape as the local plugins).
type Policy struct {
	AllowWrite bool
	Confirm    func(ctx context.Context, action, detail string) bool
	// Rule, when set, returns the operator's per-tool rule for an action id
	// ("<label>:<tool>"): "allow" | "deny" | "ask" | "" for none. Consulted
	// before the connector's trust: deny refuses even a trusted connector, ask
	// prompts even under trust allow, allow skips the gate even under trust ask.
	Rule func(action string) string
	// Locked, when set, reports whether the surface the call comes from locks
	// action (the Discord broker's lock while its exec mode is off). It
	// outranks a rule allow and trust allow, as it does in the broker, which
	// they never ask.
	Locked func(ctx context.Context, action string) bool
}

// Trust modes — the operator's LIVE, per-connector decision about a server's
// tools (the same ask / allow / deny vocabulary as the per-category permissions
// and the Discord relay). Set at adoption (the `mcp_add` / `/mcp add` flow asks)
// and changeable any time without reconnecting or restarting.
const (
	TrustAsk   = "ask"   // default: every gated call prompts (read-only-annotated tools skip the gate when annotations are trusted)
	TrustAllow = "allow" // the connector is trusted: its tools run without per-call approval
	TrustDeny  = "deny"  // every call is refused (and the mux hides the tools)
)

// ParseTrust normalizes a trust mode ("" ⇒ ask).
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

// Dispatcher adapts a remote MCP session to Tenant's agent tool interface:
// Tools() from the server's tools/list (cached), Dispatch() → tools/call.
type Dispatcher struct {
	label   string
	session *mcp.ClientSession
	policy  Policy
	auth    *persistentHandler // nil for peers / static servers (no OAuth)
	trust   atomic.Value       // string: TrustAsk / TrustAllow / TrustDeny ("" ⇒ ask)
	ownLog  bool               // a connector's or local server's: its failed calls go to its log (a peer's are peering's)

	trustAnnotations bool
	ungate           map[string]bool

	// The tool list, which a re-list replaces (TEN-691), under mu.
	mu       sync.RWMutex
	specs    []model.ToolSpec
	gated    map[string]bool // what asks: the tools' own gating, and everything held
	raw      map[string]bool // the tools' own gating, before holding
	held     map[string]bool // new or changed since connect: gated until it connects again
	ttl      time.Duration   // the list's last freshness hint
	onChange func()          // the mux's refresh
	timer    *time.Timer     // the re-list a freshness hint asks for
	closed   bool
	relistMu sync.Mutex  // one re-list at a time
	pending  atomic.Bool // a re-list waits for relistMu
	listed   time.Time   // the last list, under relistMu
	bg       context.Context
}

// Label is the connector's tool-group label in the mux.
func (d *Dispatcher) Label() string { return d.label }

// SetTrust changes the connector's trust mode live (see Trust* consts).
func (d *Dispatcher) SetTrust(mode string) {
	if m, ok := ParseTrust(mode); ok {
		d.trust.Store(m)
	}
}

// Trust reports the connector's current trust mode.
func (d *Dispatcher) Trust() string {
	if v, _ := d.trust.Load().(string); v != "" {
		return v
	}
	return TrustAsk
}

// gateCall is the per-call decision: the connector's trust mode first (deny
// refuses), the surface's lock on a gated tool, a tool rule, trust allow
// (skips), then — under ask — the deny-by-default annotation gate.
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
			return d.gate(ctx, name) // the broker sees the same rule and prompts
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

// HeldAction is the approval a held tool asks under (TEN-691). The host makes
// it explicit-only: a category allow or a session grant does not answer it.
const HeldAction = "mcp_changed"

// isHeld reports whether name is new or changed since the connector connected.
func (d *Dispatcher) isHeld(name string) bool {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.held[name]
}

// gateHeld asks about a held tool on every call: a tool rule's allow, trust
// allow and --mcp-allow-write were given for the tool as it was, so none of
// them answers for what it has become. Connecting again ends the hold.
func (d *Dispatcher) gateHeld(ctx context.Context, name string) error {
	detail := fmt.Sprintf("MCP tool %q (%s) is new or changed since the connector connected; it asks each time until the connector connects again", name, d.label)
	if d.policy.Confirm != nil && d.policy.Confirm(ctx, HeldAction, detail) {
		return nil
	}
	return fmt.Errorf("blocked: %s, and this call was not approved", detail)
}

// isGated reports whether a call to name needs approval under trust ask: a
// name the current list lacks does (deny-by-default).
func (d *Dispatcher) isGated(name string) bool {
	d.mu.RLock()
	defer d.mu.RUnlock()
	g, ok := d.gated[name]
	return g || !ok
}

// AuthHealth reports the connector's authorization state (zero for connectors
// without OAuth — peers, static servers).
func (d *Dispatcher) AuthHealth() Health {
	if d.auth == nil {
		return Health{}
	}
	return d.auth.Health()
}

// reauthText is the failure the MODEL — and so the operator reading its
// summary — sees while a connector needs re-authorization. An opaque oauth2
// error gets quietly worked around ("Jira: no data"); this one names the
// condition and the fix so the brief says it plainly.
func (d *Dispatcher) reauthText() string {
	h := d.AuthHealth()
	since := ""
	if !h.Since.IsZero() {
		since = " since " + h.Since.Format("2006-01-02 15:04 UTC")
	}
	return d.label + " is NOT AUTHORIZED" + since + ": its sign-in expired and could not be refreshed, so its tools are unavailable until the operator reconnects it at the host (`" + d.auth.fixCommand() + "`, or the dashboard's Remote services page). Report this plainly in your summary; do not retry."
}

// newDispatcher lists the remote tools and caches their specs + gate status.
// Deny-by-default: a tool is gated (needs approval) UNLESS the operator trusts
// this server's annotations AND the server explicitly marks it read-only. The
// MCP spec says unannotated tools default to write+destructive, and that clients
// must not trust a server's annotations unless the server is trusted — both of
// which this honors.
//
// ungate is an explicit allowlist of tool NAMES that bypass gating regardless of
// the annotation rule (TEN-252): a tool is ungated iff it's in `ungate` OR the
// annotation rule ungates it. Peers pass trustAnnotations=false + the fixed
// federation toolset, so a compromised peer that advertises a NOVEL read-only
// tool can't get it auto-called — only the known federation tools ungate. nil
// ungate ⇒ pure annotation rule (the remote-MCP / Atlassian path, unchanged).
func newDispatcher(ctx context.Context, label string, session *mcp.ClientSession, trustAnnotations bool, ungate map[string]bool, policy Policy) (*Dispatcher, error) {
	d := &Dispatcher{label: label, session: session, policy: policy, trustAnnotations: trustAnnotations,
		ungate: ungate, held: map[string]bool{}, bg: context.WithoutCancel(ctx)}
	specs, gated, ttl, err := d.list(ctx)
	if err != nil {
		return nil, err
	}
	d.specs, d.gated, d.raw, d.ttl, d.listed = specs, gated, maps.Clone(gated), ttl, time.Now()
	d.relistAfter(ttl)
	return d, nil
}

// maxToolPages bounds a tools/list walk: a server whose cursor never ends
// cannot hold a connect or a re-list forever.
const maxToolPages = 1000

// list reads every page of the server's tools (the old single-shot read lost
// Atlassian's searchJiraIssuesUsingJql on 2026-08-26 when the list paginated)
// and the first page's freshness hint. A tool is gated unless the operator
// trusts the server's annotations and it is marked read-only, or a peer's
// ungate names it.
func (d *Dispatcher) list(ctx context.Context) ([]model.ToolSpec, map[string]bool, time.Duration, error) {
	var specs []model.ToolSpec
	gated := map[string]bool{}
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
			g := gatedTool(readOnly, d.trustAnnotations) && !d.ungate[t.Name]
			gated[t.Name] = g
			specs = append(specs, toolSpec(t, g))
		}
		if res.NextCursor == "" {
			return specs, gated, ttl, nil
		}
		params = &mcp.ListToolsParams{Cursor: res.NextCursor}
	}
	return nil, nil, 0, fmt.Errorf("tools/list ran past %d pages", maxToolPages)
}

// toolSpec is an MCP tool as the agent sees it.
func toolSpec(t *mcp.Tool, gated bool) model.ToolSpec {
	schema, _ := json.Marshal(t.InputSchema)
	if len(schema) == 0 || string(schema) == "null" {
		schema = json.RawMessage(`{"type":"object"}`)
	}
	var returns json.RawMessage
	if t.OutputSchema != nil {
		returns, _ = json.Marshal(t.OutputSchema)
	}
	return model.ToolSpec{
		Name:        t.Name,
		Description: t.Description,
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

// gatedTool decides whether a remote tool requires approval. Deny-by-default:
// a tool is ungated ONLY when the operator trusts this server's annotations AND
// the server explicitly marked it read-only. Everything else is gated.
func gatedTool(readOnly, trustAnnotations bool) bool {
	return !(trustAnnotations && readOnly)
}

// Tools is the connector's current tool list.
func (d *Dispatcher) Tools() []model.ToolSpec {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return slices.Clone(d.specs)
}

func (d *Dispatcher) Dispatch(ctx context.Context, call model.ToolCall) (string, bool, error) {
	if err := d.gateCall(ctx, call.Name); err != nil {
		return err.Error(), true, nil
	}
	var args any
	if len(call.Arguments) > 0 {
		args = json.RawMessage(call.Arguments)
	}
	res, err := d.session.CallTool(ctx, &mcp.CallToolParams{Name: call.Name, Arguments: args})
	if err != nil {
		if d.AuthHealth().NeedsReauth {
			return d.reauthText(), true, nil // its death is logged once (NeedsReauth), not per call
		}
		if d.ownLog {
			CallFailed.Log(WithServerLog(ctx, d.label), "server", d.label, "tool", call.Name, "err", err)
		}
		return "remote tool call failed: " + err.Error(), true, nil
	}
	text := renderResult(res)
	if text == "" && res.IsError {
		text = "remote tool reported an error"
	}
	return text, res.IsError, nil
}

// CallRawJSON calls a remote tool and returns its result as JSON bytes — the
// StructuredContent (typed result) when present, else the flattened text
// content. Unlike Dispatch (which renders human text for the agent), this is for
// callers that need the machine-readable result, e.g. the peer_hello capability
// stamp whose fields live in StructuredContent, not a text block. It applies the
// SAME deny-by-default gate as Dispatch — a structured call must not be a way to
// invoke a gated/write tool without approval.
func (d *Dispatcher) CallRawJSON(ctx context.Context, call model.ToolCall) ([]byte, error) {
	// Same trust + deny-by-default gate as Dispatch — exporting a structured call
	// must not become a way to invoke a gated/write tool without approval.
	// (peer_hello is marked read-only by a trusting server, so it's ungated and
	// this is a no-op.)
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

// renderResult is what the model is given of a tool result: its text blocks;
// a line naming each block it is not shown; and the structured content as
// JSON, unless a text block already says the same (servers are asked to send
// both). (TEN-685)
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

// droppedBlock names a content block the model is not given, "" for text.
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

// structuredText is a result's structured content as JSON, or "" when it has
// none or a text block carries the same value.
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

// renderContent flattens an MCP tool result's text blocks to text (the agent
// consumes strings). renderResult adds what the other blocks were.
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
