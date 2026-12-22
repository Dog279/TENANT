package approval

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"tenant/internal/agent"
	"tenant/internal/control"
	"tenant/internal/runtrace"
)

type registry struct {
	mu      sync.Mutex
	pending map[string]*pendingReq
	emit    func(agent.Event)
}

type pendingReq struct {
	id     string
	req    control.ApprovalRequest
	origin string
	at     time.Time
	reply  chan control.ApprovalDecision
	span   *runtrace.Span
	by     string
	via    string
	sticky bool
}

func newRegistry() *registry {
	return &registry{pending: map[string]*pendingReq{}}
}

var seq atomic.Uint64

func nextID() string {
	return fmt.Sprintf("%.8s-%d", runtrace.BootID(), seq.Add(1))
}

func (r *registry) register(ctx context.Context, id string, req control.ApprovalRequest, origin string, sticky bool) *pendingReq {
	reply := make(chan control.ApprovalDecision, 1)
	req.ID = id
	req.Reply = reply
	p := &pendingReq{id: id, req: req, origin: origin, at: time.Now(), reply: reply, span: runtrace.SpanFromContext(ctx), via: callerOf(ctx), sticky: sticky}
	p.recordApproval("pending")
	r.mu.Lock()
	r.pending[id] = p
	r.mu.Unlock()
	r.emitEvent(agent.EventApprovalPending, p, "")
	return p
}

func (r *registry) Resolve(id string, d control.ApprovalDecision, surface string) bool {
	r.mu.Lock()
	p := r.pending[id]
	if p != nil {
		delete(r.pending, id)
	}
	r.mu.Unlock()
	if p == nil {
		return false
	}
	p.by = surface
	p.reply <- d
	r.emitEvent(agent.EventApprovalResolved, p, outcomeOf(d))
	p.recordApproval(outcomeOf(d))
	return true
}

func (r *registry) removeIfPending(id string) {
	r.mu.Lock()
	p := r.pending[id]
	if p != nil {
		delete(r.pending, id)
	}
	r.mu.Unlock()
	if p != nil {
		r.emitEvent(agent.EventApprovalResolved, p, "expired")
		p.recordApproval("expired")
	}
}

func (r *registry) DenyAll() {
	r.mu.Lock()
	pend := r.pending
	r.pending = map[string]*pendingReq{}
	r.mu.Unlock()
	for _, p := range pend {
		select {
		case p.reply <- control.DenyShutdown:
		default:
		}
		r.emitEvent(agent.EventApprovalResolved, p, outcomeOf(control.DenyShutdown))
		p.recordApproval(outcomeOf(control.DenyShutdown))
	}
}

func (p *pendingReq) recordApproval(outcome string) {
	if p == nil || p.span == nil {
		return
	}
	p.span.AddApproval(runtrace.Approval{
		ID: p.id, Category: p.req.Category, Action: p.req.Action,
		Detail: p.req.Detail, Note: p.req.KeptNote, Origin: p.origin, Outcome: outcome, Via: p.via,
	})
}

func (r *registry) Pending() []control.PendingApproval {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]control.PendingApproval, 0, len(r.pending))
	now := time.Now()
	for _, p := range r.pending {
		out = append(out, control.PendingApproval{
			ID:        p.id,
			Category:  p.req.Category,
			Action:    p.req.Action,
			Detail:    p.req.Detail,
			Note:      p.req.Note,
			AgeSecs:   int(now.Sub(p.at).Seconds()),
			Origin:    p.origin,
			SessionOK: p.sticky,
			Host:      p.req.Host,
			HostName:  p.req.HostName,
		})
	}
	return out
}

func (r *registry) emitEvent(kind agent.EventKind, p *pendingReq, outcome string) {
	if r.emit == nil {
		return
	}
	r.emit(agent.Event{
		Kind:    kind,
		TraceID: p.span.TraceID(),
		Text:    fmt.Sprintf("%s: %s", p.req.Action, p.req.Detail),
		Approval: &agent.ApprovalEvent{
			ID: p.id, Category: p.req.Category, Action: p.req.Action,
			Detail: p.req.Detail, Note: p.req.Note, KeptNote: p.req.KeptNote, Origin: p.origin, Outcome: outcome, Once: p.req.Once,
		},
	})
}

func (r *registry) emitBeside(ctx context.Context, kind agent.EventKind, req control.ApprovalRequest, origin, outcome string) {
	if r == nil || r.emit == nil {
		return
	}
	r.emit(agent.Event{
		Kind:    kind,
		TraceID: runtrace.IDFromContext(ctx),
		Text:    fmt.Sprintf("%s: %s", req.Action, req.Detail),
		Approval: &agent.ApprovalEvent{
			ID: "beside-" + origin, Category: req.Category, Action: req.Action,
			Detail: req.Detail, Note: req.Note, KeptNote: req.KeptNote, Origin: origin, Outcome: outcome,
		},
	})
}

func outcomeOf(d control.ApprovalDecision) string {
	switch d {
	case control.ApproveOnce:
		return "approved"
	case control.ApproveSession:
		return "approved_session"
	case control.ApproveAlways:
		return "approved_always"
	case control.Expired:
		return "expired"
	case control.DenyShutdown:
		return "denied_shutdown"
	default:
		return "denied"
	}
}
