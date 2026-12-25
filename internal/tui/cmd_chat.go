package tui

import (
	"context"
	"fmt"

	tea "github.com/charmbracelet/bubbletea"

	"tenant/internal/cmdreg"
)

func chatCommands() []*slashCommand {
	var out []*slashCommand
	for _, c := range cmdreg.ChatCommands() {
		out = append(out, &slashCommand{Names: c.Names, Section: c.Section, Summary: c.Summary, Rows: c.Rows, Task: c.Task,
			Run: func(m *model, line string) tea.Cmd { return m.runChat(c, line) }})
	}
	return out
}

func (m *model) runChat(c *cmdreg.ChatCommand, line string) tea.Cmd {
	_, _, arg := slashParts(line)
	var after tea.Cmd
	h := m.chatHost(&after)
	if c.Run.Check != nil {
		if no := c.Run.Check(h); no != "" {
			m.sysChat(no)
			return nil
		}
	}
	if !c.Run.Slow {
		if said, _ := c.Run.Do(m.ctx, h, arg); said != "" {
			m.sysChat(said)
		}
		return after
	}
	if m.slowCancel != nil {
		m.sysChat("not run: another command is still running. Esc stops it.")
		return nil
	}
	ctx, cancel := context.WithCancel(m.ctx)
	m.slowCancel = cancel
	m.sysChat(c.Run.Start)
	return func() tea.Msg {
		defer cancel()
		said, _ := c.Run.Do(ctx, h, arg)
		return slowDoneMsg{text: said}
	}
}

func (m *model) stopSlow() bool {
	if m.slowCancel == nil {
		return false
	}
	m.slowCancel()
	return true
}

func (m *model) chatHost(after *tea.Cmd) *cmdreg.ChatHost {
	busy := m.busy
	h := &cmdreg.ChatHost{
		Busy:   func() bool { return busy },
		Clear:  m.clearChat,
		Whoami: func() (string, string, string) { return m.cfg.AgentID, m.cfg.Backend, m.cfg.Model },
		Image: func(_ context.Context, arg string) (string, bool) {
			*after = slashImage(m, "/image "+arg)
			return "", true
		},
		Help: func(topic string) string {
			*after = slashHelp(m, "/help "+topic)
			return ""
		},
	}
	if ag := m.cfg.Agent; ag != nil {
		h.Compact, h.Expand = ag.CompactNow, ag.ExpandText
	}
	if fb := m.cfg.Feedback; fb != nil {
		h.Ack, h.Undo = fb.Ack, fb.Undo
	}
	return h
}

func (m *model) clearChat() (string, bool) {
	if m.busy {
		return "can't start a new conversation mid-turn — let it finish or /cancel first", false
	}
	if m.cfg.Agent == nil {
		return "starting a new conversation is not available in this session", false
	}
	n, cleared := m.cfg.Agent.ClearContext()
	if !cleared {
		return "not started: a turn is running (started from the dashboard or another surface, or a /compress). Try again when it's done.", false
	}
	m.clearFeed()
	return fmt.Sprintf("started a new conversation; %d message(s) left the context. Facts, episodes and the archive are kept, and your agent may still recall the earlier one.", n), true
}
