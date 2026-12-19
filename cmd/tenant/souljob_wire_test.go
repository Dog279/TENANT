package main

import (
	"context"
	"path/filepath"
	"testing"

	"tenant/internal/memory/soul"
)

func TestEvalSoulScorer_MissingBaselineFailsClosed(t *testing.T) {
	s := evalSoulScorer{
		baselinePath: filepath.Join(t.TempDir(), "fitness.json"),
	}
	regressed, delta, err := s.Score(context.Background(), &soul.Soul{Agent: soul.Agent{ID: "main"}})
	if err == nil {
		t.Fatal("missing baseline must return an error (fail closed)")
	}
	if regressed || delta != 0 {
		t.Errorf("on error, expected (false, 0), got (%v, %v)", regressed, delta)
	}
}
