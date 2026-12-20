package main

import (
	"context"

	"tenant/internal/agent"
)

type offsiteConfirm func(ctx context.Context, action, detail string) bool

type offsiteConfirmKey struct{}

func withOffsiteConfirm(ctx context.Context, c offsiteConfirm) context.Context {
	if c == nil {
		return ctx
	}
	return context.WithValue(ctx, offsiteConfirmKey{}, c)
}

func offsiteConfirmFrom(ctx context.Context) offsiteConfirm {
	c, _ := ctx.Value(offsiteConfirmKey{}).(offsiteConfirm)
	return c
}

type offsiteLockKey struct{}

func withOffsiteLock(ctx context.Context, locked func(action string) bool) context.Context {
	if locked == nil {
		return ctx
	}
	return context.WithValue(ctx, offsiteLockKey{}, locked)
}

func offsiteLocked(ctx context.Context, action string) bool {
	locked, _ := ctx.Value(offsiteLockKey{}).(func(string) bool)
	return locked != nil && locked(action)
}

func originConfirm(broker offsiteConfirm) offsiteConfirm {
	return func(ctx context.Context, action, detail string) bool {
		if c := offsiteConfirmFrom(ctx); c != nil && !agent.FromScript(ctx) {
			return c(ctx, action, detail)
		}
		if broker == nil {
			return false
		}
		return broker(ctx, action, detail)
	}
}
