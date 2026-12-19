package tui

import (
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"tenant/internal/cmdreg"
)

type DesktopControl interface {
	Built() bool
	Enabled() bool
	Set(on bool, surface string) error
}

const computerUsage = "usage: /computer [status] | enable | disable   (add --fleet <name> for one fleet machine)"

func slashComputer(m *model, line string) tea.Cmd {
	_, _, arg := slashParts(line)
	words := strings.Fields(strings.ToLower(arg))
	if i := slices.Index(words, "--fleet"); i >= 0 {
		rest := slices.Concat(words[:i], words[min(i+2, len(words)):])
		if i+1 >= len(words) || len(rest) > 1 {
			m.sysChat(computerUsage)
			return nil
		}
		if len(rest) == 1 && rest[0] == "status" {
			rest = nil
		}
		return slashFleet(m, strings.TrimSpace("/fleet desktop "+strings.Fields(arg)[i+1]+" "+strings.Join(rest, " ")))
	}
	c := m.cfg.Desktop
	if c == nil || !c.Built() {
		m.sysChat("computer use: the screen tools are not built for this operating system yet (macOS and Windows so far)")
		return nil
	}
	const asks = "It asks you before each look and each action. /permissions set computer allow stops the asking, deny refuses them all, and a rule can name one tool (/permissions add desktop_look allow)."
	switch strings.Join(words, " ") {
	case "", "status":
		if c.Enabled() {
			m.sysChat("computer use: ON. Your agent can ask to see this computer's screen and to click and type in it. " + asks + " Turn it off with /computer disable")
		} else {
			m.sysChat("computer use: OFF. The screen tools are not offered to your agent. Turn it on with /computer enable")
		}
	case "enable", "on":
		if err := c.Set(true, "the terminal app"); err != nil {
			m.sysChat("computer use: " + err.Error())
			return nil
		}
		m.sysChat("computer use: ON. Your agent can now ask to see this computer's screen and to click and type in any program. " + asks)
	case "disable", "off":
		if err := c.Set(false, "the terminal app"); err != nil {
			m.sysChat("computer use: " + err.Error())
			return nil
		}
		m.sysChat("computer use: OFF. The screen tools no longer run.")
	default:
		m.sysChat(computerUsage)
	}
	return nil
}

func desktopCommands() []*slashCommand {
	return []*slashCommand{
		{Names: []string{"/computer", "/desktop"}, Section: "safety", Run: slashComputer,
			Summary: "computer use: whether your agent may see a computer's screen and click and type in it",
			Rows: []cmdreg.Row{
				{Syntax: "/computer [status] [--fleet <name>]", Desc: "whether computer use is on, on this machine or on one fleet machine"},
				{Syntax: "/computer enable | disable [--fleet <name>]", Desc: "the switch for the screen tools (default off), here or on one fleet machine; on, each look and action asks until /permissions set computer says otherwise"},
			}},
	}
}
