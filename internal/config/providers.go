package config

import (
	"cmp"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

const (
	ScopeInternal = "internal"
	ScopeExternal = "external"
)

func (l *Launch) ScopeOf(kind, endpoint string) string {
	marked := false
	if l != nil {
		entries := make([]*Provider, 0, len(l.Providers)+1)
		entries = append(entries, l.Embed)
		for _, p := range l.Providers {
			entries = append(entries, p)
		}
		for _, p := range entries {
			if p == nil || p.Scope == "" || p.Kind != kind {
				continue
			}
			at := endpointOf(p)
			same := at != "" && strings.EqualFold(at, trimEndpoint(endpoint))
			if p.Scope != ScopeInternal && (same || at == "") {
				return ScopeExternal
			}
			marked = marked || (p.Scope == ScopeInternal && same)
		}
	}
	k := ProviderKinds[kind]
	if marked || k.Backend == "echo" || k.Local && privateAddress(cmp.Or(trimEndpoint(endpoint), k.DefaultEndpoint)) {
		return ScopeInternal
	}
	return ScopeExternal
}

var (
	carrierNAT      = netip.MustParsePrefix("100.64.0.0/10")
	privateSuffixes = []string{".local", ".lan", ".internal", ".home.arpa", ".ts.net"}
)

func privateAddress(endpoint string) bool {
	if !strings.Contains(endpoint, "://") {
		endpoint = "http://" + endpoint
	}
	u, err := url.Parse(endpoint)
	if err != nil {
		return false
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if ip, err := netip.ParseAddr(host); err == nil {
		ip = ip.Unmap()
		return ip.IsLoopback() || ip.IsUnspecified() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || carrierNAT.Contains(ip)
	}
	if !strings.Contains(host, ".") {
		_, err := strconv.ParseUint(host, 0, 64)
		return host != "" && err != nil
	}
	return slices.ContainsFunc(privateSuffixes, func(s string) bool { return strings.HasSuffix(host, s) })
}

func endpointOf(p *Provider) string {
	if at := trimEndpoint(p.Endpoint); at != "" {
		return at
	}
	return trimEndpoint(ProviderKinds[p.Kind].DefaultEndpoint)
}

func trimEndpoint(s string) string {
	return strings.TrimRight(strings.TrimSpace(s), "/")
}

type ProviderKind struct {
	ID                string
	Label             string
	Backend           string
	DefaultEndpoint   string
	DefaultToolFmt    string
	DefaultModel      string
	ChatPath          string
	NeedsKey          bool
	KeyEnv            string
	EstimateTokens    bool
	Wired             bool
	Local             bool
	ForceHTTP1        bool
	SupportsReasoning bool
}

const ClaudeCodeAutoEndpoint = "claudecode://auto"

var ProviderKinds = map[string]ProviderKind{
	"vllm": {
		ID: "vllm", Label: "vLLM (self-hosted)", Backend: "vllm",
		DefaultToolFmt: "gemma", Local: true, Wired: true, SupportsReasoning: true,
	},
	"ollama": {
		ID: "ollama", Label: "Ollama (local)", Backend: "vllm",
		DefaultEndpoint: "http://localhost:11434", DefaultToolFmt: "openai",
		EstimateTokens: true, Local: true, Wired: true,
	},
	"llamacpp": {
		ID: "llamacpp", Label: "llama.cpp server (local)", Backend: "vllm",
		DefaultEndpoint: "http://localhost:8080", DefaultToolFmt: "openai",
		EstimateTokens: true, Local: true, Wired: true,
	},
	"openai-compat": {
		ID: "openai-compat", Label: "OpenAI-compatible server (self-hosted)", Backend: "vllm",
		DefaultToolFmt: "openai", EstimateTokens: true, Local: true, Wired: true,
	},
	"openai": {
		ID: "openai", Label: "OpenAI", Backend: "vllm",
		DefaultEndpoint: "https://api.openai.com", DefaultToolFmt: "openai",
		DefaultModel: "gpt-4o", NeedsKey: true, KeyEnv: "OPENAI_API_KEY",
		EstimateTokens: true, Wired: true,
	},
	"grok": {
		ID: "grok", Label: "Grok (xAI)", Backend: "vllm",
		DefaultEndpoint: "https://api.x.ai", DefaultToolFmt: "openai",
		DefaultModel: "grok-2-latest", NeedsKey: true, KeyEnv: "XAI_API_KEY",
		EstimateTokens: true, Wired: true,
	},
	"zai": {
		ID: "zai", Label: "Z.ai (GLM — coding plan, global) [DEFAULT]", Backend: "vllm",
		DefaultEndpoint: "https://api.z.ai/api/coding/paas/v4", ChatPath: "/chat/completions",
		DefaultToolFmt: "openai", DefaultModel: "glm-4.6", NeedsKey: true,
		KeyEnv: "ZAI_API_KEY", EstimateTokens: true, Wired: true, ForceHTTP1: true,
	},
	"zai-coding": {
		ID: "zai-coding", Label: "Z.ai (GLM — coding plan, global)", Backend: "vllm",
		DefaultEndpoint: "https://api.z.ai/api/coding/paas/v4", ChatPath: "/chat/completions",
		DefaultToolFmt: "openai", DefaultModel: "glm-4.6", NeedsKey: true,
		KeyEnv: "ZAI_API_KEY", EstimateTokens: true, Wired: true, ForceHTTP1: true,
	},
	"zai-coding-cn": {
		ID: "zai-coding-cn", Label: "Z.ai (GLM — coding plan, China / bigmodel.cn)", Backend: "vllm",
		DefaultEndpoint: "https://open.bigmodel.cn/api/coding/paas/v4", ChatPath: "/chat/completions",
		DefaultToolFmt: "openai", DefaultModel: "glm-4.6", NeedsKey: true,
		KeyEnv: "ZAI_API_KEY", EstimateTokens: true, Wired: true, ForceHTTP1: true,
	},
	"zai-metered": {
		ID: "zai-metered", Label: "Z.ai (GLM — metered API, per-token billing)", Backend: "vllm",
		DefaultEndpoint: "https://api.z.ai/api/paas/v4", ChatPath: "/chat/completions",
		DefaultToolFmt: "openai", DefaultModel: "glm-4.6", NeedsKey: true,
		KeyEnv: "ZAI_API_KEY", EstimateTokens: true, Wired: true, ForceHTTP1: true,
	},
	"sakana": {
		ID: "sakana", Label: "Sakana AI (Fugu)", Backend: "vllm",
		DefaultEndpoint: "https://api.sakana.ai", DefaultToolFmt: "openai",
		DefaultModel: "fugu-ultra", NeedsKey: true, KeyEnv: "SAKANA_API_KEY",
		EstimateTokens: true, Wired: true, SupportsReasoning: true,
	},
	"openrouter": {
		ID: "openrouter", Label: "OpenRouter", Backend: "vllm",
		DefaultEndpoint: "https://openrouter.ai/api", DefaultToolFmt: "openai",
		DefaultModel: "openrouter/auto", NeedsKey: true, KeyEnv: "OPENROUTER_API_KEY",
		EstimateTokens: true, Wired: true,
	},
	"gemini": {
		ID: "gemini", Label: "Google Gemini", Backend: "vllm",
		DefaultEndpoint: "https://generativelanguage.googleapis.com/v1beta/openai", ChatPath: "/chat/completions",
		DefaultToolFmt: "openai", DefaultModel: "gemini-flash-latest", NeedsKey: true,
		KeyEnv: "GEMINI_API_KEY", EstimateTokens: true, Wired: true,
	},
	"anthropic": {
		ID: "anthropic", Label: "Anthropic (Claude)", Backend: "anthropic",
		DefaultEndpoint: "https://api.anthropic.com", DefaultModel: "claude-sonnet-4-20250514",
		NeedsKey: true, KeyEnv: "ANTHROPIC_API_KEY", EstimateTokens: true, Wired: true,
	},
	"claudecode": {
		ID: "claudecode", Label: "Claude Code CLI (subscription — claude -p)", Backend: "claudecode",
		DefaultEndpoint: ClaudeCodeAutoEndpoint, DefaultModel: "opus", DefaultToolFmt: "qwen",
		EstimateTokens: true, Wired: true,
		SupportsReasoning: true,
	},
	"echo": {
		ID: "echo", Label: "Echo (offline dev, deterministic)", Backend: "echo",
		Wired: true, Local: true,
	},
}

var ProviderOrder = []string{"vllm", "ollama", "llamacpp", "openai-compat", "openai", "grok", "zai", "zai-coding", "zai-coding-cn", "zai-metered", "sakana", "openrouter", "gemini", "anthropic", "claudecode", "echo"}
