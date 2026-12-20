package model

import (
	"context"
	"encoding/json"
)

type ScriptCaller func(ctx context.Context, name string, args json.RawMessage) (result string, failed bool)

type scriptCallsKey struct{}

type scriptCalls struct {
	open  func(context.Context) ScriptCaller
	tools map[string]bool
}

func WithScriptCalls(ctx context.Context, open func(context.Context) ScriptCaller, tools map[string]bool) context.Context {
	return context.WithValue(ctx, scriptCallsKey{}, scriptCalls{open: open, tools: tools})
}

func OpenScriptCalls(ctx context.Context) (ScriptCaller, map[string]bool) {
	if s, ok := ctx.Value(scriptCallsKey{}).(scriptCalls); ok && s.open != nil {
		return s.open(ctx), s.tools
	}
	return nil, nil
}
