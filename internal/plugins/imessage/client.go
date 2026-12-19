package imessage

import (
	"context"
	"fmt"
	"net/url"
	"strings"
)

type Chat struct {
	GUID         string
	Name         string
	Participants []string
	LastMessage  string
}

type Message struct {
	GUID     string
	Text     string
	From     string
	Name     string
	IsFromMe bool
	Date     string
}

func (s *Service) ListChats(ctx context.Context, limit int) ([]Chat, error) {
	if limit <= 0 {
		limit = 25
	}
	body := map[string]any{
		"limit": limit, "offset": 0,
		"with": []string{"lastMessage", "participants"},
		"sort": "lastmessage",
	}
	var raw []bbChat
	if err := s.a.do(ctx, "POST", "/chat/query", nil, body, &raw); err != nil {
		return nil, err
	}
	out := make([]Chat, 0, len(raw))
	for _, c := range raw {
		out = append(out, c.normalize())
	}
	return out, nil
}

func (s *Service) ChatMessages(ctx context.Context, chatGUID string, limit int) ([]Message, error) {
	if strings.TrimSpace(chatGUID) == "" {
		return nil, fmt.Errorf("imessage: chat guid required")
	}
	if limit <= 0 {
		limit = 25
	}
	q := url.Values{
		"with":  {"handle"},
		"limit": {fmt.Sprintf("%d", limit)},
		"sort":  {"DESC"},
	}
	var raw []bbMessage
	if err := s.a.do(ctx, "GET", "/chat/"+url.PathEscape(chatGUID)+"/message", q, nil, &raw); err != nil {
		return nil, err
	}
	return normalizeMsgs(raw), nil
}

func (s *Service) SearchMessages(ctx context.Context, text string, limit int) ([]Message, error) {
	if strings.TrimSpace(text) == "" {
		return nil, fmt.Errorf("imessage: search text required")
	}
	if limit <= 0 {
		limit = 25
	}
	raw, err := s.queryMessages(ctx, limit, "DESC", []map[string]any{{
		"statement": "message.text LIKE :term",
		"args":      map[string]string{"term": "%" + text + "%"},
	}})
	if err != nil {
		return nil, err
	}
	return normalizeMsgs(raw), nil
}

func (s *Service) MessagesSince(ctx context.Context, afterRowID int64, limit int) ([]InboundMessage, error) {
	if limit <= 0 {
		limit = 100
	}
	raw, err := s.queryMessages(ctx, limit, "ASC", []map[string]any{{
		"statement": "message.ROWID > :rowid",
		"args":      map[string]int64{"rowid": afterRowID},
	}})
	if err != nil {
		return nil, err
	}
	out := make([]InboundMessage, 0, len(raw))
	for _, m := range raw {
		in := InboundMessage{Message: m.normalize(), RowID: m.ROWID}
		for _, a := range m.Attachments {
			in.Attachments = append(in.Attachments, Attachment{GUID: a.GUID, MIME: a.MimeType, Name: a.TransferName})
		}
		if len(m.Chats) > 0 {
			in.ChatGUID = m.Chats[0].GUID
		}
		if m.Handle != nil {
			in.Service = m.Handle.Service
		}
		out = append(out, in)
	}
	return out, nil
}

func (s *Service) LatestRowID(ctx context.Context) (int64, error) {
	raw, err := s.queryMessages(ctx, 1, "DESC", nil)
	if err != nil || len(raw) == 0 {
		return 0, err
	}
	return raw[0].ROWID, nil
}

func (s *Service) queryMessages(ctx context.Context, limit int, sort string, where []map[string]any) ([]bbMessage, error) {
	body := map[string]any{"limit": limit, "offset": 0, "with": []string{"handle", "chat", "attachment"}, "sort": sort}
	if where != nil {
		body["where"] = where
	}
	var raw []bbMessage
	if err := s.a.do(ctx, "POST", "/message/query", nil, body, &raw); err != nil {
		return nil, err
	}
	return raw, nil
}

func (s *Service) Close() error { return nil }

func OpenBackend(cfg Config) (Backend, error) {
	if strings.TrimSpace(cfg.URL) == "" {
		return OpenNative(NativeConfig{})
	}
	s, err := Open(cfg)
	if err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Service) SendText(ctx context.Context, chatGUID, text string) (string, error) {
	if strings.TrimSpace(chatGUID) == "" {
		return "", fmt.Errorf("imessage: chat guid required")
	}
	if strings.TrimSpace(text) == "" {
		return "", fmt.Errorf("imessage: message text is empty")
	}
	text = sanitizeOutbound(text)
	if text == "" {
		return "", fmt.Errorf("imessage: message text is empty")
	}
	body := map[string]any{
		"chatGuid": chatGUID,
		"tempGuid": tempGUID(),
		"message":  text,
		"method":   s.sendMethod,
	}
	var res bbMessage
	if err := s.a.do(ctx, "POST", "/message/text", nil, body, &res); err != nil {
		return "", err
	}
	return res.GUID, nil
}

func (s *Service) NewChat(ctx context.Context, address, text string) (string, error) {
	if strings.TrimSpace(address) == "" {
		return "", fmt.Errorf("imessage: recipient address (phone/email) required")
	}
	if strings.TrimSpace(text) == "" {
		return "", fmt.Errorf("imessage: message text is empty")
	}
	text = sanitizeOutbound(text)
	if text == "" {
		return "", fmt.Errorf("imessage: message text is empty")
	}
	body := map[string]any{
		"addresses": []string{address},
		"message":   text,
		"method":    s.sendMethod,
		"tempGuid":  tempGUID(),
	}
	var res bbMessage
	if err := s.a.do(ctx, "POST", "/chat/new", nil, body, &res); err != nil {
		return "", err
	}
	return res.GUID, nil
}

type bbHandle struct {
	Address string `json:"address"`
	Service string `json:"service"`
}

type bbChat struct {
	GUID         string     `json:"guid"`
	DisplayName  string     `json:"displayName"`
	Participants []bbHandle `json:"participants"`
	LastMessage  *bbMessage `json:"lastMessage"`
}

func (c bbChat) normalize() Chat {
	out := Chat{GUID: c.GUID, Name: c.DisplayName}
	for _, p := range c.Participants {
		if p.Address != "" {
			out.Participants = append(out.Participants, p.Address)
		}
	}
	if out.Name == "" {
		out.Name = strings.Join(out.Participants, ", ")
	}
	if c.LastMessage != nil {
		out.LastMessage = c.LastMessage.Text
	}
	return out
}

type bbMessage struct {
	ROWID       int64          `json:"originalROWID"`
	Chats       []bbChat       `json:"chats"`
	GUID        string         `json:"guid"`
	Text        string         `json:"text"`
	DateCreated int64          `json:"dateCreated"`
	IsFromMe    bool           `json:"isFromMe"`
	Handle      *bbHandle      `json:"handle"`
	Attachments []bbAttachment `json:"attachments"`
}

type bbAttachment struct {
	GUID         string `json:"guid"`
	MimeType     string `json:"mimeType"`
	TransferName string `json:"transferName"`
}

func (m bbMessage) normalize() Message {
	from := ""
	if m.IsFromMe {
		from = "me"
	} else if m.Handle != nil {
		from = m.Handle.Address
	}
	return Message{
		GUID: m.GUID, Text: m.Text, From: from,
		IsFromMe: m.IsFromMe, Date: msToTime(m.DateCreated),
	}
}

func normalizeMsgs(raw []bbMessage) []Message {
	out := make([]Message, 0, len(raw))
	for _, m := range raw {
		out = append(out, m.normalize())
	}
	return out
}
