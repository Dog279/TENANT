package model

import (
	"context"
	"encoding/json"
)

type ScriptCaller func(ctx context.Context, name string, args json.RawMessage) (result string, failed bool)

type scriptCallsKey struct{}

func WithScriptCalls(ctx context.Context, open func(context.Context) ScriptCaller) context.Context {
	return context.WithValue(ctx, scriptCallsKey{}, open)
}

func OpenScriptCalls(ctx context.Context) ScriptCaller {
	if open, ok := ctx.Value(scriptCallsKey{}).(func(context.Context) ScriptCaller); ok && open != nil {
		return open(ctx)
	}
	return nil
}
