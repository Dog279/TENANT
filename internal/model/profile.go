package model

import (
	"fmt"
	"time"

	"gopkg.in/yaml.v3"
)

type Profile struct {
	ID                       string `yaml:"id"`
	Role                     Role   `yaml:"role"`
	Backend                  string `yaml:"backend"`
	ProviderKind             string `yaml:"provider_kind,omitempty"`
	Endpoint                 string `yaml:"endpoint"`
	Model                    string `yaml:"model"`
	ContextLength            int    `yaml:"context_length"`
	OperationalContextBudget int    `yaml:"operational_context_budget"`
	ReserveSoul              int    `yaml:"reserve_soul"`
	ReserveSystemPrompt      int    `yaml:"reserve_system_prompt"`
	ReserveToolDefs          int    `yaml:"reserve_tool_defs"`
	ReserveResponse          int    `yaml:"reserve_response"`
	ToolFormat               string `yaml:"tool_format"`
	EmbedDim                 int    `yaml:"embed_dim,omitempty"`
	SupportsGrammar          bool   `yaml:"supports_grammar"`

	APIKey string `yaml:"-"`

	EstimateTokensOnly bool `yaml:"estimate_tokens_only,omitempty"`

	ForceHTTP11 bool `yaml:"force_http1,omitempty"`

	RequestTimeout time.Duration `yaml:"request_timeout,omitempty"`

	ChatPath string `yaml:"chat_path,omitempty"`
	Vision   string `yaml:"vision,omitempty"`

	ReasoningEffort     string         `yaml:"reasoning_effort,omitempty"`
	MaxToolsPerCall     int            `yaml:"max_tools_per_call"`
	MaxParallelTools    int            `yaml:"max_parallel_tools"`
	PlanLoopCeiling     int            `yaml:"plan_loop_ceiling"`
	MaxToolResultTokens int            `yaml:"max_tool_result_tokens"`
	LazyToolsAbove      int            `yaml:"lazy_tools_above,omitempty"`
	SkillsInline        bool           `yaml:"skills_inline,omitempty"`
	Capabilities        map[string]any `yaml:"capabilities,omitempty"`
}

func (p Profile) OperationalBudget() int {
	if p.OperationalContextBudget > 0 {
		return p.OperationalContextBudget
	}
	if p.ContextLength > 0 {
		return (p.ContextLength * 8) / 10
	}
	return 0
}

const defaultVLLMToolResultTokens = 4096

const defaultToolResultTokens = 8192

func (p Profile) ToolResultCap() int {
	if p.MaxToolResultTokens != 0 {
		return p.MaxToolResultTokens
	}
	if p.SelfHostedVLLM() {
		return defaultVLLMToolResultTokens
	}
	if p.Backend == "echo" {
		return 0
	}
	return defaultToolResultTokens
}

func (p Profile) SelfHostedVLLM() bool {
	return p.Backend == "vllm" && p.SupportsGrammar
}

func (p Profile) selfHostedServer() bool {
	switch p.ProviderKind {
	case "vllm", "ollama", "llamacpp", "openai-compat":
		return true
	}
	return p.SelfHostedVLLM()
}

const defaultLazyToolsAbove = 40

func (p Profile) LazyToolsThreshold() int {
	switch {
	case p.LazyToolsAbove != 0:
		return p.LazyToolsAbove
	case p.selfHostedServer():
		return -1
	}
	return defaultLazyToolsAbove
}

func (p Profile) WritableBudget() int {
	w := p.OperationalBudget() - p.ReserveSoul - p.ReserveSystemPrompt - p.ReserveToolDefs - p.ReserveResponse
	if w < 0 {
		return 0
	}
	return w
}

const recallHeuristicBudget = 32768

var gateHeuristics = map[string]func(Profile) bool{
	"recall": func(p Profile) bool { return p.WritableBudget() >= recallHeuristicBudget },
}

func (p Profile) GateKnown(gate string) bool {
	if _, ok := p.Capabilities[gate]; ok {
		return true
	}
	_, ok := gateHeuristics[gate]
	return ok
}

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
