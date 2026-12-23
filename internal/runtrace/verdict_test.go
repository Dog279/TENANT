package runtrace

import (
	"bytes"
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
)

func finished(t *testing.T, s *Store, r Run) {
	t.Helper()
	ctx := context.Background()
	if err := s.Start(ctx, r); err != nil {
		t.Fatal(err)
	}
	if err := s.Finish(ctx, r); err != nil {
		t.Fatal(err)
	}
}

func TestVerdictIsStoredWithTheRun(t *testing.T) {
	ctx := context.Background()
	s, err := Open(":memory:", Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	span := NewSpan("judged")
	span.SetVerdict(Verdict{Task: true, Done: true, Summary: "done 0.93", By: "clef-flash"})
	r := Run{TraceID: "judged", Outcome: "success"}
	span.Apply(&r)
	finished(t, s, r)
	got, err := s.Get(ctx, "judged")
	if err != nil {
		t.Fatal(err)
	}
	if v := got.Verdict; v == nil || !v.Task || !v.Done || v.Summary != "done 0.93" || v.By != "clef-flash" || v.At.IsZero() {
		t.Fatalf("the verdict the turn ended with = %+v", got.Verdict)
	}

	finished(t, s, Run{TraceID: "later", Outcome: "success"})
	if got, _ := s.Get(ctx, "later"); got.Verdict != nil {
		t.Fatalf("a run nobody graded has a verdict: %+v", got.Verdict)
	}
	if err := s.SetVerdict(ctx, "later", Verdict{Task: true, Summary: "every_part: the second file was not renamed", By: "m"}); err != nil {
		t.Fatal(err)
	}
	got, _ = s.Get(ctx, "later")
	if v := got.Verdict; v == nil || !v.Task || v.Done || v.Summary != "every_part: the second file was not renamed" || v.At.IsZero() {
		t.Fatalf("the verdict set afterwards = %+v", got.Verdict)
	}
	if err := s.SetVerdict(ctx, "missing", Verdict{}); err == nil {
		t.Fatal("a verdict for a run that does not exist was accepted")
	}

	var b bytes.Buffer
	if err := s.ExportJSONL(ctx, &b); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.String(), `"verdict":{"task":true,"done":true`) {
		t.Fatalf("the export lacks the verdict:\n%s", b.String())
	}
}

func TestVerdictSummaryIsDroppedWhenBodiesAreRedacted(t *testing.T) {
	ctx := context.Background()
	s, err := Open(":memory:", Config{RedactBodies: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	finished(t, s, Run{TraceID: "t1", Outcome: "success"})
	if err := s.SetVerdict(ctx, "t1", Verdict{Task: true, Summary: "the file /secret/x was not sent"}); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Get(ctx, "t1")
	if v := got.Verdict; v == nil || !v.Task || v.Summary != "" {
		t.Fatalf("verdict = %+v, want it kept without its summary", got.Verdict)
	}
}

func TestOpenAddsTheVerdictColumnToAnOlderDatabase(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "runs.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(schema + `; ALTER TABLE runs ADD COLUMN parent_trace_id TEXT;
 ALTER TABLE runs ADD COLUMN think_ms INTEGER NOT NULL DEFAULT 0; ALTER TABLE runs ADD COLUMN tools_ms INTEGER NOT NULL DEFAULT 0;
 INSERT INTO runs (trace_id, agent_id, session_id, source, started_at, outcome) VALUES ('old', 'main', '', 'tui', '2026-12-01T10:00:00Z', 'success')`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	s, err := Open(path, Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if got, err := s.Get(ctx, "old"); err != nil || got.Verdict != nil {
		t.Fatalf("the old run = %+v, %v", got, err)
	}
	if err := s.SetVerdict(ctx, "old", Verdict{Task: true, Done: true}); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Get(ctx, "old"); got.Verdict == nil || !got.Verdict.Done {
		t.Fatalf("the old run after grading = %+v", got.Verdict)
	}
}
