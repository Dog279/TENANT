package gsuite

import (
	"context"
	"encoding/base64"
	"fmt"
	"strings"

	gmail "google.golang.org/api/gmail/v1"
)

type Gmail struct{ svc *gmail.Service }

const gmailUser = "me"

type MsgHdr struct {
	ID, From, Subject, Date, Snippet string
}

func (g *Gmail) Search(ctx context.Context, query string, max int) ([]MsgHdr, error) {
	if max <= 0 {
		max = 10
	}
	if max > 25 {
		max = 25
	}
	list, err := g.svc.Users.Messages.List(gmailUser).Q(query).MaxResults(int64(max)).Context(ctx).Do()
	if err != nil {
		return nil, err
	}
	out := make([]MsgHdr, 0, len(list.Messages))
	for _, m := range list.Messages {
		msg, err := g.svc.Users.Messages.Get(gmailUser, m.Id).
			Format("metadata").MetadataHeaders("From", "Subject", "Date").Context(ctx).Do()
		if err != nil {
			return nil, err
		}
		h := headerMap(msg)
		out = append(out, MsgHdr{
			ID: m.Id, From: h["from"], Subject: h["subject"],
			Date: h["date"], Snippet: msg.Snippet,
		})
	}
	return out, nil
}

type Message struct {
	ID, From, To, Subject, Date, Body string
}

func (g *Gmail) Read(ctx context.Context, id string) (*Message, error) {
	if strings.TrimSpace(id) == "" {
		return nil, fmt.Errorf("gsuite: message id required")
	}
	msg, err := g.svc.Users.Messages.Get(gmailUser, id).Format("full").Context(ctx).Do()
	if err != nil {
		return nil, err
	}
	h := headerMap(msg)
	return &Message{
		ID: id, From: h["from"], To: h["to"], Subject: h["subject"],
		Date: h["date"], Body: bodyText(msg.Payload),
	}, nil
}

func (g *Gmail) Send(ctx context.Context, to, subject, body string) (string, error) {
	if strings.TrimSpace(to) == "" || strings.TrimSpace(subject) == "" {
		return "", fmt.Errorf("gsuite: send needs both `to` and `subject`")
	}
	msg := &gmail.Message{Raw: encodeRFC822(to, subject, body)}
	res, err := g.svc.Users.Messages.Send(gmailUser, msg).Context(ctx).Do()
	if err != nil {
		return "", err
	}
	return res.Id, nil
}

func (g *Gmail) Draft(ctx context.Context, to, subject, body string) (string, error) {
	if strings.TrimSpace(subject) == "" && strings.TrimSpace(body) == "" {
		return "", fmt.Errorf("gsuite: draft needs at least a subject or body")
	}
	d := &gmail.Draft{Message: &gmail.Message{Raw: encodeRFC822(to, subject, body)}}
	res, err := g.svc.Users.Drafts.Create(gmailUser, d).Context(ctx).Do()
	if err != nil {
		return "", err
	}
	return res.Id, nil
}

type Label struct {
	ID, Name, Type string
}

func (g *Gmail) Labels(ctx context.Context) ([]Label, error) {
	res, err := g.svc.Users.Labels.List(gmailUser).Context(ctx).Do()
	if err != nil {
		return nil, err
	}
	out := make([]Label, 0, len(res.Labels))
	for _, l := range res.Labels {
		out = append(out, Label{ID: l.Id, Name: l.Name, Type: l.Type})
	}
	return out, nil
}

func (g *Gmail) Modify(ctx context.Context, id string, add, remove []string) ([]string, error) {
	if strings.TrimSpace(id) == "" {
		return nil, fmt.Errorf("gsuite: modify needs a message id")
	}
	if len(add) == 0 && len(remove) == 0 {
		return nil, fmt.Errorf("gsuite: modify needs at least one label to add or remove")
	}
	req := &gmail.ModifyMessageRequest{AddLabelIds: add, RemoveLabelIds: remove}
	msg, err := g.svc.Users.Messages.Modify(gmailUser, id, req).Context(ctx).Do()
	if err != nil {
		return nil, err
	}
	return msg.LabelIds, nil
}

func (g *Gmail) Trash(ctx context.Context, id string) error {
	if strings.TrimSpace(id) == "" {
		return fmt.Errorf("gsuite: trash needs a message id")
	}
	_, err := g.svc.Users.Messages.Trash(gmailUser, id).Context(ctx).Do()
	return err
}

func encodeRFC822(to, subject, body string) string {
	var msg strings.Builder
	if strings.TrimSpace(to) != "" {
		fmt.Fprintf(&msg, "To: %s\r\n", to)
	}
	fmt.Fprintf(&msg, "Subject: %s\r\n", subject)
	msg.WriteString("MIME-Version: 1.0\r\n")
	msg.WriteString("Content-Type: text/plain; charset=\"UTF-8\"\r\n\r\n")
	msg.WriteString(body)
	return base64.RawURLEncoding.EncodeToString([]byte(msg.String()))
}

func headerMap(m *gmail.Message) map[string]string {
	h := map[string]string{}
	if m == nil || m.Payload == nil {
		return h
	}
	for _, x := range m.Payload.Headers {
		h[strings.ToLower(x.Name)] = x.Value
	}
	return h
}

func bodyText(p *gmail.MessagePart) string {
	if p == nil {
		return ""
	}
	if t := walkParts(p, "text/plain"); t != "" {
		return t
	}
	if t := walkParts(p, "text/html"); t != "" {
		return stripHTML(t)
	}
	if p.Body != nil {
		return decodeB64URL(p.Body.Data)
	}
	return ""
}

func walkParts(p *gmail.MessagePart, want string) string {
	if p == nil {
		return ""
	}
	if strings.HasPrefix(p.MimeType, want) && p.Body != nil && p.Body.Data != "" {
		return decodeB64URL(p.Body.Data)
	}
	for _, c := range p.Parts {
		if t := walkParts(c, want); t != "" {
			return t
		}
	}
	return ""
}

func decodeB64URL(s string) string {
	if s == "" {
		return ""
	}
	if b, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(s, "=")); err == nil {
		return string(b)
	}
	if b, err := base64.StdEncoding.DecodeString(s); err == nil {
		return string(b)
	}
	return ""
}

func stripHTML(s string) string {
	var b strings.Builder
	depth := 0
	for _, r := range s {
		switch r {
		case '<':
			depth++
		case '>':
			if depth > 0 {
				depth--
			}
		default:
			if depth == 0 {
				b.WriteRune(r)
			}
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}
