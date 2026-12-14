package main

// relaychannel.go is the channel seam (TEN-525): what makes the relay, its
// approval cards and its manager Discord's or Telegram's. The relay core
// (discordrelay.go), the approver (discordapprove.go) and the manager
// (discordmgr.go) are written once over it; each channel brings its name, its
// message limit, how its cards read, its catalogued events, and a driver
// that runs its inbound and opens a chat with the operator.
//
// A channel's messages, clicks and buttons travel in the Discord plugin's
// shapes (discord.Inbound, discord.Interaction, discord.Button): the relay
// was built on them, and a Telegram update is translated into them at its
// own edge (telegramrelay.go) rather than the shared code learning a second
// set.

import (
	"context"

	"tenant/internal/logs/event"
	"tenant/internal/plugins/discord"
)

// relayChannel is one channel's identity in the shared relay code.
type relayChannel struct {
	// name is the exec surface, the approval origin, the interrupted-turn
	// record's surface and the cursor file's prefix: "discord", "telegram".
	name string
	// label is the name in a sentence ("Discord"); cmd is the slash command
	// that drives it ("/relay", "/telegram").
	label, cmd string
	// limit is the platform's per-message character cap.
	limit int
	// plain cards carry no Markdown and name the approver by id: Telegram
	// shows "**" and "<@id>" as typed.
	plain bool
	// fileCap caps one inbound file; 0 is the ingestor's own cap.
	fileCap int64
	// discover lets the relay run with no operator, driving nobody, so the
	// user can learn their id from the bot (Telegram's /start, D7).
	discover bool
	// locks is what exec mode off refuses on this channel's turns; nil is
	// relayExecLocks (Discord's, which spares its own post and react).
	locks func(action, cat string) bool
	ev    chanEvents
}

// execLocks is the channel's exec-mode lock.
func (c *relayChannel) execLocks(action, cat string) bool {
	if c.locks == nil {
		return relayExecLocks(action, cat)
	}
	return c.locks(action, cat)
}

// chanEvents are the catalogued events the shared code logs for a channel.
// Each channel's plugin declares its own, with these fields.
type chanEvents struct {
	Received, RelayTurn, Throttled, AttachmentFailed                   *event.Def
	CardPosted, CardFallback, CardNoChannel, CardEditFailed, AckFailed *event.Def
}

// discordChannel is the zero value's meaning everywhere: a relay, an
// approver or a manager with no channel set is Discord's.
var discordChannel = relayChannel{
	name: surfaceDiscord, label: "Discord", cmd: "/relay", limit: discordMsgLimit,
	ev: chanEvents{
		Received: discord.Received, RelayTurn: discord.RelayTurn, Throttled: discord.Throttled,
		AttachmentFailed: discord.AttachmentFailed,
		CardPosted:       discord.CardPosted, CardFallback: discord.CardFallback, CardNoChannel: discord.CardNoChannel,
		CardEditFailed: discord.CardEditFailed, AckFailed: discord.AckFailed,
	},
}

// orDiscord is ch, or Discord's when nil.
func orDiscord(ch *relayChannel) *relayChannel {
	if ch == nil {
		return &discordChannel
	}
	return ch
}

// relayDriver is the part of a channel its manager cannot share: running the
// inbound (Discord's gateway, Telegram's long poll) and finding the chat to
// reach the operator in.
type relayDriver interface {
	// serve wires rl to the channel's inbound and runs it under ctx,
	// returning once started; rep is how it reports trouble.
	serve(ctx context.Context, rl *relay, rep relayReport)
	// openDM is the chat with userID: Discord opens a DM channel, Telegram's
	// private chat id is the user id.
	openDM(ctx context.Context, userID string) (string, error)
}

// relayReport is how a running driver tells its manager what went wrong:
// fatal for a stop it cannot recover from (a revoked token), trouble for a
// state it waits out (Telegram's token polled elsewhere), nil once it clears.
type relayReport struct {
	fatal   func(error)
	trouble func(error)
}

// relayParts is what building a channel's agent yields for its manager.
type relayParts struct {
	runner   relayRunner
	drv      relayDriver
	approver *cardApprover
	sender   messageSender
}

// discordDriver runs the Discord gateway for a relay.
type discordDriver struct {
	svc   *discord.Service
	token string
}

func (d discordDriver) serve(ctx context.Context, rl *relay, rep relayReport) {
	rl.reader = d.svc // the catch-up after a READY (TEN-499)
	gw := &discord.Gateway{
		Token:         d.token,
		GetURL:        d.svc.GatewayURL,
		OnMessage:     rl.handleInbound,
		OnInteraction: rl.handleInteraction,
		OnReady:       rl.ready, // the bot id, then the DMs missed while down (TEN-499)
		OnFatal:       rep.fatal,
	}
	// Run returns nil once ctx ends; an error is a fatal close, which OnFatal
	// already reported and Run's Connection activity records as failed.
	go gw.Run(ctx)
}

func (d discordDriver) openDM(ctx context.Context, userID string) (string, error) {
	return d.svc.OpenDM(ctx, userID)
}
