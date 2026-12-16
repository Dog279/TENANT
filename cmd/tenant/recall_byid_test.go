package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"tenant/internal/agent"
	"tenant/internal/memory/archive"
	"tenant/internal/model"
)

// TestRecallByCallID covers TEN-170: recall(call_id) fetches the exact archived
// tool-result body by the id from a compaction elision marker.
func TestRecallByCallID(t *testing.T) {
	dir := t.TempDir()
	w := archive.NewWriter(dir)
	body := "THE BIG TOOL OUTPUT that compaction elided — line 1\nline 2\nline 3"
	if err := w.Append(archive.Event{
		Timestamp:  time.Now().UTC(),
		AgentID:    "main",
		SessionID:  "s1",
		Role:       "tool",
		ToolResult: &archive.ToolResult{CallID: "call-77", Content: body},
	}); err != nil {
		t.Fatalf("append: %v", err)
	}
	rt := &recallTool{archive: w.Reader(), agentID: "main"}
	call := func(args string) (string, bool, error) {
		return rt.Dispatch(context.Background(), model.ToolCall{Name: "recall", Arguments: json.RawMessage(args)})
	}

	// Hit: returns the full body, reference-framed.
	out, isErr, err := call(`{"call_id":"call-77"}`)
	if err != nil || isErr {
		t.Fatalf("recall hit errored: isErr=%v err=%v", isErr, err)
	}
	if !strings.Contains(out, "THE BIG TOOL OUTPUT") || !strings.Contains(out, "line 3") {
		t.Fatalf("recalled body missing:\n%s", out)
	}
	if !strings.Contains(out, "<recalled-memory>") || !strings.Contains(out, "call-77") {
		t.Errorf("output not reference-framed / id missing:\n%s", out)
	}

	// Miss: unknown id → helpful, non-error message.
	out2, isErr2, _ := call(`{"call_id":"does-not-exist"}`)
	if isErr2 || !strings.Contains(out2, "no archived tool result") {
		t.Fatalf("miss handling: isErr=%v out=%q", isErr2, out2)
	}

	// Empty id → caller error.
	_, isErr3, _ := call(`{"call_id":""}`)
	if !isErr3 {
		t.Error("empty call_id should be a caller error")
	}
}

// TestRecallToolSpecs: both memory_recall (query) and recall (call_id) are
// exposed and gated.
func TestRecallToolSpecs(t *testing.T) {
	specs := (&recallTool{}).Tools()
	byName := map[string]model.ToolSpec{}
	for _, s := range specs {
		byName[s.Name] = s
	}
	for _, name := range []string{"memory_recall", "recall"} {
		s, ok := byName[name]
		if !ok {
			t.Fatalf("tool %q not exposed", name)
		}
		if s.Gate != "recall" {
			t.Errorf("tool %q gate = %q, want recall", name, s.Gate)
		}
	}
}

// TestRecallByCallID_RangeReads covers TEN-686: starting from the offset a cut
// note gives and following each "read on" offset reassembles the archived
// result exactly, multi-byte text included; an offset past the end says so.
func TestRecallByCallID_RangeReads(t *testing.T) {
	dir := t.TempDir()
	w := archive.NewWriter(dir)
	full := "  " + strings.Repeat("héllo 世界 🙂 line\n", 3000) + "  " // spaces: offsets count untrimmed bytes
	if err := w.Append(archive.Event{
		Timestamp: time.Now().UTC(), AgentID: "main", SessionID: "s1", Role: "tool",
		ToolResult: &archive.ToolResult{CallID: "call_3", Content: full},
	}); err != nil {
		t.Fatal(err)
	}
	rt := &recallTool{archive: w.Reader(), agentID: "main"}
	ctx := agent.WithConversation(context.Background(), "s1")
	pages := 0
	read := func(args string) string {
		t.Helper()
		out, isErr, err := rt.Dispatch(ctx, model.ToolCall{Name: "recall", Arguments: json.RawMessage(args)})
		if err != nil || isErr {
			t.Fatalf("recall %s: isErr=%v err=%v out=%q", args, isErr, err, out)
		}
		// Each page is itself archived as a tool result, under its own id, as
		// the agent does; the next read must still find the original.
		pages++
		if err := w.Append(archive.Event{
			Timestamp: time.Now().UTC(), AgentID: "main", SessionID: "s1", Role: "tool",
			ToolResult: &archive.ToolResult{CallID: fmt.Sprintf("call_page_%d", pages), Content: out},
		}); err != nil {
			t.Fatal(err)
		}
		return out
	}
	// A cut note's offset is the bytes shown: here the cut ends after the last
	// newline in the 32768-byte limit's last eighth, as contextView cuts.
	cut := strings.LastIndexByte(full[:32768], '\n') + 1
	for _, limit := range []string{"", `,"limit":1001`, `,"limit":99999`} {
		got, offset := full[:cut], cut
		for i := 0; ; i++ {
			if i > len(full) {
				t.Fatalf("limit %q: never reached the end", limit)
			}
			out := read(fmt.Sprintf(`{"call_id":"call_3","offset":%d%s}`, offset, limit))
			lines := strings.SplitN(out, "\n", 3)
			rest := lines[2][:strings.LastIndex(lines[2], "\n[")]
			got += rest
			tail := out[strings.LastIndex(out, "\n["):]
			if strings.Contains(tail, "[End of tool result call_3") {
				break
			}
			if _, err := fmt.Sscanf(tail[strings.Index(tail, "offset=")+len("offset="):], "%d", &offset); err != nil {
				t.Fatalf("limit %q: no read-on offset in %q", limit, tail)
			}
		}
		if got != full {
			t.Fatalf("limit %q: reassembled %d bytes, want the original %d", limit, len(got), len(full))
		}
	}
	// A limit smaller than one character still reads that whole character.
	smile := strings.Index(full, "🙂")
	if out := read(fmt.Sprintf(`{"call_id":"call_3","offset":%d,"limit":1}`, smile)); !strings.Contains(out, "]\n🙂\n[") ||
		!strings.Contains(out, fmt.Sprintf("offset=%d)", smile+4)) {
		t.Fatalf("limit 1 at a 4-byte character: %q", out)
	}
	if out := read(fmt.Sprintf(`{"call_id":"call_3","offset":%d}`, len(full))); !strings.HasPrefix(out, "Nothing to read: offset") {
		t.Fatalf("offset at the end: %q", out)
	}
	// No offset and no limit: the old capped, trimmed view.
	if out := read(`{"call_id":"call_3"}`); strings.Contains(out, "To read on") || !strings.HasSuffix(out, "…") {
		t.Fatalf("default read changed: %q", out[len(out)-80:])
	}
}

// TestRecallByCallID_FindsTheCallingSession covers TEN-686: recall(call_id)
// reads the calling session's archive first and takes its newest match, so a
// result is found behind more than maxArchiveScan older events of other
// sessions, and another session's same id does not shadow it.
func TestRecallByCallID_FindsTheCallingSession(t *testing.T) {
	w := archive.NewWriterWithOptions(t.TempDir(), archive.WriterOptions{SyncInterval: 1 << 20})
	add := func(session, id, content string) {
		t.Helper()
		ev := archive.Event{Timestamp: time.Now().UTC(), AgentID: "main", SessionID: session, Role: "user", Content: content}
		if id != "" {
			ev.Role, ev.Content, ev.ToolResult = "tool", "", &archive.ToolResult{CallID: id, Content: content}
		}
		if err := w.Append(ev); err != nil {
			t.Fatal(err)
		}
	}
	add("a-old", "call_0", "OLD SESSION RESULT") // files are read in name order: a-old first
	for i := 0; i < maxArchiveScan; i++ {
		add("a-old", "", "filler")
	}
	add("z-cur", "call_0", "FIRST CURRENT RESULT")
	add("z-cur", "call_late", "ONLY IN THE CURRENT SESSION")
	add("z-cur", "call_0", "NEWEST CURRENT RESULT")
	rt := &recallTool{archive: w.Reader(), agentID: "main"}
	recall := func(ctx context.Context, id string) string {
		out, _, _ := rt.Dispatch(ctx, model.ToolCall{Name: "recall", Arguments: json.RawMessage(`{"call_id":"` + id + `"}`)})
		return out
	}
	cur := agent.WithConversation(context.Background(), "z-cur")
	if out := recall(cur, "call_late"); !strings.Contains(out, "ONLY IN THE CURRENT SESSION") {
		t.Fatalf("current session's result past the scan bound not found: %q", out)
	}
	if out := recall(context.Background(), "call_late"); !strings.Contains(out, "no archived tool result") {
		t.Fatalf("without the session the bounded scan should miss it: %q", out)
	}
	if out := recall(cur, "call_0"); !strings.Contains(out, "NEWEST CURRENT RESULT") {
		t.Fatalf("call_0 in the current session: %q, want its newest result", out)
	}
	if out := recall(context.Background(), "call_0"); !strings.Contains(out, "OLD SESSION RESULT") {
		t.Fatalf("no session: %q, want the agent-wide first match as before", out)
	}
}
