package claudecode

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"tenant/internal/model"
	"tenant/internal/model/toolfmt"
)

const successEnvelope = `{
  "type": "result", "subtype": "success", "is_error": false,
  "result": "Escalation answer.",
  "session_id": "sess-abc", "num_turns": 1, "duration_ms": 4200,
  "total_cost_usd": 0,
  "usage": {"input_tokens": 12, "output_tokens": 40,
            "cache_creation_input_tokens": 3000, "cache_read_input_tokens": 25000}
}`

func TestParseResultSuccess(t *testing.T) {
	res, err := parseResult(successEnvelope)
	if err != nil {
		t.Fatalf("parseResult: %v", err)
	}
	if res.Result != "Escalation answer." || res.SessionID != "sess-abc" {
		t.Fatalf("unexpected result: %+v", res)
	}
	if res.Usage.CacheReadInputTokens != 25000 {
		t.Fatalf("usage not parsed: %+v", res.Usage)
	}
}

func TestParseResultToleratesLeadingNoise(t *testing.T) {
	res, err := parseResult("warning: some update notice\n" + successEnvelope)
	if err != nil {
		t.Fatalf("parseResult with noise: %v", err)
	}
	if res.Result != "Escalation answer." {
		t.Fatalf("unexpected result text %q", res.Result)
	}
}

func TestParseResultGarbage(t *testing.T) {
	if _, err := parseResult("not json at all"); !errors.Is(err, model.ErrInternal) {
		t.Fatalf("want ErrInternal, got %v", err)
	}
}

func TestBuildResponsePlainText(t *testing.T) {
	res, _ := parseResult(successEnvelope)
	out, err := buildResponse(res, toolfmt.AdapterFor("qwen"), nil)
	if err != nil {
		t.Fatalf("buildResponse: %v", err)
	}
	if out.FinishReason != "stop" || out.Text != "Escalation answer." {
		t.Fatalf("unexpected response: %+v", out)
	}
	if out.Usage.PromptTokens != 12+25000+3000 || out.Usage.CompletionTokens != 40 {
		t.Fatalf("usage mapping wrong: %+v", out.Usage)
	}
	if out.Usage.CachedTokens != 25000 || !out.Usage.CacheReported {
		t.Fatalf("cached tokens = %+v, want 25000 reported", out.Usage)
	}
}

func TestBuildResponse_SeveralInnerStepsAreASum(t *testing.T) {
	for turns, summed := range map[int]bool{0: false, 1: false, 2: true} {
		out, err := buildResponse(&cliResult{Result: "ok", NumTurns: turns}, toolfmt.AdapterFor("qwen"), nil)
		if err != nil {
			t.Fatal(err)
		}
		if out.Usage.Summed != summed {
			t.Errorf("%d inner steps: Summed = %v, want %v", turns, out.Usage.Summed, summed)
		}
	}
}

func TestBuildResponseExtractsQwenToolCalls(t *testing.T) {
	res := &cliResult{
		Result: "I'll check the ledger.\n<tool_call>\n{\"name\": \"memory_recall\", \"arguments\": {\"q\": \"burn rate\"}}\n</tool_call>",
	}
	out, err := buildResponse(res, toolfmt.AdapterFor("qwen"), nil)
	if err != nil {
		t.Fatalf("buildResponse: %v", err)
	}
	if out.FinishReason != "tool_calls" || len(out.ToolCalls) != 1 {
		t.Fatalf("tool call not extracted: %+v", out)
	}
	if out.ToolCalls[0].Name != "memory_recall" {
		t.Fatalf("wrong tool: %+v", out.ToolCalls[0])
	}
	if strings.Contains(out.Text, "<tool_call>") {
		t.Fatalf("markup leaked into text: %q", out.Text)
	}
}

func TestBuildPromptSplitsSystemAndTranscript(t *testing.T) {
	req := model.GenerateRequest{
		Messages: []model.Message{
			{Role: "system", Content: "You are Tenant's planner."},
			{Role: "user", Content: "What should today look like?"},
			{Role: "assistant", Content: "Checking.", ToolCalls: []model.ToolCall{
				{ID: "call_0", Name: "list_tasks", Arguments: json.RawMessage(`{}`)},
			}},
			{Role: "tool", ToolCallID: "call_0", Content: "3 open tasks"},
		},
		Tools: []model.ToolSpec{{Name: "list_tasks", Description: "List tasks", Parameters: json.RawMessage(`{"type":"object"}`)}},
	}
	system, prompt, err := buildPrompt(req, toolfmt.AdapterFor("qwen"))
	if err != nil {
		t.Fatalf("buildPrompt: %v", err)
	}
	if !strings.Contains(system, "You are Tenant's planner.") || !strings.Contains(system, "<tools>") {
		t.Fatalf("system missing pieces:\n%s", system)
	}
	for _, want := range []string{"[user]", "[assistant]", "[assistant tool call call_0]", "[tool result for call_0]", "3 open tasks"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt missing %q:\n%s", want, prompt)
		}
	}
	if strings.Contains(prompt, "planner") {
		t.Fatalf("system leaked into transcript:\n%s", prompt)
	}
	if want := "<tool_call>\n{\"name\": \"list_tasks\", \"arguments\": {}}\n</tool_call>"; !strings.Contains(prompt, want) {
		t.Fatalf("the earlier call is not in the qwen form:\n%s", prompt)
	}
}

func TestBuildResponseReadsClaudesOwnCallForm(t *testing.T) {
	tools := []model.ToolSpec{{Name: "os_read_file", Parameters: json.RawMessage(
		`{"type":"object","properties":{"path":{"type":"string"},"note":{"type":["string","null"]},"limit":{"type":"integer"},"tags":{"type":"array"}}}`)}}
	res := &cliResult{Result: "Continuing to birch.txt.\n\n\n<invoke name=\"os_read_file\">\n" +
		"<parameter name=\"path\">/tmp/trail/birch.txt</parameter>\n<parameter name=\"note\">7</parameter>\n" +
		"<parameter name=\"limit\">5</parameter>\n<parameter name=\"tags\">[\"a\", \"b\"]</parameter>\n</invoke>"}
	out, err := buildResponse(res, toolfmt.AdapterFor("qwen"), tools)
	if err != nil {
		t.Fatal(err)
	}
	if out.FinishReason != "tool_calls" || len(out.ToolCalls) != 1 || out.ToolCalls[0].Name != "os_read_file" {
		t.Fatalf("the call was not read: %+v", out)
	}
	var got map[string]any
	if err := json.Unmarshal(out.ToolCalls[0].Arguments, &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"path": "/tmp/trail/birch.txt", "note": "7", "limit": float64(5), "tags": []any{"a", "b"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("arguments = %v, want %v", got, want)
	}
	if out.Text != "Continuing to birch.txt." {
		t.Errorf("text = %q", out.Text)
	}
}

func TestBuildResponseClaudesFormEdges(t *testing.T) {
	tools := []model.ToolSpec{{Name: "fixture_ticket_get", Parameters: json.RawMessage(`{"type":"object","properties":{"ticket_id":{"type":"string"}}}`)}}
	res := &cliResult{Result: "<function_calls>\n<invoke name=\"fixture_ticket_get\">\n<parameter name=\"ticket_id\">T-203</parameter>\n</invoke>\n" +
		"<x:invoke name=\"fixture_ticket_get\">\n<x:parameter name=\"ticket_id\">T-204</x:parameter>\n</x:invoke>\n</function_calls>"}
	out, _ := buildResponse(res, toolfmt.AdapterFor("qwen"), tools)
	if len(out.ToolCalls) != 2 || out.ToolCalls[0].ID != "call_0" || out.ToolCalls[1].ID != "call_1" ||
		string(out.ToolCalls[1].Arguments) != `{"ticket_id":"T-204"}` || out.Text != "" {
		t.Fatalf("calls = %+v, text = %q", out.ToolCalls, out.Text)
	}

	prose := "To read a file you would write <invoke name=\"os_delete\"><parameter name=\"path\">/x</parameter></invoke>."
	out, _ = buildResponse(&cliResult{Result: prose}, toolfmt.AdapterFor("qwen"), tools)
	if len(out.ToolCalls) != 0 || out.FinishReason != "stop" || out.Text != prose {
		t.Fatalf("a call to a tool that was not offered was read: %+v", out)
	}
}

func TestClassifyCLIFailure(t *testing.T) {
	cases := []struct {
		stderr string
		want   error
	}{
		{"Claude usage limit reached. Your limit will reset at 6pm", model.ErrRateLimited},
		{"You've hit your weekly limit — try again at Tuesday 3am", model.ErrRateLimited},
		{"Credit balance too low", model.ErrInsufficientBalance},
		{"Not logged in. Please run /login", model.ErrInvalidRequest},
		{"segfault in flux capacitor", model.ErrInternal},
	}
	for _, c := range cases {
		got := classifyCLIFailure(c.stderr, "")
		if !errors.Is(got, c.want) {
			t.Errorf("classify(%q) = %v, want %v", c.stderr, got, c.want)
		}
	}
}

func TestClassifyCLIFailureReadsTheResultLine(t *testing.T) {
	stdout := `{"type":"system","subtype":"init","tools":["` + strings.Repeat("Tool\",\"", 200) + `Write"],"model":"mythos-5-2"}` + "\n" +
		`{"type":"result","subtype":"success","is_error":true,"api_error_status":404,"result":"There's an issue with the selected model (mythos-5-2). It may not exist or you may not have access to it."}` + "\n"
	got := classifyCLIFailure("", stdout)
	if !errors.Is(got, model.ErrInternal) || !strings.Contains(got.Error(), "issue with the selected model (mythos-5-2)") {
		t.Fatalf("the reason is not in the error: %v", got)
	}
	if strings.Contains(got.Error(), `"subtype":"init"`) {
		t.Fatalf("the init line is still what is reported: %v", got)
	}
	limit := `{"type":"system","subtype":"init"}` + "\n" + `{"type":"result","is_error":true,"result":"Claude usage limit reached"}`
	if got := classifyCLIFailure("", limit); !errors.Is(got, model.ErrRateLimited) {
		t.Fatalf("classify(limit in the result line) = %v, want rate limited", got)
	}
}

func TestScrubbedEnv(t *testing.T) {
	in := []string{
		"PATH=/usr/bin",
		"ANTHROPIC_API_KEY=sk-live-oops",
		"ANTHROPIC_BASE_URL=https://api.z.ai/api/anthropic",
		"ANTHROPIC_AUTH_TOKEN=tok",
		"TENANT_LOG=debug",
	}
	out := scrubbedEnv(in)
	joined := strings.Join(out, "\n")
	for _, banned := range []string{"ANTHROPIC_API_KEY", "ANTHROPIC_BASE_URL", "ANTHROPIC_AUTH_TOKEN"} {
		if strings.Contains(joined, banned) {
			t.Fatalf("%s survived scrub:\n%s", banned, joined)
		}
	}
	for _, kept := range []string{"PATH=/usr/bin", "TENANT_LOG=debug", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1"} {
		if !strings.Contains(joined, kept) {
			t.Fatalf("%s missing after scrub:\n%s", kept, joined)
		}
	}
}

func TestDiscoverBinaryExplicitPathMissing(t *testing.T) {
	_, err := discoverBinary(filepath.Join(t.TempDir(), "nope", "claude.exe"))
	if !errors.Is(err, model.ErrEndpointDown) {
		t.Fatalf("want ErrEndpointDown, got %v", err)
	}
}

func TestDiscoverBinaryExplicitPathFound(t *testing.T) {
	p := filepath.Join(t.TempDir(), "claude.exe")
	if err := os.WriteFile(p, []byte("stub"), 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := discoverBinary(p)
	if err != nil || got != p {
		t.Fatalf("discoverBinary(%q) = %q, %v", p, got, err)
	}
}

func TestVersionLess(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"2.1.221", "2.1.1000", true},
		{"2.1.1000", "2.1.221", false},
		{"2.1.221", "2.1.221", false},
		{"2.0.9", "2.1.0", true},
	}
	for _, c := range cases {
		if got := versionLess(c.a, c.b); got != c.want {
			t.Errorf("versionLess(%q,%q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}

func testLedger(t *testing.T, budget int64) *ledger {
	t.Helper()
	return &ledger{
		path:   filepath.Join(t.TempDir(), "usage.json"),
		budget: budget,
	}
}

func TestLedgerAccumulatesAndGuards(t *testing.T) {
	l := testLedger(t, 100)
	if l.overBudget() {
		t.Fatal("fresh ledger should not be over budget")
	}
	l.add(60)
	if l.overBudget() {
		t.Fatalf("60/100 should not trip the guard (spent=%d)", l.spent())
	}
	l.add(50)
	if !l.overBudget() {
		t.Fatalf("110/100 should trip the guard (spent=%d)", l.spent())
	}
}

func TestLedgerPrunesOldEntries(t *testing.T) {
	l := testLedger(t, 100)
	stale := ledgerFile{Entries: []ledgerEntry{
		{TS: time.Now().Add(-8 * 24 * time.Hour), Tokens: 999},
		{TS: time.Now().Add(-time.Hour), Tokens: 10},
	}}
	if err := l.save(stale); err != nil {
		t.Fatal(err)
	}
	if got := l.spent(); got != 10 {
		t.Fatalf("spent() = %d, want 10 (stale entry must not count)", got)
	}
	l.add(5)
	lf := l.load()
	if len(lf.Entries) != 2 {
		t.Fatalf("prune failed, entries = %+v", lf.Entries)
	}
}

func TestLedgerZeroBudgetNeverGuards(t *testing.T) {
	l := testLedger(t, 0)
	l.add(1 << 30)
	if l.overBudget() {
		t.Fatal("budget 0 means unlimited")
	}
}

func TestStreamJSON_ReportsInnerTools(t *testing.T) {
	stream := `{"type":"system","subtype":"init"}
{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t1","name":"Grep","input":{"pattern":"x"}}]}}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"3 matches","is_error":false}]}}
{"type":"result","subtype":"success","result":"done","num_turns":2}
`
	var got []string
	w := &lineWriter{fn: func(l []byte) {
		reportInnerTools(l, func(id, name, args string, done bool, result string, isErr bool) {
			got = append(got, fmt.Sprintf("%s|%s|%s|%v|%s|%v", id, name, args, done, result, isErr))
		})
	}}
	w.Write([]byte(stream[:50]))
	w.Write([]byte(stream[50:]))
	want := []string{`t1|Grep|{"pattern":"x"}|false||false`, `t1|||true|3 matches|false`}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("inner tools = %q, want %q", got, want)
	}
	res, err := parseResult(stream)
	if err != nil || res.Result != "done" || res.NumTurns != 2 {
		t.Fatalf("parseResult = %+v, %v", res, err)
	}
}

func TestParseInvokeCallsValuesHoldingTags(t *testing.T) {
	tools := []model.ToolSpec{
		{Name: "write", Parameters: json.RawMessage(`{"type":"object","properties":{"body":{"type":"string"},"n":{"type":"integer"}}}`)},
		{Name: "w", Parameters: json.RawMessage(`{"type":"object"}`)},
	}
	text := "first\n<invoke name=\"write\">\n<parameter name=\"body\">a </parameter> b</parameter>\n<parameter name='n'>2</parameter>\n</invoke>\n" +
		"<invoke name='write'><parameter name=\"body\">see <invoke name=\"w\"></invoke> here</parameter></invoke>" +
		"<invoke name=\"w\"></invoke> last"
	calls, rest := parseInvokeCalls(text, tools)
	want := []string{`write {"body":"a </parameter> b","n":2}`, `write {"body":"see <invoke name=\"w\"></invoke> here"}`, `w {}`}
	var got []string
	for _, c := range calls {
		var args map[string]any
		_ = json.Unmarshal(c.Arguments, &args)
		b := new(strings.Builder)
		enc := json.NewEncoder(b)
		enc.SetEscapeHTML(false)
		_ = enc.Encode(args)
		got = append(got, c.Name+" "+strings.TrimSpace(b.String()))
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("calls =\n%q\nwant\n%q", got, want)
	}
	if rest != "first\n\n last" {
		t.Errorf("rest = %q", rest)
	}
	open := `<invoke name="w"><parameter name="x">1</parameter>`
	if calls, rest := parseInvokeCalls(open, tools); len(calls) != 0 || rest != open {
		t.Errorf("an unclosed call was read: %+v, %q", calls, rest)
	}
}

func TestStringParamsAnyOf(t *testing.T) {
	tools := []model.ToolSpec{{Name: "t", Parameters: json.RawMessage(
		`{"type":"object","properties":{"a":{"anyOf":[{"type":"string"},{"type":"null"}]},"o":{"oneOf":[{"type":"integer"},{"type":["string","null"]}]},"i":{"anyOf":[{"type":"integer"},{"type":"null"}]}}}`)}}
	calls, _ := parseInvokeCalls(`<invoke name="t"><parameter name="a">123</parameter><parameter name="o">4</parameter><parameter name="i">5</parameter></invoke>`, tools)
	if len(calls) != 1 || string(calls[0].Arguments) != `{"a":"123","i":5,"o":"4"}` {
		t.Fatalf("calls = %+v", calls)
	}
}

func TestBuildResponseInvokeFallbackIsNarrow(t *testing.T) {
	tools := []model.ToolSpec{{Name: "w", Parameters: json.RawMessage(`{"type":"object"}`)}}
	invoke := `<invoke name="w"></invoke>`
	broken := "<tool_call>\n{\"arguments\": {}}\n</tool_call>\n" + invoke
	if _, err := toolfmt.AdapterFor("qwen").ParseToolCalls(broken); err == nil {
		t.Fatal("the qwen adapter no longer fails on a call with no name; pick another broken call")
	}
	for name, c := range map[string]struct {
		text  string
		tools []model.ToolSpec
	}{"parse error": {broken, tools}, "no tools": {invoke, nil}} {
		out, err := buildResponse(&cliResult{Result: c.text}, toolfmt.AdapterFor("qwen"), c.tools)
		if err != nil || len(out.ToolCalls) != 0 || out.FinishReason != "stop" {
			t.Errorf("%s: %+v, %v", name, out, err)
		}
	}
}

func TestPastCallBadArguments(t *testing.T) {
	got := pastCall(toolfmt.AdapterFor("qwen"), model.ToolCall{Name: "w", Arguments: json.RawMessage(`{"a":`)})
	if want := "<tool_call>\n{\"name\": \"w\", \"arguments\": {}}\n</tool_call>"; got != want {
		t.Errorf("pastCall = %q", got)
	}
}

func TestBuildPromptSaysResultsComeFromTenant(t *testing.T) {
	msgs := []model.Message{{Role: "system", Content: "You are Tenant's planner."}, {Role: "user", Content: "Add up the receipts."}}
	tools := []model.ToolSpec{{Name: "read_file", Description: "Read a file", Parameters: json.RawMessage(`{"type":"object"}`)}}
	with, _, err := buildPrompt(model.GenerateRequest{Messages: msgs, Tools: tools}, toolfmt.AdapterFor("qwen"))
	if err != nil {
		t.Fatal(err)
	}
	without, _, err := buildPrompt(model.GenerateRequest{Messages: msgs}, toolfmt.AdapterFor("qwen"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(with, "\n"+resultRule) || strings.Contains(without, resultRule) {
		t.Fatalf("the result rule should follow the calling rules only when tools are offered:\n--- with\n%s\n--- without\n%s", with, without)
	}
}

func TestStreamJSON_ReadsArgumentsWhereverTheCallPutsThem(t *testing.T) {
	tools := []model.ToolSpec{{Name: "os_python", Parameters: json.RawMessage(`{"type":"object","properties":{"code":{"type":"string"}},"required":["code"]}`)}}
	for payload, want := range map[string]string{
		`{"name": "os_python", "parameters": {"code": "print(1)"}}`:                      `{"code": "print(1)"}`,
		`{"name": "os_python", "arguments": {"code": "a"}, "parameters": {"code": "b"}}`: `{"code": "a"}`,
		`{"name": "os_python", "code": "print(1)"}`:                                      `{"code":"print(1)"}`,
		`{"name": "os_python", "code": "print(1)", "timeout": 5,}`:                       `{"code":"print(1)","timeout":5}`,
		`{"name": "os_python", "arguments": {}, "code": "print(1)"}`:                     `{}`,
		`{"name": "os_python"}`: `{}`,
	} {
		result, _ := json.Marshal("I'll compute it.\n<tool_call>\n" + payload + "\n</tool_call>")
		stream := `{"type":"system","subtype":"init"}` + "\n" +
			`{"type":"assistant","message":{"content":[{"type":"text","text":` + string(result) + `}]}}` + "\n" +
			`{"type":"result","subtype":"success","is_error":false,"result":` + string(result) + `,"num_turns":1,"usage":{}}` + "\n"
		res, err := parseResult(stream)
		if err != nil {
			t.Fatal(err)
		}
		out, err := buildResponse(res, toolfmt.AdapterFor("qwen"), tools)
		if err != nil || len(out.ToolCalls) != 1 || string(out.ToolCalls[0].Arguments) != want || out.Text != "I'll compute it." {
			t.Errorf("%s: %+v, %v; want arguments %s", payload, out, err, want)
		}
	}
}

func TestBuildPromptToolChoiceNoneKeepsTheSystemText(t *testing.T) {
	req := model.GenerateRequest{
		Messages: []model.Message{{Role: "system", Content: "rules"}, {Role: "user", Content: "hi"}},
		Tools:    []model.ToolSpec{{Name: "search", Description: "web search", Parameters: json.RawMessage(`{"type":"object"}`)}},
	}
	auto, _, err := buildPrompt(req, toolfmt.AdapterFor("qwen"))
	if err != nil {
		t.Fatal(err)
	}
	req.ToolChoice = model.ToolChoice{Mode: "none"}
	none, _, err := buildPrompt(req, toolfmt.AdapterFor("qwen"))
	if err != nil || none != auto || !strings.Contains(none, "search") {
		t.Errorf("the system text changed under none (err %v):\n%s\n%s", err, auto, none)
	}
}
