package main

import (
	"context"
	"strings"

	"tenant/internal/agent"
	"tenant/internal/model"
	"tenant/internal/plugins/discord"
)

var relayExecCategories = []string{catExec, catWrite, catDestructive, catSandbox, catSend}

func relayExecLocks(action, cat string) bool {
	switch action {
	case discord.ActionSendMessage, discord.ActionReact:
		return false
	}
	return containsString(relayExecCategories, cat)
}

type discordRegistry struct {
	live agent.ToolRegistry
}

func (r *discordRegistry) Get(name string) (model.ToolSpec, bool) { return r.live.Get(name) }
func (r *discordRegistry) Search(ctx context.Context, emb []float32, k int) ([]model.ToolSpec, error) {
	return r.live.Search(ctx, emb, k)
}
func (r *discordRegistry) All() []model.ToolSpec { return r.live.All() }

func (r *discordRegistry) CoreTools() []model.ToolSpec { return coreToolsOf(r.live) }

func restrictForDiscord(live agent.ToolRegistry, inner agent.ToolDispatcher) (*discordRegistry, *restrictedDispatcher) {
	return &discordRegistry{live: live}, &restrictedDispatcher{inner: inner}
}

type restrictedDispatcher struct {
	inner agent.ToolDispatcher
}

func (d *restrictedDispatcher) Dispatch(ctx context.Context, call model.ToolCall) (string, bool, error) {
	return d.inner.Dispatch(ctx, call)
}

func (d *restrictedDispatcher) Refuses(ctx context.Context, call model.ToolCall) (string, bool) {
	return agent.Refusal(ctx, d.inner, call)
}

type discordRoutingDispatcher struct {
	discord agent.ToolDispatcher
	rest    agent.ToolDispatcher
}

func (d *discordRoutingDispatcher) Dispatch(ctx context.Context, call model.ToolCall) (string, bool, error) {
	if strings.HasPrefix(call.Name, "discord_") {
		return d.discord.Dispatch(ctx, call)
	}
	return d.rest.Dispatch(ctx, call)
}

func (d *discordRoutingDispatcher) Refuses(ctx context.Context, call model.ToolCall) (string, bool) {
	if strings.HasPrefix(call.Name, "discord_") {
		return agent.Refusal(ctx, d.discord, call)
	}
	return agent.Refusal(ctx, d.rest, call)
}
