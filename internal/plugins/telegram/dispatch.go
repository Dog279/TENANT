package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"tenant/internal/model"
)

const ActionSendMessage = "sends a Telegram message"

const chunkRunes = MessageLimit / 2

const maxChunks = 8

type Policy struct {
	AllowSend bool
	Confirm   func(ctx context.Context, action, detail string) bool
}

func (p Policy) gate(ctx context.Context, action, detail string) error {
	if p.AllowSend {
		return nil
	}
	if p.Confirm != nil && p.Confirm(ctx, action, detail) {
		return nil
	}
	return fmt.Errorf("blocked: this %s and was not approved "+
		"— relaunch with --telegram-allow-send or confirm interactively. "+
		"This is a blast-radius boundary, not a bug", action)
}

type Dispatcher struct {
	c        *Client
	operator func() (string, error)
	policy   Policy
}

func NewDispatcher(c *Client, operator func() (string, error), policy Policy) *Dispatcher {
	return &Dispatcher{c: c, operator: operator, policy: policy}
}

func (d *Dispatcher) Tools() []model.ToolSpec {
	return []model.ToolSpec{{
		Name: "telegram_send_message",
		Description: "Send a plain-text Telegram message to the operator, in their chat with the bot " +
			"(the only chat it writes to). No Markdown. GATED: requires operator approval.",
		Parameters: json.RawMessage(`{"type":"object","properties":{"text":{"type":"string","description":"the message, plain text"}},"required":["text"]}`),
		Gated:      true,
		Outbound:   true,
	}}
}

func (d *Dispatcher) Dispatch(ctx context.Context, call model.ToolCall) (string, bool, error) {
	if d.c == nil {
		return "telegram is not configured — run /configure telegram, or relaunch with --telegram --telegram-bot-token=<token>", true, nil
	}
	if call.Name != "telegram_send_message" {
		return "unknown telegram tool: " + call.Name, true, nil
	}
	var a struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(call.Arguments, &a); err != nil {
		return "invalid arguments: " + err.Error(), true, nil
	}
	msg, err := d.send(ctx, a.Text)
	if err != nil {
		return err.Error(), true, nil
	}
	return msg, false, nil
}

func (d *Dispatcher) send(ctx context.Context, text string) (string, error) {
	text = strings.TrimSpace(text)
	runes := utf8.RuneCountInString(text)
	switch {
	case runes == 0:
		return "", errors.New("text is empty")
	case runes > maxChunks*chunkRunes:
		return "", fmt.Errorf("text is too long (%d characters, the most is %d): shorten it", runes, maxChunks*chunkRunes)
	}
	chat, err := d.chat()
	if err != nil {
		return "", err
	}
	detail := fmt.Sprintf("message to your Telegram chat: %q (%d chars)", clip(text, 80), runes)
	if err := d.policy.gate(ctx, ActionSendMessage, detail); err != nil {
		return "", err
	}
	chunks := chunk(text)
	for i, c := range chunks {
		if _, err := d.c.SendMessage(ctx, chat, c, nil); err != nil {
			return "", fmt.Errorf("sent %d of %d message(s), then failed: %w", i, len(chunks), err)
		}
	}
	return fmt.Sprintf("sent %d message(s) to the operator on Telegram", len(chunks)), nil
}

func (d *Dispatcher) chat() (int64, error) {
	var op string
	if d.operator != nil {
		var err error
		if op, err = d.operator(); err != nil {
			return 0, fmt.Errorf("cannot read the Telegram operator: %w", err)
		}
	}
	op = strings.TrimSpace(op)
	if op == "" {
		return 0, errors.New("no Telegram operator is set, so there is no chat to send to: " +
			"the operator messages the bot /start in Telegram, then runs /telegram allow <their id> at the machine")
	}
	id, err := strconv.ParseInt(op, 10, 64)
	if err != nil || id <= 0 {
		return 0, fmt.Errorf("the Telegram operator id %q is not a user id", op)
	}
	return id, nil
}

func chunk(s string) []string {
	var out []string
	for r := []rune(s); len(r) > 0; {
		n := min(len(r), chunkRunes)
		out = append(out, string(r[:n]))
		r = r[n:]
	}
	return out
}

func clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}
