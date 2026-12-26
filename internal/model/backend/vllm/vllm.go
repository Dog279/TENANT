package vllm

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"tenant/internal/model"
	"tenant/internal/model/toolfmt"
)

type Backend struct {
	profile       model.Profile
	client        *http.Client
	log           *slog.Logger
	streamUsage   atomic.Int32
	schemaRefused atomic.Bool
	cacheSeen     atomic.Bool
}

func New(_ context.Context, p model.Profile, log *slog.Logger) (any, error) {
	if log == nil {
		log = slog.Default()
	}
	tr := &http.Transport{
		MaxIdleConnsPerHost: 4,
		IdleConnTimeout:     90 * time.Second,
		DisableCompression:  false,
	}
	if p.ForceHTTP11 {
		tr.TLSNextProto = map[string]func(authority string, c *tls.Conn) http.RoundTripper{}
	}
	return &Backend{
		profile: p,
		log:     log,
		client: &http.Client{
			Timeout:   0,
			Transport: tr,
		},
	}, nil
}

type chatRequest struct {
	Model           string          `json:"model"`
	Messages        []wireMsg       `json:"messages"`
	Tools           []chatTool      `json:"tools,omitempty"`
	ToolChoice      any             `json:"tool_choice,omitempty"`
	MaxTokens       int             `json:"max_tokens,omitempty"`
	Temperature     float32         `json:"temperature,omitempty"`
	Stop            []string        `json:"stop,omitempty"`
	Stream          bool            `json:"stream"`
	ResponseFormat  *responseFormat `json:"response_format,omitempty"`
	StreamOptions   *streamOptions  `json:"stream_options,omitempty"`
	Reasoning       *reasoningSpec  `json:"reasoning,omitempty"`
	ReasoningEffort string          `json:"reasoning_effort,omitempty"`
}

type streamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

const (
	usageUntried int32 = iota
	usageTaken
	usageRefused
)

type reasoningSpec struct {
	Effort string `json:"effort"`
}

func (b *Backend) applyReasoning(body *chatRequest) {
	e := strings.ToLower(strings.TrimSpace(b.profile.ReasoningEffort))
	switch {
	case e == "":
	case b.profile.ProviderKind == "sakana":
		body.Reasoning = &reasoningSpec{Effort: e}
	default:
		body.ReasoningEffort = e
	}
}

type wireMsg struct {
	Role       string         `json:"role"`
	Content    string         `json:"content,omitempty"`
	ToolCalls  []wireToolCall `json:"tool_calls,omitempty"`
	ToolCallID string         `json:"tool_call_id,omitempty"`
	Name       string         `json:"name,omitempty"`
	Parts      []contentPart  `json:"-"`
}

type wireToolCall struct {
	ID       string       `json:"id"`
	Type     string       `json:"type"`
	Function wireToolFunc `json:"function"`
}

type wireToolFunc struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

var mediaMarkerRe = regexp.MustCompile(`<__media(?:_[A-Za-z0-9]+)?__>`)

func scrubMediaMarkers(s string) string {
	if !strings.Contains(s, "<__media") {
		return s
	}
	return mediaMarkerRe.ReplaceAllString(s, "(media marker omitted)")
}

func toWireMessages(msgs []model.Message) []wireMsg {
	out := make([]wireMsg, 0, len(msgs))
	toolNames := map[string]string{}
	var pendingTools []string
	var pendingImgs []model.Image
	flush := func() {
		if len(pendingImgs) > 0 {
			out = append(out, toolImageMessage(pendingTools, pendingImgs))
		}
		pendingTools, pendingImgs = nil, nil
	}
	for _, m := range msgs {
		if m.Role != "tool" {
			flush()
		}
		wm := wireMsg{
			Role:       m.Role,
			Content:    scrubMediaMarkers(m.Content),
			ToolCallID: m.ToolCallID,
			Name:       m.Name,
		}
		if len(m.Images) > 0 {
			switch m.Role {
			case "user":
				wm.Parts = userParts(wm.Content, m.Images)
			case "tool":
				pendingTools = append(pendingTools, toolNames[m.ToolCallID])
				pendingImgs = append(pendingImgs, m.Images...)
			default:
				wm.Content = model.WithNotes(wm.Content, m.Images, model.ReasonNoPreview)
			}
		}
		for _, tc := range m.ToolCalls {
			toolNames[tc.ID] = tc.Name
			args := strings.TrimSpace(string(tc.Arguments))
			if args == "" || !json.Valid([]byte(args)) {
				args = "{}"
			}
			wm.ToolCalls = append(wm.ToolCalls, wireToolCall{
				ID:       tc.ID,
				Type:     "function",
				Function: wireToolFunc{Name: tc.Name, Arguments: args},
			})
		}
		out = append(out, wm)
	}
	flush()
	return out
}

type chatTool struct {
	Type     string       `json:"type"`
	Function chatToolFunc `json:"function"`
}

type chatToolFunc struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}

type chatResponse struct {
	Choices []struct {
		Message struct {
			Role      string `json:"role"`
			Content   string `json:"content"`
			Reasoning string `json:"reasoning,omitempty"`
			ToolCalls []struct {
				ID       string `json:"id"`
				Type     string `json:"type"`
				Function struct {
					Name      string          `json:"name"`
					Arguments json.RawMessage `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls,omitempty"`
		} `json:"message"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage wireUsage `json:"usage"`
}

func (b *Backend) Generate(ctx context.Context, req model.GenerateRequest) (*model.GenerateResponse, error) {
	body := chatRequest{
		Model:       b.profile.Model,
		Messages:    b.wireMessages(req.Messages),
		MaxTokens:   req.MaxTokens,
		Temperature: req.Temperature,
		Stop:        req.StopSequences,
		Stream:      false,
	}
	if len(req.Tools) > 0 {
		body.Tools = make([]chatTool, len(req.Tools))
		for i, t := range req.Tools {
			body.Tools[i] = chatTool{
				Type:     "function",
				Function: chatToolFunc{Name: t.Name, Description: t.Description, Parameters: t.Parameters},
			}
		}
		body.ToolChoice = toolChoiceWire(req.ToolChoice)
	}
	b.applyReasoning(&body)

	var resp chatResponse
	if err := b.postChat(ctx, &body, req.JSONSchema, &resp); err != nil {
		return nil, err
	}
	if len(resp.Choices) == 0 {
		return nil, fmt.Errorf("%w: empty choices", model.ErrInternal)
	}
	ch := resp.Choices[0]
	adapter := toolfmt.AdapterFor(b.profile.ToolFormat)
	content := ch.Message.Content
	thinking := strings.TrimSpace(content) == "" && strings.TrimSpace(ch.Message.Reasoning) != ""
	if thinking {
		content = ch.Message.Reasoning
	}
	text := adapter.CleanText(content)
	out := &model.GenerateResponse{
		Text:         text,
		FinishReason: ch.FinishReason,
		Usage:        *b.usageOf(resp.Usage),

		ThinkingInText: thinking || toolfmt.Answer(text) != strings.TrimSpace(adapter.CleanText(toolfmt.Answer(content))),
	}
	if len(ch.Message.ToolCalls) > 0 {
		out.ToolCalls = make([]model.ToolCall, len(ch.Message.ToolCalls))
		for i, tc := range ch.Message.ToolCalls {
			out.ToolCalls[i] = model.ToolCall{
				ID:        tc.ID,
				Name:      tc.Function.Name,
				Arguments: normalizeToolArgs(tc.Function.Arguments),
			}
		}
		return out, nil
	}
	if strings.TrimSpace(content) != "" {
		parsed, err := adapter.ParseToolCalls(content)
		if err != nil {
			b.log.Debug("vllm: tool-call safety-net parse failed",
				"format", b.profile.ToolFormat, "err", err)
		} else if len(parsed) > 0 {
			out.ToolCalls = parsed
			out.FinishReason = "tool_calls"
			out.Text = adapter.StripToolCalls(out.Text)
		}
	}
	if len(out.ToolCalls) == 0 {
		b.log.Debug("vllm: completion had no tool call (treated as final answer)",
			"format", b.profile.ToolFormat, "text", clipDbg(out.Text, 600))
	}
	return out, nil
}

func clipDbg(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

func (b *Backend) GenerateStream(ctx context.Context, req model.GenerateRequest) (<-chan model.StreamChunk, error) {
	return b.generateStream(ctx, req)
}

const (
	DialectVLLM     = "vllm"
	DialectLlamaCpp = "llamacpp"
)

func TokenizeDialect(kind string, estimateOnly bool) string {
	switch {
	case kind == "llamacpp":
		return DialectLlamaCpp
	case estimateOnly:
		return ""
	}
	return DialectVLLM
}

type tokenizeRequest struct {
	Model            string `json:"model,omitempty"`
	Prompt           string `json:"prompt,omitempty"`
	Content          string `json:"content,omitempty"`
	AddSpecialTokens bool   `json:"add_special_tokens,omitempty"`
	AddSpecial       bool   `json:"add_special,omitempty"`
}

type tokenizeResponse struct {
	Count  int   `json:"count"`
	Tokens []int `json:"tokens"`
}

func (r tokenizeResponse) n() int {
	if r.Count > 0 {
		return r.Count
	}
	return len(r.Tokens)
}

func (b *Backend) TokenCount(ctx context.Context, text string) (int, error) {
	if text == "" {
		return 0, nil
	}
	dialect := TokenizeDialect(b.profile.ProviderKind, b.profile.EstimateTokensOnly)
	if dialect == "" {
		return estimateTokens(text), nil
	}
	n, err := b.Tokenize(ctx, dialect, text)
	if err != nil {
		if errors.Is(err, model.ErrCancelled) {
			return 0, err
		}
		return estimateTokens(text), nil
	}
	if n > 0 {
		return n, nil
	}
	if strings.TrimSpace(text) != "" {
		return estimateTokens(text), nil
	}
	return 0, nil
}

func (b *Backend) Tokenize(ctx context.Context, dialect, text string) (int, error) {
	body := tokenizeRequest{Model: b.profile.Model}
	switch dialect {
	case DialectLlamaCpp:
		body.Content, body.AddSpecial = text, true
	case DialectVLLM:
		body.Prompt, body.AddSpecialTokens = text, true
	default:
		return 0, fmt.Errorf("%w: unknown /tokenize dialect %q", model.ErrInternal, dialect)
	}
	var resp tokenizeResponse
	if err := b.postJSON(ctx, "/tokenize", body, &resp); err != nil {
		return 0, err
	}
	return resp.n(), nil
}

func estimateTokens(text string) int {
	n := len(text) / 4
	if n == 0 && len(text) > 0 {
		return 1
	}
	return n
}

func (b *Backend) chatPath() string {
	if b.profile.ChatPath != "" {
		return b.profile.ChatPath
	}
	return "/v1/chat/completions"
}

type embedRequest struct {
	Model string   `json:"model"`
	Input []string `json:"input"`
}

type embedResponse struct {
	Data []struct {
		Embedding []float32 `json:"embedding"`
		Index     int       `json:"index"`
	} `json:"data"`
}

func (b *Backend) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	if len(texts) == 0 {
		return [][]float32{}, nil
	}
	body := embedRequest{Model: b.profile.Model, Input: texts}
	var resp embedResponse
	if err := b.postJSON(ctx, "/v1/embeddings", body, &resp); err != nil {
		return nil, err
	}
	out := make([][]float32, len(texts))
	for _, d := range resp.Data {
		if d.Index < 0 || d.Index >= len(texts) {
			return nil, fmt.Errorf("%w: embedding index %d out of range", model.ErrInternal, d.Index)
		}
		out[d.Index] = d.Embedding
	}
	return out, nil
}

func (b *Backend) postJSON(ctx context.Context, path string, body, out any) error {
	_, err := b.postJSONStatus(ctx, path, body, out)
	return err
}

func (b *Backend) postJSONStatus(ctx context.Context, path string, body, out any) (status int, err error) {
	parent := ctx
	if d := b.profile.RequestTimeout; d > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, d)
		defer cancel()
	}
	buf, err := json.Marshal(body)
	if err != nil {
		return 0, fmt.Errorf("%w: marshal: %v", model.ErrInternal, err)
	}
	url := strings.TrimRight(b.profile.Endpoint, "/") + path
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(buf))
	if err != nil {
		return 0, fmt.Errorf("%w: build request: %v", model.ErrInternal, err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if b.profile.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+b.profile.APIKey)
	}

	resp, err := b.client.Do(req)
	if err != nil {
		if b.timedOut(ctx, parent) {
			return 0, b.timeoutErr()
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return 0, fmt.Errorf("%w: %v", model.ErrCancelled, err)
		}
		return 0, fmt.Errorf("%w: %v", model.ErrEndpointDown, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		return resp.StatusCode, classifyHTTPError(resp)
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		if b.timedOut(ctx, parent) {
			return 0, b.timeoutErr()
		}
		return 0, fmt.Errorf("%w: decode: %v", model.ErrInternal, err)
	}
	return 0, nil
}

func (b *Backend) timedOut(ctx, parent context.Context) bool {
	return b.profile.RequestTimeout > 0 && errors.Is(ctx.Err(), context.DeadlineExceeded) && parent.Err() == nil
}

func (b *Backend) timeoutErr() error {
	return fmt.Errorf("%w: no answer within request_timeout %s", model.ErrEndpointDown, b.profile.RequestTimeout)
}

func classifyHTTPError(resp *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	snippet := strings.TrimSpace(string(body))
	lower := strings.ToLower(snippet)
	switch {
	case resp.StatusCode == 429 && isBillingError(lower):
		return fmt.Errorf("%w: %s", model.ErrInsufficientBalance, snippet)
	case resp.StatusCode == 429:
		return fmt.Errorf("%w: %s", model.ErrRateLimited, snippet)
	case resp.StatusCode == 400 && strings.Contains(lower, "context"):
		return fmt.Errorf("%w: %s", model.ErrContextOverflow, snippet)
	case resp.StatusCode >= 400 && resp.StatusCode < 500:
		return fmt.Errorf("%w: %d %s", model.ErrInvalidRequest, resp.StatusCode, snippet)
	default:
		return fmt.Errorf("%w: %d %s", model.ErrInternal, resp.StatusCode, snippet)
	}
}

func isBillingError(lowerBody string) bool {
	for _, marker := range []string{
		"insufficient balance",
		"insufficient_balance",
		"no resource package",
		"please recharge",
		"quota exhausted",
		"quota_exhausted",
		"quota exceeded",
		"quota_exceeded",
		"billing",
		"out of credits",
		"insufficient_quota",
	} {
		if strings.Contains(lowerBody, marker) {
			return true
		}
	}
	return false
}

func toolChoiceWire(tc model.ToolChoice) any {
	switch tc.Mode {
	case "", "auto":
		return "auto"
	case "required":
		return "required"
	case "none":
		return "none"
	case "specific":
		return map[string]any{
			"type":     "function",
			"function": map[string]string{"name": tc.Name},
		}
	default:
		return "auto"
	}
}

func normalizeToolArgs(raw json.RawMessage) json.RawMessage {
	b := bytes.TrimSpace(raw)
	if len(b) == 0 || string(b) == "null" {
		return json.RawMessage(`{}`)
	}
	switch b[0] {
	case '{', '[':
		if json.Valid(b) {
			return b
		}
		return json.RawMessage(`{}`)
	case '"':
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return json.RawMessage(`{}`)
		}
		s = strings.TrimSpace(s)
		if s == "" {
			return json.RawMessage(`{}`)
		}
		if !json.Valid([]byte(s)) {
			return json.RawMessage(`{}`)
		}
		return json.RawMessage(s)
	default:
		return json.RawMessage(`{}`)
	}
}
