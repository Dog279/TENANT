package agent_test

import (
	"context"
	"path/filepath"
	"testing"

	"tenant/internal/agent"
	"tenant/internal/memory/archive"
	"tenant/internal/memory/semantic"
	"tenant/internal/model"
)

func TestClearContext_KeepsEpisodesFactsAndTheArchive(t *testing.T) {
	ctx := context.Background()
	facts, err := semantic.Open(filepath.Join(t.TempDir(), "facts.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = facts.Close() })
	if _, err := facts.Insert(ctx, &semantic.Fact{AgentID: "test-agent", Fact: "the build box is called anvil", EmbedderID: "e", Embedding: []float32{1, 0}}); err != nil {
		t.Fatal(err)
	}
	arch := archive.NewWriter(t.TempDir())
	a, fake, w, episodes := buildAgentFull(t, model.Profile{}, nil, dispatchOK("unused"), nil, nil, func(c *agent.Config) {
		c.Archive, c.Semantic = arch, facts
	})
	fake.GenerateFn = func(context.Context, model.GenerateRequest) (*model.GenerateResponse, error) {
		return &model.GenerateResponse{Text: "noted"}, nil
	}
	if _, err := a.Turn(ctx, agent.TurnRequest{UserQuery: "the code word is kumquat"}); err != nil {
		t.Fatal(err)
	}
	if n, cleared := a.ClearContext(); !cleared || n != 2 || w.Len() != 0 {
		t.Fatalf("cleared %v, %d messages, %d left", cleared, n, w.Len())
	}
	if n, err := episodes.Count(ctx, false); err != nil || n != 1 {
		t.Errorf("episodes after the clear: %d (%v), want 1", n, err)
	}
	if n, err := facts.Count(ctx, false, false); err != nil || n != 1 {
		t.Errorf("facts after the clear: %d (%v), want 1", n, err)
	}
	if err := arch.Flush(); err != nil {
		t.Fatal(err)
	}
	kept := 0
	for ev, err := range arch.Reader().Stream(archive.Filter{Role: "user"}) {
		if err != nil {
			t.Fatal(err)
		}
		if ev.Content == "the code word is kumquat" {
			kept++
		}
	}
	if kept != 1 {
		t.Errorf("the archive holds the cleared message %d times, want 1", kept)
	}
}
