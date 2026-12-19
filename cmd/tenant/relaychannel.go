package main

import (
	"context"

	"tenant/internal/logs/catalog"
	"tenant/internal/logs/event"
	"tenant/internal/plugins/discord"
)

type relayChannel struct {
	name       string
	label, cmd string
	limit      int
	plain      bool
	fileCap    int64
	discover   bool
	locks      func(action, cat string) bool
	validID    func(string) error
	execAudit  *event.Def
	ev         chanEvents
}

func (c *relayChannel) execLocks(action, cat string) bool {
	if c.locks == nil {
		return relayExecLocks(action, cat)
	}
	return c.locks(action, cat)
}

type chanEvents struct {
	Received, RelayTurn, Throttled, AttachmentFailed                   *event.Def
	CardPosted, CardFallback, CardNoChannel, CardEditFailed, AckFailed *event.Def
}

var discordChannel = relayChannel{
	name: surfaceDiscord, label: "Discord", cmd: "/relay", limit: discordMsgLimit, execAudit: catalog.RelayExecMode,
	ev: chanEvents{
		Received: discord.Received, RelayTurn: discord.RelayTurn, Throttled: discord.Throttled,
		AttachmentFailed: discord.AttachmentFailed,
		CardPosted:       discord.CardPosted, CardFallback: discord.CardFallback, CardNoChannel: discord.CardNoChannel,
		CardEditFailed: discord.CardEditFailed, AckFailed: discord.AckFailed,
	},
}

func orDiscord(ch *relayChannel) *relayChannel {
	if ch == nil {
		return &discordChannel
	}
	return ch
}

type relayDriver interface {
	serve(ctx context.Context, rl *relay, fatal func(error))
	openDM(ctx context.Context, userID string) (string, error)
}

type relayParts struct {
	runner   relayRunner
	drv      relayDriver
	approver *cardApprover
	sender   messageSender
}

type discordDriver struct {
	svc   *discord.Service
	token string
}

func (d discordDriver) serve(ctx context.Context, rl *relay, fatal func(error)) {
	rl.reader = d.svc
	gw := &discord.Gateway{
		Token:         d.token,
		GetURL:        d.svc.GatewayURL,
		OnMessage:     rl.handleInbound,
		OnInteraction: rl.handleInteraction,
		OnReady:       rl.ready,
		OnFatal:       fatal,
	}
	go gw.Run(ctx)
}

func (d discordDriver) openDM(ctx context.Context, userID string) (string, error) {
	return d.svc.OpenDM(ctx, userID)
}
