package archive

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func replayOf(t *testing.T, dir string, resultCap int) Replay {
	t.Helper()
	ix := NewSessionIndex(NewWriter(dir), "main")
	ix.SetResultCap(resultCap)
	got := listed(t, ix, 30)
	if len(got) != 1 {
		t.Fatalf("listed %+v, want one session", got)
	}
	return got[0].Replay
}

func TestReplay_CountsTheTextNotItsJSON(t *testing.T) {
	for name, text := range map[string]string{
		"plain":            "it is noon",
		"empty":            "",
		"quotes and lines": "a \"quoted\"\n\tline \\ and\r\nmore\x00\x1b\u007f",
		"escaped by Go":    strings.Repeat("<a href=\"x\">&amp;</a>\u2028\n", 400),
		"wide characters":  strings.Repeat("né 日本 😀 ", 9000),
		"bad UTF-8":        "a\xffb",
	} {
		t.Run(name, func(t *testing.T) {
			raw, err := json.Marshal(text)
			if err != nil {
				t.Fatal(err)
			}
			var back string
			if err := json.Unmarshal(raw, &back); err != nil {
				t.Fatal(err)
			}
			for _, limit := range []int{0, 1 << 20} {
				dir := t.TempDir()
				labelled := toolLine("s", text, sessionT0)
				labelled.ToolResult.Read = &ToolRead{Text: "not replayed"}
				labelled.Metadata = map[string]any{"images": "not replayed"}
				put(t, dir, said("s", "user", "hi", sessionT0), labelled)
				if got, want := replayOf(t, dir, limit).Bytes, len("userhi")+len("tool")+len(back); got != want {
					t.Errorf("limit %d: %d bytes, want %d", limit, got, want)
				}
			}
		})
	}
}

func TestReplay_ToolResultsUpToTheCap(t *testing.T) {
	dir := t.TempDir()
	call := said("s", "assistant", "", sessionT0)
	call.ToolCalls = []ToolCall{{ID: "c1", Name: "read", Arguments: json.RawMessage(`{"path":"a"}`)}}
	scripted := toolLine("s", strings.Repeat("z", 5000), sessionT0)
	scripted.ToolResult.CallID = "c1.script-1"
	put(t, dir, said("s", "user", "hi", sessionT0), call, toolLine("s", strings.Repeat("\n<", 100<<10), sessionT0),
		toolLine("s", "noon", sessionT0), scripted, said("s", "system", "stopped", sessionT0))
	named(t, dir, "s", "Home")
	want := Replay{Bytes: 6 + 25 + 16388 + 8, Since: 6 + 25 + 16388 + 8,
		Newest: []Replayed{{"user", 6}, {"assistant", 25}, {"tool", 16388}, {"tool", 8}}}
	if got := replayOf(t, dir, 16384); !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}

	ix := NewSessionIndex(NewWriter(dir), "main")
	ix.SetResultCap(16384)
	listed(t, ix, 30)
	path := PathFor(dir, sessionT0, "s")
	scan := ix.files[path].scan
	ix.SetResultCap(16384)
	if listed(t, ix, 30); ix.files[path].scan != scan {
		t.Error("the same cap made the file be read again")
	}
	ix.SetResultCap(8192)
	if got := listed(t, ix, 30)[0].Replay.Bytes; got != want.Bytes-8192 {
		t.Errorf("with half the cap: %d bytes, want %d", got, want.Bytes-8192)
	}
}

func TestReplay_TheNewestCountAndWhatCameAfterIt(t *testing.T) {
	counted := func(text string, tokens, month int) Event {
		e := said("s", "assistant", text, sessionT0.AddDate(0, month, 0))
		e.PromptTokens = tokens
		return e
	}
	user := func(text string, month int) Event { return said("s", "user", text, sessionT0.AddDate(0, month, 0)) }
	for name, c := range map[string]struct {
		events        []Event
		prompt, since int
	}{
		"none":                      {[]Event{user("hi", 0), counted("yes", 0, 0)}, 0, 18},
		"the last answer":           {[]Event{user("hi", 0), counted("yes", 900, 0)}, 900, 12},
		"the newer of two":          {[]Event{user("hi", 0), counted("yes", 900, 0), user("go", 0), counted("ok", 950, 0)}, 950, 11},
		"text after it":             {[]Event{user("hi", 0), counted("yes", 900, 0), user("go", 0), counted("ok", 0, 0)}, 900, 29},
		"in an older month":         {[]Event{user("hi", 0), counted("yes", 900, 0), user("go", 1)}, 900, 18},
		"in both months":            {[]Event{user("hi", 0), counted("yes", 900, 0), user("go", 1), counted("ok", 950, 1)}, 950, 11},
		"a number no model returns": {[]Event{user("hi", 0), counted("yes", MaxPromptTokens+1, 0)}, 0, 18},
		"a negative one":            {[]Event{user("hi", 0), counted("yes", -5, 0)}, 0, 18},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			put(t, dir, c.events...)
			if got := replayOf(t, dir, 0); got.Prompt != c.prompt || got.Since != c.since {
				t.Errorf("%d tokens and %d bytes since, want %d and %d", got.Prompt, got.Since, c.prompt, c.since)
			}
		})
	}
}

func TestReplay_KeepsOnlyTheNewestSizes(t *testing.T) {
	var a, b Replay
	for i := range 3*replayNewest + 5 {
		a.put("user", i)
		if len(a.Newest) > 2*replayNewest {
			t.Fatalf("%d sizes are kept", len(a.Newest))
		}
	}
	b.join(a)
	if n := len(b.Newest); n != replayNewest || b.Newest[n-1].Bytes != 4+3*replayNewest+4 || b.Newest[0].Bytes != 4+2*replayNewest+5 {
		t.Errorf("%d sizes from %+v to %+v", n, b.Newest[0], b.Newest[n-1])
	}
}

func BenchmarkScanSession(b *testing.B) {
	dir := b.TempDir()
	w := NewWriterWithOptions(dir, WriterOptions{SyncInterval: 1 << 30})
	text := strings.Repeat("func main() {\n\tfmt.Println(\"a < b\")\n}\n", 800)
	for i := range 700 {
		for _, e := range []Event{said("s", "user", fmt.Sprint("question ", i), sessionT0), toolLine("s", text, sessionT0), said("s", "assistant", "answer", sessionT0)} {
			if err := w.Append(e); err != nil {
				b.Fatal(err)
			}
		}
	}
	for b.Loop() {
		ix := NewSessionIndex(w, "main")
		ix.SetResultCap(32 << 10)
		if _, err := ix.List(30); err != nil {
			b.Fatal(err)
		}
	}
}
