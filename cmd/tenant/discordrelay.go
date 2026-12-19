package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"tenant/internal/agent"
	"tenant/internal/attach"
	"tenant/internal/logs/event"
	"tenant/internal/model"
	"tenant/internal/plugins/discord"
)

const maxInboundLen = 4000

const discordMsgLimit = 2000

type relayRunner interface {
	Turn(ctx context.Context, req agent.TurnRequest) (*agent.TurnResult, error)
	Interject(msg string)
}

type messageSender interface {
	Send(ctx context.Context, channelID, content string) error
}

type channelReader interface {
	ReadChannel(ctx context.Context, channelID string, limit int) ([]discord.Message, error)
}

type relay struct {
	runner     relayRunner
	sender     messageSender
	operatorID string
	botID      string
	rl         *rateLimiter
	approver   *cardApprover
	confirm    offsiteConfirm
	locked     func(string) bool
	degraded   func() bool
	ingest     func(text string)
	files      *attachmentIngestor
	images     *attach.Store
	dataDir    string
	stopping   func() bool
	reader     channelReader
	ch         *relayChannel
	cursorFile string

	mu     sync.Mutex
	base   context.Context
	active bool
	cancel context.CancelFunc
	cursor map[string]string
}

func (r *relay) kind() *relayChannel { return orDiscord(r.ch) }

func newRelay(runner relayRunner, sender messageSender, operatorID string) *relay {
	return &relay{
		runner: runner, sender: sender,
		operatorID: strings.TrimSpace(operatorID),
		rl:         newRateLimiter(6, 30*time.Second),
		base:       context.Background(),
	}
}

func (r *relay) Start(ctx context.Context) {
	r.mu.Lock()
	r.base = ctx
	r.cursor = map[string]string{}
	if r.dataDir != "" {
		if b, err := os.ReadFile(r.cursorPath()); err == nil {
			_ = json.Unmarshal(b, &r.cursor)
		} else if !errors.Is(err, fs.ErrNotExist) {
			sysConfigNotLoaded.Log(ctx, "path", r.cursorPath(), "fallback", "no "+r.kind().label+" catch-up this start", "err", err)
		}
	}
	r.mu.Unlock()
}

func (r *relay) cursorPath() string {
	return filepath.Join(r.dataDir, cmp.Or(r.cursorFile, r.kind().name+"-cursor.json"))
}

func (r *relay) setBotID(id string) {
	r.mu.Lock()
	r.botID = id
	r.mu.Unlock()
}

func (r *relay) ready(botID string) {
	r.setBotID(botID)
	r.catchUp()
}

func snowflake(id string) uint64 {
	n, _ := strconv.ParseUint(id, 10, 64)
	return n
}

func (r *relay) accept(channelID, messageID string) bool {
	id := snowflake(messageID)
	if id == 0 {
		return true
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if id <= snowflake(r.cursor[channelID]) {
		return false
	}
	r.cursor[channelID] = messageID
	if r.dataDir != "" {
		if b, err := json.Marshal(r.cursor); err == nil {
			if err := atomicWrite(r.cursorPath(), b); err != nil {
				sysNotSaved.Log(context.Background(), "what", "the "+r.kind().label+" cursor", "path", r.cursorPath(), "err", err)
			}
		}
	}
	return true
}

func (r *relay) catchUp() {
	r.mu.Lock()
	reader, base := r.reader, r.base
	cursors := make(map[string]string, len(r.cursor))
	for ch, id := range r.cursor {
		cursors[ch] = id
	}
	r.mu.Unlock()
	if reader == nil || len(cursors) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(base, 10*time.Second)
	defer cancel()
	for ch, cur := range cursors {
		msgs, err := reader.ReadChannel(ctx, ch, 20)
		if err != nil {
			discord.CatchUpFailed.Log(ctx, "channel", ch, "err", err)
			continue
		}
		var missed []discord.Message
		for _, m := range msgs {
			if snowflake(m.ID) > snowflake(cur) {
				missed = append(missed, m)
			}
		}
		if len(missed) == 0 {
			continue
		}
		slices.SortFunc(missed, func(a, b discord.Message) int { return cmp.Compare(snowflake(a.ID), snowflake(b.ID)) })
		discord.CaughtUp.Log(ctx, "channel", ch, "n", len(missed))
		for _, m := range missed {
			r.handleInbound(discord.Inbound{
				MessageID: m.ID, ChannelID: cmp.Or(m.ChannelID, ch),
				AuthorID: m.Author.ID, AuthorBot: m.Author.Bot, Content: m.Content,
			})
		}
	}
}

func (r *relay) handleInbound(in discord.Inbound) {
	if in.AuthorBot {
		return
	}

	if in.GuildID != "" {
		r.mu.Lock()
		bid := r.botID
		r.mu.Unlock()
		if bid == "" {
			return
		}
		if !isMentioned(in.Content, bid) {
			return
		}
		in.Content = stripMention(in.Content, bid)
	} else {
		if r.operatorID == "" || in.AuthorID != r.operatorID {
			return
		}
		if !r.accept(in.ChannelID, in.MessageID) {
			return
		}
	}

	r.kind().ev.Received.Log(context.Background(), "message", in.MessageID, "channel", in.ChannelID, "guild", in.GuildID,
		"author", in.AuthorID, "bytes", len(in.Content), "attachments", len(in.Attachments), "text", in.Content)

	if r.approver != nil && r.operatorID != "" && in.AuthorID == r.operatorID && r.approver.tryConsume(in) {
		return
	}
	atts := in.Attachments
	if r.files == nil || r.operatorID == "" || in.AuthorID != r.operatorID {
		atts = nil
	}
	text := strings.TrimSpace(in.Content)
	if text == "" && len(atts) == 0 {
		return
	}
	if len(text) > maxInboundLen {
		text = text[:maxInboundLen]
	}
	if !r.rl.allow(in.AuthorID) {
		r.kind().ev.Throttled.Log(context.Background(), "author", in.AuthorID, "channel", in.ChannelID)
		r.reply(in.ChannelID, "slow down — rate limited; try again shortly.")
		return
	}

	switch strings.ToLower(text) {
	case "stop", "cancel":
		if r.stopActive() {
			r.reply(in.ChannelID, "stopped the running turn.")
		} else {
			r.reply(in.ChannelID, "nothing is running.")
		}
		return
	}

	if r.degraded != nil && r.degraded() {
		r.reply(in.ChannelID, "⚠ the model is unavailable on the host right now (running on a local fallback). I'm not answering with a stub — try again once it's back, or fix it at the console with /model.")
		return
	}

	if len(atts) > 0 {
		go r.ingestAndRoute(in.ChannelID, in.MessageID, text, atts)
		return
	}
	r.routeTurn(in.ChannelID, in.MessageID, text)
}

func (r *relay) ingestAndRoute(channelID, messageID, text string, atts []discord.Attachment) {
	r.mu.Lock()
	base := r.base
	r.mu.Unlock()
	if base == nil {
		base = context.Background()
	}
	ctx, cancel := context.WithTimeout(base, attachmentIngestTimeout)
	defer cancel()

	saved, rejected := r.files.Ingest(ctx, atts)
	if len(saved) == 0 && text == "" {
		msg := fmt.Sprintf("no attachments accepted (allowed: png, jpg, gif, webp, heic, pdf, csv, txt, mp4; max %d MB).", r.files.limit()>>20)
		if len(rejected) > 0 {
			msg = "no attachments accepted: " + strings.Join(rejected, "; ")
		}
		r.reply(channelID, msg)
		return
	}
	full := text
	if manifest := attachmentManifest(saved, rejected); manifest != "" {
		if full != "" {
			full += "\n\n"
		}
		full += manifest
	}
	images, notes := r.imagesOf(ctx, saved)
	for _, n := range notes {
		full += "\n" + n
	}
	r.routeTurnWith(channelID, messageID, full, images)
}

func (r *relay) imagesOf(ctx context.Context, saved []savedAttachment) ([]model.Image, []string) {
	if r.images == nil {
		return nil, nil
	}
	var imgs []model.Image
	var notes []string
	for _, s := range saved {
		if !sniffsAsImage(s.Path) {
			continue
		}
		data, err := os.ReadFile(s.Path)
		if err != nil {
			continue
		}
		img, err := r.images.Add(ctx, data, filepath.Base(s.Path))
		if err != nil {
			notes = append(notes, fmt.Sprintf("[image %s not shown: %v]", filepath.Base(s.Path), err))
			continue
		}
		imgs = append(imgs, img)
	}
	return imgs, notes
}

func sniffsAsImage(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	head := make([]byte, 512)
	n, _ := io.ReadFull(f, head)
	return attach.Sniff(head[:n]) != ""
}

func (r *relay) routeTurn(channelID, messageID, text string) {
	r.routeTurnWith(channelID, messageID, text, nil)
}

func (r *relay) routeTurnWith(channelID, messageID, text string, images []model.Image) {
	if r.ingest != nil {
		r.ingest(text)
	}
	if r.start(channelID, messageID, text, images) {
		return
	}
	interjectWithImages(r.runner, text, images)
	r.reply(channelID, "added to the running turn.")
}

func (r *relay) handleInteraction(in discord.Interaction) {
	if r.operatorID == "" || in.UserID != r.operatorID {
		if r.approver != nil {
			r.approver.ackEphemeral(in, "Only the operator can approve this.")
		}
		return
	}
	if strings.HasPrefix(in.CustomID, "ext-") && r.kind().name == surfaceDiscord {
		r.handleExtApprove(in)
		return
	}
	if r.approver != nil && r.approver.tryInteraction(in) {
		return
	}
	if r.approver != nil {
		r.approver.ackEphemeral(in, "That button isn't active anymore.")
	}
}

func (r *relay) start(channelID, messageID, text string, images []model.Image) bool {
	r.mu.Lock()
	if r.active {
		r.mu.Unlock()
		return false
	}
	base := r.base
	if base == nil {
		base = context.Background()
	}
	ctx, cancel := context.WithCancel(base)
	r.active = true
	r.cancel = cancel
	r.mu.Unlock()

	turnCtx := ctx
	if r.approver != nil {
		r.approver.setChannel(channelID)
	}
	approvals := "NONE (gated actions will prompt the host broker)"
	switch {
	case r.confirm != nil:
		turnCtx = withOffsiteConfirm(ctx, r.confirm)
		approvals = "broker"
	case r.approver != nil:
		turnCtx = withOffsiteConfirm(ctx, r.approver.Confirm)
		approvals = "approver"
	}
	turnCtx = withExecSurface(withOffsiteLock(turnCtx, r.locked), r.kind().name)

	go func() {
		defer r.finish(cancel)
		actCtx, act := event.Start(turnCtx, r.kind().ev.RelayTurn, "channel", channelID, "approvals", approvals)
		res, err := r.runner.Turn(actCtx, agent.TurnRequest{
			UserQuery: text, RouteSurface: agent.RouteSurfaceRelay, Images: images,
		})
		failed := err
		if ctx.Err() != nil {
			failed = nil
		}
		act.End(&failed)
		if ctx.Err() != nil && r.stopping != nil && r.stopping() {
			if err := recordInterrupted(r.dataDir, newInterrupted(r.kind().name, channelID, messageID, text, res)); err != nil {
				sysNotSaved.Log(context.Background(), "what", "the interrupted-turn record", "path", interruptedPath(r.dataDir), "err", err)
			}
			r.replyWithin(channelID, stopNotice, 2*time.Second)
			return
		}
		r.deliver(ctx, channelID, res, err)
	}()
	return true
}

func (r *relay) finish(cancel context.CancelFunc) {
	r.mu.Lock()
	r.active = false
	r.cancel = nil
	r.mu.Unlock()
	cancel()
}

func (r *relay) stopActive() bool {
	r.mu.Lock()
	cancel := r.cancel
	was := r.active
	r.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	return was
}

func (r *relay) deliver(ctx context.Context, channelID string, res *agent.TurnResult, err error) {
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		r.reply(channelID, "the turn failed: "+err.Error())
		return
	}
	text := ""
	if res != nil {
		text = strings.TrimSpace(stripStatusToken(res.Response))
	}
	if text == "" {
		text = "(no answer)"
	}
	for _, c := range chunkMessage(text, r.kind().limit) {
		r.reply(channelID, c)
	}
}

func (r *relay) reply(channelID, content string) { r.replyWithin(channelID, content, 15*time.Second) }

func (r *relay) replyWithin(channelID, content string, timeout time.Duration) {
	if r.sender == nil || channelID == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	_ = r.sender.Send(ctx, channelID, content)
}

func stripStatusToken(s string) string {
	s = regexp.MustCompile(`(?im)^\s*STATUS:\s*(DONE|DONE_WITH_CONCERNS|BLOCKED|NEEDS_CONTEXT)\b.*$`).ReplaceAllString(s, "")
	s = regexp.MustCompile(`(?im)\n+\s*\(?(DONE|DONE_WITH_CONCERNS|BLOCKED|NEEDS_CONTEXT)\)?\s*$`).ReplaceAllString(s, "")
	return strings.TrimSpace(s)
}

func chunkMessage(s string, limit int) []string {
	r := []rune(s)
	if len(r) <= limit {
		return []string{s}
	}
	var out []string
	for len(r) > 0 {
		n := limit
		if n > len(r) {
			n = len(r)
		}
		if n == limit {
			if nl := lastIndexRune(r[:n], '\n'); nl > limit/2 {
				n = nl + 1
			}
		}
		out = append(out, string(r[:n]))
		r = r[n:]
	}
	return out
}

func lastIndexRune(r []rune, target rune) int {
	for i := len(r) - 1; i >= 0; i-- {
		if r[i] == target {
			return i
		}
	}
	return -1
}

type rateLimiter struct {
	mu       sync.Mutex
	buckets  map[string]*bucket
	capacity int
	refill   time.Duration
}

type bucket struct {
	tokens float64
	last   time.Time
}

func newRateLimiter(capacity int, window time.Duration) *rateLimiter {
	per := window / time.Duration(maxIntPos(capacity, 1))
	return &rateLimiter{buckets: map[string]*bucket{}, capacity: capacity, refill: per}
}

func (rl *rateLimiter) allow(user string) bool {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	now := time.Now()
	b := rl.buckets[user]
	if b == nil {
		b = &bucket{tokens: float64(rl.capacity), last: now}
		rl.buckets[user] = b
	}
	if rl.refill > 0 {
		b.tokens += now.Sub(b.last).Seconds() / rl.refill.Seconds()
		if b.tokens > float64(rl.capacity) {
			b.tokens = float64(rl.capacity)
		}
	}
	b.last = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

func maxIntPos(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func isMentioned(content, botID string) bool {
	return strings.Contains(content, "<@"+botID+">") ||
		strings.Contains(content, "<@!"+botID+">")
}

func stripMention(content, botID string) string {
	for _, prefix := range []string{"<@!" + botID + ">", "<@" + botID + ">"} {
		if strings.HasPrefix(content, prefix) {
			return strings.TrimSpace(strings.TrimPrefix(content, prefix))
		}
	}
	return strings.TrimSpace(content)
}

type discordSender struct{ svc *discord.Service }

func (d discordSender) Send(ctx context.Context, channelID, content string) error {
	_, err := d.svc.SendMessage(ctx, channelID, content)
	return err
}

func (d discordSender) SendComponents(ctx context.Context, channelID, content string, buttons []discord.Button) (string, error) {
	m, err := d.svc.SendComponents(ctx, channelID, content, buttons)
	if err != nil {
		return "", err
	}
	return m.ID, nil
}

func (d discordSender) RespondInteraction(ctx context.Context, interactionID, token, content string) error {
	return d.svc.RespondInteraction(ctx, interactionID, token, content)
}

func (d discordSender) SendCard(ctx context.Context, channelID, content string, buttons []discord.Button) (string, error) {
	m, err := d.svc.SendCard(ctx, channelID, content, buttons)
	if err != nil {
		return "", err
	}
	return m.ID, nil
}

func (d discordSender) RespondUpdate(ctx context.Context, in discord.Interaction, content string, buttons []discord.Button, v2 bool) error {
	return d.svc.RespondUpdate(ctx, in.ID, in.Token, content, buttons, v2)
}

func (d discordSender) RespondEphemeral(ctx context.Context, in discord.Interaction, text string) error {
	return d.svc.RespondEphemeral(ctx, in.ID, in.Token, text)
}

func (d discordSender) EditMessage(ctx context.Context, channelID, messageID, content string, buttons []discord.Button, v2 bool) error {
	return d.svc.EditMessage(ctx, channelID, messageID, content, buttons, v2)
}
