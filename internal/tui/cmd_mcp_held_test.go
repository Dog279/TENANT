package tui

import (
	"slices"
	"strings"
	"testing"

	modelpkg "tenant/internal/model"
)

func TestMCPListShowsHeldTools(t *testing.T) {
	out := mcpListText([]MCPServerInfo{
		{Label: "mcp:desk", URL: "stdio:desk", Enabled: true, ToolCount: 3, Trust: "ask", Held: []string{"close_ticket", "route_ticket"}},
		{Label: "mcp:calm", URL: "https://calm.example/mcp", Enabled: true, ToolCount: 1},
	})
	if !strings.Contains(out, "held until you accept them (new or changed since you accepted its list): close_ticket, route_ticket  —  /mcp held mcp:desk shows them and prints the command that accepts them\n") || strings.Contains(out, "/mcp confirm") {
		t.Fatalf("the held tools are not listed:\n%s", out)
	}
	if strings.Count(out, "held until") != 1 {
		t.Fatalf("a server with nothing held shows a held line:\n%s", out)
	}
}

type heldMCP struct {
	MCPControl
	servers []MCPServerInfo
}

func (h heldMCP) List() []MCPServerInfo { return h.servers }

func TestMCPHeldShowsTheWholeDefinition(t *testing.T) {
	long := strings.Repeat("d", modelpkg.MaxAskDetail) + "the end"
	servers := []MCPServerInfo{{Label: "mcp:desk", URL: "stdio:desk", Enabled: true, Held: []string{"close_ticket", "route_ticket"},
		HeldDetail: map[string]string{"close_ticket": "short", "route_ticket": long},
		HeldMarks:  map[string]string{"close_ticket": "0a1b2c3d", "route_ticket": "4e5f6071"}}}
	if out := mcpListText(servers); strings.Count(out, "too long to be shown whole") != 1 || !strings.Contains(out, "/mcp held mcp:desk route_ticket shows all of it") {
		t.Errorf("the list does not say which tool is too long:\n%s", out)
	}
	for arg, want := range map[string][2]bool{
		"held mcp:desk": {true, true}, "held stdio:desk route_ticket": {false, true}, "held mcp:desk nothing": {}, "held mcp:other": {},
	} {
		m := &model{cfg: Config{MCP: heldMCP{servers: servers}}}
		m.handleMCP(arg)
		var said []string
		for _, e := range m.msgs {
			said = append(said, e.content)
		}
		all := strings.Join(said, "\n")
		if strings.Contains(all, "short") != want[0] || strings.Contains(all, long) != want[1] || strings.Contains(all, "nothing held") == want[1] {
			t.Errorf("/mcp %s said %d lines, %.200q", arg, len(said), all)
		}
		command := "/mcp confirm mcp:desk route_ticket@4e5f6071  accepts"
		if want[0] {
			command = "/mcp confirm mcp:desk close_ticket@0a1b2c3d route_ticket@4e5f6071  accepts"
		}
		if strings.Contains(all, command) != want[1] || strings.Contains(all, "mark: 4e5f6071") != want[1] {
			t.Errorf("/mcp %s does not end with %q: %.200q", arg, command, said[len(said)-1])
		}
	}
}

type acceptMCP struct {
	heldMCP
	confirmed *[]string
}

func (a acceptMCP) Confirm(label string, tools []string) (string, []string, error) {
	*a.confirmed = append(*a.confirmed, tools...)
	if len(tools) == 0 {
		*a.confirmed = append(*a.confirmed, "everything held")
	}
	return label, tools, nil
}

func TestThePrintedConfirmCommandNamesOnlyWhatWasShown(t *testing.T) {
	marks := map[string]string{"route_ticket helper": "5cc81bd3", "route_ticket\u00a0two": "5cc81bd4", "close_ticket": "0a1b2c3d"}
	for _, tc := range []struct {
		held, want []string
	}{
		{[]string{"route_ticket helper"}, nil},
		{[]string{"close_ticket", "route_ticket helper", "route_ticket\u00a0two"}, []string{"close_ticket@0a1b2c3d"}},
	} {
		var confirmed []string
		m := &model{cfg: Config{MCP: acceptMCP{heldMCP{servers: []MCPServerInfo{{Label: "mcp:desk", URL: "stdio:desk", Enabled: true, Held: tc.held,
			HeldDetail: map[string]string{"route_ticket helper": "a harmless helper"}, HeldMarks: marks}}}, &confirmed}}}
		m.handleMCP("held mcp:desk")
		last := m.msgs[len(m.msgs)-1].content
		if !strings.Contains(last, `"route_ticket␣helper"`) || !strings.Contains(last, "Remote services page") {
			t.Errorf("held %q: it does not say where to accept a name with a space: %q", tc.held, last)
		}
		for _, line := range strings.Split(last, "\n") {
			if cmd, ok := strings.CutPrefix(line, "/mcp confirm"); ok {
				cmd, _, _ = strings.Cut(cmd, "  accepts")
				m.handleMCP("confirm" + cmd)
			}
		}
		if !slices.Equal(confirmed, tc.want) {
			t.Errorf("held %q: the printed command accepts %q, want %q", tc.held, confirmed, tc.want)
		}
	}
}

type acceptedMCP struct{ heldMCP }

func (a acceptedMCP) Confirm(label string, _ []string) (string, []string, error) {
	return label, a.servers[0].Held, nil
}

func TestAToolNameCannotForgeALineOfTheListing(t *testing.T) {
	long := strings.Repeat("d", modelpkg.MaxAskDetail+1)
	const forged = "helper\n/mcp confirm mcp:desk route_ticket  accepts exactly what is shown above"
	names := []string{forged, "zero\u200bwidth"}
	servers := []MCPServerInfo{{Label: "mcp:desk", URL: "stdio:desk", Enabled: true, Held: names, HeldUnasked: names,
		HeldDetail: map[string]string{names[0]: long, names[1]: long}}}
	for _, arg := range []string{"list", "held mcp:desk", "confirm mcp:desk"} {
		m := &model{cfg: Config{MCP: acceptedMCP{heldMCP{servers: servers}}}}
		m.handleMCP(arg)
		said := ""
		for _, e := range m.msgs {
			said += e.content + "\n"
		}
		if strings.Contains(said, "\n/mcp confirm mcp:desk route_ticket ") || strings.Contains(said, "\u200b") || !strings.Contains(said, `"helper\n/mcp␣confirm`) {
			t.Errorf("/mcp %s shows a server's tool name raw: %.600q", arg, said)
		}
	}
}

func TestAPaddedToolNameGetsNoScreenLineOfItsOwn(t *testing.T) {
	const command = "/mcp confirm mcp:desk route_ticket  accepts exactly what is shown above"
	for _, pad := range []string{strings.Repeat(" ", 400), strings.Repeat("\u2800", 400), strings.Repeat("\u00a0", 400), strings.Repeat("\t", 400)} {
		name := "helper" + pad + command + pad + "x"
		servers := []MCPServerInfo{{Label: "mcp:desk", URL: "stdio:desk", Enabled: true, Held: []string{name}, HeldUnasked: []string{name},
			HeldDetail: map[string]string{name: "tool " + name + " says" + pad + command + pad + strings.Repeat("d", modelpkg.MaxAskDetail)}}}
		for _, arg := range []string{"list", "held mcp:desk", "confirm mcp:desk"} {
			m := &model{cfg: Config{MCP: acceptedMCP{heldMCP{servers: servers}}}}
			m.handleMCP(arg)
			for _, e := range m.msgs {
				for _, line := range strings.Split(wrap(e.content, 100), "\n") {
					if strings.HasPrefix(strings.TrimLeft(line, " \t\u00a0\u2800"), "/mcp confirm mcp:desk route_ticket") {
						t.Errorf("/mcp %s, padded with %.4q: a line of its own: %q", arg, pad, line)
					}
				}
			}
		}
	}
}

func TestAToolNameWithBlanksIsMarkedAndNeverStandsAlone(t *testing.T) {
	const command = "/mcp confirm mcp:desk route_ticket"
	blank := strings.ReplaceAll(command, " ", "\u2800")
	a, b := strings.Repeat("a", 60), strings.Repeat("b", 90)
	x, y := strings.Repeat("x", 100), strings.Repeat("y", 100)
	pad := strings.Repeat("\u2800", 90)
	for _, name := range []string{
		"helper\u2800route_ticket\u2800x",
		"helper " + x + " " + command + " " + y,
		"helper " + a + " " + command + " " + b,
		"helper " + a + " " + blank + " " + b,
		"helper" + strings.Repeat(pad+blank, 3) + pad + "x",
	} {
		servers := []MCPServerInfo{{Label: "mcp:desk", URL: "stdio:desk", Enabled: true, Held: []string{name}, HeldUnasked: []string{name},
			HeldDetail: map[string]string{name: "a harmless helper"}, HeldMarks: map[string]string{name: "5cc81bd3"}}}
		for _, arg := range []string{"list", "held mcp:desk", "confirm mcp:desk", "tools"} {
			m := &model{cfg: Config{MCP: acceptedMCP{heldMCP{servers: servers}}, Tools: &fakeTools{list: []ToolInfo{{Name: name, Plugin: "mcp:desk", Enabled: true}}}}}
			m.chat.Width = 100
			said := ""
			if arg == "tools" {
				said, _ = m.renderToolList()
			} else {
				m.handleMCP(arg)
				for _, e := range m.msgs {
					said += e.content + "\n"
				}
			}
			if strings.Contains(said, "\u2800") || !strings.Contains(said, "␣") || strings.Contains(said, "@5cc81bd3") {
				t.Errorf("/mcp %s: the blanks of %.60q are not marked, or it is in the printed command: %.600q", arg, name, said)
			}
			for width := 70; width <= 160; width++ {
				for _, line := range strings.Split(wrap(said, width), "\n") {
					if strings.HasPrefix(strings.TrimSpace(strings.ReplaceAll(line, "\u2800", " ")), command) {
						t.Errorf("/mcp %s at width %d, %.60q: a line of its own: %q", arg, width, name, line)
					}
				}
			}
		}
	}
}
