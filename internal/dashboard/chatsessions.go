package dashboard

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"tenant/internal/agent"
	"tenant/internal/control"
	"tenant/internal/httplimits"
)

const (
	chatSessionsShown  = 30
	maxChatSessionID   = 128
	maxChatTitle       = 80
	chatOpenWait       = 150 * time.Second
	chatSessionsUnread = "Couldn't read your earlier conversations. Reload the page to try again."
	chatSessionsOff    = "Earlier conversations aren't available on this Tenant."
	chatSessionsSignIn = "Nothing changed: an earlier conversation is opened or renamed from the Chat page in a signed-in browser."
	chatClearListed    = "This page is emptied and your agent starts a new conversation. This one stays under Conversations, and your agent may still recall it from memory."
	chatClearRecalled  = "This page is emptied and your agent starts a new conversation. It may still recall this one from memory."
	chatSessionOpened  = "Conversation opened."
	chatSessionIsOpen  = "That conversation is already open."
	chatSessionGone    = "That conversation is no longer in the list. Nothing changed."
	chatSessionBusy    = "Not opened: your agent is still answering. Try again when it's done, or press Stop."
	chatSessionBusyNow = "Not opened: your agent is busy right now. Try again in a moment."
	chatSessionStopped = "Not opened: stopped. Nothing changed."
	chatSessionSlow    = "Not opened: that conversation took too long to read. Nothing changed."
	chatSessionFailed  = "Couldn't open that conversation. The Logs page has the reason."
	chatRenamed        = "Renamed."
	chatTitleBad       = "Nothing changed: a name is 1 to 80 characters."
	chatRenameFailed   = "Couldn't rename that conversation. Nothing changed."
)

type sessionLoader interface {
	LoadSession(ctx context.Context, id string) (agent.LoadedSession, error)
}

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
	if n := snippetStr(c.Title, maxChatTitle*utf8.UTFMax); n != "" {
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

func (c ChatSession) Size() string {
	return "about " + control.Tokens(c.Tokens) + " tokens to continue"
}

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

func (s *Server) chatChange(w http.ResponseWriter, r *http.Request) bool {
	if s.chats == nil {
		s.formDone(w, r, "/chat", "", chatSessionsOff, nil)
		return false
	}
	if _, ok := s.signedInBrowser(r); !ok {
		refused(r, "chat conversation change without a signed-in browser", r.Pattern)
		http.Error(w, chatSessionsSignIn, http.StatusForbidden)
		return false
	}
	return true
}

func (s *Server) chatSession(ctx context.Context, id string) (row ChatSession, errMsg string) {
	if id == "" || len(id) > maxChatSessionID {
		return ChatSession{}, chatSessionGone
	}
	rows, err := s.chats.Sessions()
	if err != nil {
		return ChatSession{}, s.flashFor(ctx, "chat sessions list", err, chatSessionsUnread)
	}
	rows = rows[:min(len(rows), chatSessionsShown)]
	i := slices.IndexFunc(rows, func(c ChatSession) bool { return c.ID == id })
	if i < 0 {
		return ChatSession{}, chatSessionGone
	}
	return rows[i], ""
}

func (s *Server) handleChatSessionOpen(w http.ResponseWriter, r *http.Request) {
	if !s.chatChange(w, r) {
		return
	}
	row, errMsg := s.chatSession(r.Context(), r.FormValue("session"))
	l, can := s.agent.(sessionLoader)
	msg := ""
	switch {
	case errMsg != "":
	case !can:
		errMsg = chatSessionsOff
	case row.Current:
		msg = chatSessionIsOpen
	case s.turnRunning():
		errMsg = chatSessionBusy
	default:
		msg, errMsg = s.openChatSession(w, r, l, row.ID)
	}
	s.formDone(w, r, "/chat", msg, errMsg, func() (string, error) { return `<div id="chat-sessions"></div>`, nil })
	if errMsg == "" && r.Header.Get("Datastar-Request") != "" {
		writeAll(w, [][]byte{shownChat(s.conversation(), s.messages())})
	}
}

func (s *Server) openChatSession(w http.ResponseWriter, r *http.Request, l sessionLoader, id string) (msg, errMsg string) {
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(chatOpenWait + httplimits.ResponseWriteTimeout))
	ctx, cancel := context.WithTimeout(agent.ByOperator(r.Context()), chatOpenWait)
	defer cancel()
	if !s.coord.hold(cancel) {
		return "", chatSessionBusyNow
	}
	defer s.coord.release()
	got, err := l.LoadSession(ctx, id)
	switch {
	case err == nil && got.Current:
		return chatSessionIsOpen, ""
	case err == nil:
		if s.chat.Drop != nil {
			s.chat.Drop()
		}
		return chatSessionOpened, ""
	case errors.Is(err, agent.ErrSessionBusy):
		return "", chatSessionBusyNow
	case errors.Is(err, agent.ErrSessionNotFound):
		return "", chatSessionGone
	case errors.Is(err, context.Canceled):
		return "", chatSessionStopped
	case errors.Is(err, context.DeadlineExceeded):
		ActionFailed.Log(r.Context(), "action", "chat session open", "target", id, "err", err)
		return "", chatSessionSlow
	}
	return "", s.flashFor(r.Context(), "chat session open", err, chatSessionFailed)
}

func chatTitle(typed string) (title string, ok bool) {
	title = strings.TrimFunc(strings.ToValidUTF8(typed, ""), func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) })
	return title, title != "" && utf8.RuneCountInString(title) <= maxChatTitle
}

func (s *Server) handleChatSessionRename(w http.ResponseWriter, r *http.Request) {
	if !s.chatChange(w, r) {
		return
	}
	ctx := r.Context()
	row, errMsg := s.chatSession(ctx, r.FormValue("session"))
	title, ok := chatTitle(r.FormValue("title"))
	msg := ""
	switch {
	case errMsg != "":
	case !ok:
		errMsg = chatTitleBad
	default:
		if err := s.chats.Rename(row.ID, title); err != nil {
			errMsg = s.flashFor(ctx, "chat session rename", err, chatRenameFailed)
		} else {
			msg = chatRenamed
		}
	}
	s.formDone(w, r, "/chat?sessions=1", msg, errMsg, func() (string, error) {
		return part(s.tmpl.chat, "chat-sessions", chatPageData{Picker: s.chatPickerView(ctx)})
	})
}
