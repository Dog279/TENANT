package dashboard

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"tenant/internal/agent"
	"tenant/internal/memory/working"
	"tenant/internal/model"
)

func TestChatStream_TokensThenMarkdownFinal(t *testing.T) {
	cs := newChatStream()
	first := cs.patches(agent.Event{Kind: agent.EventToken, Text: "Hello **wor"})
	if len(first) != 1 || !strings.Contains(string(first[0]), "selector #chat-log") || !strings.Contains(string(first[0]), `id="chat-cur"`) || !strings.Contains(string(first[0]), "Hello **wor") {
		t.Fatalf("first token should append the streaming bubble: %q", first)
	}
	if more := cs.patches(agent.Event{Kind: agent.EventToken, Text: "ld**"}); more != nil {
		t.Fatalf("a later token should wait for the tick, got %q", more)
	}
	if p := string(cs.flush()); !strings.Contains(p, "Hello **world**") || strings.Contains(p, "selector") {
		t.Fatalf("the tick should morph #chat-cur with the text so far: %q", p)
	}
	if cs.flush() != nil {
		t.Fatal("nothing new, nothing sent")
	}
	fin := cs.patches(agent.Event{Kind: agent.EventFinal, Text: "Hello **world**\n\n- one\n- two"})
	if len(fin) != 1 {
		t.Fatalf("final patches = %d", len(fin))
	}
	got := string(fin[0])
	for _, want := range []string{"mode replace", "selector #chat-cur", `class="bubble md"`, "<strong>world</strong>", "<li>one</li>"} {
		if !strings.Contains(got, want) {
			t.Errorf("final answer missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, `id="chat-cur"`) {
		t.Error("the settled answer must not keep the streaming id")
	}
	if p := cs.patches(agent.Event{Kind: agent.EventToken, Text: "again"}); len(p) != 1 || !strings.Contains(string(p[0]), "mode append") {
		t.Fatalf("a new answer should append a new bubble: %q", p)
	}
}

func TestChatStream_FinalWithoutTokensAndTextBeforeTool(t *testing.T) {
	cs := newChatStream()
	if p := cs.patches(agent.Event{Kind: agent.EventFinal, Text: "done"}); len(p) != 1 || !strings.Contains(string(p[0]), "mode append") || !strings.Contains(string(p[0]), "done") {
		t.Fatalf("final without tokens: %q", p)
	}
	cs.patches(agent.Event{Kind: agent.EventToken, Text: "Let me look."})
	ps := cs.patches(agent.Event{Kind: agent.EventToolCall, Tool: "web_search", ToolCallID: "c1", Args: `{"q":"x"}`})
	if len(ps) != 2 || !strings.Contains(string(ps[0]), "mode replace") || !strings.Contains(string(ps[0]), "Let me look.") || !strings.Contains(string(ps[1]), `id="tool-`+cs.cardID("c1")+`"`) {
		t.Fatalf("text before a call should settle, then the card appends: %q", ps)
	}
}

func TestChatStream_ToolCardsSettleInPlace(t *testing.T) {
	cs := newChatStream()
	cs.patches(agent.Event{Kind: agent.EventTurnStart})
	c1 := cs.cardID("c1")
	call := string(cs.patches(agent.Event{Kind: agent.EventToolCall, Tool: "web_search", ToolCallID: "c1", Args: `{"q":"tenant docs"}`, TraceID: "tr1"})[0])
	for _, want := range []string{"mode append", `<details class="tool running" id="tool-` + c1 + `">`, "⚡ web_search", `pill run`, "running", `{&#34;q&#34;:&#34;tenant docs&#34;}`} {
		if !strings.Contains(call, want) {
			t.Errorf("running card missing %q in:\n%s", want, call)
		}
	}
	res := string(cs.patches(agent.Event{Kind: agent.EventToolResult, Tool: "web_search", ToolCallID: "c1", Result: "three results", Duration: 1200 * time.Millisecond, TraceID: "tr1"})[0])
	for _, want := range []string{`<details class="tool" id="tool-` + c1 + `"`, `pill ok`, "ok 1.2s", "three results", `href="/logs?`, "trace", "open in Logs"} {
		if !strings.Contains(res, want) {
			t.Errorf("settled card missing %q in:\n%s", want, res)
		}
	}
	if strings.Contains(res, "running") {
		t.Errorf("a settled card must drop the running mark:\n%s", res)
	}
	if strings.Contains(res, "selector") || strings.Contains(res, "mode ") {
		t.Errorf("a settled card morphs by id, no selector or mode: %s", res)
	}
	cs.patches(agent.Event{Kind: agent.EventToolCall, Tool: "os_exec", ToolCallID: "c2"})
	errCard := string(cs.patches(agent.Event{Kind: agent.EventToolResult, Tool: "os_exec", ToolCallID: "c2", Result: "blocked: needs your OK", IsErr: true})[0])
	if !strings.Contains(errCard, `id="tool-`+cs.cardID("c2")+`" open>`) || !strings.Contains(errCard, "pill err") || !strings.Contains(errCard, "blocked: needs your OK") {
		t.Errorf("failed call not open with its error:\n%s", errCard)
	}
	noID := string(cs.patches(agent.Event{Kind: agent.EventToolCall, Tool: "os_read"})[0])
	if !strings.Contains(noID, `id="tool-`+cs.cardID("n1")+`"`) {
		t.Fatalf("a call without an id should get one: %s", noID)
	}
	if got := string(cs.patches(agent.Event{Kind: agent.EventToolResult, Tool: "os_read", Result: "x"})[0]); !strings.Contains(got, `id="tool-`+cs.cardID("n1")+`"`) || strings.Contains(got, "mode append") {
		t.Errorf("the result should settle the card it matches by name: %s", got)
	}
	lost := cs.patches(agent.Event{Kind: agent.EventToolResult, Tool: "web_read", ToolCallID: "c7", Result: "page text"})
	if len(lost) != 2 || !strings.Contains(string(lost[1]), "4 tools") || !strings.Contains(string(lost[0]), "mode append") || !strings.Contains(string(lost[0]), "page text") {
		t.Errorf("a result without its call should still show: %q", lost)
	}
	cs.patches(agent.Event{Kind: agent.EventTurnStart})
	again := string(cs.patches(agent.Event{Kind: agent.EventToolCall, Tool: "web_search", ToolCallID: "c1"})[0])
	if strings.Contains(again, `id="tool-`+c1+`"`) || !strings.Contains(again, `id="tool-`+cs.cardID("c1")+`"`) {
		t.Errorf("a reused call id must not reuse the card id: %s", again)
	}
	if a, b := newChatStream().tag, newChatStream().tag; a == "" || a == b {
		t.Errorf("streams need distinct tags: %q %q", a, b)
	}
}

func TestChatStream_ToolCallsInARowFold(t *testing.T) {
	cs := newChatStream()
	cs.patches(agent.Event{Kind: agent.EventTurnStart})
	call := func(tool, id string) []string {
		var out []string
		for _, p := range cs.patches(agent.Event{Kind: agent.EventToolCall, Tool: tool, ToolCallID: id}) {
			out = append(out, string(p))
		}
		return out
	}
	done := func(tool, id string, failed bool) []string {
		var out []string
		for _, p := range cs.patches(agent.Event{Kind: agent.EventToolResult, Tool: tool, ToolCallID: id, Result: "r", IsErr: failed}) {
			out = append(out, string(p))
		}
		return out
	}
	run := "run-" + cs.tag + "-1"
	if c := run[0]; c < 'a' || c > 'z' {
		t.Fatalf("the run's id %q does not start with a letter: it is used in a selector", run)
	}

	first := call("os_read", "functions.os_read:0")
	if len(first) != 1 || !strings.Contains(first[0], "selector #chat-log") || !strings.Contains(first[0], `<div class="toolrun" id="`+run+`">`) ||
		!strings.Contains(first[0], `<details class="toolrun-fold one" id="`+run+`-fold">`) || !strings.Contains(first[0], `<div class="toolrun-body" id="`+run+`-body"><details class="tool running"`) {
		t.Fatalf("the first call of a run:\n%v", first)
	}
	if got := done("os_read", "functions.os_read:0", false); len(got) != 1 || strings.Contains(got[0], "selector") {
		t.Errorf("a run of one settles its card and draws no line: %v", got)
	}
	thought := string(cs.patches(agent.Event{Kind: agent.EventThought, Duration: 2 * time.Second})[0])
	if !strings.Contains(thought, "selector #"+run+"-body") || !strings.Contains(thought, "thought for 2s") {
		t.Errorf("a thought between two calls is not put in the run: %s", thought)
	}

	second := call("os_exec", "c2")
	if len(second) != 2 || !strings.Contains(second[0], "selector #"+run+"-body") || !strings.Contains(second[0], "mode append") ||
		!strings.Contains(second[1], `<details class="toolrun-fold" id="`+run+`-fold"><summary id="`+run+`-sum">2 tools <span class="pill run">os_exec running…</span></summary></details>`) {
		t.Fatalf("the second call does not fold the run:\n%v", second)
	}
	third := call("os_write", "c3")
	if len(third) != 2 || strings.Contains(third[1], "<details") || !strings.Contains(third[1], `<summary id="`+run+`-sum">3 tools`) {
		t.Errorf("a later call redraws more than the line (an opened run would close):\n%v", third)
	}
	done("os_exec", "c2", true)
	last := done("os_write", "c3", false)
	if len(last) != 2 || !strings.Contains(last[1], `<summary id="`+run+`-sum">Ran 3 tools <span class="pill err">1 failed</span></summary>`) {
		t.Errorf("the settled run's line:\n%v", last)
	}
	for _, p := range append(append(first, second...), third...) {
		if strings.Contains(p, "selector #tool-") || strings.Contains(p, "selector #functions") {
			t.Errorf("a selector holds a model's call id: %s", p)
		}
	}

	cs.patches(agent.Event{Kind: agent.EventToken, Text: "Done."})
	cs.patches(agent.Event{Kind: agent.EventFinal, Text: "Done."})
	if next := call("os_read", "c4"); len(next) != 1 || !strings.Contains(next[0], `id="run-`+cs.tag+`-2"`) || !strings.Contains(next[0], "selector #chat-log") {
		t.Errorf("a call after the agent spoke does not start a new run:\n%v", next)
	}
}

func TestTranscriptFoldsToolCallsInARow(t *testing.T) {
	tc := func(id string) model.ToolCall {
		return model.ToolCall{ID: id, Name: "os_read", Arguments: json.RawMessage(`{}`)}
	}
	s := New(Config{}, nil, &fakeTools{}, nil, nil, nil)
	s.SetTranscript(func() []working.Message {
		return []working.Message{
			{Role: "user", Content: "go"},
			{Role: "assistant", ToolCalls: []model.ToolCall{tc("a"), tc("b")}},
			{Role: "tool", ToolCallID: "a", Content: "ra"}, {Role: "tool", ToolCallID: "b", Content: "rb"},
			{Role: "assistant", ToolCalls: []model.ToolCall{tc("c")}},
			{Role: "tool", ToolCallID: "c", Content: "rc"},
			{Role: "assistant", Content: "Half way.", ToolCalls: []model.ToolCall{tc("d")}},
			{Role: "tool", ToolCallID: "d", Content: "rd"},
			{Role: "assistant", Content: "Done."},
		}
	})
	var page strings.Builder
	for _, h := range s.transcriptHTML(20) {
		page.WriteString(string(h))
	}
	got := page.String()
	if !strings.Contains(got, `<details class="toolrun-fold" id="h-run-1-fold"><summary id="h-run-1-sum">Ran 3 tools</summary></details>`) {
		t.Errorf("three calls in a row are not one closed run:\n%s", got)
	}
	if !strings.Contains(got, `<details class="toolrun-fold one" id="h-run-2-fold">`) || strings.Count(got, `class="toolrun"`) != 2 {
		t.Errorf("the call after the agent spoke is not a run of its own, of one:\n%s", got)
	}
	if strings.Index(got, "Half way.") < strings.Index(got, "h-run-1") || strings.Index(got, "Half way.") > strings.Index(got, "h-run-2") {
		t.Error("the agent's words are not between the two runs")
	}
}

func TestTranscriptMarksACallThatFailed(t *testing.T) {
	tc := func(id, name string) model.ToolCall {
		return model.ToolCall{ID: id, Name: name, Arguments: json.RawMessage(`{}`)}
	}
	s := New(Config{}, nil, &fakeTools{}, nil, nil, nil)
	s.SetTranscript(func() []working.Message {
		return []working.Message{
			{Role: "user", Content: "go"},
			{Role: "assistant", ToolCalls: []model.ToolCall{tc("denied", "desktop_front")}},
			{Role: "tool", ToolCallID: "denied", Content: "blocked: this wasn't approved", ToolError: true},
			{Role: "assistant", Content: "It was refused.", ToolCalls: []model.ToolCall{tc("a", "os_read"), tc("b", "os_read"), tc("c", "os_read")}},
			{Role: "tool", ToolCallID: "a", Content: "ra"},
			{Role: "tool", ToolCallID: "b", Content: "no such file", ToolError: true},
			{Role: "tool", ToolCallID: "c", Content: "rc"},
			{Role: "assistant", Content: "Done."},
			{Role: "tool", ToolCallID: "gone", Content: "timed out", ToolError: true},
		}
	})
	var page strings.Builder
	for _, h := range s.transcriptHTML(20) {
		page.WriteString(string(h))
	}
	got := page.String()
	label := func(id string) string {
		at := strings.Index(got, `id="tool-`+id+`"`)
		if at < 0 {
			t.Fatalf("no card for call %s:\n%s", id, got)
		}
		card := got[at:]
		card = card[:strings.Index(card, "</summary>")]
		switch {
		case strings.Contains(card, `<span class="pill err">error</span>`):
			return "error"
		case strings.Contains(card, `<span class="pill ok">ok</span>`):
			return "ok"
		}
		return card
	}
	for id, want := range map[string]string{"denied": "error", "a": "ok", "b": "error", "c": "ok", "gone": "error"} {
		if l := label(id); l != want {
			t.Errorf("call %s is marked %q after a reload, want %q", id, l, want)
		}
	}
	if !strings.Contains(got, `<details class="tool" id="tool-denied" open>`) {
		t.Errorf("the denied call's card is not open:\n%s", got)
	}
	if !strings.Contains(got, `Ran 3 tools <span class="pill err">1 failed</span>`) {
		t.Errorf("the run of three does not say that one failed:\n%s", got)
	}
}

func TestChatStream_ARunCountsAScriptsCallsAndNamesTheOneRunning(t *testing.T) {
	const script = "call_1"
	cs := newChatStream()
	send := func(kind agent.EventKind, tool, id string, failed bool) string {
		return string(bytes.Join(cs.patches(agent.Event{Kind: kind, Tool: tool, ToolCallID: id, IsErr: failed}), nil))
	}
	cs.patches(agent.Event{Kind: agent.EventTurnStart})
	send(agent.EventToolCall, "tool_script", script, false)
	if got := send(agent.EventToolCall, "os_read_file", script+".script-1", false); !strings.Contains(got, ">2 tools <span class=\"pill run\">os_read_file running…") {
		t.Errorf("while the read runs: %s", got)
	}
	if got := send(agent.EventToolResult, "os_read_file", script+".script-1", false); !strings.Contains(got, ">2 tools <span class=\"pill run\">tool_script running…") {
		t.Errorf("the read is done, so the script is what runs: %s", got)
	}
	if got := send(agent.EventToolResult, "wiki_search", script+".script-2", true); !strings.Contains(got, ">3 tools <span class=\"pill run\">tool_script running…</span> <span class=\"pill err\">1 failed") || !strings.Contains(got, "-body") {
		t.Errorf("a refused call is a card in the run and is counted: %s", got)
	}
	if got := send(agent.EventToolResult, "tool_script", script, false); !strings.Contains(got, ">Ran 3 tools <span class=\"pill err\">1 failed") {
		t.Errorf("the settled run: %s", got)
	}

	cs = newChatStream()
	send(agent.EventToolResult, "os_write_file", script+".script-1", false)
	for _, id := range []string{script + ".script-2", script + ".script-3"} {
		send(agent.EventToolCall, "os_write_file", id, false)
		send(agent.EventToolResult, "os_write_file", id, false)
	}
	if got := send(agent.EventToolResult, "tool_script", script, false); !strings.Contains(got, ">Ran 4 tools</summary>") {
		t.Errorf("a page opened while the script's first write waited counts the script and all three writes: %s", got)
	}
}

func TestChatStream_AStoppedTurnSettlesItsBubble(t *testing.T) {
	cs := newChatStream()
	send := func(kind agent.EventKind, text string) string {
		return string(bytes.Join(cs.patches(agent.Event{Kind: kind, Text: text, Duration: time.Second, Think: time.Second}), nil))
	}
	send(agent.EventTurnStart, "")
	send(agent.EventToken, "half an ans")
	send(agent.EventToken, "wer")
	end := send(agent.EventTurnEnd, "")
	settled, row := strings.Index(end, "half an answer"), strings.Index(end, "turn 1s")
	if !strings.Contains(end, "mode replace\ndata: selector #chat-cur") || settled < 0 || row < settled {
		t.Errorf("the stopped answer is not settled above the turn's row: %s", end)
	}
	if cs.flush() != nil {
		t.Error("the settled bubble is still streamed to")
	}
	send(agent.EventTurnStart, "")
	next := send(agent.EventToken, "second")
	if !strings.Contains(next, "mode append\ndata: selector #chat-log") || !strings.Contains(next, "second") || strings.Contains(next, "half") {
		t.Errorf("the next answer does not open its own bubble: %s", next)
	}
	if got := send(agent.EventFinal, "second answer"); !strings.Contains(got, "mode replace") || !strings.Contains(got, "second answer") {
		t.Errorf("the final answer: %s", got)
	}
	if got := send(agent.EventTurnEnd, ""); strings.Contains(got, "chat-cur") {
		t.Errorf("a turn that answered has nothing to settle: %s", got)
	}
}

func TestChatStream_AResultAloneIsCountedOnce(t *testing.T) {
	cs := newChatStream()
	send := func(kind agent.EventKind, tool, id string) string {
		return string(bytes.Join(cs.patches(agent.Event{Kind: kind, Tool: tool, ToolCallID: id}), nil))
	}
	send(agent.EventTurnStart, "", "")
	send(agent.EventToolResult, "wiki_search", "c1")
	if got := send(agent.EventToolResult, "wiki_search", "c1"); strings.Contains(got, "mode append") {
		t.Errorf("the same result again is a second card: %s", got)
	}
	send(agent.EventToolCall, "os_read_file", "c2")
	if got := send(agent.EventToolResult, "os_read_file", "c2"); !strings.Contains(got, ">Ran 2 tools</summary>") {
		t.Errorf("two calls, one of them seen by its result alone: %s", got)
	}
}

func TestChatStream_StartSweepsStaleLiveElements(t *testing.T) {
	sweep := newChatStream().start()
	if len(sweep) != 5 {
		t.Fatalf("sweep = %d patches", len(sweep))
	}
	for i, sel := range []string{"#chat-cur", "#chat-thinking", deadRuns, "details.tool.running", ".toolrun-fold .pill.run"} {
		if p := string(sweep[i]); !strings.Contains(p, "mode remove") || !strings.Contains(p, "selector "+sel) {
			t.Errorf("sweep %d = %q, want remove %s", i, p, sel)
		}
	}
	rec := openEvents(t, New(Config{}, nil, &fakeTools{}, nil, agent.NewBroker(0), nil), "/events")
	out := streamed(t, rec, "the opening sweep", func(s string) bool { return strings.Contains(s, "selector details.tool.running") }, nil)
	if strings.Index(out, "selector #chat-cur") > strings.Index(out, "selector details.tool.running") {
		t.Errorf("the sweep should open the stream:\n%s", out)
	}
	only := openEvents(t, New(Config{}, nil, &fakeTools{}, nil, agent.NewBroker(0), nil), "/events?only=approvals")
	if s := streamed(t, only, "the approvals snapshot", func(s string) bool { return strings.Contains(s, "approval-queue") }, nil); strings.Contains(s, "details.tool.running") {
		t.Error("the approvals-only stream must not touch the chat")
	}
}

func TestAnswerBubble_RawHTMLIsText(t *testing.T) {
	got := answerBubble("hi <script>alert(1)</script> [x](javascript:alert(1)) <b>bold</b>", "")
	for _, bad := range []string{"<script", "javascript:", "<b>"} {
		if strings.Contains(got, bad) {
			t.Errorf("%q reached the page:\n%s", bad, got)
		}
	}
	if !strings.Contains(got, "&lt;script&gt;") {
		t.Errorf("the tag should show as text:\n%s", got)
	}
}

func TestChatPage_ShowsTranscript(t *testing.T) {
	s := mustServer()
	s.SetTranscript(func() []working.Message {
		msgs := []working.Message{{Role: "system", Kind: "summary", Content: "earlier"}, {Role: "system", Kind: "summary", Content: "earlier too"}}
		for i := 0; i < 25; i++ {
			msgs = append(msgs, working.Message{Role: "user", Content: "question " + string(rune('A'+i))},
				working.Message{Role: "assistant", Content: "answer " + string(rune('A'+i))})
		}
		msgs = append(msgs,
			working.Message{Role: "user", Content: "back it up <i>now</i>"},
			working.Message{Role: "assistant", Content: "Checking.", ToolCalls: []model.ToolCall{{ID: "c9", Name: "os_exec", Arguments: json.RawMessage(`{"cmd":"tenant backup --help"}`)}}},
			working.Message{Role: "tool", ToolCallID: "c9", Content: "Usage: tenant backup"},
			working.Message{Role: "assistant", Content: "## Steps\n\n1. `tenant backup create`"},
			working.Message{Role: "tool", ToolCallID: "gone", Content: "a result whose call was compacted away"},
		)
		return msgs
	})
	rec := get(t, s, "/chat")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{"back it up &lt;i&gt;now&lt;/i&gt;", `class="bubble md"`, "<h2>Steps</h2>", "<code>tenant backup create</code>", `id="tool-c9"`, "Usage: tenant backup", "pill ok", "question Y", "question G", "a result whose call was compacted away"} {
		if !strings.Contains(body, want) {
			t.Errorf("chat page missing %q", want)
		}
	}
	if strings.Contains(body, "question F") || strings.Contains(body, "summarized") {
		t.Errorf("the page should show the last 20 exchanges only (F and the summary rows are older)")
	}
	s2 := mustServer()
	s2.SetTranscript(func() []working.Message {
		return []working.Message{{Role: "user", Content: "q"}, {Role: "system", Kind: "summary"}, {Role: "system", Kind: "summary"}, {Role: "assistant", Content: "a"}}
	})
	if b := get(t, s2, "/chat").Body.String(); strings.Count(b, "summarized to save room") != 1 {
		t.Errorf("summary rows = %d, want 1", strings.Count(b, "summarized to save room"))
	}
	if b := get(t, mustServer(), "/chat").Body.String(); strings.Contains(b, "conversation so far") || !strings.Contains(b, `<div id="activity-rail" class="rail-lines"></div>`) {
		t.Error("the page explains itself, or its activity rail does not start empty")
	}
}

func TestChatStream_AReconnectCountsWhatIsLeft(t *testing.T) {
	cs := newChatStream()
	last := ""
	send := func(kind agent.EventKind, id string, failed bool) string {
		out := string(bytes.Join(cs.live(agent.Event{Kind: kind, Tool: "web_read", ToolCallID: id, IsErr: failed}), nil))
		for line := range strings.Lines(out) {
			if v, ok := strings.CutPrefix(line, "id: "); ok {
				last = strings.TrimSpace(v)
			}
		}
		return out
	}
	again := func() string { return string(bytes.Join(recount(last), nil)) }
	send(agent.EventTurnStart, "", false)
	send(agent.EventToolCall, "1", false)
	if got := again(); got != "" {
		t.Errorf("the sweep removes a run with nothing finished, so there is nothing to count: %s", got)
	}
	send(agent.EventToolCall, "2", false)
	send(agent.EventToolResult, "1", false)
	if got := again(); !strings.Contains(got, `class="toolrun-fold one"`) || !strings.Contains(got, `id="run-`+cs.tag+`-1-fold"`) {
		t.Errorf("one card left: %s", got)
	}
	send(agent.EventToolResult, "2", true)
	send(agent.EventToolCall, "3", false)
	if got := again(); !strings.Contains(got, `id="run-`+cs.tag+`-1-sum">Ran 2 tools <span class="pill err">1 failed</span></summary>`) {
		t.Errorf("two cards left, one failed: %s", got)
	}
	send(agent.EventFinal, "", false)
	if send(agent.EventTurnEnd, "", false); last != "" {
		t.Errorf("the run is over and the page still names it: %q", last)
	}
	for _, bad := range []string{"", "x", "run-abcdefgh-1.2", `run-abcdefgh-1.2.0"><img>`, "run-ABCDEFGH-1.2.0"} {
		if got := recount(bad); got != nil {
			t.Errorf("recount(%q) = %q", bad, got)
		}
	}
}

func TestChatStream_AStoppedTurnWithOnlyWhitespaceLeavesNoBubble(t *testing.T) {
	cs := newChatStream()
	cs.patches(agent.Event{Kind: agent.EventToken, Text: "\n "})
	got := string(bytes.Join(cs.patches(agent.Event{Kind: agent.EventTurnEnd}), nil))
	if !strings.Contains(got, "mode remove\ndata: selector #chat-cur") || strings.Contains(got, "bubble") {
		t.Errorf("an empty bubble stays: %s", got)
	}
}

func TestTranscriptLeavesOutACallWithNoResult(t *testing.T) {
	s := mustServer()
	s.SetTranscript(func() []working.Message {
		return []working.Message{{Role: "user", Content: "q"},
			{Role: "assistant", ToolCalls: []model.ToolCall{{ID: "1", Name: "a"}, {ID: "2", Name: "b"}, {ID: "3", Name: "c"}}},
			{Role: "tool", ToolCallID: "1", Content: "x"}, {Role: "tool", ToolCallID: "2", Content: "y"}}
	})
	if b := get(t, s, "/chat").Body.String(); !strings.Contains(b, "Ran 2 tools") || strings.Contains(b, "running…") {
		t.Error("a call still running is on the page: the stream's sweep removes its card and leaves the count wrong")
	}
}
