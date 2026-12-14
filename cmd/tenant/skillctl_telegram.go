package main

// The Telegram entry of /configure and `tenant setup` (TEN-526): the bot
// token and, optionally, the operator's user id. The probe is getMe.

import (
	"context"
	"errors"
	"strings"

	"tenant/internal/plugins/telegram"
)

func telegramSkillKind() skillKind {
	return skillKind{
		ID:    "telegram",
		Label: "Telegram (bot)",
		Wired: true,
		// The commands are Telegram's, sent in Telegram, so they are quoted:
		// the Integrations page names no Tenant command (C-6).
		SetupHint: "Talk to @BotFather in Telegram: send \"/newbot\", then paste the token it gives you. " +
			"Leave the user id empty and send your bot \"/start\": it answers with your id.",
		Fields: []skillKindField{
			{Key: "token", Prompt: "Telegram bot token (from @BotFather)", Secret: true, Required: true, Validate: validateTelegramToken},
			{Key: "operator_id", Prompt: "Your Telegram user id (optional: leave empty, then send your bot \"/start\" and it answers with your id)",
				Validate: validateTelegramUserID},
		},
		Probe: probeTelegram,
	}
}

// validateTelegramToken checks the shape BotFather issues, <bot id>:<secret>,
// without echoing the value.
func validateTelegramToken(s string) error {
	s = strings.TrimSpace(s)
	id, secret, ok := strings.Cut(s, ":")
	switch {
	case s == "":
		return errors.New("the bot token is required")
	case strings.ContainsAny(s, " \t\r\n"):
		return errors.New("contains whitespace: paste the token alone")
	case !ok || !allDigits(id) || secret == "" || strings.IndexFunc(secret, notTokenRune) >= 0:
		return errors.New("not shaped like a BotFather token (<digits>:<letters, digits, - and _>): check you copied all of it")
	}
	return nil
}

func notTokenRune(r rune) bool {
	return !('a' <= r && r <= 'z' || 'A' <= r && r <= 'Z' || '0' <= r && r <= '9' || r == '-' || r == '_')
}

// validateTelegramUserID accepts an empty id (the relay then answers /start
// with the sender's) or a numeric one.
func validateTelegramUserID(s string) error {
	s = strings.TrimSpace(s)
	if s != "" && !allDigits(s) {
		return errors.New("a Telegram user id is a number (send your bot \"/start\" to get yours), not a @username")
	}
	return nil
}

func allDigits(s string) bool {
	return s != "" && strings.IndexFunc(s, func(r rune) bool { return r < '0' || r > '9' }) < 0
}

// probeTelegram calls getMe with the stored token.
func probeTelegram(ctx context.Context, creds *credentials, _ map[string]string, _ func() error) (string, error) {
	return probeTelegramAt(ctx, creds.Get(skillSecretID("telegram", "token")), "")
}

// probeTelegramAt calls getMe at base ("" = api.telegram.org) and returns the
// bot's @username. Its errors never carry the token (the client strips it).
func probeTelegramAt(ctx context.Context, token, base string) (string, error) {
	if token == "" {
		return "", errors.New("the Telegram bot token is missing: run /configure telegram")
	}
	c, err := telegram.New(telegram.Config{Token: token, BaseURL: base})
	if err != nil {
		return "", err
	}
	u, err := c.GetMe(ctx)
	if err != nil {
		return "", err
	}
	return "@" + u.Username, nil
}
