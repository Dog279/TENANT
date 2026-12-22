package toolfmt

import (
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"tenant/internal/model"
)

type Qwen struct{}

func (Qwen) Name() string { return "qwen" }

func (Qwen) FormatToolPrompt(tools []model.ToolSpec) (string, error) {
	if len(tools) == 0 {
		return "", nil
	}
	arr, err := toolsAsJSONArray(tools)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString("You have access to the following tools:\n<tools>\n")
	b.WriteString(arr)
	b.WriteString("\n</tools>\n")
	b.WriteString("For each function call, return a json object with the function name and arguments within <tool_call></tool_call> XML tags.")
	return b.String(), nil
}

var qwenToolCallRE = regexp.MustCompile(`(?s)<tool_call>\s*(.*?)\s*</tool_call>`)

var (
	hermesXMLFunctionRE = regexp.MustCompile(`(?s)<function=([^>\s]+)>(.*?)</function>`)
	hermesXMLParamRE    = regexp.MustCompile(`(?s)<parameter=([^>\s]+)>\s*(.*?)\s*</parameter>`)
)

func parseHermesXMLCalls(content string) []model.ToolCall {
	matches := hermesXMLFunctionRE.FindAllStringSubmatch(content, -1)
	if len(matches) == 0 {
		return nil
	}
	out := make([]model.ToolCall, 0, len(matches))
	for i, m := range matches {
		name := strings.TrimSpace(m[1])
		if name == "" {
			continue
		}
		argsMap := map[string]json.RawMessage{}
		for _, pm := range hermesXMLParamRE.FindAllStringSubmatch(m[2], -1) {
			key := strings.TrimSpace(pm[1])
			val := strings.TrimSpace(pm[2])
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
		argsJSON, err := json.Marshal(argsMap)
		if err != nil {
			argsJSON = []byte(`{}`)
		}
		out = append(out, model.ToolCall{
			ID:        fmt.Sprintf("call_%d", i),
			Name:      name,
			Arguments: argsJSON,
		})
	}
	return out
}

var qwenThinkRE = regexp.MustCompile(`(?is)<think(?:ing)?>.*?</think(?:ing)?>`)

func (Qwen) StripToolCalls(s string) string {
	s = qwenToolCallRE.ReplaceAllString(s, "")
	s = hermesXMLFunctionRE.ReplaceAllString(s, "")
	return strings.TrimSpace(s)
}

func (Qwen) CleanText(s string) string {
	original := s
	s = qwenThinkRE.ReplaceAllString(s, "")
	if i := strings.LastIndex(s, "</think>"); i >= 0 {
		s = s[i+len("</think>"):]
	}
	cleaned := strings.TrimSpace(s)
	if cleaned == "" && strings.TrimSpace(original) != "" {
		salvaged := strings.NewReplacer(
			"<think>", "", "</think>", "",
			"<thinking>", "", "</thinking>", "",
		).Replace(original)
		return strings.TrimSpace(salvaged)
	}
	return cleaned
}

type qwenCallPayload struct {
	Name       string          `json:"name"`
	Arguments  json.RawMessage `json:"arguments"`
	Parameters json.RawMessage `json:"parameters"`
}

func (Qwen) ParseToolCalls(content string) ([]model.ToolCall, error) {
	matches := qwenToolCallRE.FindAllStringSubmatch(content, -1)
	if len(matches) == 0 {
		if xml := parseHermesXMLCalls(content); len(xml) > 0 {
			return xml, nil
		}
		return nil, nil
	}
	first := strings.TrimSpace(matches[0][1])
	if len(first) > 0 && first[0] == '<' {
		if xml := parseHermesXMLCalls(content); len(xml) > 0 {
			return xml, nil
		}
		return nil, fmt.Errorf("qwen: tool_call block is XML-shape but no <function=> found")
	}
	out := make([]model.ToolCall, 0, len(matches))
	for i, m := range matches {
		var p qwenCallPayload
		object := m[1]
		if err := json.Unmarshal([]byte(object), &p); err != nil {
			object = RepairJSON(m[1])
			p = qwenCallPayload{}
			if object == m[1] || json.Unmarshal([]byte(object), &p) != nil {
				return nil, fmt.Errorf("qwen: parse tool_call %d: %w", i, err)
			}
		}
		if p.Name == "" {
			return nil, fmt.Errorf("qwen: tool_call %d missing name", i)
		}
		args := p.Arguments
		if absentArgs(args) {
			args = p.Parameters
		}
		beside := absentArgs(args)
		if beside {
			args = argsBesideName(object)
		}
		out = append(out, model.ToolCall{
			ID:        fmt.Sprintf("call_%d", i),
			Name:      p.Name,
			Arguments: args,

			ArgsBesideName: beside,
		})
	}
	return out, nil
}

func absentArgs(raw json.RawMessage) bool {
	s := string(raw)
	return s == "" || s == "null" || s == `""`
}

func argsBesideName(object string) json.RawMessage {
	args := map[string]json.RawMessage{}
	_ = json.Unmarshal([]byte(object), &args)
	for _, k := range []string{"name", "arguments", "parameters"} {
		delete(args, k)
	}
	out, err := json.Marshal(args)
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return out
}

var xmlFirstTagRE = regexp.MustCompile(`<function=[^>\s]+>\s*<(\w+[ =]?)`)

const (
	shapeNameRunes = 40
	shapeKeys      = 8
	shapeCalls     = 4
	shapeRunes     = 300
)

func CallShapes(content string) string {
	matches := qwenToolCallRE.FindAllStringSubmatch(content, -1)
	if len(matches) == 0 {
		return "no tool_call block" + xmlShape(content)
	}
	shapes := make([]string, 0, shapeCalls)
	for _, m := range matches[:min(len(matches), shapeCalls)] {
		var object map[string]json.RawMessage
		if json.Unmarshal([]byte(RepairJSON(m[1])), &object) != nil {
			shapes = append(shapes, "not JSON"+xmlShape(m[1]))
			continue
		}
		keys := slices.Sorted(maps.Keys(object))
		keys = keys[:min(len(keys), shapeKeys)]
		for i, k := range keys {
			keys[i] = shapeName(k)
		}
		shapes = append(shapes, "JSON keys "+strings.Join(keys, ",")+more(len(object)-len(keys)))
	}
	return cutRunes(strings.Join(shapes, "; ")+more(len(matches)-len(shapes)), shapeRunes)
}

func more(n int) string {
	if n <= 0 {
		return ""
	}
	return fmt.Sprintf(" and %d more", n)
}

func shapeName(s string) string {
	return strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return '\uFFFD'
		}
		return r
	}, cutRunes(s, shapeNameRunes))
}

func cutRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

func xmlShape(content string) string {
	if !hermesXMLFunctionRE.MatchString(content) {
		return ""
	}
	if m := xmlFirstTagRE.FindStringSubmatch(content); m != nil {
		return ", <function=> holding <" + shapeName(m[1])
	}
	return ", <function=> holding no tag"
}
