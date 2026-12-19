package main

import (
	"context"
	"encoding/json"

	"tenant/internal/model"
)

type fakePlugin struct {
	name    string
	lastHit *string
}

func (f fakePlugin) Tools() []model.ToolSpec {
	return []model.ToolSpec{{Name: f.name + "_do", Parameters: json.RawMessage(`{}`)}}
}
func (f fakePlugin) Dispatch(_ context.Context, c model.ToolCall) (string, bool, error) {
	*f.lastHit = f.name
	return "ok:" + f.name, false, nil
}

func testPluginFlags(set ...func(*pluginFlags)) *pluginFlags {
	pf := &pluginFlags{}
	for _, f := range set {
		f(pf)
	}
	return pf
}
