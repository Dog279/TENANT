package toolfmt

import "tenant/internal/model"

type OpenAI struct{}

func (OpenAI) Name() string { return "openai" }

func (OpenAI) FormatToolPrompt(_ []model.ToolSpec) (string, error) {
	return "", nil
}

func (OpenAI) ParseToolCalls(_ string) ([]model.ToolCall, error) {
	return nil, nil
}

func (OpenAI) CleanText(s string) string      { return s }
func (OpenAI) StripToolCalls(s string) string { return s }
