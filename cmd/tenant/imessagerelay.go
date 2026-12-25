package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"tenant/internal/agent"
	"tenant/internal/attach"
	"tenant/internal/lifecycle"
	"tenant/internal/logs/event"
	"tenant/internal/memory/archive"
	"tenant/internal/memory/episodic"
	"tenant/internal/memory/semantic"
	"tenant/internal/memory/soul"
	"tenant/internal/memory/userprofile"
	"tenant/internal/memory/working"
	"tenant/internal/model"
	"tenant/internal/plugins/imessage"
	"tenant/internal/runtrace"
)

type imsgPoller interface {
	Poll(ctx context.Context, limit int) ([]imessage.InboundMessage, error)
	RecordSent(chatGUID, text string)
}

type imsgSender interface {
	SendText(ctx context.Context, chatGUID, text string) (string, error)
}

type imsgRunner interface {
	Turn(ctx context.Context, req agent.TurnRequest) (*agent.TurnResult, error)
}

type imessageResponder struct {
	poller   imsgPoller
	sender   imsgSender
	runner   imsgRunner
	confirm  offsiteConfirm
	interval time.Duration
	pollN    int
	log      *slog.Logger
	degraded func() bool
	ingest   func(text string)
	stopping func() bool
	dataDir  string
	approver *imessageApprover
	allowed  func(handle string) bool
	passive  func() bool

	pollErr string

	mu     sync.Mutex
	active bool
	wg     sync.WaitGroup
	sendMu sync.Mutex
}

func (r *imessageResponder) Run(ctx context.Context) {
	iv := r.interval
	if iv <= 0 {
		iv = 3 * time.Second
	}
	ctx, act := event.Start(ctx, imessage.Responder, "interval", iv)
	defer act.End(nil)
	t := time.NewTicker(iv)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			r.drain(ctx)
		}
	}
}

func (r *imessageResponder) drain(ctx context.Context) {
	limit := r.pollN
	if limit <= 0 {
		limit = 20
	}
	pctx, act := event.Start(ctx, imessage.Poll)
	msgs, err := r.poller.Poll(pctx, limit)
	act.End(&err)
	if err != nil {
		if err.Error() != r.pollErr {
			imessage.PollFailed.Log(ctx, "err", err)
			trackIMessage(ctx, lifecycle.Degraded, err)
		}
		r.pollErr = err.Error()
		return
	}
	if r.pollErr != "" {
		trackIMessage(ctx, lifecycle.Running, nil)
	}
	r.pollErr = ""
	for _, m := range msgs {
		if ctx.Err() != nil {
			return
		}
		r.handle(ctx, m)
	}
}

func (r *imessageResponder) handle(ctx context.Context, m imessage.InboundMessage) {
	body := strings.TrimSpace(strings.ReplaceAll(m.Text, "\uFFFC", ""))
	text := body
	pics := imageAttachments(m.Attachments)
	if (text == "" && len(pics) == 0) || strings.TrimSpace(m.ChatGUID) == "" {
		return
	}
	if len(pics) > 0 {
		text = strings.TrimSpace(text + fmt.Sprintf(" [%d image(s)]", len(pics)))
	}
	if why := r.undrivable(m); why != "" {
		imessage.Observed.Log(ctx, "row", m.RowID, "reason", why, "from", m.From, "name", m.Name, "chat", m.ChatGUID, "text", text)
		if r.ingest != nil {
			who := m.From
			if m.Name != "" {
				who = m.Name + " <" + m.From + ">"
			}
			r.ingest(who + " (" + why + "): " + text)
		}
		return
	}
	imessage.Received.Log(ctx, "row", m.RowID, "bytes", len(text), "from", m.From, "chat", m.ChatGUID, "text", text)
	if r.approver != nil && r.approver.OnReply(text, m.From) {
		return
	}
	if r.degraded != nil && r.degraded() {
		r.send(ctx, m.ChatGUID, "⚠ the model is unavailable on the host right now (running on a local fallback). Try again once it's back.")
		return
	}
	r.mu.Lock()
	if r.active {
		r.mu.Unlock()
		r.send(ctx, m.ChatGUID, "⏳ still working on your last message — I'll answer when it's done.")
		return
	}
	r.active = true
	r.mu.Unlock()
	if r.ingest != nil {
		r.ingest(text)
	}
	if r.approver != nil {
		r.approver.setChat(m.ChatGUID)
	}
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		defer func() {
			r.mu.Lock()
			r.active = false
			r.mu.Unlock()
		}()
		r.turn(ctx, m.ChatGUID, strconv.FormatInt(m.RowID, 10), body, pics)
	}()
}

func imageAttachments(atts []imessage.Attachment) []imessage.Attachment {
	var out []imessage.Attachment
	for _, a := range atts {
		if a.IsImage() {
			out = append(out, a)
		}
	}
	return out
}

func (r *imessageResponder) imagesOf(ctx context.Context, pics []imessage.Attachment) ([]model.Image, []string) {
	if len(pics) == 0 {
		return nil, nil
	}
	if len(pics) > maxAttachmentsPerMsg {
		pics = pics[:maxAttachmentsPerMsg]
	}
	src, _ := r.poller.(interface {
		AttachmentBytes(context.Context, imessage.Attachment) ([]byte, error)
	})
	var store *attach.Store
	if a, ok := r.runner.(interface{ Attachments() *attach.Store }); ok {
		store = a.Attachments()
	}
	var imgs []model.Image
	var notes []string
	for _, a := range pics {
		err := errors.New("images can't be read here")
		if src != nil && store != nil {
			var data []byte
			if data, err = src.AttachmentBytes(ctx, a); err == nil {
				var img model.Image
				if img, err = store.Add(ctx, data, a.Name); err == nil {
					imgs = append(imgs, img)
					continue
				}
			}
		}
		notes = append(notes, fmt.Sprintf("[image %s not shown: %v]", a.Name, err))
	}
	return imgs, notes
}

func (r *imessageResponder) undrivable(m imessage.InboundMessage) string {
	if r.passive != nil && r.passive() {
		return "passive"
	}
	if why := imessage.Undrivable(m); why != "" {
		return why
	}
	if r.allowed == nil || !r.allowed(m.From) {
		return "not_allowed"
	}
	return ""
}

func (r *imessageResponder) turn(ctx context.Context, chatGUID, inboundID, text string, pics []imessage.Attachment) {
	turnCtx, act := event.Start(withExecSurface(withOffsiteConfirm(ctx, r.confirm), surfaceIMessage), imessage.Turn, "chat", chatGUID)
	actx, cancel := context.WithTimeout(turnCtx, attachmentIngestTimeout)
	imgs, notes := r.imagesOf(actx, pics)
	cancel()
	if text == "" && len(pics) > 0 {
		text = "(image)"
	}
	query := strings.TrimSpace(strings.Join(append([]string{text}, notes...), "\n"))
	res, err := r.runner.Turn(turnCtx, agent.TurnRequest{
		UserQuery: query, Images: imgs, RouteSurface: agent.RouteSurfaceRelay,
	})
	failed := err
	if ctx.Err() != nil {
		failed = nil
	}
	act.End(&failed)
	if ctx.Err() != nil && r.stopping != nil && r.stopping() {
		if err := recordInterrupted(r.dataDir, newInterrupted("imessage", chatGUID, inboundID, text, res)); err != nil {
			sysNotSaved.Log(context.Background(), "what", "the interrupted-turn record", "path", interruptedPath(r.dataDir), "err", err)
		}
		nctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		r.send(nctx, chatGUID, stopNotice)
		return
	}
	if err != nil {
		r.send(ctx, chatGUID, "sorry — I hit an error handling that. Try again.")
		return
	}
	reply := strings.TrimSpace(res.Response)
	if reply == "" {
		reply = "(no response)"
	}
	r.send(ctx, chatGUID, reply)
}

func (r *imessageResponder) SendText(ctx context.Context, chatGUID, text string) (_ string, err error) {
	ctx, act := event.Start(ctx, imessage.Delivery, "bytes", len(text), "chat", chatGUID)
	defer act.End(&err)
	r.sendMu.Lock()
	defer r.sendMu.Unlock()
	id, err := r.sender.SendText(ctx, chatGUID, text)
	if err == nil {
		r.poller.RecordSent(chatGUID, text)
	}
	return id, err
}

func (r *imessageResponder) send(ctx context.Context, chatGUID, text string) {
	_, _ = r.SendText(ctx, chatGUID, text)
}

type imessageAgentDeps struct {
	lazyTools   *bool
	router      *model.Router
	soulLive    *soul.Live
	archive     *archive.Writer
	episodic    *episodic.Store
	semantic    *semantic.Store
	runs        *runtrace.Store
	skills      agent.SkillRetriever
	compactor   agent.Compactor
	userProfile *userprofile.Profile
	fullTools   agent.ToolRegistry
	fullDisp    agent.ToolDispatcher
	sysPrompt   string
	log         *slog.Logger
	routeHook   agent.RouteHook
	routeActive agent.RouteActive
	routeSticky agent.RouteSticky
	events      func(agent.Event)
	stopping    func() bool
}

const imessageSysSuffix = "\n\nYou are answering over iMessage (SMS-style). Keep replies concise and " +
	"plain-text — no markdown tables or long code blocks. You can read/search the user's messages and " +
	"use your read/research tools freely. Dangerous or gated actions (running commands, writing files, " +
	"texting a different person) require the operator's approval; if one isn't available, say so plainly " +
	"rather than pretending it's done."

type responderRunnable interface {
	Run(ctx context.Context)
}

type imessageResponderManager struct {
	base      context.Context
	buildFn   func() (responderRunnable, func(), error)
	allowFrom func() []string
	persist   func(enabled bool) error
	onStart   func()

	mu      sync.Mutex
	running bool
	cancel  context.CancelFunc
	cleanup func()
	sender  imsgSender
}

func (m *imessageResponderManager) sendTo(ctx context.Context, chatGUID, text string) error {
	m.mu.Lock()
	s := m.sender
	m.mu.Unlock()
	if s == nil {
		return fmt.Errorf("imessage responder not running")
	}
	_, err := s.SendText(ctx, chatGUID, text)
	return err
}

func trackIMessage(ctx context.Context, st lifecycle.State, err error) {
	lifecycle.Track(ctx, "imessage responder", lifecycle.Connector, "imessage", st, err)
}

func (m *imessageResponderManager) On() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.running
}

func (m *imessageResponderManager) Start() (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.running {
		return "imessage responder is already on", nil
	}
	var allow []string
	if m.allowFrom != nil {
		allow = m.allowFrom()
	}
	r, cleanup, err := m.buildFn()
	if err != nil {
		trackIMessage(m.base, lifecycle.Failed, err)
		return "", err
	}
	base := m.base
	if base == nil {
		base = context.Background()
	}
	ctx, cancel := context.WithCancel(base)
	m.cancel, m.cleanup, m.running = cancel, cleanup, true
	m.sender, _ = r.(imsgSender)
	trackIMessage(base, lifecycle.Running, nil)
	go r.Run(ctx)
	if m.onStart != nil {
		m.onStart()
	}
	if m.persist != nil {
		if perr := m.persist(true); perr != nil {
			return "", errNotSaved("imessage responder ON", perr)
		}
	}
	return fmt.Sprintf("imessage responder ON — %d allowed handle(s); gated tools follow /imessage permissions (\"ask\" texts the operator a Y <nonce> prompt when imessage.operator is set)", len(allow)), nil
}

func (m *imessageResponderManager) Stop() (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.running {
		return "imessage responder is already off", nil
	}
	if m.cancel != nil {
		m.cancel()
	}
	if m.cleanup != nil {
		m.cleanup()
	}
	m.cancel, m.cleanup, m.running, m.sender = nil, nil, false, nil
	trackIMessage(m.base, lifecycle.Stopped, nil)
	if m.persist != nil {
		if perr := m.persist(false); perr != nil {
			return "", errNotSaved("imessage responder OFF", perr)
		}
	}
	return "imessage responder OFF", nil
}

func buildIMessageAgent(d imessageAgentDeps) (*agent.Agent, error) {
	return agent.New(agent.Config{
		LazyTools:              d.lazyTools,
		AgentID:                "tenant-imessage",
		Router:                 d.router,
		SoulLive:               d.soulLive,
		Working:                working.New(),
		Archive:                d.archive,
		Origin:                 archive.OriginRelay,
		Episodic:               d.episodic,
		Semantic:               d.semantic,
		Runs:                   d.runs,
		Tools:                  d.fullTools,
		Dispatcher:             d.fullDisp,
		ConfirmSensitiveEgress: originConfirm(nil),
		Logger:                 d.log,
		Skills:                 d.skills,
		Compactor:              d.compactor,
		UserProfile:            d.userProfile,
		SystemPrompt:           d.sysPrompt + imessageSysSuffix,
		RenderAgents:           func() string { return fleetRelayRoster(surfaceIMessage) },
		Observer:               mirrorObserver(d.events, "tenant-imessage", "imessage"),
		RouteHook:              d.routeHook,
		RouteActive:            d.routeActive,
		RouteSticky:            d.routeSticky,
		Stopping:               d.stopping,
	})
}
