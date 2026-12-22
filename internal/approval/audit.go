package approval

import (
	"context"

	"tenant/internal/agent"
	"tenant/internal/control"
	"tenant/internal/logs/catalog"
	"tenant/internal/logs/event"
)

const actorTenant = "tenant"

type decider struct {
	actor string
	kv    []any
}

type deciderKey struct{}

func DecidedBy(ctx context.Context, actor string, kv ...any) {
	if d, ok := ctx.Value(deciderKey{}).(*decider); ok {
		if actor != "" {
			d.actor = actor
		}
		d.kv = kv
	}
}

func Verdict(ctx context.Context, category, action, detail, origin, via string, allow bool) bool {
	d, outcome := control.DenyOnce, "denied_policy"
	if allow {
		d, outcome = control.ApproveOnce, "approved"
	}
	return verdict(ctx, category, action, detail, origin, via, outcome, d)
}

func verdict(ctx context.Context, cat, action, detail, origin, via, outcome string, d control.ApprovalDecision) bool {
	id := policyID(cat, action)
	if outcome != "" {
		recordPolicyApproval(ctx, id, cat, action, detail, origin, outcome)
	}
	return granted(approvalRec{id, cat, action, detail, origin}.decided(ctx, d, actorTenant, origin, via))
}

func granted(d control.ApprovalDecision) bool {
	return d == control.ApproveOnce || d == control.ApproveSession || d == control.ApproveAlways
}

type approvalRec struct{ id, cat, action, detail, origin string }

func (r approvalRec) under(ctx context.Context) context.Context {
	event.NoteApproval(ctx, r.id)
	return event.WithApproval(context.WithoutCancel(ctx), r.id)
}

func (r approvalRec) fields(ctx context.Context, actor, surface string, kv ...any) []any {
	out := []any{"category", r.cat, "action", r.action, "detail", r.detail}
	if note := agent.KeptNote(ctx); note != "" {
		out = append(out, "note", note)
	}
	out = append(append(out, "origin", r.origin, "actor", actor, "surface", surface), kv...)
	if c := callerOf(ctx); c != "" {
		out = append(out, "caller", c)
	}
	return out
}

func callerOf(ctx context.Context) string {
	if agent.FromScript(ctx) {
		return "script"
	}
	return ""
}

func (r approvalRec) asked(ctx context.Context, actor string) error {
	return catalog.ApprovalAsk.Gate(r.under(ctx), r.fields(ctx, actor, r.origin, hostFields(ctx)...)...)
}

type hostKey struct{}

func withHost(ctx context.Context, m *Machine) context.Context {
	if m == nil {
		return ctx
	}
	return context.WithValue(ctx, hostKey{}, m)
}

func hostFields(ctx context.Context) []any {
	m, _ := ctx.Value(hostKey{}).(*Machine)
	if m == nil {
		return nil
	}
	return []any{"host", m.ID, "host_name", m.Name}
}

func (r approvalRec) decided(ctx context.Context, d control.ApprovalDecision, actor, surface, via string, kv ...any) control.ApprovalDecision {
	kv = append(hostFields(ctx), kv...)
	ctx = r.under(ctx)
	switch {
	case granted(d):
		grant := map[control.ApprovalDecision]string{control.ApproveOnce: "once", control.ApproveSession: "session", control.ApproveAlways: "always"}[d]
		if catalog.ApprovalYes.Gate(ctx, r.fields(ctx, actor, surface, append([]any{"grant", grant, "via", via}, kv...)...)...) != nil {
			return control.DenyOnce
		}
	case d == control.Expired:
		_ = catalog.ApprovalExpired.Audit(ctx, r.fields(ctx, actor, surface, kv...)...)
	case d == control.DenyShutdown:
		_ = catalog.ApprovalShutdown.Audit(ctx, r.fields(ctx, actor, surface, kv...)...)
	default:
		_ = catalog.ApprovalNo.Audit(ctx, r.fields(ctx, actor, surface, append([]any{"via", via}, kv...)...)...)
	}
	return d
}
