package tui

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"tenant/internal/cmdreg"
)

// DesktopControl is this machine's switch for computer use: the desktop_*
// tools, which show the model the screen and work the pointer and the
// keyboard. cmd/tenant's desktopCtl implements it.
type DesktopControl interface {
	// Built reports whether the screen tools are built for this operating
	// system at all.
	Built() bool
	Enabled() bool
	// Set turns the switch and saves it. It takes effect at once. surface
	// names where it was turned, for the log.
	Set(on bool, surface string) error
}

// slashDesktop is /desktop: the operator's switch for computer use. It sits
// above the approvals: off, the screen tools are not offered and nothing
// else turns them on; on, every look and every action still asks.
func slashDesktop(m *model, line string) tea.Cmd {
	_, _, arg := slashParts(line)
	c := m.cfg.Desktop
	if c == nil || !c.Built() {
		m.sysChat("computer use: the screen tools are not built for this operating system yet (macOS and Windows so far)")
		return nil
	}
	switch strings.ToLower(strings.TrimSpace(arg)) {
	case "", "status":
		if c.Enabled() {
			m.sysChat("computer use: ON. Your agent can ask to see this computer's screen and to click and type in it; it asks you before every look and every action. Turn it off with /desktop disable")
		} else {
			m.sysChat("computer use: OFF. The screen tools are not offered to your agent. Turn it on with /desktop enable")
		}
	case "enable", "on":
		if err := c.Set(true, "the terminal app"); err != nil {
			m.sysChat("computer use: " + err.Error())
			return nil
		}
		m.sysChat("computer use: ON. Your agent can now ask to see this computer's screen and to click and type in any program. It asks you before every look and every action, and no \"always\" covers them.")
	case "disable", "off":
		if err := c.Set(false, "the terminal app"); err != nil {
			m.sysChat("computer use: " + err.Error())
			return nil
		}
		m.sysChat("computer use: OFF. The screen tools no longer run.")
	default:
		m.sysChat("usage: /desktop enable | disable | status")
	}
	return nil
}

// desktopCommands is the switch for computer use.
func desktopCommands() []*slashCommand {
	return []*slashCommand{
		{Names: []string{"/desktop"}, Section: "safety", Run: slashDesktop,
			Summary: "computer use: whether your agent may see this computer's screen and click and type in it",
			Rows: []cmdreg.Row{
				{Syntax: "/desktop [status]", Desc: "whether computer use is on"},
				{Syntax: "/desktop enable | disable", Desc: "this machine's switch for the screen tools (default off); on, every look and action still asks"},
			}},
	}
}
