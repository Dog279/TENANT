package model

import "testing"

// TEN-259 wiring: the tool-result cap engages by default for self-hosted vLLM
// (4096); since TEN-686 every other backend but echo gets 8192, hosted
// providers on the OpenAI-compatible "vllm" backend included. An explicit value
// always wins (negative turns the cap off).
func TestProfile_ToolResultCap(t *testing.T) {
	cases := []struct {
		name    string
		backend string
		grammar bool
		set     int
		want    int
	}{
		{"self-hosted vLLM default-on", "vllm", true, 0, defaultVLLMToolResultTokens},
		{"self-hosted vLLM explicit cap wins", "vllm", true, 2048, 2048},
		{"self-hosted vLLM explicit disable", "vllm", true, -1, -1},
		{"hosted on vllm backend (zai/openai/grok) default", "vllm", false, 0, defaultToolResultTokens},
		{"hosted explicit cap honored", "vllm", false, 9000, 9000},
		{"hosted explicit disable", "vllm", false, -1, -1},
		{"anthropic default", "anthropic", false, 0, 8192},
		{"anthropic explicit cap wins", "anthropic", false, 2048, 2048},
		{"anthropic explicit disable", "anthropic", false, -1, -1},
		{"claudecode default", "claudecode", false, 0, 8192},
		{"echo uncapped", "echo", false, 0, 0},
		{"echo explicit cap honored", "echo", false, 100, 100},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := Profile{Backend: c.backend, SupportsGrammar: c.grammar, MaxToolResultTokens: c.set}
			if got := p.ToolResultCap(); got != c.want {
				t.Fatalf("ToolResultCap() = %d, want %d", got, c.want)
			}
		})
	}
}
