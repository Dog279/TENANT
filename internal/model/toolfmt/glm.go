package toolfmt

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"tenant/internal/model"
)

type GLM struct{}

func (GLM) Name() string { return "glm" }

func (GLM) FormatToolPrompt(tools []model.ToolSpec) (string, error) {
	if len(tools) == 0 {
		return "", nil
	}
	var b strings.Builder
	b.WriteString("# Tools\n\nYou may call one or more functions to assist with the user query.\n\n" +
		"You are provided with function signatures within <tools></tools> XML tags:\n<tools>\n")
	for _, t := range tools {
		params := t.Parameters
		if len(params) == 0 {
			params = json.RawMessage(`{}`)
		}
		line, err := json.Marshal(map[string]any{"type": "function", "function": map[string]any{
			"name": t.Name, "description": t.Description, "parameters": params,
		}})
		if err != nil {
			return "", fmt.Errorf("glm: tool %s: %w", t.Name, err)
		}
		b.Write(line)
		b.WriteByte('\n')
	}
	b.WriteString("</tools>\n\nFor each function call, output the function name and arguments within the following XML format:\n" +
		"<tool_call>{function-name}\n<arg_key>{arg-key-1}</arg_key>\n<arg_value>{arg-value-1}</arg_value>\n" +
		"<arg_key>{arg-key-2}</arg_key>\n<arg_value>{arg-value-2}</arg_value>\n...\n</tool_call>")
	return b.String(), nil
}

var (
	glmToolCallRE = regexp.MustCompile(`(?s)<tool_call>\s*([^\s<]+)\s*(.*?)(</tool_call>|\z)`)
	glmArgRE      = regexp.MustCompile(`(?s)<arg_key>\s*(.*?)\s*</arg_key>\s*<arg_value>(.*?)</arg_value>`)
)

func glmBlock(m []string) bool {
	return m[3] != "" || glmArgRE.MatchString(m[2])
}

func (GLM) ParseToolCalls(content string) ([]model.ToolCall, error) {
	matches := glmToolCallRE.FindAllStringSubmatch(content, -1)
	if len(matches) == 0 || strings.HasPrefix(matches[0][1], "{") {
		return Qwen{}.ParseToolCalls(content)
	}
	out := make([]model.ToolCall, 0, len(matches))
	for i, m := range matches {
		if !glmBlock(m) {
			continue
		}
		body := strings.TrimSpace(m[2])
		var args json.RawMessage
		if strings.HasPrefix(body, "{") {
			if !json.Valid([]byte(body)) {
				body = RepairJSON(body)
			}
			if !json.Valid([]byte(body)) {
				return nil, fmt.Errorf("glm: tool_call %d: arguments are not JSON", i)
			}
			args = json.RawMessage(body)
		} else {
			argsMap := map[string]json.RawMessage{}
			for _, am := range glmArgRE.FindAllStringSubmatch(body, -1) {
				key, val := strings.TrimSpace(am[1]), strings.TrimSpace(am[2])
				if key == "" {
					continue
				}
				if val != "" && json.Valid([]byte(val)) {
					argsMap[key] = json.RawMessage(val)
				} else {
					b, _ := json.Marshal(val)
					argsMap[key] = json.RawMessage(b)
				}
			}
			args, _ = json.Marshal(argsMap)
		}
		out = append(out, model.ToolCall{ID: fmt.Sprintf("call_%d", i), Name: m[1], Arguments: args})
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

func (GLM) CleanText(s string) string { return Qwen{}.CleanText(s) }

func (GLM) StripToolCalls(s string) string {
	s = glmToolCallRE.ReplaceAllStringFunc(s, func(block string) string {
		if m := glmToolCallRE.FindStringSubmatch(block); m != nil && !glmBlock(m) {
			return block
		}
		return ""
	})
	return Qwen{}.StripToolCalls(s)
}
