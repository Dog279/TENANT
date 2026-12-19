package echo

import (
	"context"
	"hash/fnv"
	"math"
	"strings"

	"log/slog"

	"tenant/internal/model"
)

const EmbedDim = 128

type Backend struct {
	profile model.Profile
}

func New(_ context.Context, p model.Profile, _ *slog.Logger) (any, error) {
	return &Backend{profile: p}, nil
}

func (b *Backend) Generate(_ context.Context, req model.GenerateRequest) (*model.GenerateResponse, error) {
	if len(req.JSONSchema) > 0 {
		return &model.GenerateResponse{
			Text:         `{"facts":[]}`,
			FinishReason: "stop",
			Usage:        model.Usage{PromptTokens: 1, CompletionTokens: 1, TotalTokens: 2},
		}, nil
	}

	req.Messages = model.StripImages(req.Messages, model.ReasonNoVision)
	lastUser := ""
	for i := len(req.Messages) - 1; i >= 0; i-- {
		if req.Messages[i].Role == "user" {
			lastUser = req.Messages[i].Content
			break
		}
	}
	reply := buildReply(lastUser, len(req.Tools))
	return &model.GenerateResponse{
		Text:         reply,
		FinishReason: "stop",
		Usage: model.Usage{
			PromptTokens:     tokens(joinContent(req.Messages)),
			CompletionTokens: tokens(reply),
			TotalTokens:      tokens(joinContent(req.Messages)) + tokens(reply),
		},
	}, nil
}

func (b *Backend) GenerateStream(ctx context.Context, req model.GenerateRequest) (<-chan model.StreamChunk, error) {
	resp, err := b.Generate(ctx, req)
	if err != nil {
		return nil, err
	}
	ch := make(chan model.StreamChunk, 2)
	ch <- model.StreamChunk{Delta: resp.Text}
	ch <- model.StreamChunk{FinishReason: resp.FinishReason, Usage: &resp.Usage}
	close(ch)
	return ch, nil
}

func (b *Backend) TokenCount(_ context.Context, text string) (int, error) {
	return tokens(text), nil
}

func (b *Backend) Embed(_ context.Context, texts []string) ([][]float32, error) {
	out := make([][]float32, len(texts))
	for i, t := range texts {
		out[i] = featureHash(t, EmbedDim)
	}
	return out, nil
}

func buildReply(userMsg string, nTools int) string {
	u := strings.TrimSpace(strings.ReplaceAll(userMsg, "\n", " "))
	if u == "" {
		return "echo: (no user content) — I'm the deterministic dev backend; wire a vLLM profile for real generation."
	}
	if len(u) > 280 {
		u = u[:280] + "..."
	}
	var b strings.Builder
	b.WriteString("echo[dev backend]: I received your message and the assembled memory context. ")
	b.WriteString("You said: \"")
	b.WriteString(u)
	b.WriteString("\". ")
	if nTools > 0 {
		b.WriteString("(")
		b.WriteString(itoa(nTools))
		b.WriteString(" tool(s) were available; the echo backend does not call tools — swap to vLLM for tool use.) ")
	}
	b.WriteString("This response is deterministic; replace the 'echo' profile backend with 'vllm' for a real model.")
	return b.String()
}

func joinContent(msgs []model.Message) string {
	var b strings.Builder
	for _, m := range msgs {
		b.WriteString(m.Content)
		b.WriteByte('\n')
	}
	return b.String()
}

func tokens(s string) int {
	if s == "" {
		return 0
	}
	return (len(s) + 3) / 4
}

func featureHash(s string, dim int) []float32 {
	v := make([]float32, dim)
	for _, tok := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9')
	}) {
		h := fnv.New32a()
		_, _ = h.Write([]byte(tok))
		idx := int(h.Sum32() % uint32(dim))
		v[idx] += 1
	}
	var norm float64
	for _, x := range v {
		norm += float64(x) * float64(x)
	}
	if norm == 0 {
		v[0] = 1
		return v
	}
	inv := float32(1.0 / math.Sqrt(norm))
	for i := range v {
		v[i] *= inv
	}
	return v
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [12]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}
