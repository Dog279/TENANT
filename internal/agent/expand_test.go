package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"tenant/internal/logs"
	"tenant/internal/memory/archive"
	"tenant/internal/memory/compress"
	"tenant/internal/memory/working"
	"tenant/internal/model"
)

func TestFilterGatedTools(t *testing.T) {
	specs := []model.ToolSpec{{Name: "web_search"}, {Name: "memory_recall", Gate: "recall"}}
	weak := model.Profile{OperationalContextBudget: 8000}
	if got, _ := filterGatedTools(specs, weak); len(got) != 1 || got[0].Name != "web_search" {
		t.Errorf("a gated tool must be filtered for a weak profile: %+v", got)
	}
	strong := model.Profile{OperationalContextBudget: 100000}
	if got, _ := filterGatedTools(specs, strong); len(got) != 2 {
		t.Errorf("a capable profile must keep the gated tool: %+v", got)
	}
}

func TestExpandLatestCompaction(t *testing.T) {
	after := time.Unix(1000, 0)
	before := time.Unix(2000, 0)
	mkAgent := func(meta map[string]any) *Agent {
		ws := working.New()
		ws.Append(working.Message{Role: "user", Content: "earlier turn"})
		ws.Append(working.Message{Role: "user", Content: "## Active Task\nship P4.6", Kind: compress.KindCompactionSummary, Meta: meta})
		aw := archive.NewWriter(t.TempDir())
		_ = aw.Append(archive.Event{Timestamp: after, SessionID: "s1", Role: "user", Content: "boundary turn"})
		_ = aw.Append(archive.Event{Timestamp: after.Add(time.Minute), SessionID: "s1", Role: "assistant", Content: "middle turn"})
		_ = aw.Append(archive.Event{Timestamp: before.Add(time.Hour), SessionID: "s1", Role: "user", Content: "AFTER the span"})
		return &Agent{cfg: Config{Working: ws, Archive: aw, SessionID: "s1"}}
	}

	intMeta := map[string]any{
		"source_session": "s1", "source_after": after.Unix(), "source_before": before.Unix(),
		"source_msg_count": 2, "source_origin": "working",
	}
	exp, err := mkAgent(intMeta).ExpandLatestCompaction(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if exp == nil {
		t.Fatal("expected an expansion")
	}
	if exp.Source.SessionID != "s1" || exp.Source.MsgCount != 2 || exp.Source.Origin != "working" {
		t.Errorf("source meta wrong: %+v", exp.Source)
	}
	got := expEventContents(exp.Events)
	if !expHas(got, "boundary turn") {
		t.Error("the event exactly at source_after must be INCLUDED (boundary fix)")
	}
	if !expHas(got, "middle turn") {
		t.Error("an in-span event must be included")
	}
	if expHas(got, "AFTER the span") {
		t.Error("an event past source_before must be excluded")
	}

	floatMeta := map[string]any{
		"source_session": "s1", "source_after": float64(after.Unix()), "source_before": float64(before.Unix()),
		"source_msg_count": float64(2), "source_origin": "working",
	}
	expF, _ := mkAgent(floatMeta).ExpandLatestCompaction(context.Background())
	if expF == nil || expF.Source.MsgCount != 2 || !expHas(expEventContents(expF.Events), "boundary turn") {
		t.Errorf("float64 Meta must parse like int64: %+v", expF)
	}
}

func TestExpandLatestCompaction_NoSummary(t *testing.T) {
	ws := working.New()
	ws.Append(working.Message{Role: "user", Content: "just a turn, no summary"})
	a := &Agent{cfg: Config{Working: ws, Archive: archive.NewWriter(t.TempDir()), SessionID: "s1"}}
	exp, err := a.ExpandLatestCompaction(context.Background())
	if err != nil || exp != nil {
		t.Errorf("no summary → (nil,nil); got exp=%+v err=%v", exp, err)
	}
}

func expEventContents(evs []ExpandedEvent) []string {
	out := make([]string, len(evs))
	for i, e := range evs {
		out[i] = e.Content
	}
	return out
}

func expHas(ss []string, want string) bool {
	for _, s := range ss {
		if s == want {
			return true
		}
	}
	return false
}

func TestWarnUnknownGateDrops(t *testing.T) {
	hub := logs.NewMemory(10)
	prev := logs.Default()
	logs.Install(hub)
	t.Cleanup(func() { logs.Install(prev) })
	var events []Event
	a := &Agent{cfg: Config{Observer: func(e Event) { events = append(events, e) }}}
	profile := model.Profile{ID: "test-prof"}

	specs := []model.ToolSpec{
		{Name: "mystery_tool", Gate: "novel-gate"},
		{Name: "memory_recall", Gate: "recall"},
	}
	kept, dropped := filterGatedTools(specs, profile)
	if len(kept) != 0 || len(dropped) != 2 {
		t.Fatalf("kept=%d dropped=%d, want 0/2", len(kept), len(dropped))
	}

	a.warnUnknownGateDrops(context.Background(), dropped, profile)
	es, _ := hub.Snapshot()
	if len(es) != 1 || es[0].Field("event") != "turns/2107" || es[0].Field("gate") != "novel-gate" || es[0].Field("tool") != "mystery_tool" {
		t.Errorf("want one warning, for the unknown gate only: %+v", es)
	}
	if len(events) != 1 {
		t.Fatalf("got %d events, want exactly 1 (the unknown gate)", len(events))
	}

	a.warnUnknownGateDrops(context.Background(), dropped, profile)
	if es, _ := hub.Snapshot(); len(es) != 1 || len(events) != 1 {
		t.Errorf("repeat drop must be deduped: log=%+v events=%d", es, len(events))
	}
}

func TestExpandText(t *testing.T) {
	ws := working.New()
	ws.Append(working.Message{Role: "user", Content: "just a turn"})
	aw := archive.NewWriter(t.TempDir())
	a := &Agent{cfg: Config{Working: ws, Archive: aw, SessionID: "s1"}}
	if got, err := a.ExpandText(context.Background()); got != "" || err != nil {
		t.Errorf("no summary: %q, %v", got, err)
	}

	after, before := time.Unix(100000, 0), time.Unix(200000, 0)
	for i := range 32 {
		content := fmt.Sprintf("message %d", i)
		if i == 31 {
			content = strings.Repeat("é", 301)
		}
		if err := aw.Append(archive.Event{Timestamp: after.Add(time.Duration(i) * time.Minute), SessionID: "s1", Role: "user", Content: content}); err != nil {
			t.Fatal(err)
		}
	}
	ws.Append(working.Message{Role: "user", Content: "the summary", Kind: compress.KindCompactionSummary, Meta: map[string]any{
		"source_session": "s1", "source_after": after.Unix(), "source_before": before.Unix(), "source_msg_count": 32, "source_origin": "archive"}})
	got, err := a.ExpandText(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(got, "\n")
	first := "what the last summary replaced: 32 messages, " + after.Format("2006-01-02 15:04") + " – " + before.Format("2006-01-02 15:04") + " (source: archive)"
	if len(lines) != 33 || lines[0] != first || lines[1] != "[user] message 2" || lines[30] != "[user] "+strings.Repeat("é", 300)+"…" ||
		lines[32] != "(showing the last 30 of 32; the dashboard's Memory page shows the same 32, up to 500 characters of each)" {
		t.Errorf("%d lines:\n%s", len(lines), got)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got, err := a.ExpandText(ctx); got != "" || !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %q, %v", got, err)
	}
	full := &CompactionExpansion{Events: make([]ExpandedEvent, expandMaxEvents)}
	if got := full.Render(); !strings.HasSuffix(got, "(showing the last 30 of the first 500; the dashboard's Memory page shows the same 500, up to 500 characters of each)") {
		t.Errorf("a span with more messages than are read: %q", got[max(0, len(got)-200):])
	}
	if got := (&CompactionExpansion{}).Render(); got != "what the last summary replaced: 0 messages, the whole session (source: working)\n(no archived messages were found for this span)" {
		t.Errorf("nothing archived: %q", got)
	}
}
