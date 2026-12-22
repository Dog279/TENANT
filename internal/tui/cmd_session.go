package tui

import (
	"fmt"
	"strings"
	"tenant/internal/cmdreg"

	tea "github.com/charmbracelet/bubbletea"
)

func slashWhoami(m *model, line string) tea.Cmd {
	var b strings.Builder
	fmt.Fprintf(&b, "agent:    %s\n", m.cfg.AgentID)
	fmt.Fprintf(&b, "backend:  %s\n", m.cfg.Backend)
	fmt.Fprintf(&b, "model:    %s\n", m.cfg.Model)
	m.sysChat(strings.TrimRight(b.String(), "\n"))
	return nil
}

func slashHelp(m *model, line string) tea.Cmd {
	_, _, arg := slashParts(line)
	sub := strings.TrimSpace(arg)
	switch strings.ToLower(sub) {
	case "":
		m.sysChatStyled(renderHelpIndex())
	case "all", "everything", "full":
		m.sysChatStyled(renderHelp())
	default:
		sec := helpSectionByID(sub)
		if sec == nil {
			m.sysChat(fmt.Sprintf("no help category named %q — type /help to see the categories", sub))
			return nil
		}
		m.sysChatStyled(renderHelpSection(sec))
	}
	return nil
}

func slashQuit(m *model, line string) tea.Cmd {
	return tea.Quit
}

func slashClear(m *model, line string) tea.Cmd {
	if m.busy {
		m.sysChat("can't clear context mid-turn — let it finish or /cancel first")
		return nil
	}
	if m.cfg.Agent == nil {
		m.sysChat("context clearing is not available in this session")
		return nil
	}
	n, cleared := m.cfg.Agent.ClearContext()
	if !cleared {
		m.sysChat("not cleared: a turn is running (started from the dashboard or another surface, or a /compress). Try /clear again when it's done.")
		return nil
	}
	m.clearFeed()
	m.sysChat(fmt.Sprintf("context cleared (%d message(s)) — fresh start. Facts, episodes, and the archive are preserved; recall still works.", n))
	return nil
}

func slashCls(m *model, line string) tea.Cmd {
	m.clearFeed()
	m.sysChat("screen cleared (context kept — use /clear to also reset the agent's context)")
	return nil
}

func slashFeed(m *model, line string) tea.Cmd {
	on := m.feedOff
	switch args := strings.Fields(line)[1:]; strings.Join(args, " ") {
	case "on":
		on = true
	case "off":
		on = false
	case "":
	default:
		m.sysChat("usage: /feed on|off   (Alt+F toggles it too)")
		return nil
	}
	m.setFeed(on, true)
	if on {
		m.sysChat("activity feed shown")
	} else {
		m.sysChat("activity feed hidden — /feed on or Alt+F brings it back")
	}
	return nil
}

func slashMouse(m *model, line string) tea.Cmd {
	_, _, arg := slashParts(line)
	switch strings.ToLower(strings.TrimSpace(arg)) {
	case "on":
		m.mouseOn, m.selectMode = true, false
		m.sysChat("🖱 wheel scrolling ON (default). To copy: press Ctrl+S (select mode — plain drag works in any terminal), or your terminal's bypass drag (iTerm2 ⌥-drag, Apple Terminal Fn-drag, Linux Shift-drag).")
		return tea.EnableMouseCellMotion
	case "off":
		m.mouseOn, m.selectMode = false, false
		m.sysChat("🖱 mouse capture OFF — plain drag selects/copies. Note: the wheel now scrolls the TERMINAL, not the TUI (PgUp/PgDn / Shift+↑/↓ still scroll the panes). `/mouse on` to restore.")
		return tea.DisableMouse
	case "", "toggle":
		m.mouseOn = !m.mouseOn
		m.selectMode = false
		if m.mouseOn {
			m.sysChat("🖱 wheel scrolling ON. Copy text with Ctrl+S select mode (or iTerm2 ⌥-drag / Apple Terminal Fn-drag).")
			return tea.EnableMouseCellMotion
		}
		m.sysChat("🖱 mouse capture OFF — plain drag selects. Wheel scrolls the terminal; use PgUp/PgDn for the panes. `/mouse on` to restore.")
		return tea.DisableMouse
	default:
		m.sysChat("usage: /mouse on|off   (on = wheel scrolls the TUI, Ctrl+S to select text; off = plain-drag selection)")
	}
	return nil
}

func slashDashboard(m *model, line string) tea.Cmd {
	_, _, arg := slashParts(line)
	if m.cfg.Dash == nil {
		m.sysChat("dashboard not available in this session")
		return nil
	}
	lan, _ := m.cfg.Dash.(DashboardLANControl)
	if f := strings.Fields(strings.ToLower(arg)); len(f) >= 2 && f[0] == "serve" {
		const usage = "usage: /dashboard serve lan [HOST:PORT]   |   /dashboard serve off"
		var said string
		var err error
		switch {
		case lan == nil:
			said = "dashboard: serving the local network is not available in this session"
		case !m.typed:
			said = "dashboard: type this command here yourself; a line the app submits does not change who can reach the dashboard"
		case f[1] == "lan" && len(f) <= 3:
			said, err = lan.ServeLAN(strings.Join(strings.Fields(arg)[2:], ""))
		case f[1] == "off" && len(f) == 2:
			said, err = lan.StopLAN()
		default:
			said = usage
		}
		if err != nil {
			said = strings.TrimSpace(said + "\ndashboard: " + err.Error())
		}
		m.sysChat(said)
		return nil
	}
	switch strings.ToLower(strings.TrimSpace(arg)) {
	case "", "status":
		if running, addr := m.cfg.Dash.Status(); running {
			hint := ""
			if m.cfg.Tailscale != nil {
				hint = "   ·   /tailscale serve to reach it from your other devices"
			}
			said := "dashboard: running at http://" + addr + hint
			if lan != nil {
				if on := lan.LANStatus(); on != "" {
					said += "\n" + on
				} else {
					said += "\ndashboard: not served to the local network   ·   /dashboard serve lan turns that on (HTTPS, off by default)"
				}
			}
			m.sysChat(said)
		} else {
			m.sysChat("dashboard: stopped")
		}
	case "on", "start", "enable":
		addr, err := m.cfg.Dash.Enable()
		if err != nil {
			m.sysChat("dashboard: " + err.Error())
		} else {
			msg := "dashboard: serving at http://" + addr
			if d, ok := m.cfg.Dash.(interface{ AuthToken() string }); ok && d.AuthToken() != "" {
				msg += "\ndashboard auth token: " + d.AuthToken()
			}
			m.sysChat(msg)
		}
	case "off", "stop", "disable":
		if err := m.cfg.Dash.Disable(); err != nil {
			m.sysChat("dashboard: " + err.Error())
		} else {
			m.sysChat("dashboard: stopped")
		}
	default:
		m.sysChat("usage: /dashboard [status|on|off]   |   /dashboard serve lan [HOST:PORT]   |   /dashboard serve off")
	}
	return nil
}

func slashTailscale(m *model, line string) tea.Cmd {
	_, _, arg := slashParts(line)
	if m.cfg.Tailscale == nil {
		m.sysChat("tailscale control not available in this session")
		return nil
	}
	fields := strings.Fields(arg)
	sub := ""
	if len(fields) > 0 {
		sub = strings.ToLower(fields[0])
	}
	serveOff := sub == "serve" && len(fields) > 1 && strings.ToLower(fields[1]) == "off"
	switch {
	case sub == "" || sub == "status":
		st, _ := m.cfg.Tailscale.Status()
		switch {
		case !st.Installed:
			m.sysChat("tailscale: CLI not found on this machine — install Tailscale, then /tailscale serve")
		case !st.LoggedIn:
			state := st.State
			if strings.TrimSpace(state) == "" {
				state = "unknown"
			}
			m.sysChat("tailscale: installed but not connected (state: " + state + ") — run `tailscale up` or log in via the app, then /tailscale serve")
		case st.Serving:
			m.sysChat("tailscale: connected as " + st.DNSName + " · dashboard published at " + st.URL + "  (/tailscale serve off to stop)")
		default:
			m.sysChat("tailscale: connected as " + st.DNSName + " · not publishing — run /tailscale serve to reach the dashboard from your tailnet")
		}
	case serveOff || sub == "off" || sub == "stop" || sub == "reset":
		if err := m.cfg.Tailscale.Unserve(); err != nil {
			m.sysChat("tailscale: " + err.Error())
		} else {
			m.sysChat("tailscale: serve stopped — the dashboard is no longer published to your tailnet")
		}
	case sub == "serve" || sub == "on" || sub == "start":
		url, err := m.cfg.Tailscale.Serve()
		if err != nil {
			m.sysChat("tailscale: " + err.Error())
			return nil
		}
		msg := "🔗 dashboard published to your tailnet: " + url +
			"\n   use the dashboard auth token printed at launch to sign in. /tailscale serve off to stop."
		if m.cfg.Dash != nil {
			if running, _ := m.cfg.Dash.Status(); !running {
				msg += "\n⚠ the dashboard itself is currently stopped — run /dashboard on, or this URL will 502."
			}
		}
		m.sysChat(msg)
	default:
		m.sysChat("usage: /tailscale [status | serve | serve off]")
	}
	return nil
}

func sessionCommands() []*slashCommand {
	return []*slashCommand{
		{Names: []string{"/image", "/img"}, Section: "session", Run: slashImage,
			Summary: "attach an image file to your next message",
			Rows:    []cmdreg.Row{{Syntax: "/image <path>", Desc: "attach an image file to your next message (or press Ctrl+V to paste one; Alt+V on Windows)"}}},
		{Names: []string{"/whoami", "/who"}, Section: "session", Run: slashWhoami,
			Summary: "show the agent ID, active backend and model (runtime truth — trust over the model's self-answer)"},
		{Names: []string{"/dashboard"}, Section: "session", Run: slashDashboard,
			Summary: "start/stop the web control panel",
			Rows: []cmdreg.Row{
				{Syntax: "/dashboard [on|off|status]", Desc: "start/stop the web control panel (auto-launches by default; choice persists)"},
				{Syntax: "/dashboard serve lan [HOST:PORT]", Desc: "also serve it to the local network over HTTPS, for a site with no VPN (off by default; default 0.0.0.0:9771; choice persists)"},
				{Syntax: "/dashboard serve off", Desc: "stop serving the local network; this computer and the tailnet reach it as before"},
			}},
		{Names: []string{"/tailscale", "/ts"}, Section: "session", Run: slashTailscale,
			Summary: "publish the dashboard to your tailnet",
			Rows:    []cmdreg.Row{{Syntax: "/tailscale [serve|serve off|status]", Desc: "publish the dashboard to your tailnet over HTTPS via tailscale serve (reach it from other devices)"}}},
		{Names: []string{"/help", "/?"}, Section: "session", Run: slashHelp,
			Summary: "show the categories, one category, or everything",
			Task:    "list the categories; /help <category> opens one",
			Rows: []cmdreg.Row{
				{Syntax: "/help", Desc: "show top-level categories"},
				{Syntax: "/help <category>", Desc: "show commands in one category (e.g. /help agents)"},
				{Syntax: "/help all", Desc: "every command in every category"},
			}},
		{Names: []string{"/quit", "/exit"}, Section: "session", Run: slashQuit,
			Summary: "close the app (the ONLY way out — Ctrl-C/Esc don't quit)",
			Task:    "close the app (Ctrl-C and Esc only stop a turn)",
			Rows:    []cmdreg.Row{{Syntax: "/exit, /quit", Desc: "close the app (the ONLY way out — Ctrl-C/Esc don't quit)"}}},
		{Names: []string{"/clear"}, Section: "session", Run: slashClear,
			Summary: "wipe the agent's context (fresh conversation) + screen; keeps facts/episodes/archive",
			Task:    "start a fresh conversation (memory is kept)"},
		{Names: []string{"/cls"}, Section: "session", Run: slashCls,
			Summary: "clear just the screen/scrollback (context untouched)"},
		{Names: []string{"/mouse"}, Section: "session", Run: slashMouse,
			Summary: "wheel capture on or off",
			Rows:    []cmdreg.Row{{Syntax: "/mouse on|off", Desc: "on (default) = wheel scrolls the TUI; off = plain-drag selection (wheel scrolls terminal)"}}},
		{Names: []string{"/feed"}, Section: "session", Run: slashFeed,
			Summary: "show or hide the activity feed (Alt+F); the choice persists",
			Rows:    []cmdreg.Row{{Syntax: "/feed on|off", Desc: "show or hide the activity feed on the right (Alt+F toggles it too); the choice persists"}}},
	}
}
