package mcpserver

import "tenant/internal/logs/event"

var Events = event.NewProvider("mcpserver", "mcp")

var EmbedFailed = Events.Event(2001, event.Warning, "Memory search", "Query embedding failed; memory_search matches keywords only: {err}", "err").
	Doc("A memory_search call from an MCP client could not embed its query, so it matched facts and episodes by keyword alone.",
		"The embedder role's model (often Ollama) is down, unreachable or not loaded.",
		"Check the embedder's backend (tenant doctor, the model log). Searches work again, in full, once it answers.")
