package config

import "testing"

func TestScopeOfAProvider(t *testing.T) {
	ring := "http://192.168.1.229:8000"
	for _, tc := range []struct {
		name      string
		providers map[string]*Provider
		kind      string
		endpoint  string
		want      string
	}{
		{"a local kind is internal", nil, "vllm", ring, ScopeInternal},
		{"a hosted kind is external", nil, "anthropic", "https://api.anthropic.com", ScopeExternal},
		{"an unknown kind is external", nil, "", "http://localhost:1", ScopeExternal},
		{"a local kind marked external is external",
			map[string]*Provider{"rented": {Kind: "vllm", Endpoint: ring + "/", Scope: ScopeExternal}},
			"vllm", ring, ScopeExternal},
		{"a hosted kind marked internal is internal",
			map[string]*Provider{"gateway": {Kind: "openai", Endpoint: "https://llm.corp.example", Scope: ScopeInternal}},
			"openai", "https://LLM.corp.example/", ScopeInternal},
		{"the mark follows the endpoint, not the kind",
			map[string]*Provider{"gateway": {Kind: "openai", Endpoint: "https://llm.corp.example", Scope: ScopeInternal}},
			"openai", "https://api.openai.com", ScopeExternal},
		{"the kind's default endpoint stands in for an empty one",
			map[string]*Provider{"claude": {Kind: "anthropic", Scope: ScopeInternal}},
			"anthropic", "https://api.anthropic.com", ScopeInternal},
		{"two entries for one endpoint: external wins",
			map[string]*Provider{
				"a": {Kind: "vllm", Endpoint: ring, Scope: ScopeInternal},
				"b": {Kind: "vllm", Endpoint: ring, Scope: ScopeExternal},
			},
			"vllm", ring, ScopeExternal},
		{"an external mark with no endpoint covers its kind",
			map[string]*Provider{"rented": {Kind: "vllm", Scope: ScopeExternal}},
			"vllm", ring, ScopeExternal},
		{"an internal mark with no endpoint covers nothing",
			map[string]*Provider{"gateway": {Kind: "house-gateway", Endpoint: " ", Scope: ScopeInternal}},
			"house-gateway", "", ScopeExternal},
		{"a mark nobody defined is external",
			map[string]*Provider{"typo": {Kind: "vllm", Endpoint: ring, Scope: "intenal"}},
			"vllm", ring, ScopeExternal},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lc := &Launch{Providers: tc.providers}
			if got := lc.ScopeOf(tc.kind, tc.endpoint); got != tc.want {
				t.Fatalf("ScopeOf(%q, %q) = %q, want %q", tc.kind, tc.endpoint, got, tc.want)
			}
		})
	}
	embed := &Launch{Embed: &Provider{Kind: "ollama", Endpoint: "http://embed.rented.example", Scope: ScopeExternal}}
	if got := embed.ScopeOf("ollama", "http://embed.rented.example"); got != ScopeExternal {
		t.Fatalf("an embedder marked external is %q, want external", got)
	}
	var none *Launch
	if got := none.ScopeOf("ollama", "http://localhost:11434"); got != ScopeInternal {
		t.Fatalf("with no config a local kind is %q, want internal", got)
	}
}
