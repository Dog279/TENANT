package main

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"tenant/internal/agent"
	"tenant/internal/approval"
	"tenant/internal/control"
	"tenant/internal/plugins/imessage"
)

type imsgApproveSender interface {
	SendText(ctx context.Context, chatGUID, text string) (string, error)
}

type imsgPending struct {
	reply  chan bool
	action string
}

type imessageApprover struct {
	sender   imsgApproveSender
	operator string
	log      *slog.Logger
	timeout  time.Duration

	mu       sync.Mutex
	chatGUID string
	pending  map[string]*imsgPending
	tooLong  bool
}

func newIMessageApprover(sender imsgApproveSender, operator string, log *slog.Logger) *imessageApprover {
	op := imessage.NormalizeHandle(operator)
	if op == "" || sender == nil {
		return nil
	}
	return &imessageApprover{
		sender:   sender,
		operator: op,
		log:      log,
		timeout:  approvalTimeout,
		pending:  map[string]*imsgPending{},
	}
}

func (a *imessageApprover) setChat(chatGUID string) {
	a.mu.Lock()
	a.chatGUID = chatGUID
	a.mu.Unlock()
}

func (a *imessageApprover) curChat() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.chatGUID
}

func (a *imessageApprover) Confirm(ctx context.Context, action, detail string) bool {
	return a.decide(ctx, action, agent.ScriptDetail(ctx, detail)) == control.ApproveOnce
}

func (a *imessageApprover) decide(ctx context.Context, action, detail string) control.ApprovalDecision {
	chat := a.curChat()
	if a.operator == "" || a.sender == nil || chat == "" {
		return control.DenyOnce
	}

	tooLong := tooLongToOffer(action, detail)
	a.mu.Lock()
	a.tooLong = tooLong
	a.mu.Unlock()
	if tooLong {
		a.post(chat, "⚠️ A tool definition is waiting\n"+askText(ctx, detail)+"\n"+readItWhole)
		return control.DenyOnce
	}
	action = actionText(action)
	nonce := genNonce()
	reply := make(chan bool, 1)
	a.mu.Lock()
	a.pending[nonce] = &imsgPending{reply: reply, action: action}
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		delete(a.pending, nonce)
		a.mu.Unlock()
	}()

	prompt := fmt.Sprintf(
		"⚠️ Approve %s? Reply  Y %s  to allow (or  deny %s ) — auto-denies in %s.\n%s",
		action, nonce, nonce, a.timeout, askText(ctx, detail))
	a.post(chat, prompt)

	tctx, cancel := context.WithTimeout(ctx, a.timeout)
	defer cancel()
	select {
	case ok := <-reply:
		approval.DecidedBy(ctx, "operator", "nonce", nonce)
		if ok {
			return control.ApproveOnce
		}
		return control.DenyOnce
	case <-tctx.Done():
		if ctx.Err() == nil {
			a.post(chat, fmt.Sprintf("⌛ approval %s expired — denied.", nonce))
		}
		approval.DecidedBy(ctx, "", "nonce", nonce)
		return control.Expired
	}
}

func (a *imessageApprover) OnReply(text, fromHandle string) (handled bool) {
	if a == nil {
		return false
	}
	if a.operator == "" || imessage.NormalizeHandle(fromHandle) != a.operator {
		return false
	}

	verb, nonce, ok := parseIMsgApprovalReply(text)
	approve := verb == "y" || verb == "yes" || verb == "approve"
	a.mu.Lock()
	p := a.pending[nonce]
	refuse := a.tooLong && p == nil && (approve || approvesByWord(strings.ToLower(strings.TrimSpace(text))))
	a.tooLong = a.tooLong && !refuse
	if p == nil {
		a.mu.Unlock()
		if refuse {
			a.post(a.curChat(), readItWhole)
		}
		if refuse || !ok {
			return refuse
		}
		a.post(a.curChat(), fmt.Sprintf("⌛ approval %s not found (already resolved or expired).", nonce))
		return true
	}
	delete(a.pending, nonce)
	trySignal(p.reply, approve)
	action := p.action
	a.mu.Unlock()

	outcome := "✅ approved."
	if !approve {
		outcome = "⛔ denied."
	}
	a.post(a.curChat(), fmt.Sprintf("%s (%s)", outcome, action))
	return true
}

func (a *imessageApprover) PendingCount() int {
	if a == nil {
		return 0
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.pending)
}

func (a *imessageApprover) post(chatGUID, text string) {
	if a.sender == nil || strings.TrimSpace(chatGUID) == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_, _ = a.sender.SendText(ctx, chatGUID, text)
}

func parseIMsgApprovalReply(text string) (verb, nonce string, ok bool) {
	fields := strings.Fields(strings.TrimSpace(text))
	if len(fields) != 2 {
		return "", "", false
	}
	v := strings.ToLower(fields[0])
	switch v {
	case "y", "yes", "approve", "n", "no", "deny":
	default:
		return "", "", false
	}
	return v, fields[1], true
}
