// Package model is Tenant's abstraction over local LLM inference backends
// (vLLM by default, with the interface designed so additional backends —
// Ollama, llama.cpp HTTP — can be added without churn).
//
// The split between LLM and Embedder reflects the deployment reality: a
// generation model (Qwen 3.6-72B on a GPU server) and an embedding model
// (Qwen3-Embedding-8B on a second machine) are different processes serving
// different endpoints. Coupling them onto one interface would force every
// backend implementation to support both or return ErrNotSupported.
package model

import (
	"context"
	"encoding/json"
)

// LLM is the generation interface. Backends speaking OpenAI-compatible HTTP
// (vLLM, llama.cpp's server, LM Studio) implement this. TokenCount is part
// of the interface, not a helper — the memory layer needs trustworthy
// per-model token accounting to make budgeting decisions before sending a
// request, not after receiving ErrContextOverflow. Computed via the
// backend's /tokenize endpoint when available; falls back to a tiktoken-
// shaped estimator otherwise.
type LLM interface {
	Generate(ctx context.Context, req GenerateRequest) (*GenerateResponse, error)
	GenerateStream(ctx context.Context, req GenerateRequest) (<-chan StreamChunk, error)
	TokenCount(ctx context.Context, text string) (int, error)
}

// Embedder is the embedding interface. Implementations are typically a
// separate backend instance pointing at a dedicated embedding model.
type Embedder interface {
	Embed(ctx context.Context, texts []string) ([][]float32, error)
}

// Role names a class of work the agent runtime needs done. Profiles
// declare which role they fulfill; the Router resolves Role → Profile.
// Shipped roles are constants below; users can extend by declaring
// new role strings in profile YAML.
type Role string

const (
	RolePlanner    Role = "planner"
	RoleExecutor   Role = "executor"
	RoleSummarizer Role = "summarizer"
	RoleEmbedder   Role = "embedder"
	RoleJudge      Role = "judge"
)

// GenerateRequest is the inbound shape for a single generation call.
// Tool-related fields go through the toolfmt adapters before reaching
// the backend so each model family sees its native serialization.
type GenerateRequest struct {
	Messages      []Message       `json:"messages"`
	Tools         []ToolSpec      `json:"tools,omitempty"`
	ToolChoice    ToolChoice      `json:"tool_choice,omitempty"`
	JSONSchema    json.RawMessage `json:"json_schema,omitempty"`
	MaxTokens     int             `json:"max_tokens,omitempty"`
	Temperature   float32         `json:"temperature,omitempty"`
	StopSequences []string        `json:"stop,omitempty"`
}

// GenerateResponse is the buffered (non-streaming) result of a Generate
// call. Streaming callers receive StreamChunk values instead.
type GenerateResponse struct {
	Text         string     `json:"text"`
	ToolCalls    []ToolCall `json:"tool_calls,omitempty"`
	FinishReason string     `json:"finish_reason,omitempty"`
	Usage        Usage      `json:"usage,omitempty"`
}

// StreamChunk is one frame from a streaming Generate call. The terminal
// chunk carries FinishReason; if a mid-stream error occurs, Error is set
// on the final chunk. Consumers MUST check Error on the terminal chunk —
// ignoring it turns mid-stream failures into silent successes.
type StreamChunk struct {
	Delta         string    `json:"delta,omitempty"`
	ToolCallDelta *ToolCall `json:"tool_call_delta,omitempty"`
	FinishReason  string    `json:"finish_reason,omitempty"`
	Usage         *Usage    `json:"usage,omitempty"`
	Error         error     `json:"-"`
}

// Message is a single chat-format message.
type Message struct {
	Role       string     `json:"role"` // system | user | assistant | tool
	Content    string     `json:"content,omitempty"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
	Name       string     `json:"name,omitempty"`
	// Images are pictures attached to this message (TEN-493). A backend
	// inlines them only when it sends, and only to a model that can see;
	// otherwise they become a note (see StripImages).
	Images []Image `json:"images,omitempty"`
}

// ToolSpec is the abstract tool description before model-specific
// adaptation. The toolfmt layer converts this to each model family's
// preferred prompt fragment.
type ToolSpec struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"` // JSON schema
	// Gated marks a tool whose handler gates a send/destructive action
	// through the plugin Policy (read tools are never gated). Internal
	// only — `json:"-"` keeps it out of the model-facing tool JSON; the
	// dashboard surfaces it as the authoritative `destructive` flag.
	Gated bool `json:"-"`
	// Gate, when non-empty, names a capability the active model Profile must
	// allow (Profile.AllowsTool) for this tool to be surfaced AND dispatched.
	// "" = always available. Used to restrict augmentation tools (e.g.
	// memory_recall) to capable models. Internal only — `json:"-"` keeps it
	// out of the model-facing tool JSON (TEN-103).
	Gate string `json:"-"`
	// ResultLabels declare the sensitivity and provenance attached to a
	// successful result from this tool. Internal only: the agent copies these
	// labels onto the result envelope after dispatch; models never see policy
	// metadata in the tool schema. (TEN-311)
	ResultLabels []InfoFlowLabel `json:"-"`
	// ReportsRead marks a tool that says itself which text of its result was
	// read from a sensitive source (NoteRead). The rest of the result is the
	// tool's own words, the same in every answer, and is not compared with
	// what later leaves. ResultLabels still label the result, and what was
	// read. Internal only. (TEN-653)
	ReportsRead bool `json:"-"`
	// Outbound marks tools whose arguments can cross a process, host, account,
	// or human boundary. The agent checks sensitive-result flows immediately
	// before dispatch. Internal only. (TEN-311)
	Outbound bool `json:"-"`
	// OutboundArgs, for an Outbound tool, names the arguments that cross the
	// boundary when not all of them do. The others, such as a reason that is
	// shown to the operator and sent nowhere, are not compared with what was
	// read. Empty means every argument. Internal only. (TEN-653)
	OutboundArgs []string `json:"-"`
	// Returns is the tool's declared return shape (an MCP tool's
	// outputSchema), when it declares one. Internal only: the ordinary loop
	// does not show it to the model. (TEN-685)
	Returns json.RawMessage `json:"-"`
}

// InfoFlowLabel is security metadata carried by a tool result. Sensitivity is
// the handling class; Provenance records the trust-boundary source.
type InfoFlowLabel struct {
	Sensitivity string `json:"sensitivity"`
	Provenance  string `json:"provenance"`
}

const (
	SensitivitySensitive = "sensitive"
	// SensitivityUntrusted marks text anyone can write, such as the log
	// book's (TEN-400): it may try to steer the agent. The flow rules track it
	// as they track sensitive data, so an outbound call quoting it asks first.
	SensitivityUntrusted = "untrusted"

	ProvenanceLocalFile    = "local_file"
	ProvenanceMemory       = "memory"
	ProvenanceWiki         = "wiki"
	ProvenanceLocalService = "local_service"
	ProvenanceService      = "service"
	ProvenanceRemoteMCP    = "remote_mcp"
	ProvenancePeer         = "peer"
	ProvenanceLog          = "log" // the log book: any process, plugin or outside writer (TEN-400)
	// ProvenanceVault is the password manager: a secret, which an unattended
	// run may type into a form or a command but never quote into a message.
	ProvenanceVault = "vault"
)

// Tracked reports whether the flow rules follow data labelled l: sensitive or
// untrusted.
func (l InfoFlowLabel) Tracked() bool {
	return l.Sensitivity == SensitivitySensitive || l.Sensitivity == SensitivityUntrusted
}

// ToolChoice selects whether and how the model is forced to call a tool.
type ToolChoice struct {
	Mode string `json:"mode"`           // "auto" | "required" | "none"
	Name string `json:"name,omitempty"` // specific tool when Mode == "specific"
}

// ToolCall is a single model-emitted tool invocation.
type ToolCall struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

// Usage reports token accounting for a single call.
type Usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

// InnerToolFunc reports a tool a backend ran inside its own process (Claude
// Code's built-in Read/Grep/Bash under `claude -p`), so the agent can show it
// like one of its own. done=false: the call started (args set); done=true: it
// returned (result, isErr set).
type InnerToolFunc func(id, name, args string, done bool, result string, isErr bool)

type innerToolKey struct{}

// WithInnerTools attaches f for backends that run tools themselves.
func WithInnerTools(ctx context.Context, f InnerToolFunc) context.Context {
	return context.WithValue(ctx, innerToolKey{}, f)
}

// InnerTools returns the reporter attached by WithInnerTools, or nil.
func InnerTools(ctx context.Context) InnerToolFunc {
	f, _ := ctx.Value(innerToolKey{}).(InnerToolFunc)
	return f
}
