package vllm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"tenant/internal/model"
	"tenant/internal/model/toolfmt"
)

type streamChoice struct {
	Delta struct {
		Content   string `json:"content,omitempty"`
		ToolCalls []struct {
			Index    int    `json:"index"`
			ID       string `json:"id,omitempty"`
			Function struct {
				Name      string `json:"name,omitempty"`
				Arguments string `json:"arguments,omitempty"`
			} `json:"function"`
		} `json:"tool_calls,omitempty"`
	} `json:"delta"`
	FinishReason string `json:"finish_reason,omitempty"`
}

type streamFrame struct {
	Choices []streamChoice `json:"choices"`
	Usage   *struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
		TotalTokens      int `json:"total_tokens"`
	} `json:"usage,omitempty"`
}

func (b *Backend) generateStream(ctx context.Context, req model.GenerateRequest) (<-chan model.StreamChunk, error) {
	body := chatRequest{
		Model:       b.profile.Model,
		Messages:    b.wireMessages(req.Messages),
		MaxTokens:   req.MaxTokens,
		Temperature: req.Temperature,
		Stop:        req.StopSequences,
		Stream:      true,
		GuidedJSON:  req.JSONSchema,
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

	state := b.streamUsage.Load()
	if state != usageRefused {
		body.StreamOptions = &streamOptions{IncludeUsage: true}
	}
	resp, status, err := b.postStream(ctx, body)
	switch {
	case err == nil && state == usageUntried:
		b.streamUsage.CompareAndSwap(usageUntried, usageTaken)
	case err != nil && state == usageUntried && (status == http.StatusBadRequest || status == http.StatusUnprocessableEntity) &&
		!errors.Is(err, model.ErrContextOverflow):
		body.StreamOptions = nil
		bare, _, bareErr := b.postStream(ctx, body)
		if bareErr != nil {
			return nil, err
		}
		if b.streamUsage.CompareAndSwap(usageUntried, usageRefused) {
			model.UsageNotSent.Log(ctx, "profile", b.profile.ID, "model", b.profile.Model, "endpoint", b.profile.Endpoint, "err", err)
		}
		resp, err = bare, nil
	}
	if err != nil {
		return nil, err
	}

	out := make(chan model.StreamChunk, 16)
	go b.pumpSSE(ctx, resp, out)
	return out, nil
}

func (b *Backend) postStream(ctx context.Context, body chatRequest) (resp *http.Response, status int, err error) {
	buf, err := json.Marshal(body)
	if err != nil {
		return nil, 0, fmt.Errorf("%w: marshal stream req: %v", model.ErrInternal, err)
	}
	url := strings.TrimRight(b.profile.Endpoint, "/") + b.chatPath()
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(buf))
	if err != nil {
		return nil, 0, fmt.Errorf("%w: build stream req: %v", model.ErrInternal, err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")
	if b.profile.APIKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+b.profile.APIKey)
	}

	resp, err = b.client.Do(httpReq)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, 0, fmt.Errorf("%w: %v", model.ErrCancelled, err)
		}
		return nil, 0, fmt.Errorf("%w: %v", model.ErrEndpointDown, err)
	}
	if resp.StatusCode >= 400 {
		err := classifyHTTPError(resp)
		_ = resp.Body.Close()
		return nil, resp.StatusCode, err
	}
	return resp, 0, nil
}

func (b *Backend) pumpSSE(ctx context.Context, resp *http.Response, out chan<- model.StreamChunk) {
	defer close(out)
	defer resp.Body.Close()

	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)

	var text strings.Builder
	type toolAcc struct {
		id, name string
		args     strings.Builder
	}
	accs := map[int]*toolAcc{}
	var order []int
	sawStructured := false
	var usage *model.Usage
	var finish string

	for sc.Scan() {
		if ctx.Err() != nil {
			select {
			case out <- model.StreamChunk{Error: fmt.Errorf("%w: %v", model.ErrCancelled, ctx.Err())}:
			default:
			}
			return
		}
		line := sc.Bytes()
		if len(line) == 0 || !bytes.HasPrefix(line, []byte("data:")) {
			continue
		}
		payload := bytes.TrimSpace(line[len("data:"):])
		if bytes.Equal(payload, []byte("[DONE]")) {
			break
		}
		var fr streamFrame
		if err := json.Unmarshal(payload, &fr); err != nil {
			b.log.Debug("vllm: skipping malformed sse frame", "err", err)
			continue
		}
		if fr.Usage != nil {
			usage = &model.Usage{PromptTokens: fr.Usage.PromptTokens, CompletionTokens: fr.Usage.CompletionTokens, TotalTokens: fr.Usage.TotalTokens}
		}
		if len(fr.Choices) == 0 {
			continue
		}
		ch := fr.Choices[0]
		if ch.FinishReason != "" {
			finish = ch.FinishReason
		}
		if ch.Delta.Content != "" {
			text.WriteString(ch.Delta.Content)
			select {
			case out <- model.StreamChunk{Delta: ch.Delta.Content}:
			case <-ctx.Done():
				select {
				case out <- model.StreamChunk{Error: fmt.Errorf("%w: %v", model.ErrCancelled, ctx.Err())}:
				default:
				}
				return
			}
		}
		for _, tc := range ch.Delta.ToolCalls {
			sawStructured = true
			a := accs[tc.Index]
			if a == nil {
				a = &toolAcc{}
				accs[tc.Index] = a
				order = append(order, tc.Index)
			}
			if tc.ID != "" {
				a.id = tc.ID
			}
			if tc.Function.Name != "" {
				a.name = tc.Function.Name
			}
			a.args.WriteString(tc.Function.Arguments)
		}
	}
	if err := sc.Err(); err != nil && !errors.Is(err, io.EOF) {
		streamErr := fmt.Errorf("%w: stream read: %v", model.ErrInternal, err)
		if ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			streamErr = fmt.Errorf("%w: %v", model.ErrCancelled, err)
		}
		select {
		case out <- model.StreamChunk{Error: streamErr}:
		default:
		}
		return
	}

	for _, idx := range order {
		a := accs[idx]
		if a.name == "" {
			continue
		}
		argsRaw := a.args.String()
		if argsRaw == "" {
			argsRaw = "{}"
		}
		select {
		case out <- model.StreamChunk{ToolCallDelta: &model.ToolCall{ID: a.id, Name: a.name, Arguments: normalizeToolArgs(json.RawMessage(argsRaw))}}:
		case <-ctx.Done():
			return
		}
	}
	b.emitTextToolCalls(ctx, out, text.String(), sawStructured)
	if finish != "" || usage != nil {
		select {
		case out <- model.StreamChunk{FinishReason: finish, Usage: usage}:
		default:
		}
	}
}

func (b *Backend) emitTextToolCalls(ctx context.Context, out chan<- model.StreamChunk, text string, sawToolCall bool) {
	if sawToolCall || text == "" {
		return
	}
	parsed, err := toolfmt.AdapterFor(b.profile.ToolFormat).ParseToolCalls(text)
	if err != nil {
		b.log.Debug("vllm: stream tool-call safety-net parse failed", "format", b.profile.ToolFormat, "err", err)
		return
	}
	for i := range parsed {
		select {
		case out <- model.StreamChunk{ToolCallDelta: &parsed[i]}:
		case <-ctx.Done():
			return
		}
	}
}
