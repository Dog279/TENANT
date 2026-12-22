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
	} {
		req := assemble.Request{Profile: model.Profile{ToolFormat: tc.format}, Tools: []model.ToolSpec{{Name: "web_search"}}}
		if got := onlyToolCalls(tc.text, req); got != tc.want {
			t.Errorf("%s %q: %v, want %v", tc.format, tc.text, got, tc.want)
		}
	}
}
