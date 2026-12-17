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
		return rt.Dispatch(agent.WithCaller(context.Background(), "main"), model.ToolCall{Name: "recall", Arguments: json.RawMessage(args)})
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
	ctx := agent.WithConversation(agent.WithCaller(context.Background(), "main"), "s1")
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
	main := agent.WithCaller(context.Background(), "main")
	cur := agent.WithConversation(main, "z-cur")
	if out := recall(cur, "call_late"); !strings.Contains(out, "ONLY IN THE CURRENT SESSION") {
		t.Fatalf("current session's result past the scan bound not found: %q", out)
	}
	if out := recall(main, "call_late"); !strings.Contains(out, "no archived tool result") {
		t.Fatalf("without the session the bounded scan should miss it: %q", out)
	}
	if out := recall(cur, "call_0"); !strings.Contains(out, "NEWEST CURRENT RESULT") {
		t.Fatalf("call_0 in the current session: %q, want its newest result", out)
	}
	if out := recall(main, "call_0"); !strings.Contains(out, "OLD SESSION RESULT") {
		t.Fatalf("no session: %q, want the agent-wide first match as before", out)
	}
}

// TestRecallByCallID_BelongsToTheCaller covers TEN-686: the tool is built for
// the main agent, but a relay agent sharing it reads back its own session's
// results, never the main agent's archive; the main agent still reaches its
// own earlier sessions; and two sessions with the same id each get their own.
func TestRecallByCallID_BelongsToTheCaller(t *testing.T) {
	w := archive.NewWriter(t.TempDir())
	add := func(agentID, session, id, content string) {
		t.Helper()
		if err := w.Append(archive.Event{Timestamp: time.Now().UTC(), AgentID: agentID, SessionID: session, Role: "tool",
			ToolResult: &archive.ToolResult{CallID: id, Content: content}}); err != nil {
			t.Fatal(err)
		}
	}
	add("main", "m-old", "call_main", "MAIN EARLIER SESSION")
	add("main", "m-old", "call_0", "MAIN CALL_0")
	add("tenant-discord", "d-1", "call_0", "RELAY SESSION ONE")
	add("tenant-discord", "d-2", "call_0", "RELAY SESSION TWO")
	add("tenant-discord", "d-2", "call_cut", "RELAY CUT RESULT")
	rt := &recallTool{archive: w.Reader(), agentID: "main"}
	recall := func(caller, session, id string) string {
		t.Helper()
		ctx := agent.WithConversation(agent.WithCaller(context.Background(), caller), session)
		out, _, _ := rt.Dispatch(ctx, model.ToolCall{Name: "recall", Arguments: json.RawMessage(`{"call_id":"` + id + `"}`)})
		return out
	}
	for _, c := range []struct{ caller, session, id, want string }{
		{"tenant-discord", "d-2", "call_cut", "RELAY CUT RESULT"},         // a relay reads its own cut result
		{"tenant-discord", "d-2", "call_main", "no archived tool result"}, // only in the main agent's archive
		{"tenant-discord", "d-new", "call_0", "no archived tool result"},  // no fallback to other sessions for a relay
		{"tenant-discord", "d-1", "call_0", "RELAY SESSION ONE"},          // same id, each session its own
		{"tenant-discord", "d-2", "call_0", "RELAY SESSION TWO"},          //
		{"main", "m-new", "call_main", "MAIN EARLIER SESSION"},            // the main agent's earlier session
		{"main", "m-new", "call_0", "MAIN CALL_0"},                        // never the relay's
		{"", "d-2", "call_cut", "no archived tool result"},                // no caller, nothing
	} {
		if out := recall(c.caller, c.session, c.id); !strings.Contains(out, c.want) {
			t.Errorf("%s in %s recalls %s = %q, want %q", c.caller, c.session, c.id, out, c.want)
		}
	}
}

// TestRecallByCallID_FitsTheResultCap covers TEN-686: under the calling
// model's per-result cap (4,096 tokens, as a self-hosted vLLM server gets, and
// an explicit 1,000), recall(limit=32000) comes back whole with its read-on
// line, and back-to-back reads cover every byte once.
func TestRecallByCallID_FitsTheResultCap(t *testing.T) {
	w := archive.NewWriter(t.TempDir())
	full := strings.Repeat("héllo 世界 🙂 line\n", 6000)
	if err := w.Append(archive.Event{Timestamp: time.Now().UTC(), AgentID: "main", SessionID: "s1", Role: "tool",
		ToolResult: &archive.ToolResult{CallID: "call_9", Content: full}}); err != nil {
		t.Fatal(err)
	}
	rt := &recallTool{archive: w.Reader(), agentID: "main"}
	for _, capTokens := range []int{4096, 1000} {
		ctx := agent.WithResultCap(agent.WithConversation(agent.WithCaller(context.Background(), "main"), "s1"), capTokens)
		room := agent.ResultRoom(ctx, true)
		if room != capTokens*4 {
			t.Fatalf("cap %d: room %d", capTokens, room)
		}
		var got strings.Builder
		for offset := 0; ; {
			out, isErr, err := rt.Dispatch(ctx, model.ToolCall{Name: "recall",
				Arguments: json.RawMessage(fmt.Sprintf(`{"call_id":"call_9","offset":%d,"limit":32000}`, offset))})
			if err != nil || isErr {
				t.Fatalf("cap %d offset %d: %v %v %q", capTokens, offset, isErr, err, out)
			}
			if len(out) > room {
				t.Fatalf("cap %d offset %d: %d bytes, over the %d the model sees whole", capTokens, offset, len(out), room)
			}
			lines := strings.SplitN(out, "\n", 3)
			body := lines[2][:strings.LastIndex(lines[2], "\n[")]
			var start, end int
			if _, err := fmt.Sscanf(lines[1][strings.Index(lines[1], "bytes "):], "bytes %d to %d", &start, &end); err != nil || start != offset {
				t.Fatalf("cap %d: header %q starts at %d, want %d (%v)", capTokens, lines[1], start, offset, err)
			}
			got.WriteString(body)
			if strings.Contains(out, "[End of tool result call_9") {
				break
			}
			if !strings.Contains(out, fmt.Sprintf("To read on: recall(call_id=\"call_9\", offset=%d).]\n</recalled-memory>", end)) {
				t.Fatalf("cap %d: no read-on line at %d: %q", capTokens, end, out[len(out)-120:])
			}
			offset = end
		}
		if got.String() != full {
			t.Fatalf("cap %d: reassembled %d bytes, want %d", capTokens, got.Len(), len(full))
		}
		// The plain read (no offset or limit) fits too.
		out, _, _ := rt.Dispatch(ctx, model.ToolCall{Name: "recall", Arguments: json.RawMessage(`{"call_id":"call_9"}`)})
		if len(out) > room {
			t.Fatalf("cap %d: plain read %d bytes, over %d", capTokens, len(out), room)
		}
	}
}
