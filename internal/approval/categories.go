package approval

import "strings"

const (
	CatExec        = "exec"
	CatWrite       = "write"
	CatDestructive = "destructive"
	CatWeb         = "web"
	CatSend        = "send"
	CatEgress      = "egress"
	CatMCP         = "mcp"
	CatSandbox     = "sandbox"
	CatComputer    = "computer"
)

var Categories = []string{CatExec, CatWrite, CatDestructive, CatWeb, CatSend, CatEgress, CatMCP, CatSandbox, CatComputer}

var CategoryDesc = map[string]string{
	CatExec:        "run shell / python / code (os_exec)",
	CatWrite:       "create / modify files (os_write/edit/append/mkdir)",
	CatDestructive: "irreversible: rm -rf, format, DROP/ALTER, web purchase/delete",
	CatWeb:         "act on the web unprompted: click, fill, select",
	CatSend:        "send outbound comms: email, iMessage, X posts",
	CatEgress:      "send sensitive tool results across a trust boundary",
	CatMCP:         "adopt / reconfigure tool servers (mcp_add, mcp_remove, mcp_trust)",
	CatSandbox:     "re-run a command outside the execution sandbox after it refused it",
	CatComputer:    "computer use: see the screen, click and type (desktop_*); only while its switch is on, and only at this computer",
}

var CategoryPlain = map[string]struct{ Title, Can string }{
	CatExec:        {"Run commands", "run commands and programs on this computer"},
	CatWrite:       {"Change files", "create and change files on this computer"},
	CatDestructive: {"Irreversible actions", "do things that can't be undone, like deleting files, dropping database tables or buying something"},
	CatWeb:         {"Act on websites", "click, type and submit forms on websites"},
	CatSend:        {"Send messages", "send email, texts and posts in your name"},
	CatEgress:      {"Share private data", "send private information it has read (mail, files, tickets) to an outside service"},
	CatMCP:         {"Connect remote services", "connect new remote services and trust their tools"},
	CatSandbox:     {"Leave the sandbox", "run a command outside the safety box after the box stopped it"},
	CatComputer:    {"Use the computer", "see the screen and click and type in any program"},
}

var OriginalCategories = []string{CatExec, CatWrite, CatDestructive, CatWeb, CatSend}

func Categorize(action string, tables ...func(action string) (string, bool)) string {
	for _, table := range tables {
		if cat, ok := table(action); ok {
			return cat
		}
	}
	return CatDestructive
}

type Mode int

const (
	ModeAsk Mode = iota
	ModeAllow
	ModeDeny
)

func (m Mode) String() string {
	switch m {
	case ModeAllow:
		return "allow"
	case ModeDeny:
		return "deny"
	default:
		return "ask"
	}
}

func ParseMode(s string) (Mode, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "ask", "prompt", "confirm":
		return ModeAsk, true
	case "allow", "on", "always", "yes":
		return ModeAllow, true
	case "deny", "off", "block", "no":
		return ModeDeny, true
	}
	return ModeAsk, false
}

func SavedModes(saved map[string]string) map[string]Mode {
	out := map[string]Mode{}
	for cat, ms := range saved {
		if !isCategory(cat) {
			continue
		}
		if m, ok := ParseMode(ms); ok {
			out[cat] = m
		}
	}
	return out
}

func isCategory(cat string) bool {
	for _, c := range Categories {
		if c == cat {
			return true
		}
	}
	return false
}
