package main

func searchPolicyPrompt() string {
	return " When you need information, search your OWN knowledge FIRST for anything internal or " +
		"project-specific — what you or your team know, past decisions, conventions, saved notes: use " +
		"memory_search (and wiki_search if a wiki/notes tool is available) — these ALSO cover any connected " +
		"peers. Go straight to web_search for open-world or current information (news, prices, weather, " +
		"external or library docs). Peer and external results are flagged \"trust but verify\": rely on them " +
		"directly for internal facts, but cross-check high-stakes or external factual claims against the web " +
		"before you act on them. Use only the tools you actually have."
}
