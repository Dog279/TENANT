package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"tenant/internal/model"
	"tenant/internal/runtrace"
)

type EligibilityFunc func(toolName, result string, isErr bool, err error) bool

type RetryDecorator struct {
	Inner      ToolDispatcher
	Eligible   EligibilityFunc
	Backoff    time.Duration
	MaxRetries int
	Observer   func(Event)
}

func (r *RetryDecorator) Dispatch(ctx context.Context, call model.ToolCall) (string, bool, error) {
	if r.Inner == nil {
		return "", true, errors.New("retry decorator: nil Inner dispatcher")
	}
	if r.Eligible == nil || r.MaxRetries <= 0 {
		return r.Inner.Dispatch(ctx, call)
	}
	backoff := r.Backoff
	if backoff <= 0 {
		backoff = time.Second
	}
	for attempt := 0; attempt <= r.MaxRetries; attempt++ {
		result, isErr, err := r.Inner.Dispatch(ctx, call)
		if err == nil && !isErr {
			return result, false, nil
		}
		if !r.Eligible(call.Name, result, isErr, err) || attempt == r.MaxRetries {
			return result, isErr, err
		}
		if r.Observer != nil {
			reason := ""
			switch {
			case err != nil:
				reason = err.Error()
			case isErr:
				reason = result
			}
			r.Observer(Event{
				Kind:    EventRetry,
				TraceID: runtrace.IDFromContext(ctx),
				Tool:    call.Name,
				Text:    fmt.Sprintf("attempt %d/%d: %s", attempt+1, r.MaxRetries, reason),
				IsErr:   true,
			})
		}
		if span := runtrace.SpanFromContext(ctx); span != nil {
			span.AddRetry()
		}
		select {
		case <-time.After(backoff << attempt):
		case <-ctx.Done():
			return "", false, ctx.Err()
		}
	}
	return "", false, nil
}

func (r *RetryDecorator) Refuses(ctx context.Context, call model.ToolCall) (string, bool) {
	return Refusal(ctx, r.Inner, call)
}

func DefaultEligibleTransient(toolName, result string, isErr bool, err error) bool {
	if mutatingTools[toolName] || strings.HasPrefix(toolName, "fleet_") {
		return false
	}
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return false
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return true
		}
		return false
	}
	if !isErr {
		return false
	}
	lower := strings.ToLower(result)
	for _, transient := range transientResultSubstrings {
		if strings.Contains(lower, transient) {
			return true
		}
	}
	return false
}

var mutatingTools = map[string]bool{
	"sql_exec":              true,
	"web_click":             true,
	"web_fill":              true,
	"web_select":            true,
	"x_post":                true,
	"imessage_send":         true,
	"gsuite_send":           true,
	"gsuite_send_email":     true,
	"memory_remember":       true,
	"discord_send_message":  true,
	"telegram_send_message": true,
	"discord_react":         true,
	"op_create":             true,
	"op_edit":               true,
	"op_delete":             true,
}

var transientResultSubstrings = []string{
	"context deadline exceeded",
	"connection refused",
	"i/o timeout",
	"no such host",
	"connection reset",
	"database is locked",
	"timeout exceeded",
}
