package agent

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"tenant/internal/memory/archive"
	"tenant/internal/memory/working"
	"tenant/internal/model"
)

func TestCapToolResultForContext(t *testing.T) {
	big := strings.Repeat("x", 10_000)

	t.Run("disabled is a no-op (frontier path)", func(t *testing.T) {
		if got := capToolResultForContext(big, 0); got != big {
			t.Fatalf("cap=0 must be a no-op; got %d bytes, want %d", len(got), len(big))
		}
		if got := capToolResultForContext(big, -1); got != big {
			t.Fatalf("negative cap must be a no-op; got %d bytes", len(got))
		}
	})

	t.Run("under cap is unchanged", func(t *testing.T) {
		small := "short result"
		if got := capToolResultForContext(small, 2048); got != small {
			t.Fatalf("under-cap content must be unchanged; got %q", got)
		}
	})

	t.Run("over cap is truncated and marked", func(t *testing.T) {
		const maxTokens = 64
		got := capToolResultForContext(big, maxTokens)
		if len(got) >= len(big) {
			t.Fatalf("over-cap content must shrink: got %d bytes, input %d", len(got), len(big))
		}
		if !strings.Contains(got, "truncated") {
			t.Fatalf("truncated content must carry the marker; got %q", got)
		}
		head := got[:strings.Index(got, "\n…[truncated")]
		if maxChars := maxTokens * 4; len(head) > maxChars {
			t.Fatalf("kept body %d chars exceeds cap %d", len(head), maxChars)
		}
	})

	t.Run("never emits invalid UTF-8 at a rune boundary", func(t *testing.T) {
		multibyte := strings.Repeat("世", 5_000)
		got := capToolResultForContext(multibyte, 64)
		if !utf8.ValidString(got) {
			t.Fatalf("result must be valid UTF-8 after a mid-rune cut")
		}
	})
}

func TestFeedToolResult_CapsContextCopy(t *testing.T) {
	ws := working.New()
	a := &Agent{cfg: Config{Working: ws}}
	big := strings.Repeat("y", 10_000)

	a.feedToolResult(context.Background(), ToolCallResult{
		Call:   model.ToolCall{ID: "t1"},
		Result: big,
	}, 64, false)
	last := lastMsg(t, ws)
	if last.Role != "tool" {
		t.Fatalf("expected a tool message, got role %q", last.Role)
	}
	if len(last.Content) >= len(big) || !strings.Contains(last.Content, "truncated") {
		t.Fatalf("context copy must be capped+marked; got %d bytes, marker=%v",
			len(last.Content), strings.Contains(last.Content, "truncated"))
	}

	a.feedToolResult(context.Background(), ToolCallResult{
		Call:   model.ToolCall{ID: "t2"},
		Result: big,
	}, 0, false)
	if got := lastMsg(t, ws).Content; got != big {
		t.Fatalf("cap=0 must feed the full result; got %d bytes, want %d", len(got), len(big))
	}
}

func TestFeedToolResult_PreservesInfoFlowLabelsInWorkingEnvelope(t *testing.T) {
	ws := working.New()
	a := &Agent{cfg: Config{Working: ws}}
	labels := []model.InfoFlowLabel{{Sensitivity: model.SensitivitySensitive, Provenance: model.ProvenanceMemory}}
	a.feedToolResult(context.Background(), ToolCallResult{
		Call: model.ToolCall{ID: "sensitive"}, Result: "secret", Labels: labels,
	}, 0, false)
	meta := lastMsg(t, ws).Meta
	got, ok := meta["infoflow_labels"].([]model.InfoFlowLabel)
	if !ok || len(got) != 1 || got[0] != labels[0] {
		t.Fatalf("working result labels = %#v", meta["infoflow_labels"])
	}
}

func lastMsg(t *testing.T, ws *working.Set) working.Message {
	t.Helper()
	msgs := ws.Messages()
	if len(msgs) == 0 {
		t.Fatal("working set is empty")
	}
	return msgs[len(msgs)-1]
}

func capToolResultForContext(content string, maxTokens int) string {
	body, note := contextView(content, maxTokens, false, "")
	return body + note
}

func TestContextView_CutsOnACharacterBoundary(t *testing.T) {
	content := "a" + strings.Repeat("世", 100)
	cases := []struct {
		name, recallID, wantNote string
	}{
		{"readable", "call_3", "\n…[cut at the 2-token context cap: 7 of this result's 301 bytes shown. To read on: recall(call_id=\"call_3\", offset=7).]"},
		{"generic", "", "\n…[truncated: tool result exceeded the 2-token context cap (7 of this result's 301 bytes shown). Refine the query or request a specific section to see the rest.]"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			body, note := contextView(content, 2, false, c.recallID)
			if body != "a世世" {
				t.Fatalf("body = %q, want %q", body, "a世世")
			}
			if note != c.wantNote {
				t.Fatalf("note = %q\nwant   %q", note, c.wantNote)
			}
		})
	}
	big := strings.Repeat("y", infoFlowMaxResultBytes+1)
	if _, note := contextView(big, 0, true, "call_9"); !strings.Contains(note, `To read on: recall(call_id="call_9", offset=1048576).`) {
		t.Fatalf("sensitive readable note = %q", note)
	}
}

func TestFeedToolResult_ArchivesTheFullBody(t *testing.T) {
	ws := working.New()
	w := archive.NewWriter(t.TempDir())
	a := &Agent{cfg: Config{Working: ws, Archive: w, AgentID: "ag", SessionID: "s1"}}
	big := strings.Repeat("z", 10_000)
	shown := a.feedToolResult(context.Background(), ToolCallResult{
		Call: model.ToolCall{ID: "call_1"}, Result: big,
	}, 64, true)
	if len(shown) != 64*toolResultCharsPerToken {
		t.Fatalf("shown %d bytes, want %d", len(shown), 64*toolResultCharsPerToken)
	}
	if got := lastMsg(t, ws).Content; !strings.HasSuffix(got, `recall(call_id="call_1", offset=256).]`) {
		t.Fatalf("working copy note = %q", got[len(shown):])
	}
	var archived string
	for ev, err := range w.Reader().Stream(archive.Filter{AgentID: "ag"}) {
		if err != nil {
			t.Fatal(err)
		}
		if ev.ToolResult != nil && ev.ToolResult.CallID == "call_1" {
			archived = ev.ToolResult.Content
		}
	}
	if archived != big {
		t.Fatalf("archive holds %d bytes, want the full %d", len(archived), len(big))
	}
}

func TestPerReplyCallID(t *testing.T) {
	for id, want := range map[string]bool{
		"": true, "call_0": true, "call_12": true,
		"call_": false, "call_abc12": false, "call_9f8e7d": false, "toolu_01AbC": false, "chatcmpl-tool-3": false,
	} {
		if got := perReplyCallID(id); got != want {
			t.Errorf("perReplyCallID(%q) = %v, want %v", id, got, want)
		}
	}
}

func TestContextView_CutsOnALineWhenOneEndsNearTheLimit(t *testing.T) {
	var b strings.Builder
	for i := 1; i <= 100; i++ {
		fmt.Fprintf(&b, "line %04d\n", i)
	}
	lines := b.String()
	body, note := contextView(lines, 64, false, "call_ab12cd34_7")
	if body != lines[:250] || !strings.HasSuffix(body, "line 0025\n") {
		t.Fatalf("body ends %q, want it to end after line 25", body[len(body)-12:])
	}
	if want := "\n…[cut at the 64-token context cap: 250 of this result's 1000 bytes shown, through its line 25. To read on: recall(call_id=\"call_ab12cd34_7\", offset=250).]"; note != want {
		t.Fatalf("note = %q\nwant   %q", note, want)
	}
	if _, note := contextView(lines, 64, false, ""); note != "\n…[truncated: tool result exceeded the 64-token context cap (250 of this result's 1000 bytes shown, through its line 25). Refine the query or request a specific section to see the rest.]" {
		t.Fatalf("generic note = %q", note)
	}
	early := "ab\n" + strings.Repeat("x", 400)
	body, note = contextView(early, 64, false, "call_1")
	if len(body) != 256 || strings.Contains(note, "through line") {
		t.Fatalf("fallback cut %d bytes, note %q", len(body), note)
	}
	big := strings.Repeat("0123456\n", infoFlowMaxResultBytes/8+10)
	if _, note := contextView(big, 0, true, ""); !strings.Contains(note, fmt.Sprintf("(%d of this result's %d bytes shown, through its line %d)", infoFlowMaxResultBytes, len(big), infoFlowMaxResultBytes/8)) {
		t.Fatalf("sensitive note = %q", note)
	}
}

func TestContextViewSaysAFileGoesOnPastItsPage(t *testing.T) {
	rows := strings.Repeat("123456789\n", 100)
	for name, c := range map[string]struct {
		tail, want string
	}{
		"page":       {"…[read stopped before line 101; next_offset: 101]", "; the file goes on past this result at next_offset 101"},
		"long line":  {"\n…[line 101 is longer than one page; next_offset: 102]", "; the file goes on past this result at next_offset 102"},
		"sized page": {"…[read stopped before line 101; the file is 305780 bytes; next_offset: 101]", "; the file is 305780 bytes and goes on past this result at next_offset 101"},
		"sized line": {"\n…[line 101 is longer than one page; the file is 305780 bytes; next_offset: 102]", "; the file is 305780 bytes and goes on past this result at next_offset 102"},
		"whole":      {"", ""},
		"own note":   {"…[read stopped before line 2; the file is 9 bytes; next_offset: 900]\n…[the file ends here; the note above is the file's own text]", ""},
		"in text":    {"…[read stopped before line 101; next_offset: 101]\nlast\n", ""},
	} {
		content := rows + c.tail
		want := fmt.Sprintf("\n…[cut at the 64-token context cap: 250 of this result's %d bytes shown, through its line 25%s. To read on: recall(call_id=\"call_1\", offset=250).]", len(content), c.want)
		if _, note := contextView(content, 64, false, "call_1"); note != want {
			t.Errorf("%s: note = %q\nwant %q", name, note, want)
		}
	}
}
