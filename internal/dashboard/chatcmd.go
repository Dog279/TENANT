package dashboard

import (
	"context"
	"errors"
	"html"
	"net/http"
	"regexp"
	"strings"
	"sync"

	"tenant/internal/agent"
	"tenant/internal/cmdreg"
)

const chatCommandDone agent.EventKind = "command"

const (
	maxChatCommand     = 4096
	chatCommandSignIn  = "Not sent: commands are taken only from a signed-in browser. Your agent did not see it."
	chatCommandUnknown = " is not a command here. Your agent did not see it. /help lists the commands. To send it as a message, start with a word."
	chatCommandLong    = "Not sent: that command is too long. Your agent did not see it."
	chatCommandBusy    = "Not run: another command is still running. Try again when it's done, or press Stop."
	chatCompactSignIn  = "Nothing changed: the conversation is compacted from the Chat page in a signed-in browser."
	chatCompactStarted = "Compacting the conversation."
	chatCompactBusy    = "Not compacted: your agent is still answering. Try again when it's done."
	chatCompactOff     = "This Tenant's conversation can't be compacted from here."
	chatPlainFailed    = "it didn't work. The Logs page has the reason."
	chatImageNext      = ": it goes with your next message"
	chatImageLater     = ": it waits until this task is done, then goes with your next message"
	chatImageOpening   = "Not attached: a conversation is opening. Try again in a moment."
	chatImageMoved     = "Not attached: Chat moved to another conversation meanwhile. Attach it again."
	chatImagesHeld     = "Sent without the attached images: they wait until this task is done, then go with your next message."
	wsNoCommands       = "not sent: commands are taken on the Chat page only"
)

var chatMenuName = regexp.MustCompile(`^/[a-z]{1,16}$`)

type CommandView struct{ Name, Summary string }

func (s *Server) commandMenu() []CommandView {
	if s.agent == nil {
		return nil
	}
	var menu []CommandView
	for _, c := range s.cmds.Commands() {
		for _, name := range c.Names {
			if chatMenuName.MatchString(name) {
				menu = append(menu, CommandView{Name: name, Summary: c.Summary})
			}
		}
	}
	return menu
}

type chatJob struct {
	mu     sync.Mutex
	cancel context.CancelFunc
}

func (j *chatJob) start() (context.Context, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.cancel != nil {
		return nil, false
	}
	ctx, cancel := context.WithCancel(context.Background())
	j.cancel = cancel
	return ctx, true
}

func (j *chatJob) stop() {
	j.mu.Lock()
	cancel := j.cancel
	j.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (j *chatJob) done() {
	j.mu.Lock()
	cancel := j.cancel
	j.cancel = nil
	j.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (j *chatJob) running() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.cancel != nil
}

func chatCommandLine(text string) bool {
	q, _ := agent.ParseRoutePrefix(text)
	return strings.HasPrefix(strings.TrimSpace(q), "/")
}

func (s *Server) chatCommand(w http.ResponseWriter, r *http.Request, line string) {
	line, _ = agent.ParseRoutePrefix(line)
	fields := strings.Fields(line)
	if len(fields) == 0 {
		return
	}
	word, said := fields[0], ""
	c := s.cmds.Lookup(word)
	switch {
	case !s.validCookie(r):
		said = chatCommandSignIn
	case len(line) > maxChatCommand:
		said = chatCommandLong
	case c == nil:
		said = "Not sent: " + snippetStr(word, 40) + chatCommandUnknown
	default:
		said = s.runChatCommand(w, r, c, strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), word)))
	}
	if said != "" {
		_, _ = w.Write(patchElements("#chat-log", "append", cmdRow(said)))
	}
	s.writeStatusPatch(w)
}

func (s *Server) runChatCommand(w http.ResponseWriter, r *http.Request, c *cmdreg.ChatCommand, arg string) string {
	h := s.chatHost()
	if c.Run.Check != nil {
		if why := c.Run.Check(h); why != "" {
			return why
		}
	}
	if c.Run.Slow {
		ctx, ok := s.job.start()
		if !ok {
			return chatCommandBusy
		}
		go s.slowChatCommand(ctx, c, h, arg)
		_, _ = w.Write([]byte(clearChatBox))
		return c.Run.Start
	}
	conv := s.conversation()
	said, ran := c.Run.Do(r.Context(), h, arg)
	if ran {
		_, _ = w.Write([]byte(clearChatBox))
	}
	if now := s.conversation(); now != conv {
		_, _ = w.Write(shownChat(now, s.messages()))
	}
	return said
}

func (s *Server) slowChatCommand(ctx context.Context, c *cmdreg.ChatCommand, h *cmdreg.ChatHost, arg string) {
	defer s.job.done()
	if said, _ := c.Run.Do(ctx, h, arg); said != "" {
		s.broker.Publish(agent.Event{Kind: chatCommandDone, Text: said})
	}
}

func (s *Server) chatHost() *cmdreg.ChatHost {
	h := s.chat.Commands
	h.Busy, h.Help = s.turnRunning, nil
	h.Clear = func() (string, bool) {
		said := s.clearChat()
		return said, said == ""
	}
	if compact := h.Compact; compact != nil {
		h.Compact = func(ctx context.Context) (int, int, bool, bool, error) {
			before, after, changed, busy, err := compact(ctx)
			return before, after, changed, busy, s.slowErr(ctx, "chat compact", err)
		}
	}
	if expand := h.Expand; expand != nil {
		h.Expand = func(ctx context.Context) (string, error) {
			text, err := expand(ctx)
			return text, s.slowErr(ctx, "chat expand", err)
		}
	}
	if image := h.Image; image != nil {
		h.Image = func(ctx context.Context, arg string) (string, bool) {
			if s.coord.isOpening() {
				return chatImageOpening, false
			}
			conv := s.conversation()
			said, ran := image(ctx, arg)
			if !ran {
				return said, false
			}
			if s.conversation() != conv {
				if s.chat.Drop != nil {
					s.chat.Drop()
				}
				return chatImageMoved, false
			}
			if busy, _ := s.coord.busy(); busy {
				return said + chatImageLater, true
			}
			return said + chatImageNext, true
		}
	}
	h.Ack = s.plainMark("chat ack", h.Ack)
	h.Undo = s.plainMark("chat undo", h.Undo)
	return &h
}

func (s *Server) plainMark(action string, mark func() (string, error)) func() (string, error) {
	if mark == nil {
		return nil
	}
	return func() (string, error) {
		said, err := mark()
		return said, s.plainErr(action, err)
	}
}

func (s *Server) slowErr(ctx context.Context, action string, err error) error {
	if errors.Is(ctx.Err(), context.Canceled) {
		return err
	}
	return s.plainErr(action, err)
}

func (s *Server) plainErr(action string, err error) error {
	if err == nil {
		return nil
	}
	return PlainError(s.flashFor(context.Background(), action, err, chatPlainFailed))
}

func (s *Server) handleChatCompact(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.signedInBrowser(r); !ok {
		refused(r, "chat compact without a signed-in browser", r.Pattern)
		http.Error(w, chatCompactSignIn, http.StatusForbidden)
		return
	}
	c, h := s.cmds.Lookup("/compact"), s.chatHost()
	msg, errMsg := "", chatCompactBusy
	switch {
	case s.agent == nil || h.Compact == nil:
		errMsg = chatCompactOff
	case h.Busy():
	default:
		if ctx, ok := s.job.start(); ok {
			msg, errMsg = chatCompactStarted, ""
			go s.slowChatCommand(ctx, c, h, "")
		}
	}
	s.formDone(w, r, "/chat", msg, errMsg, nil)
}

func cmdRow(text string) string {
	text = visibleText(capText(text, 12000))
	if !strings.Contains(text, "\n") {
		return sysRow(text)
	}
	return `<div class="msg sys"><pre class="tool-io dim">` + html.EscapeString(text) + `</pre></div>`
}
