package toolfmt

import (
	"fmt"

	"tenant/internal/model"
)

type Adapter interface {
	Name() string

	FormatToolPrompt(tools []model.ToolSpec) (string, error)

	ParseToolCalls(content string) ([]model.ToolCall, error)

	CleanText(content string) string

	StripToolCalls(content string) string
}

func AdapterFor(format string) Adapter {
	switch format {
	case "qwen", "hermes":
		return Qwen{}
	case "gemma":
		return Gemma{}
	case "llama":
		return Llama{}
	case "mistral":
		return Mistral{}
	case "glm":
		return GLM{}
	case "", "openai":
		return OpenAI{}
	default:
		return OpenAI{}
	}
}

func toolsAsJSONArray(tools []model.ToolSpec) (string, error) {
	if len(tools) == 0 {
		return "[]", nil
	}
	out := "["
	for i, t := range tools {
		if i > 0 {
			out += ","
		}
		params := string(t.Parameters)
		if params == "" {
			params = "{}"
		}
		out += fmt.Sprintf(`{"name":%q,"description":%q,"parameters":%s}`, t.Name, t.Description, params)
	}
	out += "]"
	return out, nil
}
