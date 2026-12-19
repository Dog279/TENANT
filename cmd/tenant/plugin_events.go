package main

import (
	"context"
	"errors"
)

func (d *pluginDescriptor) logStart(ctx context.Context, err error) {
	switch {
	case d.Events == nil || errors.Is(err, errNotConfigured):
	case err != nil:
		d.Events.StartFailed.Log(ctx, "err", err)
	default:
		d.Events.Started.Log(ctx)
	}
}

func logPluginToggle(label, target string, on bool, tools int) {
	d, ok := plugins().Get(label)
	if !ok || d.Events == nil {
		return
	}
	def := d.Events.Disabled
	if on {
		def = d.Events.Enabled
	}
	def.Log(context.Background(), "target", target, "tools", tools)
}
