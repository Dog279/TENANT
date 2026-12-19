package main

import (
	"context"
	"fmt"
	"strings"

	"tenant/internal/agent"
	"tenant/internal/model"
)

func fanOut(name string) bool {
	return strings.HasPrefix(name, "team") || strings.HasPrefix(name, "orchestr") || name == "spawn_agent"
}

func readCommsSafe(sp model.ToolSpec) bool {
	return !fanOut(sp.Name) && !sp.Gated
}

func execAllowed(model.ToolSpec) bool {
	return true
}

type restrictedView struct {
	inner   agent.ToolRegistry
	allow   func(model.ToolSpec) bool
	deny    func(name string) bool
	surface string
}

func (v *restrictedView) permitted(sp model.ToolSpec) bool {
	if v.deny != nil && v.deny(sp.Name) {
		return false
	}
	return v.allow(sp)
}

func (v *restrictedView) Get(name string) (model.ToolSpec, bool) {
	sp, ok := v.inner.Get(name)
	if !ok || !v.permitted(sp) {
		return model.ToolSpec{}, false
	}
	return sp, true
}

func (v *restrictedView) All() []model.ToolSpec {
	full := v.inner.All()
	out := make([]model.ToolSpec, 0, len(full))
	for _, sp := range full {
		if v.permitted(sp) {
			out = append(out, sp)
		}
	}
	return out
}

func (v *restrictedView) Search(ctx context.Context, embedding []float32, k int) ([]model.ToolSpec, error) {
	extra := 0
	for _, sp := range v.inner.All() {
		if !v.permitted(sp) {
			extra++
		}
	}
	ranked, err := v.inner.Search(ctx, embedding, k+extra)
	if err != nil {
		return nil, err
	}
	out := make([]model.ToolSpec, 0, len(ranked))
	for _, sp := range ranked {
		if v.permitted(sp) {
			out = append(out, sp)
		}
	}
	return out, nil
}

func (v *restrictedView) CoreTools() []model.ToolSpec {
	var out []model.ToolSpec
	for _, sp := range coreToolsOf(v.inner) {
		if v.permitted(sp) {
			out = append(out, sp)
		}
	}
	return out
}

func coreToolsOf(r agent.ToolRegistry) []model.ToolSpec {
	if cl, ok := r.(agent.CoreToolLister); ok {
		return cl.CoreTools()
	}
	return nil
}

var (
	_ agent.ToolRegistry   = (*restrictedView)(nil)
	_ agent.CoreToolLister = (*restrictedView)(nil)
)

func restrictSurface(full agent.ToolRegistry, inner agent.ToolDispatcher, surface string, allow func(model.ToolSpec) bool, extraDeny func(name string) bool) (*restrictedView, *readCommsDispatcher) {
	view := &restrictedView{inner: full, allow: allow, deny: extraDeny, surface: surface}
	return view, &readCommsDispatcher{inner: inner, view: view, surface: surface}
}

func restrictReadComms(full agent.ToolRegistry, inner agent.ToolDispatcher, surface string, extraDeny func(name string) bool) (*restrictedView, *readCommsDispatcher) {
	return restrictSurface(full, inner, surface, readCommsSafe, extraDeny)
}

func restrictExec(full agent.ToolRegistry, inner agent.ToolDispatcher, surface string, extraDeny func(name string) bool) (*restrictedView, *readCommsDispatcher) {
	return restrictSurface(full, inner, surface, execAllowed, extraDeny)
}

type readCommsDispatcher struct {
	inner   agent.ToolDispatcher
	view    *restrictedView
	surface string
}

func (d *readCommsDispatcher) Dispatch(ctx context.Context, call model.ToolCall) (string, bool, error) {
	if _, ok := d.view.Get(call.Name); !ok {
		return fmt.Sprintf("%q is not available to %s — these runs are UNATTENDED and read/research-only "+
			"(exec / write / destructive / outbound-send, job-scheduling, and team/orchestra are disabled). "+
			"Report what you found instead of attempting that action.", call.Name, d.surface), true, nil
	}
	return d.inner.Dispatch(ctx, call)
}

func (d *readCommsDispatcher) Refuses(ctx context.Context, call model.ToolCall) (string, bool) {
	if _, ok := d.view.Get(call.Name); !ok {
		return "", false
	}
	return agent.Refusal(ctx, d.inner, call)
}
