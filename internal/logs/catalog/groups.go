package catalog

import "strings"

func Group(log string) []string {
	switch {
	case strings.HasPrefix(log, "ext."):
		return []string{"External"}
	case log == "mcp" || strings.HasPrefix(log, "mcp."):
		return []string{"Subsystems", "Integrations", "MCP"}
	case strings.HasPrefix(log, "plugin."):
		return []string{"Subsystems", "Integrations", "Plugins"}
	}
	if g, ok := groups[log]; ok {
		return g
	}
	return []string{"Subsystems"}
}

var (
	tenant     = []string{"Tenant"}
	channels   = []string{"Subsystems", "Channels"}
	model      = []string{"Subsystems", "Model"}
	memory     = []string{"Subsystems", "Memory"}
	backupPriv = []string{"Subsystems", "Backup and Privacy"}

	groups = map[string][]string{
		"system": tenant, "security": tenant, "turns": tenant, "subagents": tenant, "alerts": tenant,
		"approvals": tenant,
		"logbook":   tenant,
		"discord":   channels, "imessage": channels,
		"cron":  {"Subsystems", "Scheduler"},
		"model": model, "route": model,
		"memory": memory, "improve": memory, "skills": memory, "research": memory,
		"sandbox":   {"Subsystems", "Sandbox"},
		"dashboard": {"Subsystems", "Dashboard"},
		"peering":   {"Subsystems", "Peering"},
		"backup":    backupPriv, "privacy": backupPriv,
		"eval":    {"Subsystems", "Eval"},
		"browser": {"Subsystems", "Integrations", "Plugins"},
		"toolmux": {"Subsystems", "Integrations", "Plugins"},
	}
)
