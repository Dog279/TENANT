package model

import (
	"context"
	"encoding/json"
)

type LLM interface {
	Generate(ctx context.Context, req GenerateRequest) (*GenerateResponse, error)
	GenerateStream(ctx context.Context, req GenerateRequest) (<-chan StreamChunk, error)
	TokenCount(ctx context.Context, text string) (int, error)
}

type Embedder interface {
	Embed(ctx context.Context, texts []string) ([][]float32, error)
}

type Role string

const (
	RolePlanner    Role = "planner"
	RoleExecutor   Role = "executor"
	RoleSummarizer Role = "summarizer"
	RoleEmbedder   Role = "embedder"
	RoleJudge      Role = "judge"
)

type GenerateRequest struct {
	Messages      []Message       `json:"messages"`
	Tools         []ToolSpec      `json:"tools,omitempty"`
	ToolChoice    ToolChoice      `json:"tool_choice,omitempty"`
	JSONSchema    json.RawMessage `json:"json_schema,omitempty"`
	MaxTokens     int             `json:"max_tokens,omitempty"`
	Temperature   float32         `json:"temperature,omitempty"`
	StopSequences []string        `json:"stop,omitempty"`
}

type GenerateResponse struct {
	Text         string     `json:"text"`
	ToolCalls    []ToolCall `json:"tool_calls,omitempty"`
	FinishReason string     `json:"finish_reason,omitempty"`
	Usage        Usage      `json:"usage,omitempty"`

	ThinkingInText bool `json:"-"`
}

type StreamChunk struct {
	Delta         string    `json:"delta,omitempty"`
	ToolCallDelta *ToolCall `json:"tool_call_delta,omitempty"`
	FinishReason  string    `json:"finish_reason,omitempty"`
	Usage         *Usage    `json:"usage,omitempty"`
	Error         error     `json:"-"`
}

type Message struct {
	Role       string     `json:"role"`
	Content    string     `json:"content,omitempty"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
	Name       string     `json:"name,omitempty"`
	Images     []Image    `json:"images,omitempty"`
}

type ToolSpec struct {
	Name         string          `json:"name"`
	Description  string          `json:"description"`
	Parameters   json.RawMessage `json:"parameters"`
	Gated        bool            `json:"-"`
	Gate         string          `json:"-"`
	ResultLabels []InfoFlowLabel `json:"-"`
	ReportsRead  bool            `json:"-"`
	Outbound     bool            `json:"-"`
	OutboundArgs []string        `json:"-"`
	Returns      json.RawMessage `json:"-"`
}

type InfoFlowLabel struct {
	Sensitivity string `json:"sensitivity"`
	Provenance  string `json:"provenance"`
}

const (
	SensitivitySensitive = "sensitive"
	SensitivityUntrusted = "untrusted"

	ProvenanceLocalFile    = "local_file"
	ProvenanceMemory       = "memory"
	ProvenanceWiki         = "wiki"
	ProvenanceLocalService = "local_service"
	ProvenanceService      = "service"
	ProvenanceRemoteMCP    = "remote_mcp"
	ProvenancePeer         = "peer"
	ProvenanceLog          = "log"
	ProvenanceVault        = "vault"
)

func (l InfoFlowLabel) Tracked() bool {
	return l.Sensitivity == SensitivitySensitive || l.Sensitivity == SensitivityUntrusted
}

type ToolChoice struct {
	Mode string `json:"mode"`
	Name string `json:"name,omitempty"`
}

type ToolCall struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`

	ArgsBesideName bool `json:"-"`
}

type Usage struct {
	PromptTokens     int  `json:"prompt_tokens"`
	CompletionTokens int  `json:"completion_tokens"`
	TotalTokens      int  `json:"total_tokens"`
	CachedTokens     int  `json:"cached_tokens,omitempty"`
	CacheReported    bool `json:"cache_reported,omitempty"`
	Summed           bool `json:"summed,omitempty"`
}

type AnsweredFunc func(llm LLM, p Profile)

type answeredKey struct{}

func WithAnswered(ctx context.Context, f AnsweredFunc) context.Context {
	return context.WithValue(ctx, answeredKey{}, f)
}

func noteAnswered(ctx context.Context, llm LLM, p Profile) {
	if f, _ := ctx.Value(answeredKey{}).(AnsweredFunc); f != nil {
		f(llm, p)
	}
}

type InnerToolFunc func(id, name, args string, done bool, result string, isErr bool)

type innerToolKey struct{}

func WithInnerTools(ctx context.Context, f InnerToolFunc) context.Context {
	return context.WithValue(ctx, innerToolKey{}, f)
}

func InnerTools(ctx context.Context) InnerToolFunc {
	f, _ := ctx.Value(innerToolKey{}).(InnerToolFunc)
	return f
}
