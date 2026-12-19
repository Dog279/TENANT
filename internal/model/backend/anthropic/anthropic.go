package anthropic

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"tenant/internal/model"
)

const anthropicVersion = "2023-06-01"

const defaultMaxTokens = 8192

type Backend struct {
	profile model.Profile
	client  *http.Client
	log     *slog.Logger
}

func New(_ context.Context, p model.Profile, log *slog.Logger) (any, error) {
	if log == nil {
		log = slog.Default()
	}
	if p.APIKey == "" {
		return nil, fmt.Errorf("%w: anthropic backend requires an API key (set one via `tenant setup`)", model.ErrInvalidRequest)
	}
	return &Backend{
		profile: p,
		log:     log,
		client: &http.Client{
			Timeout: 0,
			Transport: &http.Transport{
				MaxIdleConnsPerHost: 4,
				IdleConnTimeout:     90 * time.Second,
			},
		},
	}, nil
}

type messagesRequest struct {
	Model         string     `json:"model"`
	MaxTokens     int        `json:"max_tokens"`
	System        string     `json:"system,omitempty"`
	Messages      []wireMsg  `json:"messages"`
	Tools         []wireTool `json:"tools,omitempty"`
	ToolChoice    any        `json:"tool_choice,omitempty"`
	Temperature   float32    `json:"temperature,omitempty"`
	StopSequences []string   `json:"stop_sequences,omitempty"`
	Stream        bool       `json:"stream,omitempty"`
}

type wireMsg struct {
	Role    string  `json:"role"`
	Content []block `json:"content"`
}

type block struct {
	Type string `json:"type"`

	Text string `json:"text,omitempty"`

	ID    string          `json:"id,omitempty"`
	Name  string          `json:"name,omitempty"`
	Input json.RawMessage `json:"input,omitempty"`

	ToolUseID     string  `json:"tool_use_id,omitempty"`
	ResultContent string  `json:"content,omitempty"`
	ResultBlocks  []block `json:"-"`

	Source *imageSource `json:"source,omitempty"`
}

type imageSource struct {
	Type      string `json:"type"`
	MediaType string `json:"media_type"`
	Data      string `json:"data"`
}

func (b block) MarshalJSON() ([]byte, error) {
	type plain block
	if len(b.ResultBlocks) == 0 {
		return json.Marshal(plain(b))
	}
	return json.Marshal(struct {
		plain
		Content []block `json:"content"`
	}{plain(b), b.ResultBlocks})
}

func imageBlocks(imgs []model.Image) (blocks []block, gone []model.Image) {
	for _, img := range imgs {
		data, err := model.ImageData(img)
		if err != nil {
			gone = append(gone, img)
			continue
		}
		blocks = append(blocks, block{Type: "image", Source: &imageSource{Type: "base64", MediaType: img.MIME, Data: data}})
	}
	return blocks, gone
}

type wireTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"input_schema"`
}

type messagesResponse struct {
	ID         string  `json:"id"`
	Type       string  `json:"type"`
	Role       string  `json:"role"`
	Content    []block `json:"content"`
	StopReason string  `json:"stop_reason"`
	Usage      struct {
		InputTokens  int `json:"input_tokens"`
		OutputTokens int `json:"output_tokens"`
	} `json:"usage"`
}

func (b *Backend) Generate(ctx context.Context, req model.GenerateRequest) (*model.GenerateResponse, error) {
	body := b.buildRequest(req, false)
	var resp messagesResponse
	if err := b.postJSON(ctx, "/v1/messages", body, &resp); err != nil {
		return nil, err
	}
	out := &model.GenerateResponse{
		FinishReason: mapStopReason(resp.StopReason),
		Usage: model.Usage{
			PromptTokens:     resp.Usage.InputTokens,
			CompletionTokens: resp.Usage.OutputTokens,
			TotalTokens:      resp.Usage.InputTokens + resp.Usage.OutputTokens,
		},
	}
	var text strings.Builder
	for _, blk := range resp.Content {
		switch blk.Type {
		case "text":
			text.WriteString(blk.Text)
		case "tool_use":
			out.ToolCalls = append(out.ToolCalls, model.ToolCall{
				ID:        blk.ID,
				Name:      blk.Name,
				Arguments: normalizeInput(blk.Input),
			})
		}
	}
	out.Text = text.String()
	return out, nil
}

func (b *Backend) GenerateStream(ctx context.Context, req model.GenerateRequest) (<-chan model.StreamChunk, error) {
	return b.generateStream(ctx, req)
}

func (b *Backend) TokenCount(_ context.Context, text string) (int, error) {
	n := len(text) / 4
	if n == 0 && len(text) > 0 {
		return 1, nil
	}
	return n, nil
}

func (b *Backend) buildRequest(req model.GenerateRequest, stream bool) messagesRequest {
	maxTok := req.MaxTokens
	if maxTok <= 0 {
		maxTok = defaultMaxTokens
	}
	out := messagesRequest{
		Model:         b.profile.Model,
		MaxTokens:     maxTok,
		System:        collectSystem(req.Messages),
		Messages:      toWireMessages(b.visibleMessages(req.Messages)),
		Temperature:   req.Temperature,
		StopSequences: req.StopSequences,
		Stream:        stream,
	}
	if len(req.Tools) > 0 {
		out.Tools = make([]wireTool, len(req.Tools))
		for i, t := range req.Tools {
			schema := t.Parameters
			if len(bytes.TrimSpace(schema)) == 0 {
				schema = json.RawMessage(`{"type":"object"}`)
			}
			out.Tools[i] = wireTool{Name: t.Name, Description: t.Description, InputSchema: schema}
		}
		out.ToolChoice = toolChoiceWire(req.ToolChoice)
	}
	return out
}

func collectSystem(msgs []model.Message) string {
	var sb strings.Builder
	for _, m := range msgs {
		if m.Role == "system" && m.Content != "" {
			if sb.Len() > 0 {
				sb.WriteString("\n\n")
			}
			sb.WriteString(m.Content)
		}
	}
	return sb.String()
}

func toWireMessages(msgs []model.Message) []wireMsg {
	var out []wireMsg
	appendBlocks := func(role string, blocks []block) {
		if len(blocks) == 0 {
			return
		}
		if n := len(out); n > 0 && out[n-1].Role == role {
			out[n-1].Content = append(out[n-1].Content, blocks...)
			return
		}
		out = append(out, wireMsg{Role: role, Content: blocks})
	}

	for _, m := range msgs {
		switch m.Role {
		case "system":
			continue
		case "tool":
			tr := block{Type: "tool_result", ToolUseID: m.ToolCallID, ResultContent: m.Content}
			if len(m.Images) > 0 {
				imgs, gone := imageBlocks(m.Images)
				text := model.WithNotes(m.Content, gone, model.ReasonFileGone)
				if text != "" {
					tr.ResultBlocks = append(tr.ResultBlocks, block{Type: "text", Text: text})
				}
				tr.ResultBlocks = append(tr.ResultBlocks, imgs...)
				tr.ResultContent = ""
			}
			appendBlocks("user", []block{tr})
		case "assistant":
			var blocks []block
			if content := model.WithNotes(m.Content, m.Images, model.ReasonNoPreview); content != "" {
				blocks = append(blocks, block{Type: "text", Text: content})
			}
			for _, tc := range m.ToolCalls {
				blocks = append(blocks, block{
					Type:  "tool_use",
					ID:    tc.ID,
					Name:  tc.Name,
					Input: normalizeInput(tc.Arguments),
				})
			}
			appendBlocks("assistant", blocks)
		default:
			imgs, gone := imageBlocks(m.Images)
			blocks := imgs
			if text := model.WithNotes(m.Content, gone, model.ReasonFileGone); text != "" {
				blocks = append(blocks, block{Type: "text", Text: text})
			}
			appendBlocks("user", blocks)
		}
	}
	return out
}

func normalizeInput(raw json.RawMessage) json.RawMessage {
	t := bytes.TrimSpace(raw)
	if len(t) == 0 || string(t) == "null" {
		return json.RawMessage(`{}`)
	}
	if t[0] == '{' || t[0] == '[' {
		return t
	}
	if t[0] == '"' {
		var s string
		if err := json.Unmarshal(t, &s); err == nil && json.Valid([]byte(s)) {
			return json.RawMessage(s)
		}
	}
	return json.RawMessage(`{}`)
}

func toolChoiceWire(tc model.ToolChoice) any {
	switch tc.Mode {
	case "required":
		return map[string]string{"type": "any"}
	case "none":
		return map[string]string{"type": "none"}
	case "specific":
		return map[string]string{"type": "tool", "name": tc.Name}
	default:
		return map[string]string{"type": "auto"}
	}
}

func mapStopReason(r string) string {
	switch r {
	case "tool_use":
		return "tool_calls"
	case "max_tokens":
		return "length"
	case "end_turn", "stop_sequence":
		return "stop"
	default:
		return r
	}
}

func (b *Backend) postJSON(ctx context.Context, path string, body, out any) error {
	buf, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("%w: marshal: %v", model.ErrInternal, err)
	}
	url := strings.TrimRight(b.profile.Endpoint, "/") + path
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(buf))
	if err != nil {
		return fmt.Errorf("%w: build request: %v", model.ErrInternal, err)
	}
	b.setHeaders(req, "application/json")

	resp, err := b.client.Do(req)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return fmt.Errorf("%w: %v", model.ErrCancelled, err)
		}
		return fmt.Errorf("%w: %v", model.ErrEndpointDown, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return classifyHTTPError(resp)
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("%w: decode: %v", model.ErrInternal, err)
	}
	return nil
}

func (b *Backend) setHeaders(req *http.Request, accept string) {
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", accept)
	req.Header.Set("x-api-key", b.profile.APIKey)
	req.Header.Set("anthropic-version", anthropicVersion)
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
	case resp.StatusCode == 401 || resp.StatusCode == 403:
		return fmt.Errorf("%w: %d (check your Anthropic API key) %s", model.ErrInvalidRequest, resp.StatusCode, snippet)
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

func (b *Backend) visibleMessages(msgs []model.Message) []model.Message {
	if model.HasImages(msgs) && !model.CanSee(b.profile) {
		return model.StripImages(msgs, model.ReasonNoVision)
	}
	return msgs
}
