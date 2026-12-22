package main

import (
	"context"
	"crypto/rand"
	"encoding/base32"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"tenant/internal/agent"
	"tenant/internal/approval"
	"tenant/internal/control"
	"tenant/internal/model"
	"tenant/internal/plugins/discord"
)

const approvalTimeout = 10 * time.Minute

const ackTimeout = 2500 * time.Millisecond

const (
	cardStyleV2     = "v2"
	cardStyleLegacy = "legacy"
)

type cardIO interface {
	Send(ctx context.Context, channelID, content string) error
	SendComponents(ctx context.Context, channelID, content string, buttons []discord.Button) (messageID string, err error)
	SendCard(ctx context.Context, channelID, content string, buttons []discord.Button) (messageID string, err error)
	RespondInteraction(ctx context.Context, interactionID, token, content string) error
	RespondUpdate(ctx context.Context, in discord.Interaction, content string, buttons []discord.Button, v2 bool) error
	RespondEphemeral(ctx context.Context, in discord.Interaction, text string) error
	EditMessage(ctx context.Context, channelID, messageID, content string, buttons []discord.Button, v2 bool) error
}

type pendingApproval struct {
	reply    chan cardVerdict
	channel  string
	msgID    string
	v2       bool
	action   string
	detail   string
	note     string
	postedAt time.Time
}

type cardVerdict struct {
	ok bool
	by string
}

type cardApprover struct {
	io        cardIO
	ch        *relayChannel
	log       *slog.Logger
	timeout   time.Duration
	cardStyle string
	notify    func(string)
	now       func() time.Time

	mu      sync.Mutex
	channel string
	pending map[string]*pendingApproval
	tooLong bool
}

func newDiscordApprover(io cardIO, log *slog.Logger) *cardApprover {
	return &cardApprover{
		io: io, log: log, timeout: approvalTimeout, cardStyle: cardStyleV2, now: time.Now,
		pending: map[string]*pendingApproval{},
	}
}

func (a *cardApprover) configure(timeout time.Duration, style string, notify func(string)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if timeout > 0 {
		a.timeout = timeout
	}
	if style != "" {
		a.cardStyle = style
	}
	if notify != nil {
		a.notify = notify
	}
}

func (a *cardApprover) knobs() (time.Duration, string, func(string)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.timeout, a.cardStyle, a.notify
}

func (a *cardApprover) setChannel(ch string) {
	a.mu.Lock()
	a.channel = ch
	a.mu.Unlock()
}

func (a *cardApprover) curChannel() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.channel
}

func approvalButtons(nonce string, disabled bool) []discord.Button {
	return []discord.Button{
		{Label: "Approve", Emoji: "✅", CustomID: "approve:" + nonce, Style: 3, Disabled: disabled},
		{Label: "Deny", Emoji: "⛔", CustomID: "deny:" + nonce, Style: 4, Disabled: disabled},
	}
}

func (a *cardApprover) kind() *relayChannel { return orDiscord(a.ch) }

func (a *cardApprover) cardText(p *pendingApproval) string {
	if a.kind().plain {
		return strings.TrimSpace("Approval needed: " + actionText(p.action) + "\n" + joinAsk(p.detail, p.note))
	}
	return "**Approval needed:** " + a.code(strings.ReplaceAll(actionText(p.action), "`", "ˋ")) + codeBlock(p.detail) + codeBlock(p.note)
}

func codeBlock(s string) string {
	if s == "" {
		return ""
	}
	return "\n```\n" + strings.ReplaceAll(s, "``", "`\u200b`") + "\n```"
}

func (a *cardApprover) verdictText(p *pendingApproval, verdict, by string, at time.Time) string {
	var line string
	switch verdict {
	case "approved":
		line = "✅ Approved"
	case "denied":
		line = "⛔ Denied"
	default:
		line = "⌛ Expired — auto-denied"
	}
	switch {
	case by != "" && a.kind().plain:
		line += " by " + by
	case by != "":
		line += " by <@" + by + ">"
	}
	line += " · " + at.UTC().Format("15:04 UTC")
	return a.cardText(p) + "\n\n" + line
}

func (a *cardApprover) Confirm(ctx context.Context, action, detail string) bool {
	return a.decide(ctx, action, agent.ScriptDetail(ctx, detail)) == control.ApproveOnce
}

func (a *cardApprover) decide(ctx context.Context, action, detail string) control.ApprovalDecision {
	channel := a.curChannel()
	if channel == "" || a.io == nil {
		a.kind().ev.CardNoChannel.Log(ctx, "action", action)
		return control.DenyOnce
	}
	shown, note := askParts(ctx, detail)
	tooLong := tooLongToOffer(action, detail)
	a.mu.Lock()
	a.tooLong = tooLong
	a.mu.Unlock()
	if tooLong {
		a.logInfo(a.kind().name+" approval not offered: the definition does not fit a card", "channel", channel, "action", action)
		text := "**A tool definition is waiting**" + codeBlock(shown) + "\n" + readItWhole
		if a.kind().plain {
			text = "A tool definition is waiting\n" + shown + "\n" + readItWhole
		}
		a.post(channel, text)
		return control.DenyOnce
	}
	nonce := genNonce()
	p := &pendingApproval{reply: make(chan cardVerdict, 1), channel: channel, action: action, detail: shown, note: note, postedAt: a.now()}
	a.mu.Lock()
	a.pending[nonce] = p
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		delete(a.pending, nonce)
		a.mu.Unlock()
	}()

	a.postCard(ctx, nonce, p)

	timeout, _, _ := a.knobs()
	tctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	select {
	case v := <-p.reply:
		approval.DecidedBy(ctx, a.kind().name+":"+v.by, "nonce", nonce)
		if v.ok {
			return control.ApproveOnce
		}
		return control.DenyOnce
	case <-tctx.Done():
		a.expire(nonce, p)
		approval.DecidedBy(ctx, "", "nonce", nonce)
		return control.Expired
	}
}

func (a *cardApprover) postCard(ctx context.Context, nonce string, p *pendingApproval) {
	content := a.cardText(p)
	buttons := approvalButtons(nonce, false)
	timeout, style, notify := a.knobs()
	if style != cardStyleLegacy {
		id, err := a.io.SendCard(ctx, p.channel, content, buttons)
		if err == nil {
			a.setCard(p, id, true)
			a.kind().ev.CardPosted.Log(ctx, "message", id, "channel", p.channel, "layout", "v2", "action", p.action)
			return
		}
		a.kind().ev.CardFallback.Log(ctx, "fallback", "legacy buttons", "channel", p.channel, "err", err)
	}
	id, err := a.io.SendComponents(ctx, p.channel, content, buttons)
	if err == nil {
		a.setCard(p, id, false)
		a.kind().ev.CardPosted.Log(ctx, "message", id, "channel", p.channel, "layout", "legacy", "action", p.action)
		return
	}
	a.kind().ev.CardFallback.Log(ctx, "fallback", "a text prompt", "channel", p.channel, "err", err)
	if notify != nil {
		notify(a.kind().name + " approval: buttons failed to post in " + p.channel + " — sent a text prompt instead (reply APPROVE-" + nonce + " / deny)")
	}
	a.post(p.channel, fmt.Sprintf("%s\nReply %s to approve or %s (auto-denies in %s).", content, a.code("APPROVE-"+nonce), a.code("deny"), timeout))
}

func (a *cardApprover) setCard(p *pendingApproval, msgID string, v2 bool) {
	a.mu.Lock()
	p.msgID, p.v2 = msgID, v2
	a.mu.Unlock()
}

func (a *cardApprover) card(p *pendingApproval) (msgID string, v2 bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return p.msgID, p.v2
}

func (a *cardApprover) expire(nonce string, p *pendingApproval) {
	a.logInfo(a.kind().name+" approval expired — denied", "channel", p.channel, "action", p.action,
		"waited", a.now().Sub(p.postedAt).Round(time.Second))
	if msgID, v2 := a.card(p); msgID != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := a.io.EditMessage(ctx, p.channel, msgID, a.verdictText(p, "expired", "", a.now()), approvalButtons(nonce, true), v2); err == nil {
			return
		} else {
			a.kind().ev.CardEditFailed.Log(ctx, "message", msgID, "verdict", "expired", "err", err)
		}
	}
	a.post(p.channel, fmt.Sprintf("⌛ approval %s expired — denied.", a.code(nonce)))
}

func (a *cardApprover) freeze(nonce string, p *pendingApproval, verdict, by string) {
	msgID, v2 := a.card(p)
	if msgID == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := a.io.EditMessage(ctx, p.channel, msgID, a.verdictText(p, verdict, by, a.now()), approvalButtons(nonce, true), v2); err != nil {
		a.kind().ev.CardEditFailed.Log(ctx, "message", msgID, "verdict", verdict, "err", err)
	}
}

func (a *cardApprover) tryConsume(in discord.Inbound) bool {
	text := strings.ToLower(strings.TrimSpace(in.Content))
	a.mu.Lock()
	channel := a.channel
	if len(a.pending) > 0 && (text == "deny" || text == "no") {
		type hit struct {
			nonce string
			p     *pendingApproval
		}
		var denied []hit
		for nonce, p := range a.pending {
			trySignal(p.reply, cardVerdict{false, in.AuthorID})
			denied = append(denied, hit{nonce, p})
		}
		a.mu.Unlock()
		for _, h := range denied {
			a.freeze(h.nonce, h.p, "denied", in.AuthorID)
			a.logInfo(a.kind().name+" approval resolved", "outcome", "denied", "via", "text", "by", in.AuthorID,
				"channel", h.p.channel, "action", h.p.action, "latency", a.now().Sub(h.p.postedAt).Round(time.Millisecond))
		}
		a.post(channel, "⛔ denied.")
		return true
	}
	for nonce, p := range a.pending {
		n := strings.ToLower(nonce)
		if text == "approve-"+n || text == n {
			trySignal(p.reply, cardVerdict{true, in.AuthorID})
			a.mu.Unlock()
			a.freeze(nonce, p, "approved", in.AuthorID)
			a.logInfo(a.kind().name+" approval resolved", "outcome", "approved", "via", "text", "by", in.AuthorID,
				"channel", p.channel, "action", p.action, "latency", a.now().Sub(p.postedAt).Round(time.Millisecond))
			a.post(channel, "✅ approved.")
			return true
		}
	}
	refuse := a.tooLong && approvesByWord(text)
	a.tooLong = a.tooLong && !refuse
	a.mu.Unlock()
	if refuse {
		a.post(channel, readItWhole)
	}
	return refuse
}

func (a *cardApprover) tryInteraction(in discord.Interaction) bool {
	approve, nonce, ok := parseButtonID(in.CustomID)
	if !ok {
		return false
	}
	a.mu.Lock()
	p, tooLong := a.pending[nonce], a.tooLong
	a.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), ackTimeout)
	defer cancel()
	if p == nil {
		stale := "⌛ This approval already resolved or expired."
		if approve && tooLong {
			stale += "\n" + readItWhole
		}
		if err := a.io.RespondEphemeral(ctx, in, stale); err != nil {
			a.kind().ev.AckFailed.Log(ctx, "click", "stale", "err", err)
		}
		return true
	}
	verdict := "approved"
	if !approve {
		verdict = "denied"
	}
	_, v2 := a.card(p)
	if err := a.io.RespondUpdate(ctx, in, a.verdictText(p, verdict, in.UserID, a.now()), approvalButtons(nonce, true), v2); err != nil {
		a.kind().ev.AckFailed.Log(ctx, "click", verdict, "err", err)
	}
	trySignal(p.reply, cardVerdict{approve, in.UserID})
	a.logInfo(a.kind().name+" approval resolved", "outcome", verdict, "via", "button", "by", in.UserID,
		"channel", p.channel, "action", p.action, "latency", a.now().Sub(p.postedAt).Round(time.Millisecond))
	return true
}

func (a *cardApprover) ackEphemeral(in discord.Interaction, text string) {
	if a.io == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), ackTimeout)
	defer cancel()
	if err := a.io.RespondEphemeral(ctx, in, text); err != nil {
		a.kind().ev.AckFailed.Log(ctx, "click", "ignored", "err", err)
	}
}

func parseButtonID(custom string) (approve bool, nonce string, ok bool) {
	if n, found := strings.CutPrefix(custom, "approve:"); found {
		return true, n, true
	}
	if n, found := strings.CutPrefix(custom, "deny:"); found {
		return false, n, true
	}
	return false, "", false
}

func (a *cardApprover) post(channel, content string) {
	if a.io == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_ = a.io.Send(ctx, channel, content)
}

func (a *cardApprover) code(s string) string {
	if a.kind().plain {
		return s
	}
	return "`" + s + "`"
}

func (a *cardApprover) logInfo(msg string, kv ...any) {
	if a.log != nil {
		a.log.Info(msg, kv...)
	}
}

func trySignal[T any](ch chan T, v T) {
	select {
	case ch <- v:
	default:
	}
}

func genNonce() string {
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		return "XXXXXX"
	}
	s := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b)
	if len(s) > 6 {
		s = s[:6]
	}
	return s
}

const (
	chatDetailMax = 600
	chatNoteMax   = 300
	chatActionMax = 100
	chatCutRoom   = 40
)

const readItWhole = "It is too long to show whole here, so it can't be approved from this chat. Read and accept all of it with /mcp held <label> in the terminal, or on the dashboard's Remote services page."

func tooLongToOffer(action, detail string) bool {
	return action == actionMCPChanged && utf8.RuneCountInString(plainDetail(detail)) > chatDetailMax
}

func approvesByWord(text string) bool {
	return text == "approve" || strings.HasPrefix(text, "approve-")
}

var padding = regexp.MustCompile(`[\p{Zs}\t\x{2800}]{9,}`)

func askText(ctx context.Context, detail string) string { return joinAsk(askParts(ctx, detail)) }

func joinAsk(detail, note string) string { return strings.TrimSpace(detail + "\n" + note) }

func askParts(ctx context.Context, detail string) (shown, note string) {
	return clipDetail(detail, chatDetailMax), clipLine(model.AskNote(ctx), chatNoteMax)
}

func actionText(action string) string {
	return clipLine(strings.ReplaceAll(action, "\n", "⏎"), chatActionMax)
}

func clipLine(s string, max int) string { return strings.ReplaceAll(clipDetail(s, max), "\n", " ") }

func plainDetail(s string) string {
	return padding.ReplaceAllStringFunc(strings.TrimSpace(control.VisibleText(s)), func(run string) string {
		return fmt.Sprintf("⟨%d spaces⟩", utf8.RuneCountInString(run))
	})
}

func clipDetail(s string, max int) string {
	s = plainDetail(s)
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	room := max - chatCutRoom
	head := room * 2 / 3
	return fmt.Sprintf("%s\n… %d characters not shown …\n%s", string(r[:head]), len(r)-room, string(r[len(r)-(room-head):]))
}
