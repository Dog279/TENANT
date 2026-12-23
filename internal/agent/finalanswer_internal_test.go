package agent

import (
	"strings"
	"testing"
	"time"

	"tenant/internal/memory/assemble"
	"tenant/internal/model"
)

func TestAReplyFullOfCallMarkersIsReadQuickly(t *testing.T) {
	for _, marker := range []string{
		"[TOOL_CALLS]", "<|python_tag|>", "<tool_call>", "<function=x>", "<parameter=x>", "```tool_code\n",
		`<invoke name="x">`, "<function_calls>", `<invoke name="x"></parameter>`, `<invoke name="x"></function_calls>`,
	} {
		text := "x " + strings.Repeat(marker, 128<<10/len(marker)) + " end"
		for what, read := range map[string]func(){
			"holdsCallMarkup":         func() { holdsCallMarkup(text) },
			"stripInvokes":            func() { stripInvokes(text) },
			"looksLikeToolCallMarkup": func() { looksLikeToolCallMarkup(text) },
			"onlyToolCalls, openai":   func() { onlyToolCalls(text, markedRequest("openai")) },
			"onlyToolCalls, qwen":     func() { onlyToolCalls(text, markedRequest("qwen")) },
			"onlyToolCalls, glm":      func() { onlyToolCalls(text, markedRequest("glm")) },
			"onlyToolCalls, mistral":  func() { onlyToolCalls(text, markedRequest("mistral")) },
			"onlyToolCalls, llama":    func() { onlyToolCalls(text, markedRequest("llama")) },
			"onlyToolCalls, gemma":    func() { onlyToolCalls(text, markedRequest("gemma")) },
		} {
			start := time.Now()
			read()
			if took := time.Since(start); took > 4*time.Second {
				t.Errorf("%s took %v on 128 KB of %q", what, took, marker)
			}
		}
	}
}

func markedRequest(format string) assemble.Request {
	return assemble.Request{Profile: model.Profile{ToolFormat: format}, Tools: []model.ToolSpec{{Name: "x"}}}
}

func TestOnlyToolCalls_EveryFamily(t *testing.T) {
	for _, tc := range []struct {
		format, text string
		want         bool
	}{
		{"mistral", `[TOOL_CALLS] [{"name":"web_search","arguments":{"q":"x"}}]`, true},
		{"llama", `<|python_tag|>{"name":"web_search","parameters":{"q":"x"}}<|eom_id|>`, true},
		{"glm", "<tool_call>web_search\n<arg_key>q</arg_key>\n<arg_value>x</arg_value>\n</tool_call>", true},
		{"gemma", `web_search(q="x")`, true},
		{"gemma", "The answer is below.\nweb_search(q=\"x\")", false},
		{"gemma", "max_tokens limit: 5", false},
		{"gemma", "The total is 42.", false},
		{"openai", `web_search(q="x")`, false},
		{"mistral", `[TOOL_CALLS] [{"name":"web_search","arguments":{"q":[1]}}]`, true},
		{"mistral", `[TOOL_CALLS]web_search{"q":"x"}`, true},
		{"mistral", `[TOOL_CALLS] [{"name":"web_se`, true},
		{"llama", `<|python_tag|>{"name":"web_search","para`, true},
		{"openai", "<invoke name=\"web_search\">\nThe answer is 42.", false},
		{"openai", "<invoke name=\"web_search\">\n<parameter name=\"q\">x</parameter>\nThe answer is 42.", false},
		{"openai", "<invoke name=\"web_search\">\n<parameter name=\"q\">x</parameter>\n<parameter name=\"n\">a <b", true},
		{"openai", "<function_calls><invoke name=\"web_search\">\n<parameter name=\"q\">x</parameter>\n</function_calls>", true},
		{"gemma", "See https://shop.example/go?to=web_search", false},
		{"gemma", "See https://shop.example/go?a=1&to=web_search", false},
		{"gemma", `<|channel|>commentary to=functions.web_search <|message|>{"q":"x"}<|call|>`, true},
	} {
		req := assemble.Request{Profile: model.Profile{ToolFormat: tc.format}, Tools: []model.ToolSpec{{Name: "web_search"}}}
		if got := onlyToolCalls(tc.text, req); got != tc.want {
			t.Errorf("%s %q: %v, want %v", tc.format, tc.text, got, tc.want)
		}
	}
}
