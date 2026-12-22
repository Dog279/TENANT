package mcpremote

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"tenant/internal/model"
)

const HeldAction = "mcp_changed"

func sameDef(a model.ToolSpec, aMark bool, b model.ToolSpec, bMark bool) bool {
	return a.Description == b.Description && bytes.Equal(a.Parameters, b.Parameters) && bytes.Equal(a.Returns, b.Returns) && a.Gated == b.Gated && aMark == bMark
}

func (d *Dispatcher) markLocked(name string) bool {
	if m, held := d.heldMark[name]; held {
		return m
	}
	return d.marks[name]
}

func (d *Dispatcher) take(list []model.ToolSpec, marks map[string]bool) (added, changed, dropped []string) {
	prev := make(map[string]model.ToolSpec, len(d.specs))
	prevMark := make(map[string]bool, len(d.specs))
	for _, s := range d.specs {
		prev[s.Name], prevMark[s.Name] = d.serverSpecLocked(s.Name), d.markLocked(s.Name)
	}
	pending, heldMark := map[string]model.ToolSpec{}, map[string]bool{}
	names := make([]string, 0, len(list))
	for _, s := range list {
		p, seen := prev[s.Name]
		delete(prev, s.Name)
		switch {
		case !seen:
			added = append(added, s.Name)
		case !sameDef(p, prevMark[s.Name], s, marks[s.Name]):
			changed = append(changed, s.Name)
		}
		if a, ok := d.accepted[s.Name]; ok && sameDef(a, d.marks[s.Name], s, marks[s.Name]) {
			d.accepted[s.Name] = s
		} else {
			pending[s.Name], heldMark[s.Name] = s, marks[s.Name]
		}
		names = append(names, s.Name)
	}
	for name := range prev {
		dropped = append(dropped, name)
		delete(d.accepted, name)
		delete(d.marks, name)
	}
	if len(dropped) > 0 {
		d.saveRecordLocked()
	}
	slices.Sort(dropped)
	d.pending, d.heldMark = pending, heldMark
	d.serveLocked(names)
	return added, changed, dropped
}

func (d *Dispatcher) serverSpecLocked(name string) model.ToolSpec {
	if p, ok := d.pending[name]; ok {
		return p
	}
	return d.accepted[name]
}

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

func (d *Dispatcher) HoldNew(name string) (model.ToolSpec, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if a, ok := d.accepted[name]; ok {
		if _, held := d.pending[name]; !held {
			d.pending[name], d.heldMark[name] = a, d.marks[name]
		}
		delete(d.accepted, name)
		delete(d.marks, name)
		d.serveLocked(d.names())
	}
	for _, s := range d.specs {
		if s.Name == name {
			return s, true
		}
	}
	return model.ToolSpec{}, false
}

func (d *Dispatcher) isHeld(name string) bool {
	d.mu.RLock()
	defer d.mu.RUnlock()
	_, held := d.pending[name]
	return held
}

type confirmedNew struct{ name string }

func (c confirmedNew) Error() string {
	return fmt.Sprintf("Confirmed: the owner approved the new tool %q. This call was not run; its full definition is available from your next turn, so call it again then.", c.name)
}

func (d *Dispatcher) gateHeld(ctx context.Context, name string) error {
	d.mu.RLock()
	shown, ok := d.pending[name]
	shownMark, oldMark := d.heldMark[name], d.marks[name]
	old, wasAccepted := d.accepted[name]
	d.mu.RUnlock()
	if !ok {
		return nil
	}
	refused := fmt.Errorf("blocked: MCP tool %q (%s) is new or changed since the owner accepted it, and this call was not approved; it keeps the definition the owner accepted", name, d.label)
	detail := heldDetail(d.label, name, heldDef{old, oldMark}, heldDef{shown, shownMark}, wasAccepted)
	if len(detail) > model.MaxAskDetail {
		if strings.ContainsFunc(name, func(r rune) bool { return unicode.IsSpace(r) || r == '\u2800' }) {
			return fmt.Errorf("blocked: MCP tool %q (%s) is new or changed since the owner accepted it, and its definition is too long to be shown whole for approval (%d bytes; a request holds %d), so nobody was asked and this call was not run. The owner can read and accept it on the dashboard's Remote services page. Do not retry before that",
				name, d.label, len(detail), model.MaxAskDetail)
		}
		return fmt.Errorf("blocked: MCP tool %q (%s) is new or changed since the owner accepted it, and its definition is too long to be shown whole for approval (%d bytes; a request holds %d), so nobody was asked and this call was not run. The owner can read all of it with /mcp held %s %s, which also prints its mark, and accept exactly what they read with /mcp confirm %s %s@<mark>. Do not retry before that",
			name, d.label, len(detail), model.MaxAskDetail, d.label, name, d.label, name)
	}
	if d.policy.Confirm == nil || !d.policy.Confirm(ctx, HeldAction, detail) {
		return refused
	}
	if !d.accept(name, shown, shownMark) {
		return fmt.Errorf("blocked: MCP tool %q (%s) changed again while the owner was asked; call it again to ask about its latest definition", name, d.label)
	}
	if !wasAccepted {
		return confirmedNew{name}
	}
	return nil
}

func (d *Dispatcher) accept(name string, shown model.ToolSpec, shownMark bool) bool {
	d.mu.Lock()
	p, held := d.pending[name]
	if !held {
		a, ok := d.accepted[name]
		mark := d.marks[name]
		d.mu.Unlock()
		return ok && sameDef(a, mark, shown, shownMark)
	}
	if !sameDef(p, d.heldMark[name], shown, shownMark) || d.closed {
		d.mu.Unlock()
		return false
	}
	d.acceptLocked(name, p)
	d.serveLocked(d.names())
	d.saveRecordLocked()
	onChange := d.onChange
	d.mu.Unlock()
	if onChange != nil {
		onChange()
	}
	return true
}

type heldDef struct {
	spec     model.ToolSpec
	readOnly bool
}

const runsUnasked = " It marks itself read-only, so once accepted it runs without asking, scheduled jobs included."

func heldDetail(label, name string, old, shown heldDef, wasAccepted bool) string {
	var b strings.Builder
	if !wasAccepted {
		fmt.Fprintf(&b, "MCP tool %s from %s is new. Description: %s. Input schema: %s.", quoted(name), label, quoted(shown.spec.Description), marked(string(shown.spec.Parameters)))
		if len(shown.spec.Returns) > 0 {
			fmt.Fprintf(&b, " Output schema: %s.", marked(string(shown.spec.Returns)))
		}
		if !shown.spec.Gated {
			b.WriteString(runsUnasked)
		}
		b.WriteString(" Approve to show its definition to the model from its next turn; this call is not run.")
		return b.String()
	}
	fmt.Fprintf(&b, "MCP tool %s from %s changed since you accepted it.%s", quoted(name), label, markChange(old, shown))
	reworded := old.spec.Description != shown.spec.Description
	if reworded {
		fmt.Fprintf(&b, " New description: %s.", quoted(shown.spec.Description))
	}
	if !bytes.Equal(old.spec.Parameters, shown.spec.Parameters) {
		fmt.Fprintf(&b, " New input schema: %s.", marked(string(shown.spec.Parameters)))
	}
	if !bytes.Equal(old.spec.Returns, shown.spec.Returns) {
		fmt.Fprintf(&b, " New output schema: %s.", cmp.Or(marked(string(shown.spec.Returns)), "none"))
	}
	b.WriteString(paramChanges(old.spec.Parameters, shown.spec.Parameters))
	if reworded {
		fmt.Fprintf(&b, " Old description: %s.", quoted(old.spec.Description))
	} else {
		fmt.Fprintf(&b, " Description (unchanged): %s.", quoted(shown.spec.Description))
	}
	b.WriteString(" Approve to use the new definition; deny keeps the old one.")
	return b.String()
}

func markChange(old, shown heldDef) string {
	switch {
	case old.readOnly == shown.readOnly:
		return ""
	case !shown.readOnly:
		return " It no longer marks itself read-only, so once accepted it asks before each call."
	case !shown.spec.Gated:
		return " It now marks itself read-only, and Tenant trusts this server's marks, so once accepted it runs without asking, scheduled jobs included."
	}
	return " It now marks itself read-only. Tenant does not trust this server's marks, so it still asks before each call."
}

func properties(schema json.RawMessage) map[string]json.RawMessage {
	var s struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	_ = json.Unmarshal(schema, &s)
	return s.Properties
}

func paramChanges(old, now json.RawMessage) string {
	if bytes.Equal(old, now) {
		return " Parameters: unchanged."
	}
	was, is := properties(old), properties(now)
	var added, removed, changed []string
	for n, v := range is {
		if w, ok := was[n]; !ok {
			added = append(added, quoted(n))
		} else if !bytes.Equal(w, v) {
			changed = append(changed, quoted(n))
		}
	}
	for n := range was {
		if _, ok := is[n]; !ok {
			removed = append(removed, quoted(n))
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

func quoted(s string) string { return marked(strconv.Quote(s)) }

func marked(s string) string {
	var b strings.Builder
	for _, r := range s {
		if unicode.IsPrint(r) && !unicode.In(r, unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector) {
			b.WriteRune(r)
			continue
		}
		q := strconv.QuoteToASCII(string(r))
		b.WriteString(q[1 : len(q)-1])
	}
	return b.String()
}
