package testllm

import (
	"context"
	"sync"

	"tenant/internal/model"
)

type Fake struct {
	GenerateFn       func(ctx context.Context, req model.GenerateRequest) (*model.GenerateResponse, error)
	GenerateStreamFn func(ctx context.Context, req model.GenerateRequest) (<-chan model.StreamChunk, error)
	TokenCountFn     func(ctx context.Context, text string) (int, error)
	EmbedFn          func(ctx context.Context, texts []string) ([][]float32, error)

	mu           sync.Mutex
	Generated    []model.GenerateRequest
	Streamed     []model.GenerateRequest
	TokenCounted []string
	Embedded     [][]string
}

func New() *Fake { return &Fake{} }

func (f *Fake) Generate(ctx context.Context, req model.GenerateRequest) (*model.GenerateResponse, error) {
	f.mu.Lock()
	f.Generated = append(f.Generated, req)
	f.mu.Unlock()
	if f.GenerateFn != nil {
		return f.GenerateFn(ctx, req)
	}
	return &model.GenerateResponse{FinishReason: "stop"}, nil
}

func (f *Fake) GenerateStream(ctx context.Context, req model.GenerateRequest) (<-chan model.StreamChunk, error) {
	f.mu.Lock()
	f.Streamed = append(f.Streamed, req)
	f.mu.Unlock()
	if f.GenerateStreamFn != nil {
		return f.GenerateStreamFn(ctx, req)
	}
	ch := make(chan model.StreamChunk)
	close(ch)
	return ch, nil
}

func (f *Fake) TokenCount(ctx context.Context, text string) (int, error) {
	f.mu.Lock()
	f.TokenCounted = append(f.TokenCounted, text)
	f.mu.Unlock()
	if f.TokenCountFn != nil {
		return f.TokenCountFn(ctx, text)
	}
	return (len(text) + 3) / 4, nil
}

func (f *Fake) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	f.mu.Lock()
	f.Embedded = append(f.Embedded, append([]string(nil), texts...))
	f.mu.Unlock()
	if f.EmbedFn != nil {
		return f.EmbedFn(ctx, texts)
	}
	out := make([][]float32, len(texts))
	for i, t := range texts {
		v := make([]float32, 8)
		v[0] = float32(len(t))
		out[i] = v
	}
	return out, nil
}

func (f *Fake) Reset() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Generated = nil
	f.Streamed = nil
	f.TokenCounted = nil
	f.Embedded = nil
}
