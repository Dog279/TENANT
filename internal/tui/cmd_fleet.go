package tui

import (
	"io"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"tenant/internal/cmdreg"
)

type FleetControl interface {
	Init(listen string, addresses []string) (FleetInit, error)
	Status() string
	Show(name string) (string, error)
	Confirm(name, code string, set []string) (string, error)
	Enroll(name string, groups []string) (string, error)
	Revoke(name, scheme string) (string, error)
	Remove(name string, sure bool) (string, error)
	Perms(name string) (PermissionControl, error)
	Defaults() FleetDefaults
	Group(args []string) (string, error)
	Relay(args []string) (string, error)
	Desktop(name, word string) (string, error)
	RemoteConfirm(args []string) (string, error)
}

type FleetDefaults interface {
	PermissionControl
	ToolRuleControl
	UnsetPermission(category string) (bool, error)
}

type FleetInit struct {
	Recovery func() error
	Done     func(recoveryErr error) string
}

type fleetInitMsg struct {
	FleetInit
	ran bool
	err error
}

func (in fleetInitMsg) next() tea.Cmd {
	if in.Recovery != nil && !in.ran {
		return tea.Exec(terminalStep(in.Recovery), func(err error) tea.Msg { return fleetInitMsg{in.FleetInit, true, err} })
	}
	return func() tea.Msg { return sysChatMsg{text: in.Done(in.err)} }
}

type terminalStep func() error

func (s terminalStep) Run() error        { return s() }
func (terminalStep) SetStdin(io.Reader)  {}
func (terminalStep) SetStdout(io.Writer) {}
func (terminalStep) SetStderr(io.Writer) {}

func fleetInitArgs(f []string) (listen string, addresses []string, ok bool) {
	for i := 0; i < len(f); i++ {
		name, val, eq := strings.Cut(f[i], "=")
		if !eq {
			if i++; i == len(f) {
				return "", nil, false
			}
			val = f[i]
		}
		switch name {
		case "--listen", "-listen":
			listen = val
		case "--address", "-address":
			addresses = append(addresses, val)
		default:
			return "", nil, false
		}
	}
	return listen, addresses, true
}

type CronFleetControl interface {
	SetFleet(id string, machines []string) (CronJobView, error)
}

const fleetUsage = "usage: /fleet   |   /fleet init [--listen ADDR] [--address HOST:PORT]...   |   /fleet show <name>   |   /fleet enroll <name> [--group <group>]...   |   /fleet confirm <name> [<six digits> [category=mode ...]]   |   /fleet revoke <name> [keep|delete]   |   /fleet remove <name> [yes]   |   /fleet desktop <name> [enable|disable]   |   /fleet relay [discord|imessage [on|off]]   |   /fleet remote-confirm [on|off]   |   /fleet group [show|create|delete|add|remove|rules|apply ...]   (a machine's permissions: /permissions fleet <name>)"

func slashFleet(m *model, line string) tea.Cmd {
	_, _, arg := slashParts(line)
	fc := m.cfg.Fleet
	if fc == nil {
		m.sysChat("the fleet is not available in this session")
		return nil
	}
	f := strings.Fields(arg)
	sub := ""
	if len(f) > 0 {
		sub = strings.ToLower(f[0])
	}
	answer := func(run func() (string, error)) tea.Cmd {
		return func() tea.Msg {
			text, err := run()
			if err != nil {
				return sysChatMsg{text: "fleet: " + err.Error()}
			}
			return sysChatMsg{text: text}
		}
	}
	typed := func() bool {
		if !m.typed {
			m.sysChat("fleet: type this command here yourself; a line the app submits does not change the fleet")
		}
		return m.typed
	}
	switch {
	case sub == "" || sub == "list" || sub == "status":
		return answer(func() (string, error) { return fc.Status(), nil })
	case sub == "init":
		listen, addresses, ok := fleetInitArgs(f[1:])
		if !ok {
			break
		}
		if !typed() {
			return nil
		}
		return func() tea.Msg {
			in, err := fc.Init(listen, addresses)
			if err != nil {
				return sysChatMsg{text: "fleet: " + err.Error()}
			}
			return fleetInitMsg{FleetInit: in}
		}
	case sub == "show" && len(f) == 2:
		return answer(func() (string, error) { return fc.Show(f[1]) })
	case sub == "enroll" && len(f) >= 2:
		groups, ok := enrollGroups(f[2:])
		if !ok {
			break
		}
		if !typed() {
			return nil
		}
		return answer(func() (string, error) { return fc.Enroll(f[1], groups) })
	case sub == "confirm" && len(f) >= 2:
		var code string
		var set []string
		for _, tok := range f[2:] {
			if strings.Contains(tok, "=") {
				set = append(set, tok)
			} else {
				code += tok
			}
		}
		if code != "" && !typed() {
			return nil
		}
		return answer(func() (string, error) { return fc.Confirm(f[1], code, set) })
	case sub == "revoke" && (len(f) == 2 || len(f) == 3):
		scheme := ""
		if len(f) == 3 {
			if scheme = strings.ToLower(f[2]); !typed() {
				return nil
			}
		}
		return answer(func() (string, error) { return fc.Revoke(f[1], scheme) })
	case sub == "remove" && (len(f) == 2 || len(f) == 3 && strings.EqualFold(f[2], "yes")):
		sure := len(f) == 3
		if sure && !typed() {
			return nil
		}
		return answer(func() (string, error) { return fc.Remove(f[1], sure) })
	case sub == "relay" && len(f) <= 3:
		if len(f) == 3 && !typed() {
			return nil
		}
		return answer(func() (string, error) { return fc.Relay(f[1:]) })
	case sub == "desktop" && (len(f) == 2 || len(f) == 3):
		word := ""
		if len(f) == 3 {
			if word = f[2]; !typed() {
				return nil
			}
		}
		return answer(func() (string, error) { return fc.Desktop(f[1], word) })
	case sub == "group":
		verb := ""
		if len(f) > 1 {
			verb = strings.ToLower(f[1])
		}
		looks := len(f) == 1 || verb == "list" && len(f) == 2 || verb == "show" && len(f) == 3 || verb == "rules" && len(f) == 3
		if !looks && !typed() {
			return nil
		}
		return answer(func() (string, error) { return fc.Group(f[1:]) })
	case sub == "remote-confirm" && len(f) <= 2:
		if len(f) == 2 && !typed() {
			return nil
		}
		return answer(func() (string, error) { return fc.RemoteConfirm(f[1:]) })
	}
	m.sysChat(fleetUsage)
	return nil
}

func enrollGroups(f []string) (groups []string, ok bool) {
	for i := 0; i < len(f); i += 2 {
		if f[i] != "--group" || i+1 == len(f) {
			return nil, false
		}
		groups = append(groups, f[i+1])
	}
	return groups, true
}

func (m *model) fleetPermissions(f []string) {
	const usage = "usage: /permissions fleet <name> [set <category> <mode> | add <pattern> <mode> | rm <pattern>]   |   /permissions fleet --defaults [set <category> <mode> | unset <category> | add <pattern> <mode> | rm <pattern>]"
	if m.cfg.Fleet == nil {
		m.sysChat("the fleet is not available in this session")
		return
	}
	if len(f) == 0 {
		m.sysChat(usage)
		return
	}
	var pc PermissionControl
	header, cmd := "Fleet defaults: what every newly confirmed machine starts with (a category not listed comes from the master's copy; set <category> <mode>, unset <category>)", "/permissions fleet --defaults"
	if f[0] == "--defaults" {
		d := m.cfg.Fleet.Defaults()
		if len(f) >= 2 && strings.EqualFold(f[1], "unset") {
			if len(f) != 3 {
				m.sysChat(usage)
				return
			}
			switch had, err := d.UnsetPermission(strings.ToLower(f[2])); {
			case err != nil:
				m.sysChat("error: " + err.Error())
			case !had:
				m.sysChat(f[2] + " is not set for new machines (see " + cmd + ")")
			default:
				m.sysChat("unset " + strings.ToLower(f[2]) + ": new machines take it from the master's copy")
			}
			return
		}
		pc = d
	} else {
		var err error
		if pc, err = m.cfg.Fleet.Perms(f[0]); err != nil {
			m.sysChat("fleet: " + err.Error())
			return
		}
		header, cmd = "Permissions of fleet machine "+f[0]+" (this machine only)", "/permissions fleet "+f[0]
	}
	m.editPermissions(pc, header, cmd, usage, f[1:])
}

func fleetCommands() []*slashCommand {
	return []*slashCommand{
		{Names: []string{"/fleet"}, Section: "fleet", Run: slashFleet,
			Summary: "the machines this Tenant is the master of: set up, status, confirm, revoke, remove",
			Rows: []cmdreg.Row{
				{Syntax: "/fleet", Desc: "each machine: online or offline, OS, user, last seen; and which process holds the fleet"},
				{Syntax: "/fleet init [--listen ADDR] [--address HOST:PORT]...", Desc: "make this Tenant a fleet master (once); the app steps aside while the recovery identity is shown on the terminal and typed back"},
				{Syntax: "/fleet show <name>", Desc: "everything known about one machine, with what it reported marked as its own words"},
				{Syntax: "/fleet enroll <name> [--group <group>]...", Desc: "a one-time code for a new machine, and the line to paste there, with Tenant on it or with nothing on it; with --group it joins that group as it enrolls"},
				{Syntax: "/fleet confirm <name>", Desc: "the confirm screen of a pending machine: what it reported, the scheme it starts with"},
				{Syntax: "/fleet confirm <name> <six digits> [category=mode ...]", Desc: "confirm it with the digits it shows; a pair sets that category for this machine alone"},
				{Syntax: "/fleet revoke <name> [keep|delete]", Desc: "end a machine; keep or delete its approval scheme"},
				{Syntax: "/fleet remove <name> [yes]", Desc: "take a machine out of the fleet and have it wipe itself: its child deletes its key, memory copies, audit log, scheduled jobs, files and service, and only the Tenant binary stays; its scheduled jobs here are removed"},
				{Syntax: "/fleet desktop <name> [enable|disable]", Desc: "computer use on one machine, the same as /computer [enable|disable] --fleet <name>: whether your agent may see that machine's screen and click and type on it (default off; the machine has to be connected)"},
				{Syntax: "/fleet relay [discord|imessage [on|off]]", Desc: "whether a relay's turns may reach the fleet at all (default off); a machine's permissions: /permissions fleet <name>"},
				{Syntax: "/fleet group [show <group> | create <group> [<machine>...] | delete <group>]", Desc: "named groups of machines, each with rules laid over its members; changing a group moves no machine"},
				{Syntax: "/fleet group add|remove <group> <machine>...", Desc: "put machines (by name or id) into a group, or take them out"},
				{Syntax: "/fleet group rules <group> [add <pattern> <mode> | rm <pattern>]", Desc: "a group's rules: laid after the fleet's rules, groups in name order, each winning over the one before"},
				{Syntax: "/fleet group apply <group>", Desc: "lay the fleet's rules and each member's groups' rules over every confirmed member's scheme, on purpose; its categories stay"},
				{Syntax: "/fleet remote-confirm [on|off]", Desc: "whether a signed-in dashboard browser on another computer may confirm a machine, with the sign-in key again (default off)"},
			}},
	}
}
