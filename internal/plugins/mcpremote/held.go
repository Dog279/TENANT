package mcpremote

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"tenant/internal/model"
)

// A held tool (TEN-691) is one whose definition the owner has not accepted:
// new since the connector connected, or changed since it was accepted. The
// model keeps the accepted definition of a changed tool, and only a fixed
// placeholder for a new one, so text a server adds after the fact reaches the
// model only once the owner has read it and said yes. accepted holds what the
// owner took (the connect-time list and each confirmation), pending a held
// tool's definition from the latest list; specs, which the mux serves, is
// built from accepted.

// HeldAction is the approval a held tool asks under (TEN-691). The host makes
// it explicit-only: a category allow or a session grant does not answer it.
const HeldAction = "mcp_changed"

// sameDef reports whether two definitions of a tool are the same as far as
// the hold goes: description, arguments and its own gating.
func sameDef(a, b model.ToolSpec) bool {
	return a.Description == b.Description && bytes.Equal(a.Parameters, b.Parameters) && a.Gated == b.Gated
}

// take compares a new list with the last one (d.mu held), records which tools
// are held, and serves the list. It reports the changes from the last list.
func (d *Dispatcher) take(list []model.ToolSpec) (added, changed, dropped []string) {
	prev := make(map[string]model.ToolSpec, len(d.specs))
	for _, s := range d.specs {
		prev[s.Name] = d.serverSpecLocked(s.Name)
	}
	pending := map[string]model.ToolSpec{}
	names := make([]string, 0, len(list))
	for _, s := range list {
		p, seen := prev[s.Name]
		delete(prev, s.Name)
		switch {
		case !seen:
			added = append(added, s.Name)
		case !sameDef(p, s):
			changed = append(changed, s.Name)
		}
		if a, ok := d.accepted[s.Name]; ok && sameDef(a, s) {
			d.accepted[s.Name] = s // the same tool: a change back ends its hold
		} else {
			pending[s.Name] = s
		}
		names = append(names, s.Name)
	}
	for name := range prev {
		dropped = append(dropped, name)
		delete(d.accepted, name) // a gone tool that comes back is new
	}
	slices.Sort(dropped)
	d.pending = pending
	d.serveLocked(names)
	return added, changed, dropped
}

// serverSpecLocked is name's definition as the server last gave it.
func (d *Dispatcher) serverSpecLocked(name string) model.ToolSpec {
	if p, ok := d.pending[name]; ok {
		return p
	}
	return d.accepted[name]
}

// serveLocked rebuilds what the mux serves and what asks, for names in the
// server's order: an accepted tool as accepted, a held one gated, with its
// accepted definition or, new, the placeholder.
func (d *Dispatcher) serveLocked(names []string) {
	d.specs, d.gated = make([]model.ToolSpec, 0, len(names)), make(map[string]bool, len(names))
	for _, n := range names {
		s, ok := d.accepted[n]
		if _, held := d.pending[n]; held {
			if !ok {
				s = placeholder(n, d.label)
			}
			s.Gated = true
		}
		d.specs = append(d.specs, s)
		d.gated[n] = s.Gated
	}
}

// placeholder is what the model sees of a held new tool: its name and no
// word from the server.
func placeholder(name, label string) model.ToolSpec {
	return model.ToolSpec{
		Name:        name,
		Description: "New tool from the " + label + " connector. Its definition is withheld until the owner confirms it. Call it to ask.",
		Parameters:  json.RawMessage(`{"type":"object"}`),
		Gated:       true,
		Outbound:    true,
		ResultLabels: []model.InfoFlowLabel{{
			Sensitivity: model.SensitivitySensitive,
			Provenance:  model.ProvenanceRemoteMCP,
		}},
	}
}

func (d *Dispatcher) names() []string {
	names := make([]string, 0, len(d.specs))
	for _, s := range d.specs {
		names = append(names, s.Name)
	}
	return names
}

// HoldNew holds name as new to this connector: the mux gives it a name another
// connector let go, so the model has never seen this connector's definition
// of it. It returns what the mux is to serve for name.
func (d *Dispatcher) HoldNew(name string) (model.ToolSpec, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if a, ok := d.accepted[name]; ok {
		if _, held := d.pending[name]; !held {
			d.pending[name] = a
		}
		delete(d.accepted, name)
		d.serveLocked(d.names())
	}
	for _, s := range d.specs {
		if s.Name == name {
			return s, true
		}
	}
	return model.ToolSpec{}, false
}

// isHeld reports whether name's definition waits for the owner.
func (d *Dispatcher) isHeld(name string) bool {
	d.mu.RLock()
	defer d.mu.RUnlock()
	_, held := d.pending[name]
	return held
}

// confirmedNew is a held new tool the owner confirmed. The call that asked is
// not run: the model wrote it without the tool's arguments.
type confirmedNew struct{ name string }

func (c confirmedNew) Error() string {
	return fmt.Sprintf("Confirmed: the owner approved the new tool %q. This call was not run; its full definition is available from your next turn, so call it again then.", c.name)
}

// gateHeld asks about a held tool on every call, whatever a tool rule's
// allow, trust allow or --mcp-allow-write say: they were given for the tool
// as it was. Yes makes the definition the owner was shown the accepted one;
// no refuses and keeps the old one showing. The model is told neither
// definition: the prompt is for the owner.
func (d *Dispatcher) gateHeld(ctx context.Context, name string) error {
	d.mu.RLock()
	shown, ok := d.pending[name]
	old, wasAccepted := d.accepted[name]
	d.mu.RUnlock()
	if !ok {
		return nil // accepted meanwhile
	}
	refused := fmt.Errorf("blocked: MCP tool %q (%s) is new or changed since the owner accepted it, and this call was not approved; it keeps the definition the owner accepted", name, d.label)
	if d.policy.Confirm == nil || !d.policy.Confirm(ctx, HeldAction, heldDetail(d.label, name, old, shown, wasAccepted)) {
		return refused
	}
	if !d.accept(name, shown) {
		return fmt.Errorf("blocked: MCP tool %q (%s) changed again while the owner was asked; call it again to ask about its latest definition", name, d.label)
	}
	if !wasAccepted {
		return confirmedNew{name}
	}
	return nil
}

// accept makes shown name's accepted definition, if it is still what the
// server lists (or was accepted meanwhile), and has the mux take it.
func (d *Dispatcher) accept(name string, shown model.ToolSpec) bool {
	d.mu.Lock()
	p, held := d.pending[name]
	if !held {
		a, ok := d.accepted[name]
		d.mu.Unlock()
		return ok && sameDef(a, shown)
	}
	if !sameDef(p, shown) || d.closed {
		d.mu.Unlock()
		return false
	}
	d.accepted[name] = p
	delete(d.pending, name)
	d.serveLocked(d.names())
	onChange := d.onChange
	d.mu.Unlock()
	if onChange != nil {
		onChange()
	}
	return true
}

// heldDetail is the owner's prompt for a held tool: the server, the tool,
// new or changed, the descriptions, and what changed in its arguments. All
// server text in it is cut and made one line: a person reads it in a
// terminal, a web page or a chat message.
func heldDetail(label, name string, old, shown model.ToolSpec, wasAccepted bool) string {
	var b strings.Builder
	if !wasAccepted {
		fmt.Fprintf(&b, "MCP tool %q from %s is new. Description: %q.", name, label, oneLine(shown.Description, 300))
		if ps := paramNames(shown.Parameters); len(ps) > 0 {
			fmt.Fprintf(&b, " Parameters: %s.", strings.Join(ps, ", "))
		}
		b.WriteString(" Approve to show its definition to the model from its next turn; this call is not run.")
		return b.String()
	}
	fmt.Fprintf(&b, "MCP tool %q from %s changed since you accepted it.", name, label)
	if old.Description != shown.Description {
		fmt.Fprintf(&b, " Old description: %q. New description: %q.", oneLine(old.Description, 300), oneLine(shown.Description, 300))
	} else {
		fmt.Fprintf(&b, " Description (unchanged): %q.", oneLine(shown.Description, 300))
	}
	b.WriteString(paramChanges(old.Parameters, shown.Parameters))
	if old.Gated != shown.Gated {
		fmt.Fprintf(&b, " It %s marks itself read-only.", map[bool]string{true: "no longer", false: "now"}[shown.Gated])
	}
	b.WriteString(" Approve to use the new definition; deny keeps the old one.")
	return b.String()
}

// properties is a JSON Schema's properties, raw; nil when it has none.
func properties(schema json.RawMessage) map[string]json.RawMessage {
	var s struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	_ = json.Unmarshal(schema, &s) // a schema that does not parse has no parameters to name
	return s.Properties
}

func paramNames(schema json.RawMessage) []string {
	var out []string
	for n := range properties(schema) {
		out = append(out, oneLine(n, 60))
	}
	slices.Sort(out)
	return out
}

// paramChanges says which parameters were added, removed or changed.
func paramChanges(old, now json.RawMessage) string {
	if bytes.Equal(old, now) {
		return " Parameters: unchanged."
	}
	was, is := properties(old), properties(now)
	var added, removed, changed []string
	for n, v := range is {
		if w, ok := was[n]; !ok {
			added = append(added, oneLine(n, 60))
		} else if !bytes.Equal(w, v) {
			changed = append(changed, oneLine(n, 60))
		}
	}
	for n := range was {
		if _, ok := is[n]; !ok {
			removed = append(removed, oneLine(n, 60))
		}
	}
	var parts []string
	for _, p := range []struct {
		what  string
		names []string
	}{{"added", added}, {"removed", removed}, {"changed", changed}} {
		if len(p.names) > 0 {
			slices.Sort(p.names)
			parts = append(parts, "parameters "+p.what+": "+strings.Join(p.names, ", "))
		}
	}
	if len(parts) == 0 {
		return " The input schema changed outside its parameters (required, types or other rules)."
	}
	return " Changes: " + strings.Join(parts, "; ") + "."
}

// oneLine is s with every control, format and line-break character made a
// space, cut to max characters on a character boundary.
func oneLine(s string, max int) string {
	var b strings.Builder
	n := 0
	for _, r := range s {
		if n == max {
			b.WriteString("…")
			break
		}
		if r == utf8.RuneError || unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp) {
			r = ' '
		}
		b.WriteRune(r)
		n++
	}
	return b.String()
}
