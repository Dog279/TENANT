package tui

import (
	"strings"
	"testing"

	modelpkg "tenant/internal/model"
)

func TestMCPListShowsHeldTools(t *testing.T) {
	out := mcpListText([]MCPServerInfo{
		{Label: "mcp:desk", URL: "stdio:desk", Enabled: true, ToolCount: 3, Trust: "ask", Held: []string{"close_ticket", "route_ticket"}},
		{Label: "mcp:calm", URL: "https://calm.example/mcp", Enabled: true, ToolCount: 1},
	})
	if !strings.Contains(out, "held until you accept them (new or changed since you accepted its list): close_ticket, route_ticket  —  /mcp confirm mcp:desk [tool…]") {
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
