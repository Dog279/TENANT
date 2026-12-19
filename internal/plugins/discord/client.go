package discord

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"tenant/internal/logs/event"
)

type Guild struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type Channel struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Type     int    `json:"type"`
	GuildID  string `json:"guild_id"`
	Position int    `json:"position"`
	Topic    string `json:"topic,omitempty"`
}

type Author struct {
	ID         string `json:"id"`
	Username   string `json:"username"`
	GlobalName string `json:"global_name,omitempty"`
	Bot        bool   `json:"bot,omitempty"`
}

type Message struct {
	ID        string `json:"id"`
	ChannelID string `json:"channel_id"`
	Content   string `json:"content"`
	Author    Author `json:"author"`
	Timestamp string `json:"timestamp"`
}

type SentMessage struct {
	ID        string `json:"id"`
	ChannelID string `json:"channel_id"`
	Content   string `json:"content"`
}

func (s *Service) GatewayURL(ctx context.Context) (string, error) {
	var out struct {
		URL string `json:"url"`
	}
	if err := s.a.do(ctx, "GET", "/gateway/bot", nil, nil, &out); err != nil {
		return "", err
	}
	if strings.TrimSpace(out.URL) == "" {
		return "", fmt.Errorf("discord: empty gateway url from /gateway/bot")
	}
	return out.URL, nil
}

func (s *Service) ListGuilds(ctx context.Context) ([]Guild, error) {
	var out []Guild
	if err := s.a.do(ctx, "GET", "/users/@me/guilds", nil, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Service) ListChannels(ctx context.Context, guildID string) ([]Channel, error) {
	if strings.TrimSpace(guildID) == "" {
		return nil, fmt.Errorf("discord: guild id required")
	}
	var out []Channel
	if err := s.a.do(ctx, "GET", "/guilds/"+url.PathEscape(guildID)+"/channels", nil, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Service) ReadChannel(ctx context.Context, channelID string, limit int) ([]Message, error) {
	if strings.TrimSpace(channelID) == "" {
		return nil, fmt.Errorf("discord: channel id required")
	}
	if limit <= 0 {
		limit = 25
	}
	if limit > 100 {
		limit = 100
	}
	q := url.Values{"limit": {fmt.Sprintf("%d", limit)}}
	var out []Message
	if err := s.a.do(ctx, "GET", "/channels/"+url.PathEscape(channelID)+"/messages", q, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Service) SendMessage(ctx context.Context, channelID, content string) (_ *SentMessage, err error) {
	ctx, act := event.Start(ctx, Delivery, "channel", channelID, "bytes", len(content))
	defer act.End(&err)
	if strings.TrimSpace(channelID) == "" {
		return nil, fmt.Errorf("discord: channel id required")
	}
	if strings.TrimSpace(content) == "" {
		return nil, fmt.Errorf("discord: message content required")
	}
	body := map[string]any{
		"content":          content,
		"allowed_mentions": map[string]any{"parse": []string{}},
	}
	var out SentMessage
	if err := s.a.do(ctx, "POST", "/channels/"+url.PathEscape(channelID)+"/messages", nil, body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *Service) AddReaction(ctx context.Context, channelID, messageID, emoji string) error {
	if strings.TrimSpace(channelID) == "" || strings.TrimSpace(messageID) == "" {
		return fmt.Errorf("discord: channel id + message id required")
	}
	if strings.TrimSpace(emoji) == "" {
		return fmt.Errorf("discord: emoji required")
	}
	path := "/channels/" + url.PathEscape(channelID) +
		"/messages/" + url.PathEscape(messageID) +
		"/reactions/" + url.PathEscape(emoji) + "/@me"
	return s.a.do(ctx, "PUT", path, nil, nil, nil)
}

type Button struct {
	Label    string
	CustomID string
	Style    int
	Emoji    string
	Disabled bool
}

func (s *Service) SendComponents(ctx context.Context, channelID, content string, buttons []Button) (*SentMessage, error) {
	if strings.TrimSpace(channelID) == "" {
		return nil, fmt.Errorf("discord: channel id required")
	}
	var out SentMessage
	if err := s.a.do(ctx, "POST", "/channels/"+url.PathEscape(channelID)+"/messages", nil, cardData(content, buttons, false), &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *Service) RespondInteraction(ctx context.Context, interactionID, token, content string) error {
	if strings.TrimSpace(interactionID) == "" || strings.TrimSpace(token) == "" {
		return fmt.Errorf("discord: interaction id + token required")
	}
	body := map[string]any{
		"type": 7,
		"data": map[string]any{"content": content, "components": []any{}},
	}
	path := "/interactions/" + url.PathEscape(interactionID) + "/" + url.PathEscape(token) + "/callback"
	return s.a.do(ctx, "POST", path, nil, body, nil)
}

const (
	flagEphemeral    = 1 << 6
	flagComponentsV2 = 1 << 15
)

const (
	compActionRow   = 1
	compButton      = 2
	compTextDisplay = 10
	compSeparator   = 14
	compContainer   = 17
)

func buttonWire(b Button) map[string]any {
	m := map[string]any{"type": compButton, "style": b.Style, "label": b.Label, "custom_id": b.CustomID}
	if b.Emoji != "" {
		m["emoji"] = map[string]any{"name": b.Emoji}
	}
	if b.Disabled {
		m["disabled"] = true
	}
	return m
}

func actionRow(buttons []Button) map[string]any {
	comps := make([]map[string]any, 0, len(buttons))
	for _, b := range buttons {
		comps = append(comps, buttonWire(b))
	}
	return map[string]any{"type": compActionRow, "components": comps}
}

func cardData(content string, buttons []Button, v2 bool) map[string]any {
	body := map[string]any{"allowed_mentions": map[string]any{"parse": []string{}}}
	if !v2 {
		body["content"] = content
		rows := []map[string]any{}
		if len(buttons) > 0 {
			rows = append(rows, actionRow(buttons))
		}
		body["components"] = rows
		return body
	}
	inner := []map[string]any{{"type": compTextDisplay, "content": content}}
	if len(buttons) > 0 {
		inner = append(inner, map[string]any{"type": compSeparator, "divider": true}, actionRow(buttons))
	}
	body["flags"] = flagComponentsV2
	body["components"] = []map[string]any{{"type": compContainer, "components": inner}}
	return body
}

func (s *Service) SendCard(ctx context.Context, channelID, content string, buttons []Button) (*SentMessage, error) {
	if strings.TrimSpace(channelID) == "" {
		return nil, fmt.Errorf("discord: channel id required")
	}
	var out SentMessage
	if err := s.a.do(ctx, "POST", "/channels/"+url.PathEscape(channelID)+"/messages", nil, cardData(content, buttons, true), &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *Service) RespondUpdate(ctx context.Context, interactionID, token, content string, buttons []Button, v2 bool) error {
	if strings.TrimSpace(interactionID) == "" || strings.TrimSpace(token) == "" {
		return fmt.Errorf("discord: interaction id + token required")
	}
	body := map[string]any{"type": 7, "data": cardData(content, buttons, v2)}
	path := "/interactions/" + url.PathEscape(interactionID) + "/" + url.PathEscape(token) + "/callback"
	return s.a.do(ctx, "POST", path, nil, body, nil)
}

func (s *Service) RespondEphemeral(ctx context.Context, interactionID, token, text string) error {
	if strings.TrimSpace(interactionID) == "" || strings.TrimSpace(token) == "" {
		return fmt.Errorf("discord: interaction id + token required")
	}
	body := map[string]any{"type": 4, "data": map[string]any{
		"content":          text,
		"flags":            flagEphemeral,
		"allowed_mentions": map[string]any{"parse": []string{}},
	}}
	path := "/interactions/" + url.PathEscape(interactionID) + "/" + url.PathEscape(token) + "/callback"
	return s.a.do(ctx, "POST", path, nil, body, nil)
}

func (s *Service) OpenDM(ctx context.Context, userID string) (string, error) {
	if strings.TrimSpace(userID) == "" {
		return "", fmt.Errorf("discord: user id required")
	}
	var out struct {
		ID string `json:"id"`
	}
	if err := s.a.do(ctx, "POST", "/users/@me/channels", nil, map[string]any{"recipient_id": userID}, &out); err != nil {
		return "", err
	}
	if out.ID == "" {
		return "", fmt.Errorf("discord: open DM: no channel id in response")
	}
	return out.ID, nil
}

func (s *Service) EditMessage(ctx context.Context, channelID, messageID, content string, buttons []Button, v2 bool) error {
	if strings.TrimSpace(channelID) == "" || strings.TrimSpace(messageID) == "" {
		return fmt.Errorf("discord: channel id + message id required")
	}
	path := "/channels/" + url.PathEscape(channelID) + "/messages/" + url.PathEscape(messageID)
	return s.a.do(ctx, "PATCH", path, nil, cardData(content, buttons, v2), nil)
}
