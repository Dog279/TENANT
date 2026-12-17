package model

import (
	"fmt"
	"time"

	"gopkg.in/yaml.v3"
)

// Profile describes one model running at one endpoint, plus the policy
// the runtime should apply when calling it. Profiles are loaded from
// embedded YAML defaults and merged with optional user overrides at
// ~/.config/tenant/profiles/*.yaml.
//
// OperationalContextBudget is intentionally separate from ContextLength.
// ContextLength is what the model SUPPORTS; OperationalContextBudget is
// what we'll actually use under concurrent multi-endpoint load with KV
// cache pressure. Treating them as one number led the original plan to
// false confidence about 128K real-world usable space.
//
// Capabilities is advisory metadata. v1 routing uses Role directly;
// v1.1 may add capability-based resolution without a schema change.
type Profile struct {
	ID      string `yaml:"id"`
	Role    Role   `yaml:"role"`
	Backend string `yaml:"backend"` // "vllm" in v1
	// ProviderKind records the cmd-layer provider catalog kind that produced
	// this profile (vllm, openai, anthropic, ...). It is non-secret provenance
	// used by routing policy to distinguish a self-hosted vLLM profile from a
	// hosted OpenAI-compatible profile even though both share Backend "vllm".
	ProviderKind             string `yaml:"provider_kind,omitempty"`
	Endpoint                 string `yaml:"endpoint"` // e.g. http://your-llm-host:8000
	Model                    string `yaml:"model"`    // model name to send in API requests
	ContextLength            int    `yaml:"context_length"`
	OperationalContextBudget int    `yaml:"operational_context_budget"`
	ReserveSoul              int    `yaml:"reserve_soul"`          // identity, persona, persistent user facts (T0)
	ReserveSystemPrompt      int    `yaml:"reserve_system_prompt"` // structural rules, format specs, tool-use protocol
	ReserveToolDefs          int    `yaml:"reserve_tool_defs"`
	ReserveResponse          int    `yaml:"reserve_response"`
	ToolFormat               string `yaml:"tool_format"` // qwen | gemma | llama | mistral | glm | openai
	EmbedDim                 int    `yaml:"embed_dim,omitempty"`
	SupportsGrammar          bool   `yaml:"supports_grammar"`

	// APIKey, when non-empty, is sent as `Authorization: Bearer <key>` so
	// one OpenAI-compatible backend serves hosted providers (OpenAI, xAI,
	// Z.ai, …) as well as a local vLLM. Resolved at router-build time from
	// an env var or the stored credentials file — never persisted in YAML.
	APIKey string `yaml:"-"`

	// EstimateTokensOnly skips the vLLM-specific /tokenize call and budgets
	// via a chars/4 estimate. Set for providers that don't expose /tokenize
	// (every hosted OpenAI-compatible API, Ollama, llama.cpp).
	EstimateTokensOnly bool `yaml:"estimate_tokens_only,omitempty"`

	// ForceHTTP11 disables HTTP/2 on the backend's HTTP client so each request
	// uses its own HTTP/1.1 connection. Set for hosted providers whose load
	// balancer recycles long-lived multiplexed HTTP/2 connections with a GOAWAY
	// mid-stream (Z.ai/GLM) — on HTTP/1.1 that recycling lands harmlessly
	// between requests instead. Pairs with the planner's transient retry
	// (TEN-218 / TEN-215). Only the vLLM (OpenAI-compatible) backend reads it.
	ForceHTTP11 bool `yaml:"force_http1,omitempty"`

	// RequestTimeout bounds one request to this endpoint (chat, tokenize, embed),
	// e.g. "90s" in YAML. 0 = no per-profile timeout (the caller's context
	// decides). A request that hits it fails as ErrEndpointDown, so fallbacks and
	// health gating treat the endpoint as down rather than the turn as cancelled.
	RequestTimeout time.Duration `yaml:"request_timeout,omitempty"`

	// ChatPath overrides the chat-completions URL suffix appended to
	// Endpoint. Default "/v1/chat/completions". Z.ai's base already carries
	// the version (…/paas/v4) so it needs "/chat/completions".
	ChatPath string `yaml:"chat_path,omitempty"`
	// Vision is the operator's word on whether this model can see images
	// (TEN-493): "on", "off", or "" / "auto" to let the probe decide (see
	// CanSee). From the provider's `vision` config key.
	Vision string `yaml:"vision,omitempty"`

	// ReasoningEffort, when non-empty, is sent to reasoning-capable
	// OpenAI-compatible providers as {"reasoning":{"effort":<value>}} on each
	// chat request (Sakana Fugu: "high" | "xhigh"). Empty — the default for
	// every other provider/model — omits the field entirely, so a strict
	// OpenAI-compatible server never sees an unrecognized key. Only the vLLM
	// (OpenAI-compatible) backend reads it; the value is operator-tuned live
	// via /reasoning and persisted per-provider in config.json.
	ReasoningEffort  string `yaml:"reasoning_effort,omitempty"`
	MaxToolsPerCall  int    `yaml:"max_tools_per_call"`
	MaxParallelTools int    `yaml:"max_parallel_tools"`
	PlanLoopCeiling  int    `yaml:"plan_loop_ceiling"`
	// MaxToolResultTokens caps each tool result fed into the model's CONTEXT
	// (working set). 0 = the backend's default (see ToolResultCap); a negative
	// value turns the cap off. The full result is always kept in the archive;
	// only the in-context copy is cut.
	MaxToolResultTokens int `yaml:"max_tool_result_tokens"`
	// LazyToolsAbove is how many enabled tools turn on-demand tool loading on
	// by itself when config.json leaves lazy_tools unset: on above this many.
	// 0 = the default (see LazyToolsThreshold); a negative value = never by
	// itself (TEN-687).
	LazyToolsAbove int `yaml:"lazy_tools_above,omitempty"`
	// SkillsInline keeps every picked skill's full body in the prompt, for a
	// model that does not read a skill before acting. Off, a body of 600
	// characters or more is listed by name and read with skill_read (TEN-688).
	SkillsInline bool           `yaml:"skills_inline,omitempty"`
	Capabilities map[string]any `yaml:"capabilities,omitempty"`
}

// OperationalBudget is the token budget the runtime actually plans against
// under concurrent multi-endpoint load — OperationalContextBudget when set,
// else an 80% fallback of ContextLength for profiles that predate the field.
// 0 only when neither is known. Both WritableBudget (fixed reserves) and the
// assembler's measured-static sizing (TEN-214) build on this single number.
func (p Profile) OperationalBudget() int {
	if p.OperationalContextBudget > 0 {
		return p.OperationalContextBudget
	}
	if p.ContextLength > 0 {
		return (p.ContextLength * 8) / 10
	}
	return 0
}

// defaultVLLMToolResultTokens caps tool results fed into a LOCAL vLLM model's
// context when a profile doesn't set MaxToolResultTokens explicitly. Local
// (often weak/30B) models drown in a 20K web_read or a wide SQL dump. (TEN-259)
const defaultVLLMToolResultTokens = 4096

// defaultToolResultTokens is the cap for every other backend but echo, which
// before were given every result whole, however large. The rest of a cut result stays in the archive, where recall reads
// on from the cut. (TEN-686)
const defaultToolResultTokens = 8192

// ToolResultCap is the effective per-tool-result token cap the agent applies
// before feeding a result back into the model's context. An explicit
// MaxToolResultTokens wins (a negative value turns the cap off); otherwise a
// self-hosted vLLM server gets defaultVLLMToolResultTokens, the echo backend
// stays uncapped (offline fixtures), and every other backend gets
// defaultToolResultTokens. This keeps the cap live for config-provider
// runtimes without threading it through every profile builder. (TEN-259,
// TEN-686)
func (p Profile) ToolResultCap() int {
	if p.MaxToolResultTokens != 0 {
		return p.MaxToolResultTokens
	}
	// Self-hosted vLLM is the only OpenAI-compatible backend that exposes
	// guided_json / a /tokenize endpoint (SupportsGrammar). Hosted providers on
	// the same "vllm" backend (Z.ai/GLM, OpenAI, Grok) and Ollama/llama.cpp set
	// EstimateTokens and leave SupportsGrammar false, so they take the general
	// default below.
	if p.SelfHostedVLLM() {
		return defaultVLLMToolResultTokens
	}
	if p.Backend == "echo" {
		return 0
	}
	return defaultToolResultTokens
}

// SelfHostedVLLM reports whether this profile talks to a self-hosted vLLM
// server: the vllm backend with guided decoding, which hosted providers on the
// same backend leave off. Such a server keeps a prompt prefix cache, so the
// agent avoids changing the tools array in the middle of a turn (TEN-687).
func (p Profile) SelfHostedVLLM() bool {
	return p.Backend == "vllm" && p.SupportsGrammar
}

// selfHostedServer reports whether this profile talks to a self-hosted model
// server: the provider kinds the provider registry (config.ProviderKinds)
// marks Local, the echo test backend aside, or a profile without a kind that
// SelfHostedVLLM recognises.
func (p Profile) selfHostedServer() bool {
	switch p.ProviderKind {
	case "vllm", "ollama", "llamacpp", "openai-compat":
		return true
	}
	return p.SelfHostedVLLM()
}

// defaultLazyToolsAbove is the enabled-tool count above which on-demand tool
// loading turns on by itself on a hosted provider (TEN-687).
const defaultLazyToolsAbove = 40

// LazyToolsThreshold is the enabled-tool count above which on-demand tool
// loading turns on by itself: LazyToolsAbove when set; otherwise never (-1) on
// a self-hosted server, where each load is one more unbilled but slow model
// call, and defaultLazyToolsAbove on a hosted provider. A negative result
// means never (TEN-687).
func (p Profile) LazyToolsThreshold() int {
	switch {
	case p.LazyToolsAbove != 0:
		return p.LazyToolsAbove
	case p.selfHostedServer():
		return -1
	}
	return defaultLazyToolsAbove
}

// WritableBudget reports the tokens available for the working set +
// retrieved memory after soul, system prompt, tool defs, and response
// reserves are deducted from the operational budget. The memory
// assembler asks for this number, not for ContextLength.
//
// Soul and SystemPrompt are tracked separately because they serve
// different concerns: Soul is identity / persona / persistent user
// facts (relatively static, grows with the agent's tenure); System
// is structural rules and format specs (varies per task and model).
//
// This uses the FIXED per-class reserves. They're calibrated guesses, and a
// full tool mux's real schema cost can be ~10x ReserveToolDefs (TEN-214), so
// the assembler sizes its variable tiers off MEASURED static instead. This
// value is retained as a back-compat field and as the recall-gating heuristic
// proxy (AllowsTool), where a static capability estimate is the right input.
func (p Profile) WritableBudget() int {
	w := p.OperationalBudget() - p.ReserveSoul - p.ReserveSystemPrompt - p.ReserveToolDefs - p.ReserveResponse
	if w < 0 {
		return 0
	}
	return w
}

// recallHeuristicBudget is the WritableBudget at/above which memory_recall is
// enabled by default (no explicit capability set) — a proxy for "strong enough
// to use augmentation well." Gated on the usable budget, NOT raw ContextLength
// (some small local models advertise 128K but have little usable space).
const recallHeuristicBudget = 32768

// gateHeuristics is the single source of truth for gates AllowsTool can
// decide WITHOUT an explicit Capabilities entry: gate name -> decision.
// Both AllowsTool (the decision) and GateKnown (is the decision deliberate?)
// read this map, so the two cannot drift - adding a heuristic gate is one
// entry here, nothing else.
var gateHeuristics = map[string]func(Profile) bool{
	// recall keys on the usable budget, NOT raw ContextLength (some small
	// local models advertise 128K but have little usable space).
	"recall": func(p Profile) bool { return p.WritableBudget() >= recallHeuristicBudget },
}

// GateKnown reports whether this profile can make a DELIBERATE decision
// about a gate: an explicit Capabilities entry, or a built-in heuristic.
// An unknown gate still denies (AllowsTool fail-safe), but the caller
// should surface that denial as a misconfiguration rather than intent -
// a tool carrying a gate nobody recognizes will otherwise vanish from
// every profile with no trace.
func (p Profile) GateKnown(gate string) bool {
	if _, ok := p.Capabilities[gate]; ok {
		return true
	}
	_, ok := gateHeuristics[gate]
	return ok
}

// AllowsTool reports whether a ToolSpec.Gate capability is permitted for this
// profile. An explicit Capabilities[gate] bool always wins; otherwise a
// per-gate heuristic decides (gateHeuristics). Unknown gates default to
// false (fail-safe: a gated tool is hidden unless explicitly understood).
// The empty gate ("") is handled by the caller.
func (p Profile) AllowsTool(gate string) bool {
	if v, ok := p.Capabilities[gate]; ok {
		b, _ := v.(bool)
		return b
	}
	if h, ok := gateHeuristics[gate]; ok {
		return h(p)
	}
	return false
}

// validate is called at registry load. Returns ErrInvalidProfile wrapping
// the specific failure so the operator sees which file / field broke.
func (p Profile) validate() error {
	if p.ID == "" {
		return fmt.Errorf("%w: missing id", ErrInvalidProfile)
	}
	if p.Role == "" {
		return fmt.Errorf("%w: id=%s missing role", ErrInvalidProfile, p.ID)
	}
	if p.Endpoint == "" {
		return fmt.Errorf("%w: id=%s missing endpoint", ErrInvalidProfile, p.ID)
	}
	if p.Backend == "" {
		return fmt.Errorf("%w: id=%s missing backend", ErrInvalidProfile, p.ID)
	}
	if p.ContextLength <= 0 {
		return fmt.Errorf("%w: id=%s context_length must be > 0", ErrInvalidProfile, p.ID)
	}
	return nil
}

// LoadProfileYAML parses one Profile from YAML bytes. Strict on syntax,
// tolerant of unknown fields (forward compatibility — adding a new
// Profile field should never break older user configs).
func LoadProfileYAML(data []byte) (Profile, error) {
	var p Profile
	if err := yaml.Unmarshal(data, &p); err != nil {
		return Profile{}, fmt.Errorf("%w: %v", ErrInvalidProfile, err)
	}
	if err := p.validate(); err != nil {
		return Profile{}, err
	}
	return p, nil
}
