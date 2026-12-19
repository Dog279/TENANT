package main

import (
	"embed"
	"sort"
	"strings"
)

//go:embed builtinsouls/agents
var builtinAgentsFS embed.FS

var builtinSpecialists = []struct{ name, desc string }{
	{"Programmer", "implements features and fixes: smallest diff, root-cause only, regression test, clean build before done"},
	{"Researcher", "deep multi-source research: pulls the primary source, adversarially verifies every claim, cites everything"},
	{"Writer", "docs, READMEs, commit/PR/ticket prose, summaries: direct voice, accuracy over polish, never overclaims"},
	{"QA", "adversarial verifier: tries to break the work, verifies against reality with file:line evidence, hunts edge cases"},
	{"Strategist", "founder-mode scoping + neutral judge: challenges the premise, finds the narrowest high-value wedge, decides what NOT to build"},
}

func builtinAgentProfiles() map[string]*agentProfile {
	out := make(map[string]*agentProfile, len(builtinSpecialists))
	for _, s := range builtinSpecialists {
		identity, err1 := builtinAgentsFS.ReadFile("builtinsouls/agents/" + s.name + "/IDENTITY.md")
		rules, err2 := builtinAgentsFS.ReadFile("builtinsouls/agents/" + s.name + "/RULES.md")
		if err1 != nil || err2 != nil {
			continue
		}
		out[s.name] = &agentProfile{
			Builtin:     true,
			Description: s.desc,
			Soul:        strings.TrimSpace(string(identity)) + "\n\n" + strings.TrimSpace(string(rules)),
		}
	}
	return out
}

func effectiveAgents(lc *launchConfig) map[string]*agentProfile {
	out := builtinAgentProfiles()
	if lc != nil {
		for name, ap := range lc.Agents {
			out[name] = ap
		}
	}
	return out
}

func sortedAgentNames(agents map[string]*agentProfile) []string {
	names := make([]string, 0, len(agents))
	for n := range agents {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}
