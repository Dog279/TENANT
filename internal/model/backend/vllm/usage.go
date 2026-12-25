package vllm

import (
	"encoding/json"

	"tenant/internal/model"
)

type wireUsage struct {
	PromptTokens     int             `json:"prompt_tokens"`
	CompletionTokens int             `json:"completion_tokens"`
	TotalTokens      int             `json:"total_tokens"`
	Details          json.RawMessage `json:"prompt_tokens_details"`
}

func (b *Backend) usageOf(u wireUsage) *model.Usage {
	out := &model.Usage{PromptTokens: u.PromptTokens, CompletionTokens: u.CompletionTokens, TotalTokens: u.TotalTokens}
	var details struct {
		CachedTokens *int `json:"cached_tokens"`
	}
	if err := json.Unmarshal(u.Details, &details); err == nil && details.CachedTokens != nil {
		b.cacheSeen.Store(true)
		out.CachedTokens = max(min(*details.CachedTokens, u.PromptTokens), 0)
	}
	out.CacheReported = b.cacheSeen.Load()
	return out
}
