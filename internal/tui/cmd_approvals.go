package tui

import (
	"fmt"
	"strings"
	"tenant/internal/cmdreg"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

func slashApprove(m *model, line string) tea.Cmd {
	_, _, arg := slashParts(line)
	m.resolveApproval(arg)
	return nil
}

func slashDeny(m *model, line string) tea.Cmd {
	m.sendDecision(DenyOnce)
	return nil
}

func slashPermissions(m *model, line string) tea.Cmd {
	_, _, arg := slashParts(line)
	if m.cfg.Perms == nil {
		m.sysChat("permissions are not available in this session")
		return nil
	}
	f := strings.Fields(arg)
	if len(f) > 0 && strings.EqualFold(f[0], "fleet") {
		m.fleetPermissions(f[1:])
		return nil
	}
	m.editPermissions(m.cfg.Perms, "Permissions", "/permissions",
		"usage: /permissions   |   /permissions set <category> <ask|allow|deny>   |   /permissions add <tool|pattern|os_exec(<prefix> *)> <ask|allow|deny>   |   /permissions rm <pattern>   |   /permissions fleet <name>", f)
	return nil
}

func (m *model) editPermissions(pc PermissionControl, header, cmd, usage string, f []string) {
	switch {
	case len(f) == 0:
		m.sysChatStyled(renderPermissionsWith(pc, header, cmd, cmd))
	case strings.ToLower(f[0]) == "set" && len(f) >= 3:
		cat, mode := strings.ToLower(f[1]), strings.ToLower(f[2])
		ok, err := pc.SetPermission(cat, mode)
		switch {
		case err != nil:
			m.sysChat("error: " + err.Error())
		case !ok:
			m.sysChat("no such category " + f[1] + " (see " + cmd + ")")
		default:
			m.sysChat("set " + cat + " → " + mode)
		}
	case (strings.ToLower(f[0]) == "add" || strings.ToLower(f[0]) == "rule") && len(f) >= 3:
		rc, ok := pc.(ToolRuleControl)
		if !ok {
			m.sysChat("tool rules are not available in this session")
			return
		}
		pattern, mode := strings.Join(f[1:len(f)-1], " "), strings.ToLower(f[len(f)-1])
		if err := rc.SetRule(pattern, mode); err != nil {
			m.sysChat("error: " + err.Error())
			return
		}
		scope := "checked before the category on every surface; most specific pattern wins"
		if cmd != "/permissions" {
			scope = "checked before the category; most specific pattern wins"
		}
		m.sysChat("rule: " + pattern + " → " + mode + "   (" + scope + ")")
	case (strings.ToLower(f[0]) == "rm" || strings.ToLower(f[0]) == "remove" || strings.ToLower(f[0]) == "del") && len(f) >= 2:
		rc, ok := pc.(ToolRuleControl)
		if !ok {
			m.sysChat("tool rules are not available in this session")
			return
		}
		pattern := strings.Join(f[1:], " ")
		removed, err := rc.RemoveRule(pattern)
		switch {
		case err != nil:
			m.sysChat("error: " + err.Error())
		case !removed:
			m.sysChat("no rule " + pattern + " (see " + cmd + ")")
		default:
			m.sysChat("removed rule " + pattern)
		}
	default:
		m.sysChat(usage)
	}
}

type relayChannel struct {
	cmd, tag, name string
	execOff        string
	sendExcept     string
	execOffTail    string
	startHint      string
}

var (
	discordRelay = relayChannel{cmd: "/relay", tag: "relay", name: "Discord",
		execOff: "read/research/Discord comms only", sendExcept: " (Discord posts excepted)",
		execOffTail: " (Discord posts still follow /relay permissions)"}
	telegramRelay = relayChannel{cmd: "/telegram", tag: "telegram", name: "Telegram",
		execOff: "read/research only", startHint: "the bot answers /start with your id"}
)

func slashRelay(m *model, line string) tea.Cmd {
	_, cmd, arg := slashParts(line)
	ch, ctl := discordRelay, m.cfg.Relay
	if cmd == telegramRelay.cmd {
		ch, ctl = telegramRelay, m.cfg.Telegram
	}
	low := strings.ToLower(ch.name)
	if ctl == nil {
		m.sysChat(low + " relay not available in this session")
		return nil
	}
	fields := strings.Fields(arg)
	sub, rest := "", ""
	if len(fields) > 0 {
		sub = strings.ToLower(fields[0])
		rest = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(arg), fields[0]))
	}
	switch sub {
	case "", "status":
		m.sysChat(relayStatus(ch, ctl))
	case "permissions", "perms", "permission":
		m.relayPermissions(ch, ctl, rest)
	case "allow":
		if rest == "" {
			m.sysChat("usage: " + ch.cmd + " allow <your-" + low + "-user-id>")
			return nil
		}
		if err := ctl.SetOperator(rest); err != nil {
			m.sysChat(ch.tag + ": " + err.Error())
		} else if running, _, _ := ctl.Status(); running {
			m.sysChat(ch.tag + ": operator set to " + rest + " — takes effect now")
		} else {
			m.sysChat(ch.tag + ": operator set to " + rest + " — run " + ch.cmd + " on to start")
		}
	case "on", "start", "enable":
		if err := ctl.Enable(); err != nil {
			m.sysChat(ch.tag + ": " + err.Error())
		} else if _, opset, _ := ctl.Status(); !opset && ch.startHint != "" {
			m.sysChat(ch.tag + ": started — with no operator set " + ch.startHint + "; then " + ch.cmd + " allow <id>")
		} else {
			m.sysChat(ch.tag + ": started — DM your bot from the allowed account")
		}
	case "off", "stop", "disable":
		if err := ctl.Disable(); err != nil {
			m.sysChat(ch.tag + ": " + err.Error())
		} else {
			m.sysChat(ch.tag + ": stopped")
		}
	case "exec":
		on, ok := parseOnOff(rest)
		if !ok {
			m.sysChat("usage: " + ch.cmd + " exec on|off  (on = unlock dangerous tools offsite, each following " + ch.cmd + " permissions)")
			return nil
		}
		if err := ctl.SetExec(on); err != nil {
			m.sysChat(ch.tag + ": " + err.Error())
		} else if on {
			m.sysChat(ch.tag + ": EXEC MODE ON — offsite exec/write/destructive/sandbox/send are now reachable, each following " + ch.cmd + " permissions (ask = your button approval). " + ch.cmd + " exec off to revoke.")
		} else {
			m.sysChat(ch.tag + ": exec mode off — offsite exec/write/destructive/sandbox/send are refused again" + ch.execOffTail)
		}
	case "timeout":
		d, err := time.ParseDuration(rest)
		if rest == "" || err != nil {
			m.sysChat("usage: " + ch.cmd + " timeout <duration>  (e.g. 10m — how long an approval card waits for your tap before auto-denying; currently " + ctl.ApprovalTimeout().String() + ")")
			return nil
		}
		if err := ctl.SetApprovalTimeout(d); err != nil {
			m.sysChat(ch.tag + ": " + err.Error())
		} else {
			m.sysChat(ch.tag + ": approval cards now auto-deny after " + d.String())
		}
	default:
		m.sysChat("usage: " + ch.cmd + " [status|allow <id>|on|off|exec on|off|timeout <duration>|permissions [set <cat> <mode>]]")
	}
	return nil
}

func relayStatus(ch relayChannel, ctl RelayControl) string {
	running, opset, execOn := ctl.Status()
	state := "stopped"
	if running {
		state = "running"
	}
	who := "no operator set — " + ch.cmd + " allow <id>"
	if ch.startHint != "" {
		who = "no operator set — " + ch.startHint + "; then " + ch.cmd + " allow <id>"
	}
	if opset {
		who = "operator set"
	}
	mode := "exec off: " + ch.execOff
	if execOn {
		mode = "EXEC ON: dangerous tools follow " + ch.cmd + " permissions"
	}
	trouble := ""
	if t, ok := ctl.(interface{ Trouble() string }); ok && t.Trouble() != "" {
		trouble = "  ·  " + t.Trouble()
	}
	return strings.ToLower(ch.name) + " relay: " + state + " (" + who + "; " + mode + ")" + trouble +
		"  ·  approvals auto-deny after " + ctl.ApprovalTimeout().String() + "  ·  " + ch.cmd + " permissions for per-category gating"
}

func (m *model) relayPermissions(ch relayChannel, ctl RelayControl, rest string) {
	pc := ctl.Perms()
	if pc == nil {
		low := strings.ToLower(ch.name)
		m.sysChat(ch.tag + " permissions unavailable (" + low + " not configured — /skill configure " + low + ")")
		return
	}
	pf := strings.Fields(rest)
	switch {
	case len(pf) == 0:
		plain, styled := renderPermissionsFor(pc, ch.name+" relay permissions", ch.cmd+" permissions")
		if _, _, execOn := ctl.Status(); !execOn {
			note := "exec mode is off: exec, write, destructive, sandbox and send" + ch.sendExcept + " are refused whatever these modes say — " + ch.cmd + " exec on to unlock"
			plain += "\n" + note
			styled += "\n" + cErr.Render(note)
		}
		m.sysChatStyled(plain, styled)
	case strings.ToLower(pf[0]) == "set" && len(pf) >= 3:
		cat, mode := strings.ToLower(pf[1]), strings.ToLower(pf[2])
		ok, err := pc.SetPermission(cat, mode)
		switch {
		case err != nil:
			m.sysChat(ch.tag + ": " + err.Error())
		case !ok:
			m.sysChat("no such category " + pf[1] + " (see " + ch.cmd + " permissions)")
		default:
			m.sysChat("🔐 " + ch.tag + " " + cat + " → " + mode)
		}
	default:
		m.sysChat("usage: " + ch.cmd + " permissions   |   " + ch.cmd + " permissions set <category> <ask|allow|deny>   (ask = button-approve in " + ch.name + ")")
	}
}

func slashIMessage(m *model, line string) tea.Cmd {
	_, _, arg := slashParts(line)
	if m.cfg.IMessage == nil {
		m.sysChat("imessage allowlist not available in this session")
		return nil
	}
	fields := strings.Fields(arg)
	sub, rest := "", ""
	if len(fields) > 0 {
		sub = strings.ToLower(fields[0])
		rest = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(arg), fields[0]))
	}
	switch sub {
	case "", "list", "status":
		m.sysChatStyled(m.renderIMessageAllow())
	case "allow", "add":
		if rest == "" {
			m.sysChat("usage: /imessage allow <phone-or-email>")
			return nil
		}
		norm, added, err := m.cfg.IMessage.Allow(rest)
		switch {
		case err != nil:
			m.sysChat("imessage: " + err.Error())
		case !added:
			m.sysChat("imessage: " + norm + " is already on the allowlist")
		default:
			m.sysChat("imessage: allowed " + norm + " — may drive the agent over iMessage once inbound is live")
		}
	case "deny", "remove", "rm", "del":
		if rest == "" {
			m.sysChat("usage: /imessage deny <phone-or-email>")
			return nil
		}
		norm, removed, err := m.cfg.IMessage.Deny(rest)
		switch {
		case err != nil:
			m.sysChat("imessage: " + err.Error())
		case !removed:
			m.sysChat("imessage: " + norm + " was not on the allowlist")
		default:
			m.sysChat("imessage: removed " + norm + " from the allowlist")
		}
	case "clear":
		n, err := m.cfg.IMessage.Clear()
		if err != nil {
			m.sysChat("imessage: " + err.Error())
		} else {
			m.sysChat(fmt.Sprintf("imessage: cleared %d handle(s) — allowlist is now empty (deny-by-default: nobody can drive the agent)", n))
		}
	case "on", "enable", "start":
		status, err := m.cfg.IMessage.SetResponder(true)
		if err != nil {
			m.sysChat("imessage: " + err.Error())
		} else {
			m.sysChat("📲 " + status)
		}
	case "off", "disable", "stop":
		status, err := m.cfg.IMessage.SetResponder(false)
		if err != nil {
			m.sysChat("imessage: " + err.Error())
		} else {
			m.sysChat("📴 " + status)
		}
	case "passive", "read", "listen", "respond", "answer":
		passive := sub == "passive" || sub == "read" || sub == "listen"
		status, err := m.cfg.IMessage.SetPassive(passive)
		if err != nil {
			m.sysChat("imessage: " + err.Error())
		} else {
			m.sysChat("📲 " + status)
		}
	case "permissions", "perms", "permission":
		pc := m.cfg.IMessage.Perms()
		if pc == nil {
			m.sysChat("imessage permissions unavailable here (responder is macOS-only)")
			return nil
		}
		pf := strings.Fields(rest)
		switch {
		case len(pf) == 0:
			plain, styled := renderPermissionsFor(pc, "iMessage permissions", "/imessage permissions")
			m.sysChatStyled(plain, styled)
		case strings.ToLower(pf[0]) == "set" && len(pf) >= 3:
			cat, mode := strings.ToLower(pf[1]), strings.ToLower(pf[2])
			ok, err := pc.SetPermission(cat, mode)
			switch {
			case err != nil:
				m.sysChat("imessage: " + err.Error())
			case !ok:
				m.sysChat("no such category " + pf[1] + " (see /imessage permissions)")
			default:
				m.sysChat("🔐 imessage " + cat + " → " + mode)
			}
		default:
			m.sysChat("usage: /imessage permissions   |   /imessage permissions set <category> <ask|allow|deny>")
		}
	default:
		m.sysChat("usage: /imessage [list | on | off | passive | respond | permissions [set <cat> <mode>] | allow <handle> | deny <handle> | clear]")
	}
	return nil
}

func (m *model) renderIMessageAllow() (string, string) {
	handles := m.cfg.IMessage.AllowList()
	var p, s strings.Builder
	const title = "iMessage drive-allowlist"
	state := "responder: OFF  (turn on with /imessage passive or /imessage respond)"
	switch {
	case m.cfg.IMessage.ResponderOn() && m.cfg.IMessage.Passive():
		state = "responder: ON, passive  (reading every text, answering none; /imessage respond to answer)"
	case m.cfg.IMessage.ResponderOn():
		state = "responder: ON, respond  (answering these handles and the operator in 1:1 iMessage chats; other texts are only read)"
	}
	p.WriteString(title + "\n  " + state + "\n")
	s.WriteString(cHeading.Render(title) + "\n  " + cDim.Render(state) + "\n")
	if len(handles) == 0 {
		const empty = "(empty) — deny-by-default: nobody can drive the agent over iMessage."
		const hint = "Add one with /imessage allow <phone-or-email>."
		p.WriteString("  " + empty + "\n  " + hint)
		s.WriteString("  " + cOffMark.Render(empty) + "\n  " + cDim.Render(hint))
		return p.String(), s.String()
	}
	for _, h := range handles {
		p.WriteString("  • " + h + "\n")
		s.WriteString("  " + cOnMark.Render("●") + " " + cName.Render(h) + "\n")
	}
	hint := fmt.Sprintf("%d handle(s) allowed — only these (and the operator) may drive the agent, 1:1 over iMessage.", len(handles))
	p.WriteString("  " + hint)
	s.WriteString("  " + cDim.Render(hint))
	return p.String(), s.String()
}

func (m *model) resolveApproval(arg string) {
	var d ApprovalDecision
	switch strings.ToLower(strings.TrimSpace(arg)) {
	case "", "once":
		d = ApproveOnce
	case "session":
		d = ApproveSession
	case "always":
		d = ApproveAlways
	default:
		m.sysChat("usage: /approve [session|always]")
		return
	}
	if len(m.pending) > 0 && m.pending[0].Once {
		d = ApproveOnce
	}
	m.sendDecision(d)
}

func renderPermissionsFor(pc PermissionControl, header, cmd string) (string, string) {
	return renderPermissionsWith(pc, header, cmd, "/permissions")
}

func renderPermissionsWith(pc PermissionControl, header, cmd, rulesCmd string) (string, string) {
	infos := pc.Permissions()
	var p, s strings.Builder
	if len(infos) == 0 {
		p.WriteString(header + "\n")
		s.WriteString(cHeading.Render(header) + "\n")
	} else {
		p.WriteString(header + "  (ask / allow / deny)   ·   " + cmd + " set <category> <mode>\n")
		s.WriteString(cHeading.Render(header) + cDim.Render("  ask / allow / deny   ·   "+cmd+" set <category> <mode>") + "\n")
	}
	anyNew := false
	for _, in := range infos {
		mode := in.Mode
		if in.New {
			mode += " (new)"
			anyNew = true
		}
		p.WriteString(fmt.Sprintf("  %-12s %-11s  %s\n", in.Category, mode, in.Desc))
		ms := cSys
		switch in.Mode {
		case "allow":
			ms = cOnMark
		case "deny":
			ms = cErr
		}
		s.WriteString("  " + cKey.Render(fmt.Sprintf("%-12s", in.Category)) + " " +
			ms.Render(fmt.Sprintf("%-11s", mode)) + "  " + cDim.Render(in.Desc) + "\n")
	}
	if anyNew {
		note := "(new) = added by an update and never chosen, so it asks first. " + cmd + " set <category> <mode> to choose."
		p.WriteString("  " + note + "\n")
		s.WriteString("  " + cDim.Render(note) + "\n")
	}
	if rc, ok := pc.(ToolRuleControl); ok {
		rules := rc.Rules()
		manage := rulesCmd + " add <tool|pattern> <mode> · " + rulesCmd + " rm <pattern>"
		p.WriteString("Tool rules  (checked before the category; most specific wins)   ·   " + manage + "\n")
		s.WriteString(cHeading.Render("Tool rules") + cDim.Render("  checked before the category; most specific wins   ·   "+manage) + "\n")
		if len(rules) == 0 {
			p.WriteString("  (none — a tool the categories don't know prompts every time; add its name to allow, deny, or always ask)\n")
			s.WriteString("  " + cDim.Render("(none — a tool the categories don't know prompts every time; add its name to allow, deny, or always ask)") + "\n")
		}
		for _, r := range rules {
			p.WriteString(fmt.Sprintf("  %-40s %-5s  %s\n", r.Pattern, r.Mode, r.Kind))
			ms := cSys
			switch r.Mode {
			case "allow":
				ms = cOnMark
			case "deny":
				ms = cErr
			}
			s.WriteString("  " + cKey.Render(fmt.Sprintf("%-40s", r.Pattern)) + " " +
				ms.Render(fmt.Sprintf("%-5s", r.Mode)) + "  " + cDim.Render(r.Kind) + "\n")
		}
	}
	return strings.TrimRight(p.String(), "\n"), strings.TrimRight(s.String(), "\n")
}

func approvalCommands() []*slashCommand {
	return []*slashCommand{
		{Names: []string{"/permissions", "/perms"}, Section: "safety", Run: slashPermissions,
			Summary: "per-category ask/allow/deny and per-tool rules",
			Rows: []cmdreg.Row{
				{Syntax: "/permissions", Desc: "view per-category safety (ask/allow/deny) + per-tool rules"},
				{Syntax: "/permissions set <cat> <mode>", Desc: "e.g. /permissions set exec allow"},
				{Syntax: "/permissions add <tool|pattern> <mode>", Desc: "per-tool rule: a name (any connector), an exact id, or a glob — delete_* deny, mcp:host:port:* allow"},
				{Syntax: "/permissions rm <pattern>", Desc: "remove a tool rule"},
				{Syntax: "/permissions fleet <name> [set|add|rm …]", Desc: "one fleet machine's own scheme, edited the same way; --defaults: the categories and rules new machines start with"},
			}},
		{Names: []string{"/approve", "/approve!"}, Section: "safety", Run: slashApprove,
			Summary: "approve a paused dangerous action",
			Rows:    []cmdreg.Row{{Syntax: "/approve [session|always]", Desc: "approve a paused dangerous action"}}},
		{Names: []string{"/deny", "/reject"}, Section: "safety", Run: slashDeny,
			Summary: "reject a paused dangerous action"},
		{Names: []string{"/relay"}, Section: "safety", Run: slashRelay,
			Summary: "the offsite Discord relay: status, operator, on/off, exec, timeout, permissions",
			Rows: []cmdreg.Row{
				{Syntax: "/relay [status]", Desc: "whether the Discord relay runs, its operator, and whether exec is on"},
				{Syntax: "/relay on | off", Desc: "start/stop the relay live (the choice persists)"},
				{Syntax: "/relay allow <discord-user-id>", Desc: "set the one operator whose DMs drive the agent"},
				{Syntax: "/relay exec on|off", Desc: "unlock dangerous tools offsite, each following /relay permissions (default off)"},
				{Syntax: "/relay timeout <duration>", Desc: "how long an approval card waits for your tap before auto-denying"},
				{Syntax: "/relay permissions [set <cat> <mode>]", Desc: "per-category ask|allow|deny for the relay (ask = button-approve in Discord)"},
			}},
		{Names: []string{"/telegram"}, Section: "safety", Run: slashRelay,
			Summary: "the offsite Telegram relay: status, operator, on/off, exec, timeout, permissions",
			Rows: []cmdreg.Row{
				{Syntax: "/telegram [status]", Desc: "whether the Telegram relay runs, its operator, whether exec is on, and any trouble"},
				{Syntax: "/telegram on | off", Desc: "start/stop the relay live (the choice persists); with no operator set the bot answers /start with your id"},
				{Syntax: "/telegram allow <telegram-user-id>", Desc: "set the one operator whose messages drive the agent; a running relay switches at once"},
				{Syntax: "/telegram exec on|off", Desc: "unlock dangerous tools offsite, each following /telegram permissions (default off; off refuses every send)"},
				{Syntax: "/telegram timeout <duration>", Desc: "how long an approval card waits for your tap before auto-denying"},
				{Syntax: "/telegram permissions [set <cat> <mode>]", Desc: "per-category ask|allow|deny for the relay (ask = button-approve in Telegram)"},
			}},
		{Names: []string{"/imessage", "/imsg"}, Section: "safety", Run: slashIMessage,
			Summary: "the iMessage responder: allowlist, on/off, permissions",
			Rows: []cmdreg.Row{
				{Syntax: "/imessage [list]", Desc: "view the iMessage allowlist + responder state"},
				{Syntax: "/imessage on | off", Desc: "start/stop the autonomous responder (reply to texts) live"},
				{Syntax: "/imessage passive | respond", Desc: "read every text and answer none, or answer allowed handles (1:1 iMessage only)"},
				{Syntax: "/imessage permissions", Desc: "per-category ask|allow|deny for the responder's tools (like /permissions)"},
				{Syntax: "/imessage allow <handle>", Desc: "permit a phone/email to drive the agent over iMessage"},
				{Syntax: "/imessage deny <handle> | clear", Desc: "remove one handle, or empty the allowlist"},
			}},
	}
}
