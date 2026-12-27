package config

import (
	"strings"
	"testing"
)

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
		{"a self-hosted kind at a hosted address is external", nil, "openai-compat", "https://api.together.xyz/v1", ScopeExternal},
		{"unless it is marked", map[string]*Provider{"mine": {Kind: "vllm", Endpoint: "https://llm.corp.example", Scope: ScopeInternal}},
			"vllm", "https://llm.corp.example/", ScopeInternal},
		{"a self-hosted kind with no address is external", nil, "vllm", "", ScopeExternal},
		{"the default address of the kind counts", nil, "ollama", "", ScopeInternal},
		{"echo sends nothing anywhere", nil, "echo", "", ScopeInternal},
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

func TestScopeFollowsTheAddressOfASelfHostedModel(t *testing.T) {
	var lc *Launch
	inside := "localhost LOCALHOST:8000 localhost. 127.0.0.1 127.9.9.9:80 0.0.0.0:8000 [::1]:8000 10.1.2.3 172.16.0.1 172.31.255.255 192.168.1.229:8000 169.254.1.1 " +
		"100.64.0.1 100.127.255.254 [fd00::1] [fe80::1%25eth0]:8000 [::ffff:10.0.0.1] spark http://spark:8000/v1 box.local box.lan box.internal box.home.arpa box.tail1234.ts.net https://10.0.0.1/v1"
	outside := "8.8.8.8 172.32.0.1 172.15.0.1 192.169.0.1 100.63.255.255 100.128.0.1 [2001:4860:4860::8888] [::ffff:8.8.8.8] api.openai.com llm.corp.example localhost.example.com " +
		"10.0.0.1.example.com ts.net.example.com notlocal.com http://localhost@evil.example/ http://evil.example/#localhost 134744072 0x08080808 http://%zz/"
	for want, list := range map[string]string{ScopeInternal: inside, ScopeExternal: outside} {
		for at := range strings.FieldsSeq(list) {
			if got := lc.ScopeOf("vllm", at); got != want {
				t.Errorf("%s is %s, want %s", at, got, want)
			}
		}
	}
}
