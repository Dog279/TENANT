package logs

import (
	"context"
	"sync"

	"tenant/internal/logs/event"
	"tenant/internal/logs/store"
)

func AuditEmitter(h *Hub, open func() (*store.Store, error)) event.Emitter {
	return &auditEmitter{h: h, attach: sync.OnceValue(func() error {
		st, err := open()
		if err == nil {
			h.AttachStore(st)
		}
		return err
	})}
}

type auditEmitter struct {
	h      *Hub
	attach func() error
}

func (a *auditEmitter) Emit(ctx context.Context, e *event.Event) { event.Fallback(ctx, e) }

func (a *auditEmitter) Audit(ctx context.Context, e *event.Event) error {
	if err := a.attach(); err != nil {
		return err
	}
	return a.h.Audit(ctx, e)
}
