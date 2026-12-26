package improve

import (
	"context"
	"fmt"
	"testing"

	"tenant/internal/memory/episodic"
	"tenant/internal/memory/skills"
	"tenant/internal/model/testllm"
)

func addCalls(t *testing.T, es *episodic.Store, prompt string, tools ...string) {
	t.Helper()
	calls := make([]episodic.ToolCallRef, len(tools))
	for i, name := range tools {
		calls[i] = episodic.ToolCallRef{Name: name}
	}
	if _, err := es.Insert(context.Background(), &episodic.Episode{
		AgentID: "main", Prompt: prompt, Response: "done", ToolCalls: calls,
		Outcome: episodic.OutcomeSuccess, EmbedderID: "x", Embedding: []float32{1, 0},
	}); err != nil {
		t.Fatal(err)
	}
}

func TestSkillInductionJob_ScansTheNewestEpisodes(t *testing.T) {
	ctx := context.Background()
	es, _ := evidenceStores(t)
	for i := 0; i < 3; i++ {
		addCalls(t, es, "an old turn", "os_read_file")
	}
	for i := 0; i < 3; i++ {
		addCalls(t, es, "build and run the report", "sql_query", "os_exec")
	}
	sk, err := skills.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer sk.Close()

	job := &SkillInductionJob{Episodic: es, Skills: sk, Embedder: testllm.New(), AgentID: "main", MinOccur: 3, Scan: 3}
	res, err := job.Run(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Changed {
		t.Fatalf("the three newest turns repeat a sequence, but nothing was proposed: %q", res.Summary)
	}
}

func TestReflectionJob_RecentEpisodesAreTheNewest(t *testing.T) {
	es, _ := evidenceStores(t)
	last := reflectRecentEpisodes + 2
	for i := 1; i <= last; i++ {
		addCalls(t, es, fmt.Sprintf("turn %d", i))
	}
	eps := (&ReflectionJob{Episodic: es, AgentID: "main"}).recentEpisodes(context.Background())
	if len(eps) != reflectRecentEpisodes || eps[0].Prompt != "turn 3" || eps[len(eps)-1].Prompt != fmt.Sprintf("turn %d", last) {
		t.Fatalf("got %d episodes, first %q", len(eps), eps[0].Prompt)
	}
}
