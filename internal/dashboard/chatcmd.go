package dashboard

import (
	"net/http"
	"strings"

	"tenant/internal/agent"
)

const (
	chatCommandSignIn  = "Not sent: commands are taken only from a signed-in browser. Your agent did not see it."
	chatCommandUnknown = " is not a command here. Your agent did not see it. To send it as a message, start with a word."
	wsNoCommands       = "not sent: commands are taken on the Chat page only"
)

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
	switch {
	case !s.validCookie(r):
		said = chatCommandSignIn
	case strings.EqualFold(word, "/clear"):
		if said = s.clearChat(); said == "" {
			_, _ = w.Write(clearedChat(s.conversation()))
			_, _ = w.Write([]byte(clearChatBox))
		}
	default:
		said = "Not sent: " + snippetStr(word, 40) + chatCommandUnknown
	}
	if said != "" {
		_, _ = w.Write(patchElements("#chat-log", "append", sysRow(said)))
	}
	s.writeStatusPatch(w)
}
