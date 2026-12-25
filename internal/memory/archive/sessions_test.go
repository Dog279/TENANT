package archive

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

var sessionT0 = time.Date(2026, 5, 16, 12, 0, 0, 0, time.UTC)

func said(session, role, content string, at time.Time) Event {
	return Event{Timestamp: at, AgentID: "main", SessionID: session, Origin: OriginOperator, Role: role, Content: content}
}

func toolLine(session, content string, at time.Time) Event {
	e := said(session, "tool", "", at)
	e.ToolResult = &ToolResult{CallID: "c1", Content: content}
	return e
}

func nudge(session, content string, at time.Time) Event {
	e := said(session, "user", content, at)
	e.Metadata = map[string]any{"kind": "judge_nudge"}
	return e
}

func put(t *testing.T, dir string, events ...Event) {
	t.Helper()
	w := NewWriterWithOptions(dir, WriterOptions{SyncInterval: 1000})
	for _, e := range events {
		if err := w.Append(e); err != nil {
			t.Fatal(err)
		}
	}
}

func appendRaw(t *testing.T, path, text string) {
	t.Helper()
	old, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(old, text...), 0o600); err != nil {
		t.Fatal(err)
	}
}

func lineBytes(t *testing.T, events ...Event) int64 {
	t.Helper()
	var n int64
	for _, e := range events {
		b, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		n += int64(len(b)) + 1
	}
	return n
}

func listed(t *testing.T, ix *SessionIndex, limit int) []SessionInfo {
	t.Helper()
	got, err := ix.List(limit)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func only(t *testing.T, dir string) SessionInfo {
	t.Helper()
	got := listed(t, NewSessionIndex(NewWriter(dir), "main"), 30)
	if len(got) != 1 {
		t.Fatalf("listed %+v, want one session", got)
	}
	return got[0]
}

func wantIDs(t *testing.T, got []SessionInfo, want ...string) {
	t.Helper()
	var ids []string
	for _, s := range got {
		ids = append(ids, s.ID)
	}
	if !slices.Equal(ids, want) {
		t.Fatalf("sessions = %v, want %v", ids, want)
	}
}

func TestSessions_NewestFirstAcrossMonths(t *testing.T) {
	dir := t.TempDir()
	day := 24 * time.Hour
	put(t, dir,
		said("april", "user", "a", sessionT0.Add(-30*day)),
		said("may_b", "user", "b", sessionT0.Add(time.Hour)),
		said("may_a", "user", "c", sessionT0),
		said("june_a", "user", "d", sessionT0.Add(30*day)),
		said("june_z", "user", "e", sessionT0.Add(29*day)),
		said("june_z", "assistant", "f", sessionT0.Add(31*day)),
	)
	ix := NewSessionIndex(NewWriter(dir), "main")
	wantIDs(t, listed(t, ix, 30), "june_z", "june_a", "may_b", "may_a", "april")

	ix = NewSessionIndex(NewWriter(dir), "main")
	wantIDs(t, listed(t, ix, 2), "june_z", "june_a")
	for p := range ix.files {
		if filepath.Base(filepath.Dir(p)) != "2026-06" {
			t.Errorf("List(2) read %s", p)
		}
	}
	wantIDs(t, listed(t, ix, 0))
}

func TestSessions_OnlyThisAgentsOwn(t *testing.T) {
	dir := t.TempDir()
	mk := func(id, agent, origin string, min int) Event {
		e := said(id, "user", id, sessionT0.Add(time.Duration(min)*time.Minute))
		e.AgentID, e.Origin = agent, origin
		return e
	}
	put(t, dir,
		mk("discord", "tenant-discord", OriginRelay, 1),
		mk("helper", "researcher", OriginSubAgent, 2),
		mk("relayed", "main", OriginRelay, 3),
		mk("mine", "main", OriginOperator, 4),
		mk("old", "main", "", 5),
		mk("old", "main", "", 6),
		mk("old", "main", "", 7),
	)
	got := listed(t, NewSessionIndex(NewWriter(dir), "main"), 30)
	wantIDs(t, got, "old", "mine")
	if got[0].Messages != 3 || got[0].Title != "old" {
		t.Errorf("a session from before the origin = %+v", got[0])
	}
}

func TestSessions_AnOldFileWithSeveralConversationsIsOneEntry(t *testing.T) {
	dir := t.TempDir()
	for i, text := range []string{"first talk", "second talk", "third talk"} {
		e := said("old", "user", text, sessionT0.Add(time.Duration(i)*time.Hour))
		e.Origin = ""
		put(t, dir, e)
	}
	if got := only(t, dir); got.Title != "first talk" || got.Messages != 3 {
		t.Errorf("got %+v", got)
	}
}

func TestSessions_LastUsedIsTheLastLineNotTheFileTime(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, said("old", "user", "a", sessionT0), said("new", "user", "b", sessionT0.Add(time.Hour)))
	now := time.Now().Add(time.Hour)
	if err := os.Chtimes(PathFor(dir, sessionT0, "old"), now, now); err != nil {
		t.Fatal(err)
	}
	got := listed(t, NewSessionIndex(NewWriter(dir), "main"), 30)
	wantIDs(t, got, "new", "old")
	if !got[1].LastUsed.Equal(sessionT0) {
		t.Errorf("last used = %v, want %v", got[1].LastUsed, sessionT0)
	}
}

func TestSessions_OneEntryForASessionInSeveralMonths(t *testing.T) {
	dir := t.TempDir()
	last := sessionT0.AddDate(0, 2, 0)
	events := []Event{
		said("s", "user", "the first", sessionT0),
		said("s", "assistant", "yes", sessionT0.AddDate(0, 1, 0)),
		said("s", "user", "the last", last),
	}
	put(t, dir, events...)
	got := only(t, dir)
	want := SessionInfo{ID: "s", Title: "the first", LastUsed: last, Messages: 3, Tokens: int(lineBytes(t, events...) / 4), TitleDue: true}
	if got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestSessions_TitleIsTheStartOfTheFirstMessage(t *testing.T) {
	form := said("s", "user", "Answer: blue", sessionT0)
	form.Metadata = map[string]any{"kind": "form"}
	for name, c := range map[string]struct {
		events []Event
		want   string
	}{
		"white space": {[]Event{said("s", "user", "  one\n\ttwo\r\n three ", sessionT0)}, "one two three"},
		"80 stay":     {[]Event{said("s", "user", strings.Repeat("é", 80), sessionT0)}, strings.Repeat("é", 80)},
		"81 are cut":  {[]Event{said("s", "user", strings.Repeat("é", 81), sessionT0)}, strings.Repeat("é", 79) + "…"},
		"cut inside a character": {
			[]Event{said("s", "user", "x"+strings.Repeat(" ", 1022)+"é", sessionT0)}, "x"},
		"nudge first": {[]Event{nudge("s", "go on", sessionT0), said("s", "user", "mine", sessionT0)}, "mine"},
		"form answer": {[]Event{form}, "Answer: blue"},
		"image":       {[]Event{said("s", "user", "(image)", sessionT0)}, "(image)"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			put(t, dir, c.events...)
			got := only(t, dir).Title
			if got != c.want || !utf8.ValidString(got) {
				t.Errorf("title = %q, want %q", got, c.want)
			}
		})
	}
}

func TestSessions_CountsWhatTheChatShows(t *testing.T) {
	dir := t.TempDir()
	call := said("s", "assistant", " \n", sessionT0)
	call.ToolCalls = []ToolCall{{ID: "c1", Name: "now"}}
	put(t, dir,
		said("s", "user", "hello", sessionT0),
		call,
		toolLine("s", "noon", sessionT0),
		said("s", "user", "and a mid-task message", sessionT0),
		nudge("s", "go on", sessionT0),
		said("s", "system", "interrupted", sessionT0),
		said("s", "assistant", "It is noon.", sessionT0),
	)
	if got := only(t, dir).Messages; got != 3 {
		t.Errorf("messages = %d, want 3", got)
	}
}

func TestSessions_SizeCountsAToolResultOnceUpToTheCap(t *testing.T) {
	big := strings.Repeat("x", 200<<10)
	dir := t.TempDir()
	user, small := said("s", "user", big, sessionT0), toolLine("s", "noon", sessionT0)
	put(t, dir, user, toolLine("s", big, sessionT0), small)
	want := int((lineBytes(t, user, small) + sessionResultCap) / 4)
	if got := only(t, dir).Tokens; got != want {
		t.Errorf("tokens = %d, want %d", got, want)
	}
}

func TestSessions_LongAndTornLastLines(t *testing.T) {
	last := sessionT0.Add(time.Hour)
	for name, size := range map[string]int{"second window": 20 << 10, "third window": 200 << 10} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			put(t, dir, said("s", "user", "hi", sessionT0), said("s", "assistant", strings.Repeat("x", size), last))
			if got := only(t, dir).LastUsed; !got.Equal(last) {
				t.Errorf("last used = %v, want %v", got, last)
			}
		})
	}
	t.Run("torn", func(t *testing.T) {
		dir := t.TempDir()
		put(t, dir, said("s", "user", "hi", sessionT0), said("s", "assistant", "yes", last))
		appendRaw(t, PathFor(dir, sessionT0, "s"), `{"ts":"2026-05-20T00:00:00Z","agent_id":"main","session_id":"s","role":"user"`)
		got := only(t, dir)
		if !got.LastUsed.Equal(last) || got.Messages != 2 {
			t.Errorf("got %+v, want the last complete line at %v and 2 messages", got, last)
		}
	})
	for name, raw := range map[string]string{
		"over the limit": `{"x":"` + strings.Repeat("x", sessionLineMax) + "\"}\n",
		"plain text":     "not an event\n",
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			june := sessionT0.AddDate(0, 1, 0)
			put(t, dir,
				said("gone", "user", "hi", sessionT0),
				said("s", "user", "in may", sessionT0),
				said("s", "user", "in june", june))
			appendRaw(t, PathFor(dir, sessionT0, "gone"), raw)
			appendRaw(t, PathFor(dir, june, "s"), raw)
			got := only(t, dir)
			if got.ID != "s" || got.Messages != 1 || !got.LastUsed.Equal(sessionT0) {
				t.Errorf("got %+v, want the older month's file to stand for the session", got)
			}
		})
	}
}

func TestSessions_ALineOverTheLimitDoesNotEndTheFile(t *testing.T) {
	dir := t.TempDir()
	first, after := said("s", "user", "hi", sessionT0), said("s", "user", "still here", sessionT0)
	put(t, dir, first, toolLine("s", strings.Repeat("x", sessionLineMax+1), sessionT0), after)
	got := only(t, dir)
	if want := int((lineBytes(t, first, after) + sessionResultCap) / 4); got.Messages != 2 || got.Tokens != want {
		t.Errorf("got %+v, want 2 messages and %d tokens", got, want)
	}
	put(t, dir, said("s", "user", strings.Repeat("y", sessionLineMax+1), sessionT0), after)
	if got := only(t, dir).Messages; got != 3 {
		t.Errorf("messages = %d, want 3: the over-long one is dropped", got)
	}
	named(t, dir, "s", "Home")
	if got := only(t, dir); got.Title != "Home" || got.Messages != 3 {
		t.Errorf("got %+v, want the name given after the over-long line", got)
	}
}

func TestSessions_OtherAgentsLinesInTheSameFile(t *testing.T) {
	dir := t.TempDir()
	theirs := said("s", "user", "from the relay", sessionT0)
	theirs.AgentID, theirs.Origin = "tenant-discord", ""
	mine := said("s", "user", "from me", sessionT0.Add(time.Minute))
	put(t, dir, theirs, mine)
	want := SessionInfo{ID: "s", Title: "from me", LastUsed: mine.Timestamp, Messages: 1, Tokens: int(lineBytes(t, mine) / 4), TitleDue: true}
	if got := only(t, dir); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestSessions_NothingToShowIsNotListed(t *testing.T) {
	later := sessionT0.Add(time.Hour)
	for name, events := range map[string][]Event{
		"tools and records": {toolLine("empty", "noon", later), said("empty", "system", "x", later)},
		"answers only":      {said("empty", "assistant", "an answer", later)},
		"a nudge only":      {nudge("empty", "go on", later), said("empty", "assistant", "an answer", later)},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			put(t, dir, said("real", "user", "hi", sessionT0))
			put(t, dir, events...)
			wantIDs(t, listed(t, NewSessionIndex(NewWriter(dir), "main"), 1), "real")
		})
	}
}

func TestSessions_SkipsWhatIsNotASessionFile(t *testing.T) {
	dir := t.TempDir()
	wantIDs(t, listed(t, NewSessionIndex(NewWriter(dir), "main"), 30))

	put(t, dir, said("real", "user", "hi", sessionT0))
	real := PathFor(dir, sessionT0, "real")
	good, err := os.ReadFile(real)
	if err != nil {
		t.Fatal(err)
	}
	month := filepath.Dir(real)
	for _, name := range []string{
		"notes.txt", "a.jsonl.privacy.tmp", "a b.jsonl", "_unknown.jsonl",
		strings.Repeat("n", 200) + ".jsonl", filepath.Join("..", "misc", "other.jsonl"),
	} {
		appendRaw(t, filepath.Join(month, name), string(good))
	}
	appendRaw(t, filepath.Join(month, "empty.jsonl"), "")
	appendRaw(t, filepath.Join(month, "unfinished.jsonl"), strings.TrimSuffix(string(good), "\n"))
	if err := os.Mkdir(filepath.Join(month, "x.jsonl"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, filepath.Join(month, "link.jsonl")); err != nil {
		t.Logf("no link on this system: %v", err)
	}
	got := listed(t, NewSessionIndex(NewWriter(dir), "main"), 30)
	wantIDs(t, got, "real")
	if !ValidSessionID(got[0].ID) {
		t.Errorf("listed id %q is not a session id", got[0].ID)
	}
}

func TestSessions_ReadsAFileOncePerVersion(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, said("s", "user", "hi", sessionT0), said("gone", "user", "bye", sessionT0))
	path, gone := PathFor(dir, sessionT0, "s"), PathFor(dir, sessionT0, "gone")
	ix := NewSessionIndex(NewWriter(dir), "main")
	listed(t, ix, 30)
	first := ix.files[path].scan
	if first == nil || ix.files[gone] == nil {
		t.Fatal("a listed file is not in the cache")
	}
	listed(t, ix, 30)
	if ix.files[path].scan != first {
		t.Error("an unchanged file was read again")
	}
	put(t, dir, said("s", "user", "more", sessionT0))
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	got := listed(t, ix, 30)
	wantIDs(t, got, "s")
	if ix.files[path].scan == first || got[0].Messages != 2 {
		t.Errorf("a file that grew was not read again: %+v", got[0])
	}
	if ix.files[gone] != nil {
		t.Error("a removed file stayed in the cache")
	}
}

type brokenReader struct{}

func (brokenReader) Read([]byte) (int, error) { return 0, os.ErrPermission }

func TestScanSession_ReturnsAReadError(t *testing.T) {
	line, err := json.Marshal(said("s", "user", "hi", sessionT0))
	if err != nil {
		t.Fatal(err)
	}
	r := io.MultiReader(bytes.NewReader(append(line, '\n')), brokenReader{})
	if err := scanSession(r, "main", &sessionScan{}); err == nil {
		t.Error("a read error was taken for the end of the file")
	}
}

func TestPeekLine(t *testing.T) {
	written := func(e Event) string {
		b, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	traced := said("s", "user", "hi", sessionT0)
	traced.TraceID = "t1"
	plain := said("s", "user", "hi", sessionT0)
	plain.Origin = ""
	long := said("s", "user", strings.Repeat("é", 1000), sessionT0)
	const head = `{"ts":"2026-05-16T12:00:00Z","agent_id":"main","session_id":"s",`
	for name, c := range map[string]struct {
		line         string
		peek, headOK bool
		origin       string
	}{
		"with a trace id":            {written(traced), true, true, OriginOperator},
		"without origin or trace id": {written(plain), true, true, ""},
		"cut inside content":         {written(long), true, true, OriginOperator},
		"role after a long content":  {head + `"content":"` + strings.Repeat("x", 600) + `","role":"user"}`, false, true, ""},
		"not JSON":                   {"hello", false, false, ""},
		"no time":                    {`{"agent_id":"main","role":"user"}`, false, false, ""},
		"origin after role":          {head + `"role":"user","origin":"relay","content":"hi"}`, false, true, OriginRelay},
		"agent after role":           {`{"ts":"2026-05-16T12:00:00Z","role":"user","agent_id":"main","content":"hi"}`, false, true, ""},
		"nothing after role":         {head + `"role":"user"}`, true, true, ""},
		"cut after role":             {head + `"role":"user"` + strings.Repeat(" ", 600) + `,"origin":"relay"}`, false, true, OriginRelay},
		"an object before role":      {head + `"meta":{"role":"tool"},"role":"user"}`, false, true, ""},
	} {
		t.Run(name, func(t *testing.T) {
			line := []byte(c.line)
			if _, ok := peekLine(line[:min(len(line), sessionPeek)]); ok != c.peek {
				t.Errorf("peekLine ok = %v, want %v", ok, c.peek)
			}
			h, ok := headOf(line)
			if ok != c.headOK {
				t.Fatalf("headOf ok = %v, want %v", ok, c.headOK)
			}
			want := lineHead{ts: sessionT0, agentID: "main", origin: c.origin, role: "user"}
			if ok && h != want {
				t.Errorf("headOf = %+v, want %+v", h, want)
			}
		})
	}
}

func named(t *testing.T, dir, id, title string) {
	t.Helper()
	if err := NewSessionIndex(NewWriter(dir), "main").Rename(id, title); err != nil {
		t.Fatal(err)
	}
}

func archiveSizes(t *testing.T, dir string) map[string]int64 {
	t.Helper()
	out := map[string]int64{}
	err := filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := e.Info()
		if err != nil {
			return err
		}
		if e.IsDir() {
			out[p] = -1
			return nil
		}
		out[p] = info.Size()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func stored(t *testing.T, dir, id string) []Event {
	t.Helper()
	var out []Event
	for e, err := range NewReader(dir).Stream(Filter{SessionID: id}) {
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, e)
	}
	return out
}

func TestSessions_ListAndRenameTogether(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, said("a", "user", "hi", sessionT0), said("b", "user", "hi", sessionT0))
	ix := NewSessionIndex(NewWriter(dir), "main")
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			if err := ix.Rename("a", fmt.Sprintf("name %d", i)); err != nil {
				t.Error(err)
			}
		})
		wg.Go(func() {
			if got, err := ix.List(30); err != nil || len(got) != 2 {
				t.Errorf("List = %+v, %v", got, err)
			}
		})
	}
	wg.Wait()
	if got := len(stored(t, dir, "a")); got != 9 {
		t.Errorf("%d lines, want the message and 8 names", got)
	}
	if got := listed(t, ix, 30)[0]; got.ID != "a" || !strings.HasPrefix(got.Title, "name ") {
		t.Errorf("got %+v, want a name", got)
	}
}

func TestSessionRename_ShowsAndSurvivesANewIndex(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, said("s", "user", "the first message", sessionT0))
	ix := NewSessionIndex(NewWriter(dir), "main")
	listed(t, ix, 30)
	if err := ix.Rename("s", "Tax return"); err != nil {
		t.Fatal(err)
	}
	if got := listed(t, ix, 30)[0].Title; got != "Tax return" {
		t.Errorf("title = %q", got)
	}
	if got := only(t, dir).Title; got != "Tax return" {
		t.Errorf("title after a restart = %q", got)
	}
}

func TestSessionRename_KeepsTheOrderAndTheMonth(t *testing.T) {
	dir := t.TempDir()
	first := said("old", "user", "a", sessionT0.AddDate(0, -1, 0))
	last := said("old", "assistant", "b", sessionT0.Add(123456*time.Microsecond))
	put(t, dir, first, last, said("new", "user", "c", sessionT0.AddDate(0, 1, 0)))
	before := listed(t, NewSessionIndex(NewWriter(dir), "main"), 30)
	files := archiveSizes(t, dir)
	named(t, dir, "old", "Tax return")

	after := listed(t, NewSessionIndex(NewWriter(dir), "main"), 30)
	wantIDs(t, after, "new", "old")
	if !after[1].LastUsed.Equal(before[1].LastUsed) {
		t.Errorf("last used = %v, want %v", after[1].LastUsed, before[1].LastUsed)
	}
	now := archiveSizes(t, dir)
	path := PathFor(dir, last.Timestamp, "old")
	if now[path] <= files[path] {
		t.Error("the name is not in the session's newest file")
	}
	delete(files, path)
	delete(now, path)
	if !maps.Equal(files, now) {
		t.Errorf("other files changed: %v, want %v", now, files)
	}

	lines := stored(t, dir, "old")
	got := lines[len(lines)-1]
	if !got.Timestamp.Equal(last.Timestamp) || got.AgentID != "main" || got.SessionID != "old" ||
		got.Origin != OriginOperator || got.Role != "system" || got.Content != "" {
		t.Errorf("record = %+v", got)
	}
	at, _ := got.Metadata["at"].(string)
	if when, err := time.Parse(time.RFC3339, at); err != nil || time.Since(when) > time.Hour {
		t.Errorf("meta.at = %q, want now", at)
	}
}

func TestSessionRename_LatestWinsAndEmptyResets(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, said("s", "user", "in may", sessionT0))
	named(t, dir, "s", "one")
	put(t, dir, said("s", "user", "in june", sessionT0.AddDate(0, 1, 0)))
	if got := only(t, dir).Title; got != "one" {
		t.Errorf("title = %q, want the name from the older month", got)
	}
	for _, c := range [][2]string{{"two", "two"}, {"three", "three"}, {" \n", "in may"}} {
		named(t, dir, "s", c[0])
		if got := only(t, dir).Title; got != c[1] {
			t.Errorf("after the name %q the title is %q, want %q", c[0], got, c[1])
		}
	}
}

func TestSessionRename_CleansAndRefuses(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, said("s", "user", "hi", sessionT0))
	long := strings.Repeat("\U0001F600", 80)
	for in, want := range map[string]string{
		"  Tax\n\t return \r\n": "Tax return",
		"a\x00b\x1b[31mc\x7f":   "ab[31mc",
		"caf\xffe":              "cafe",
		long:                    long,
	} {
		named(t, dir, "s", in)
		if got := only(t, dir).Title; got != want {
			t.Errorf("the name %q shows as %q, want %q", in, got, want)
		}
	}
	before := archiveSizes(t, dir)
	for _, in := range []string{strings.Repeat("é", 81), strings.Repeat(" ", 5<<10)} {
		if err := NewSessionIndex(NewWriter(dir), "main").Rename("s", in); !errors.Is(err, ErrTitleTooLong) {
			t.Errorf("a title of %d bytes: %v, want ErrTitleTooLong", len(in), err)
		}
	}
	if after := archiveSizes(t, dir); !maps.Equal(before, after) {
		t.Error("a refused name was written")
	}
}

func TestSessionRename_OnlyAnExistingOwnSession(t *testing.T) {
	if err := NewSessionIndex(NewWriter(t.TempDir()), "main").Rename("s", "x"); !errors.Is(err, ErrNoSession) {
		t.Errorf("no archive folder: %v", err)
	}
	dir := t.TempDir()
	relayed := said("relayed", "user", "hi", sessionT0)
	relayed.Origin = OriginRelay
	theirs := said("theirs", "user", "hi", sessionT0)
	theirs.AgentID = "researcher"
	put(t, dir, said("s", "user", "hi", sessionT0), relayed, theirs)
	before := archiveSizes(t, dir)
	for _, id := range []string{"", "../x", "a/b", strings.Repeat("n", 129), "unknown", "relayed", "theirs"} {
		if err := NewSessionIndex(NewWriter(dir), "main").Rename(id, "x"); !errors.Is(err, ErrNoSession) {
			t.Errorf("Rename(%q) = %v, want ErrNoSession", id, err)
		}
	}
	opened := 0
	installTestFileFactory(t, func(path string, flag int) (archiveFile, error) {
		opened++
		if flag&os.O_CREATE != 0 {
			t.Error("a rename may create a file")
		}
		return nil, &fs.PathError{Op: "open", Path: path, Err: fs.ErrNotExist}
	})
	if err := NewSessionIndex(NewWriter(dir), "main").Rename("s", "x"); !errors.Is(err, ErrNoSession) || opened != 1 {
		t.Errorf("a file that went away: %v after %d opens, want ErrNoSession after 1", err, opened)
	}
	if after := archiveSizes(t, dir); !maps.Equal(before, after) {
		t.Errorf("the archive changed: %v, want %v", after, before)
	}
}

func TestSessionRename_ReturnsAWriteError(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, said("s", "user", "hi", sessionT0))
	boom := errors.New("boom")
	for name, c := range map[string]struct {
		file *fakeArchiveFile
		want error
	}{
		"write": {&fakeArchiveFile{writeErr: boom}, boom},
		"short": {&fakeArchiveFile{shortWrite: true}, io.ErrShortWrite},
		"sync":  {&fakeArchiveFile{syncErr: boom}, boom},
		"close": {&fakeArchiveFile{closeErr: boom}, boom},
	} {
		t.Run(name, func(t *testing.T) {
			installTestFileFactory(t, func(string, int) (archiveFile, error) { return c.file, nil })
			if err := NewSessionIndex(NewWriter(dir), "main").Rename("s", "x"); !errors.Is(err, c.want) {
				t.Errorf("got %v, want %v", err, c.want)
			}
			if c.file.closeCalls != 1 {
				t.Errorf("closed %d times", c.file.closeCalls)
			}
		})
	}
}

func TestSessionRename_CutShortDoesNotSwallowTheNextEvent(t *testing.T) {
	dir := t.TempDir()
	w := NewWriter(dir)
	if err := w.Append(said("s", "user", "hi", sessionT0)); err != nil {
		t.Fatal(err)
	}
	installTestFileFactory(t, func(path string, _ int) (archiveFile, error) {
		appendRaw(t, path, `{"ts":"2026-05-20T00:00:00Z","agent_id":"ma`)
		return &fakeArchiveFile{shortWrite: true}, nil
	})
	if err := NewSessionIndex(w, "main").Rename("s", "Home"); !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("Rename = %v, want a short write", err)
	}
	testFileFactory = nil
	if err := w.Append(said("s", "assistant", "kept", sessionT0)); err != nil {
		t.Fatal(err)
	}
	if got := stored(t, dir, "s"); len(got) != 2 || got[1].Content != "kept" {
		t.Errorf("stored %+v, want both messages", got)
	}
}

func TestSessionRename_HoldsTheWriter(t *testing.T) {
	dir := t.TempDir()
	w := NewWriter(dir)
	if err := w.Append(said("s", "user", "hi", sessionT0)); err != nil {
		t.Fatal(err)
	}
	installTestFileFactory(t, func(string, int) (archiveFile, error) {
		if w.mu.TryLock() {
			w.mu.Unlock()
			t.Error("a rename writes while the writer is free to append")
		}
		return &fakeArchiveFile{}, nil
	})
	if err := NewSessionIndex(w, "main").Rename("s", "Home"); err != nil {
		t.Fatal(err)
	}
}

func TestSessionRename_BesideAppendsLosesNoEvent(t *testing.T) {
	const rounds = 40
	dir := t.TempDir()
	put(t, dir, said("s", "user", "hi", sessionT0))
	path := PathFor(dir, sessionT0, "s")
	old := time.Now().Add(-time.Hour)
	for i := range rounds {
		appendRaw(t, path, `{"ts":"2026-05-20T00:00:00Z","agent_id":"ma`)
		if err := os.Chtimes(path, old, old); err != nil {
			t.Fatal(err)
		}
		w := NewWriter(dir)
		ix := NewSessionIndex(w, "main")
		var wg sync.WaitGroup
		wg.Go(func() {
			if err := ix.Rename("s", fmt.Sprintf("name %d", i)); err != nil {
				t.Error(err)
			}
		})
		wg.Go(func() {
			if err := w.Append(said("s", "assistant", "kept", sessionT0)); err != nil {
				t.Error(err)
			}
		})
		wg.Wait()
	}
	if got := len(stored(t, dir, "s")); got != 1+2*rounds {
		t.Errorf("%d lines, want %d", got, 1+2*rounds)
	}
}

func TestSessionRename_AfterATornLine(t *testing.T) {
	for name, c := range map[string]struct {
		age  time.Duration
		kept bool
	}{
		"left by a crash":          {time.Hour, false},
		"perhaps still in writing": {0, true},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			put(t, dir, said("s", "user", "hi", sessionT0))
			path := PathFor(dir, sessionT0, "s")
			appendRaw(t, path, `{"ts":"2026-05-20T00:00:00Z","agent_id":"main","session_id":"s","role":"user","content":"my secret`)
			when := time.Now().Add(-c.age)
			if err := os.Chtimes(path, when, when); err != nil {
				t.Fatal(err)
			}
			named(t, dir, "s", "Home")
			got := only(t, dir)
			if got.Title != "Home" || got.Messages != 1 || !got.LastUsed.Equal(sessionT0) {
				t.Errorf("got %+v", got)
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Contains(raw, []byte("my secret")) != c.kept {
				t.Errorf("the unfinished line kept = %v, want %v", !c.kept, c.kept)
			}
			if !c.kept && len(stored(t, dir, "s")) != 2 {
				t.Error("want the message and the name, nothing else")
			}
		})
	}
}

func TestSessions_AnUnreadableNewestFileIsNotReplacedByAnOlderOne(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("a file's mode does not stop this user from reading it")
	}
	dir := t.TempDir()
	june := sessionT0.AddDate(0, 1, 0)
	put(t, dir, said("s", "user", "in may", sessionT0), said("s", "user", "in june", june), said("other", "user", "hi", sessionT0))
	path := PathFor(dir, june, "s")
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	before := archiveSizes(t, dir)
	ix := NewSessionIndex(NewWriter(dir), "main")
	wantIDs(t, listed(t, ix, 30), "other")
	if err := ix.Rename("s", "Home"); !errors.Is(err, fs.ErrPermission) {
		t.Errorf("Rename = %v, want the read error", err)
	}
	if after := archiveSizes(t, dir); !maps.Equal(before, after) {
		t.Errorf("the archive changed: %v, want %v", after, before)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	got := listed(t, ix, 30)
	wantIDs(t, got, "s", "other")
	if got[0].Messages != 2 || !got[0].LastUsed.Equal(june) {
		t.Errorf("got %+v, want both months", got[0])
	}
}

func TestTailOf_AReadErrorIsNotCached(t *testing.T) {
	f := &sessionFile{size: 10}
	if _, err := NewSessionIndex(NewWriter(""), "main").tailOf(t.TempDir(), f); err == nil || f.tail != nil {
		t.Errorf("reading a folder: err = %v, cached %+v", err, f.tail)
	}
}

func TestSessionRename_IsNotAMessage(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, said("s", "user", "hi", sessionT0), said("s", "assistant", "yes", sessionT0))
	named(t, dir, "s", "Home")
	if got := only(t, dir).Messages; got != 2 {
		t.Errorf("messages = %d, want 2", got)
	}
	lines := stored(t, dir, "s")
	last := lines[len(lines)-1]
	if len(lines) != 3 || last.Role != "system" || last.Content != "" || last.Metadata["kind"] != SessionTitleKind {
		t.Errorf("%d lines, the last %+v", len(lines), last)
	}
}

func TestSessionTitle_RenameThenAgentThenFirstMessage(t *testing.T) {
	type step func(t *testing.T, dir string)
	person := func(title string) step { return func(t *testing.T, dir string) { named(t, dir, "s", title) } }
	model := func(title string) step {
		return func(t *testing.T, dir string) {
			if err := NewSessionIndex(NewWriter(dir), "main").SetAgentTitle("s", title, 1); err != nil {
				t.Fatal(err)
			}
		}
	}
	june := func(t *testing.T, dir string) { put(t, dir, said("s", "user", "in june", sessionT0.AddDate(0, 1, 0))) }
	for name, c := range map[string]struct {
		steps []step
		want  string
		due   bool
	}{
		"nothing written":              {nil, "in may", true},
		"agent":                        {[]step{model("A")}, "A", false},
		"newest agent":                 {[]step{model("A"), model("B")}, "B", false},
		"person, agent":                {[]step{person("P"), model("A")}, "P", false},
		"agent, person":                {[]step{model("A"), person("P")}, "P", false},
		"agent, person, agent":         {[]step{model("A"), person("P"), model("B")}, "P", false},
		"person, person, agent":        {[]step{person("P"), person("Q"), model("A")}, "Q", false},
		"person in may, agent in june": {[]step{person("P"), june, model("A")}, "P", false},
		"agent in may, person in june": {[]step{model("A"), june, person("P")}, "P", false},
		"agent in may, more in june":   {[]step{model("A"), june}, "A", false},
		"a name taken off again":       {[]step{model("A"), person("P"), person("")}, "A", false},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			put(t, dir, said("s", "user", "in may", sessionT0))
			for _, s := range c.steps {
				s(t, dir)
			}
			if got := only(t, dir); got.Title != c.want || got.TitleDue != c.due {
				t.Errorf("title %q, due %v; want %q, %v", got.Title, got.TitleDue, c.want, c.due)
			}
		})
	}
}

func TestSessionTitle_DueAfterTenMoreMessages(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, said("s", "user", "hi", sessionT0), said("s", "assistant", "yes", sessionT0))
	ix := NewSessionIndex(NewWriter(dir), "main")
	if err := ix.SetAgentTitle("s", "A", 2); err != nil {
		t.Fatal(err)
	}
	for i := range 10 {
		if got, err := ix.Session("s"); err != nil || got.TitleDue || got.Messages != 2+i {
			t.Errorf("%d messages later: %+v, %v", i, got, err)
		}
		put(t, dir, said("s", "user", "more", sessionT0))
	}
	if got, err := ix.Session("s"); err != nil || !got.TitleDue || got.Title != "A" {
		t.Errorf("10 messages later: %+v, %v", got, err)
	}
	if err := ix.SetAgentTitle("s", "B", 99); err != nil {
		t.Fatal(err)
	}
	if got, err := ix.Session("s"); err != nil || !got.TitleDue {
		t.Errorf("messages were removed since the title: %+v, %v", got, err)
	}
	for _, id := range []string{"none", "../x"} {
		if _, err := ix.Session(id); !errors.Is(err, ErrNoSession) {
			t.Errorf("Session(%q) = %v", id, err)
		}
	}
}
