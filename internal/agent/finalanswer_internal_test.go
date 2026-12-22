package agent

import (
	"testing"

	"tenant/internal/memory/assemble"
	"tenant/internal/model"
)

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
