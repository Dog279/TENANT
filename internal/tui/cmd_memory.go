package tui

import (
	"fmt"
	"strings"
	"tenant/internal/cmdreg"

	tea "github.com/charmbracelet/bubbletea"
)

func slashMemory(m *model, line string) tea.Cmd {
	_, _, arg := slashParts(line)
	m.sysChat(m.handleMemory(arg))
	return nil
}

func (m *model) handleMemory(arg string) string {
	if m.cfg.Memory == nil {
		return "memory controls are not available in this session"
	}
	fields := strings.Fields(arg)
	if len(fields) == 0 {
		return m.cfg.Memory.Stats()
	}
	sub := strings.ToLower(fields[0])
	rest := strings.TrimSpace(strings.TrimPrefix(arg, fields[0]))
	switch sub {
	case "stats":
		return m.cfg.Memory.Stats()
	case "search":
		if rest == "" {
			return "usage: /memory search <query>"
		}
		return m.cfg.Memory.Search(rest)
	case "facts":
		return m.cfg.Memory.Facts(rest)
	case "recent":
		n := 10
		if rest != "" {
			fmt.Sscan(rest, &n)
		}
		return m.cfg.Memory.Recent(n)
	case "forget":
		if rest == "" {
			return "usage: /memory forget fact:<id> | ep:<id>"
		}
		return m.cfg.Memory.Forget(rest)
	case "soul":
		sf := strings.Fields(rest)
		if len(sf) == 0 {
			return m.cfg.Memory.SoulView()
		}
		if strings.ToLower(sf[0]) == "import" {
			p := strings.TrimSpace(strings.TrimPrefix(rest, sf[0]))
			if p == "" {
				return "usage: /memory soul import <path.md>"
			}
			return m.cfg.Memory.SoulImport(p)
		}
		return "the soul is view-only here — use `/memory soul import <path.md>` or edit the TOML in the OS"
	case "rules":
		sf := strings.Fields(rest)
		if len(sf) == 0 {
			return m.cfg.Memory.RulesView()
		}
		if strings.ToLower(sf[0]) == "import" {
			p := strings.TrimSpace(strings.TrimPrefix(rest, sf[0]))
			if p == "" {
				return "usage: /memory rules import <path.md|folder>"
			}
			return m.cfg.Memory.SoulImport(p)
		}
		return "rules are the soul's operating instructions — `/memory rules` to view, `/memory rules import <path>` to set"
	case "distill":
		return m.cfg.Memory.Distill()
	case "profile", "user":
		if strings.EqualFold(strings.TrimSpace(rest), "refresh") {
			return m.cfg.Memory.ProfileRefresh()
		}
		return m.cfg.Memory.ProfileView()
	default:
		return "unknown /memory subcommand " + sub + " (stats/search/facts/recent/forget/soul/rules/profile/distill)"
	}
}

func memoryCommands() []*slashCommand {
	return []*slashCommand{
		{Names: []string{"/memory", "/mem"}, Section: "memory", Run: slashMemory,
			Summary: "stats, search, facts, recent turns, forget, soul, rules, profile, distill",
			Rows: []cmdreg.Row{
				{Syntax: "/memory", Desc: "stats: episodes, facts, skills, soul"},
				{Syntax: "/memory search <q>", Desc: "hybrid search over facts + episodes"},
				{Syntax: "/memory facts [q]", Desc: "list distilled facts (T3)"},
				{Syntax: "/memory recent [n]", Desc: "recent episodes (T2)"},
				{Syntax: "/memory forget fact:<id>|ep:<id>", Desc: "hide a fact or episode from recall (tenant privacy forget deletes for good)"},
				{Syntax: "/memory soul", Desc: "view the soul (T0)"},
				{Syntax: "/memory soul import <path>", Desc: "replace rules from a .md file or folder"},
				{Syntax: "/memory rules", Desc: "view operating rules (the instructions)"},
				{Syntax: "/memory rules import <path>", Desc: "set rules (same as soul import)"},
				{Syntax: "/memory profile [refresh]", Desc: "view / rebuild the learned user model"},
				{Syntax: "/memory distill", Desc: "run a distillation pass now"},
			}},
	}
}
