package archive

import (
	"bufio"
	"cmp"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

func readPlainly(dir, agent, id string) (SessionInfo, error) {
	out := SessionInfo{ID: id}
	first, auto, name := "", "", ""
	for e, err := range NewReader(dir).Stream(Filter{SessionID: id, AgentID: agent}) {
		if errors.Is(err, bufio.ErrTooLong) {
			return out, err
		}
		if err != nil {
			continue
		}
		out.LastUsed = e.Timestamp
		kind, _ := e.Metadata["kind"].(string)
		switch {
		case e.Role == "system" && kind == "session_title" && e.Metadata["by"] == "agent":
			auto, _ = e.Metadata["title"].(string)
		case e.Role == "system" && kind == "session_title":
			name, _ = e.Metadata["title"].(string)
		case e.Role == "user" && kind != "judge_nudge":
			out.Messages++
			first = cmp.Or(first, clipTitle(e.Content))
		case e.Role == "assistant" && strings.TrimSpace(e.Content) != "":
			out.Messages++
		}
	}
	out.Title = cmp.Or(name, auto, first)
	return out, nil
}

func checkAgainstPlainReader(t *testing.T, dir, agent string) int {
	t.Helper()
	ix := NewSessionIndex(NewWriter(dir), agent)
	start := time.Now()
	listed(t, ix, 30)
	first := time.Since(start)
	start = time.Now()
	rows := listed(t, ix, 30)
	t.Logf("first list %v, second %v, %d sessions", first, time.Since(start), len(rows))
	compared := 0
	for _, got := range rows {
		t.Logf("%s  %s  %4d messages  %d bytes  %q", got.ID, got.LastUsed.Format(time.RFC3339), got.Messages, got.Replay.Bytes, got.Title)
		want, err := readPlainly(dir, agent, got.ID)
		if err != nil {
			t.Logf("%s: not compared: %v", got.ID, err)
			continue
		}
		compared++
		if got.Title != want.Title || got.Messages != want.Messages || !got.LastUsed.Equal(want.LastUsed) {
			t.Errorf("%s: listed %+v, on disk %+v", got.ID, got, want)
		}
	}
	return compared
}

func TestSessions_AgreesWithThePlainReader(t *testing.T) {
	dir := t.TempDir()
	june := sessionT0.AddDate(0, 1, 0)
	put(t, dir,
		nudge("a", "go on", sessionT0),
		said("a", "user", "in may", sessionT0),
		toolLine("a", strings.Repeat("x", 200<<10), june),
		said("a", "assistant", "in june", june),
		said("b", "user", "unnamed", sessionT0),
		said("long", "user", "hi", sessionT0),
		toolLine("long", strings.Repeat("x", sessionLineMax+1), sessionT0),
		said("long", "user", "after", sessionT0),
	)
	named(t, dir, "a", "Home")
	if err := NewSessionIndex(NewWriter(dir), "main").SetAgentTitle("b", "By the model", 1); err != nil {
		t.Fatal(err)
	}
	if got := checkAgainstPlainReader(t, dir, "main"); got != 2 {
		t.Errorf("compared %d sessions, want 2: the plain reader stops in the third", got)
	}
}

func TestSessions_RealArchive(t *testing.T) {
	dir := os.Getenv("TENANT_LIVE_ARCHIVE")
	if dir == "" {
		t.Skip("set TENANT_LIVE_ARCHIVE to a data folder")
	}
	if checkAgainstPlainReader(t, dir, cmp.Or(os.Getenv("TENANT_LIVE_ARCHIVE_AGENT"), "main")) == 0 {
		t.Error("no session was compared")
	}
}
