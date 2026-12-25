package cmdreg

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

const ChatSlowTimeout = 15 * time.Minute

const (
	chatStopped     = "stopped: nothing was changed"
	chatNoCompact   = "compacting is not available here"
	chatCompactBusy = "not compacted: a task is still running. Try again when it's done."
)

type ChatHost struct {
	Busy    func() bool
	Clear   func() (said string, cleared bool)
	Compact func(ctx context.Context) (before, after int, changed, busy bool, err error)
	Expand  func(ctx context.Context) (string, error)
	Whoami  func() (agent, backend, model string)
	Ack     func() (string, error)
	Undo    func() (string, error)
	Image   func(ctx context.Context, arg string) (said string, ran bool)
	Help    func(topic string) string
}

type Chat struct {
	Do    func(ctx context.Context, h *ChatHost, arg string) (said string, ran bool)
	Check func(h *ChatHost) string
	Slow  bool
	Start string
}

type ChatCommand = Command[Chat]

func ChatCommands() []*ChatCommand {
	return []*ChatCommand{
		{Names: []string{"/clear", "/new"}, Section: "session", Run: Chat{Do: chatClear},
			Summary: "start a new conversation; your agent may still recall this one from memory",
			Task:    "start a new conversation (memory is kept)",
			Rows:    []Row{{Syntax: "/clear, /new", Desc: "start a new conversation on an empty screen; facts, episodes and the archive are kept, and your agent may still recall this one"}}},
		{Names: []string{"/compress", "/compact"}, Section: "memory",
			Run:     Chat{Do: chatCompact, Check: chatCheckCompact, Slow: true, Start: "compacting the conversation…"},
			Summary: "compact the conversation now: older messages become a summary",
			Rows:    []Row{{Syntax: "/compress, /compact", Desc: "compact the conversation now: older messages become a summary (not while a task is running)"}}},
		{Names: []string{"/expand"}, Section: "memory",
			Run:     Chat{Do: chatExpand, Slow: true, Start: "reading what the last summary replaced…"},
			Summary: "show the messages the last summary replaced (read-only)"},
		{Names: []string{"/whoami", "/who"}, Section: "session", Run: Chat{Do: chatWhoami},
			Summary: "show the agent ID, the backend and the model that are running"},
		{Names: []string{"/ack"}, Section: "skills", Run: Chat{Do: chatAck},
			Summary: "mark the last answer as good (the self-improvement success signal)"},
		{Names: []string{"/undo"}, Section: "skills", Run: Chat{Do: chatUndo},
			Summary: "mark the last answer as bad (pauses automatic acceptance of trusted skills)"},
		{Names: []string{"/image", "/img"}, Section: "session", Run: Chat{Do: chatImage},
			Summary: "attach an image file to your next message",
			Rows:    []Row{{Syntax: "/image <path>", Desc: "attach an image file to your next message (in the terminal app Ctrl+V pastes one; Alt+V on Windows)"}}},
		{Names: []string{"/help", "/?"}, Section: "session", Run: Chat{Do: chatHelp},
			Summary: "list the commands",
			Task:    "list the categories; /help <category> opens one",
			Rows: []Row{
				{Syntax: "/help", Desc: "show top-level categories"},
				{Syntax: "/help <category>", Desc: "show commands in one category (e.g. /help agents)"},
				{Syntax: "/help all", Desc: "every command in every category"},
			}},
	}
}

func ChatRegistry() *Registry[Chat] {
	return MustNew([]Section{{ID: "session"}, {ID: "memory"}, {ID: "skills"}}, ChatCommands())
}

func ChatHelp() string {
	var rows []Row
	for _, c := range ChatCommands() {
		rows = append(rows, Row{Syntax: strings.Join(c.Names, ", "), Desc: c.Summary})
	}
	return "Commands in this chat:\n" + strings.TrimSuffix(Table(rows, "  ", 22), "\n")
}

func chatClear(_ context.Context, h *ChatHost, _ string) (string, bool) {
	if h.Clear == nil {
		return "starting a new conversation is not available here", false
	}
	return h.Clear()
}

func chatCheckCompact(h *ChatHost) string {
	if h.Compact == nil {
		return chatNoCompact
	}
	if h.Busy != nil && h.Busy() {
		return chatCompactBusy
	}
	return ""
}

func chatCompact(ctx context.Context, h *ChatHost, _ string) (string, bool) {
	if h.Compact == nil {
		return chatNoCompact, false
	}
	cctx, cancel := context.WithTimeout(ctx, ChatSlowTimeout)
	defer cancel()
	before, after, changed, busy, err := h.Compact(cctx)
	switch {
	case busy:
		return chatCompactBusy, false
	case err != nil:
		return chatFailed(cctx, "not compacted: ", err), true
	case !changed:
		return "nothing to compact yet (the conversation is still short)", true
	case before == after:
		return "shortened old tool results (nothing to summarize yet)", true
	}
	return fmt.Sprintf("compacted the conversation: %d → %d messages", before, after), true
}

func chatExpand(ctx context.Context, h *ChatHost, _ string) (string, bool) {
	if h.Expand == nil {
		return "showing what a summary replaced is not available here", false
	}
	cctx, cancel := context.WithTimeout(ctx, ChatSlowTimeout)
	defer cancel()
	text, err := h.Expand(cctx)
	switch {
	case err != nil:
		return chatFailed(cctx, "could not read it: ", err), true
	case text == "":
		return "nothing has been compacted yet", true
	}
	return text, true
}

func chatFailed(ctx context.Context, what string, err error) string {
	if errors.Is(ctx.Err(), context.Canceled) {
		return chatStopped
	}
	return what + err.Error()
}

func chatWhoami(_ context.Context, h *ChatHost, _ string) (string, bool) {
	if h.Whoami == nil {
		return "who is running is not available here", false
	}
	agent, backend, model := h.Whoami()
	return fmt.Sprintf("agent:    %s\nbackend:  %s\nmodel:    %s", agent, backend, model), true
}

func chatAck(_ context.Context, h *ChatHost, _ string) (string, bool) {
	return chatMark(h.Ack)
}

func chatUndo(_ context.Context, h *ChatHost, _ string) (string, bool) {
	return chatMark(h.Undo)
}

func chatMark(mark func() (string, error)) (string, bool) {
	if mark == nil {
		return "feedback isn't available here", false
	}
	status, err := mark()
	if err != nil {
		return "not marked: " + err.Error(), true
	}
	return status, true
}

func chatImage(ctx context.Context, h *ChatHost, arg string) (string, bool) {
	if h.Image == nil {
		return "images can't be attached here", false
	}
	return h.Image(ctx, arg)
}

func chatHelp(_ context.Context, h *ChatHost, arg string) (string, bool) {
	if h.Help != nil {
		return h.Help(arg), true
	}
	return ChatHelp(), true
}
