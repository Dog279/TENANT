package vllm

import "tenant/internal/model"

type wireUsage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
	Details          *struct {
		CachedTokens *int `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`
}

func (b *Backend) usageOf(u wireUsage) *model.Usage {
	out := &model.Usage{PromptTokens: u.PromptTokens, CompletionTokens: u.CompletionTokens, TotalTokens: u.TotalTokens}
	if u.Details != nil && u.Details.CachedTokens != nil {
		b.cacheSeen.Store(true)
		out.CachedTokens = max(min(*u.Details.CachedTokens, u.PromptTokens), 0)
	}
	out.CacheReported = b.cacheSeen.Load()
	return out
}
