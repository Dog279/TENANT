package tui

import (
	"strings"
	"testing"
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
