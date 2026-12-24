package dashboard

import (
	"context"
	"net/http"
	"time"
)

const chatSessionsShown = 30

const chatSessionsUnread = "Couldn't read your earlier conversations. Reload the page to try again."

type ChatSessionControl interface {
	Sessions() ([]ChatSession, error)
	Rename(id, title string) error
}

type ChatSession struct {
	ID       string
	Title    string
	Used     time.Time
	Messages int
	Tokens   int
	Current  bool
}

type chatPicker struct {
	Rows []ChatSession
	Busy bool
	Err  string
}

func (s *Server) SetChatSessions(c ChatSessionControl) { s.chats = c }

func (c ChatSession) Name() string {
	if n := snippetStr(c.Title, 120); n != "" {
		return n
	}
	return "Conversation of " + c.When()
}

func (c ChatSession) When() string { return fmtWhen(c.Used) }

func (c ChatSession) Count() string {
	if c.Messages == 1 {
		return "1 message"
	}
	return ovCount(c.Messages) + " messages"
}

func (c ChatSession) Size() string { return "about " + ovTokens(c.Tokens) + " tokens" }

func (s *Server) chatOperator(r *http.Request) bool { return s.chats != nil && s.validCookie(r) }

func (s *Server) chatPickerView(ctx context.Context) *chatPicker {
	p := &chatPicker{Busy: s.turnRunning()}
	rows, err := s.chats.Sessions()
	if err != nil {
		p.Err = s.flashFor(ctx, "chat sessions list", err, chatSessionsUnread)
		return p
	}
	p.Rows = rows[:min(len(rows), chatSessionsShown)]
	return p
}
