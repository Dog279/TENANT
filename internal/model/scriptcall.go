package model

import (
	"context"
	"encoding/json"
)

type ScriptCaller func(ctx context.Context, name string, args json.RawMessage) (result string, failed bool)

type scriptCallsKey struct{}

type scriptCalls struct {
	open     func(context.Context) ScriptCaller
	tools    map[string]bool
	inScript bool
}

func WithScriptCalls(ctx context.Context, open func(context.Context) ScriptCaller, tools map[string]bool) context.Context {
	return context.WithValue(ctx, scriptCallsKey{}, scriptCalls{open: open, tools: tools})
}

func MarkScriptCall(ctx context.Context) context.Context {
	return context.WithValue(ctx, scriptCallsKey{}, scriptCalls{inScript: true})
}

func ClearScriptCall(ctx context.Context) context.Context {
	if _, ok := ctx.Value(scriptCallsKey{}).(scriptCalls); !ok {
		return ctx
	}
	return context.WithValue(ctx, scriptCallsKey{}, scriptCalls{})
}

func InScriptCall(ctx context.Context) bool {
	s, _ := ctx.Value(scriptCallsKey{}).(scriptCalls)
	return s.inScript
}

func OpenScriptCalls(ctx context.Context) (ScriptCaller, map[string]bool) {
	if s, ok := ctx.Value(scriptCallsKey{}).(scriptCalls); ok && s.open != nil {
		return s.open(ctx), s.tools
	}
	return nil, nil
}
