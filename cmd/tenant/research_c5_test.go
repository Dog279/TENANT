package main

import (
	"context"
	"strings"
	"testing"
)

func TestHasReflectDoneSentinel(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want bool
	}{
		{"empty", "", false},
		{"bare", "DONE", true},
		{"surrounded by whitespace", "   DONE   ", true},
		{"trailing period", "DONE.", true},
		{"trailing bang", "DONE!", true},
		{"markdown emphasis", "**DONE**", true},
		{"bracketed", "[DONE]", true},
		{"lowercase", "done", true},
		{"mixed case", "Done.", true},
		{"WELLDONE substring", "WELLDONE", false},
		{"DONELY substring", "DONELY", false},
		{"buried in sentence", "The investigation is DONE", false},
		{"numbered list item", "1. DONE", false},
		{"after reasoning preamble", "Looking through findings, all key angles answered.\n\nDONE", true},
		{"gaps without sentinel", "1. What about X?\n2. What about Y?", false},
		{"sentinel plus stray list", "DONE\n\n1. (was going to ask but no need)", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := hasReflectDoneSentinel(c.in); got != c.want {
				t.Errorf("hasReflectDoneSentinel(%q) = %v, want %v", c.in, got, c.want)
			}
		})
	}
}

type fakeEmbedder struct {
	byText map[string][]float32
	err    error
	calls  int
}

func (f *fakeEmbedder) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	out := make([][]float32, len(texts))
	for i, t := range texts {
		v, ok := f.byText[t]
		if !ok {
			v = []float32{0, 0, 1}
		}
		out[i] = v
	}
	return out, nil
}

func TestRerankAndDedup_NilEmbedderPassthrough(t *testing.T) {
	in := []TeamResult{
		{ID: "a1", Status: "done", Result: "x"},
		{ID: "a2", Status: "done", Result: "y"},
	}
	got := rerankAndDedupFindings(context.Background(), nil, "q", in, nil)
	if len(got) != 2 || got[0].ID != "a1" || got[1].ID != "a2" {
		t.Errorf("passthrough broken: %+v", got)
	}
}

func TestRerankAndDedup_TooFewFindings(t *testing.T) {
	emb := &fakeEmbedder{byText: map[string][]float32{}}
	in := []TeamResult{
		{ID: "a1", Status: "done", Result: "only one"},
		{ID: "a2", Status: "error", Result: "boom"},
	}
	got := rerankAndDedupFindings(context.Background(), emb, "q", in, nil)
	if len(got) != 2 || got[0].ID != "a1" || got[1].ID != "a2" {
		t.Errorf("expected unchanged, got %+v", got)
	}
	if emb.calls != 0 {
		t.Errorf("should not have called Embed for 1 done finding; calls=%d", emb.calls)
	}
}

func TestRerankAndDedup_RanksByRelevance(t *testing.T) {
	emb := &fakeEmbedder{byText: map[string][]float32{
		"q":          {1, 0, 0},
		"low-match":  {0, 1, 0},
		"high-match": {1, 0, 0},
	}}
	in := []TeamResult{
		{ID: "low", Status: "done", Result: "low-match"},
		{ID: "high", Status: "done", Result: "high-match"},
	}
	got := rerankAndDedupFindings(context.Background(), emb, "q", in, nil)
	if len(got) != 2 {
		t.Fatalf("want 2 results, got %d", len(got))
	}
	if got[0].ID != "high" || got[1].ID != "low" {
		t.Errorf("rerank order wrong: got %s,%s want high,low", got[0].ID, got[1].ID)
	}
}

func TestRerankAndDedup_DropsNearDuplicates(t *testing.T) {
	emb := &fakeEmbedder{byText: map[string][]float32{
		"q":        {1, 0, 0},
		"dup-body": {1, 0, 0},
		"distinct": {0, 1, 0},
	}}
	in := []TeamResult{
		{ID: "first-dup", Status: "done", Result: "dup-body"},
		{ID: "second-dup", Status: "done", Result: "dup-body"},
		{ID: "distinct", Status: "done", Result: "distinct"},
	}
	var logged []string
	say := func(format string, args ...any) {
		logged = append(logged, format)
	}
	got := rerankAndDedupFindings(context.Background(), emb, "q", in, say)
	gotIDs := map[string]bool{}
	for _, r := range got {
		gotIDs[r.ID] = true
	}
	if !gotIDs["distinct"] {
		t.Errorf("distinct should survive: %+v", got)
	}
	dupCount := 0
	if gotIDs["first-dup"] {
		dupCount++
	}
	if gotIDs["second-dup"] {
		dupCount++
	}
	if dupCount != 1 {
		t.Errorf("exactly one dup should remain, got %d; result=%+v", dupCount, got)
	}
	sawDropLog := false
	for _, m := range logged {
		if strings.Contains(m, "near-duplicate") {
			sawDropLog = true
			break
		}
	}
	if !sawDropLog {
		t.Errorf("expected a near-duplicate log line, got %v", logged)
	}
}

func TestRerankAndDedup_EmbedErrorPassthrough(t *testing.T) {
	emb := &fakeEmbedder{err: context.DeadlineExceeded}
	in := []TeamResult{
		{ID: "a1", Status: "done", Result: "body 1"},
		{ID: "a2", Status: "done", Result: "body 2"},
	}
	got := rerankAndDedupFindings(context.Background(), emb, "q", in, nil)
	if len(got) != 2 || got[0].ID != "a1" || got[1].ID != "a2" {
		t.Errorf("error should pass through unchanged: %+v", got)
	}
}

func TestRerankAndDedup_PreservesFailureTail(t *testing.T) {
	emb := &fakeEmbedder{byText: map[string][]float32{
		"q":   {1, 0, 0},
		"a-r": {1, 0, 0},
		"b-r": {0, 1, 0},
	}}
	in := []TeamResult{
		{ID: "ok-a", Status: "done", Result: "a-r"},
		{ID: "errored", Status: "error", Result: "stack trace..."},
		{ID: "ok-b", Status: "done", Result: "b-r"},
		{ID: "empty", Status: "done", Result: ""},
	}
	got := rerankAndDedupFindings(context.Background(), emb, "q", in, nil)
	if len(got) != 4 {
		t.Fatalf("all 4 results must be preserved (kept + failures appended), got %d: %+v", len(got), got)
	}
	if got[0].ID != "ok-a" || got[1].ID != "ok-b" {
		t.Errorf("kept-order wrong: %s,%s want ok-a,ok-b", got[0].ID, got[1].ID)
	}
	tail := map[string]bool{got[2].ID: true, got[3].ID: true}
	if !tail["errored"] || !tail["empty"] {
		t.Errorf("failure tail missing entries: %+v", got[2:])
	}
}
