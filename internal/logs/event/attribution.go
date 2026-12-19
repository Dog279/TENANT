package event

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
)

type approvalKey struct{}

func WithApproval(ctx context.Context, id string) context.Context {
	s := new(atomic.Pointer[string])
	s.Store(&id)
	return context.WithValue(ctx, approvalKey{}, s)
}

func NoteApproval(ctx context.Context, id string) {
	if s, ok := ctx.Value(approvalKey{}).(*atomic.Pointer[string]); ok {
		s.Store(&id)
	}
}

type toolCallKey struct{}

func WithToolCall(ctx context.Context, id string) context.Context {
	if id == "" {
		return ctx
	}
	return context.WithValue(ctx, toolCallKey{}, id)
}

func ToolCallOf(ctx context.Context) string {
	id, _ := ctx.Value(toolCallKey{}).(string)
	return id
}

func attribute(ctx context.Context, e *Event) {
	e.Data = slices.DeleteFunc(e.Data, func(f Field) bool {
		switch f.Key {
		case "actor":
			e.Actor = f.Text()
		case "surface":
			e.Surface = f.Text()
		default:
			return false
		}
		return true
	})
	if ctx == nil {
		return
	}
	if s, ok := ctx.Value(approvalKey{}).(*atomic.Pointer[string]); ok {
		e.Corr.ApprovalID = *s.Load()
	}
	if id, ok := ctx.Value(toolCallKey{}).(string); ok && e.Corr.ToolCallID == "" {
		e.Corr.ToolCallID = id
	}
}

var ErrRefused = errors.New("event: the Security log can't be written, so gated actions are refused")

func (d *Def) Gate(ctx context.Context, kv ...any) error {
	if err := d.Audit(ctx, kv...); errors.Is(err, ErrRefused) {
		return err
	}
	return nil
}
