package improve

import (
	"context"
	"log/slog"
	"strings"
	"testing"

	"tenant/internal/memory/soul"
	"tenant/internal/model"
	"tenant/internal/model/testllm"
)

func routerWithSummarizerModel(t *testing.T, modelID, genText string) *model.Router {
	t.Helper()
	return routerWithGenerate(t, modelID, func(model.GenerateRequest) string { return genText })
}

func routerWithGenerate(t *testing.T, modelID string, gen func(model.GenerateRequest) string) *model.Router {
	t.Helper()
	return routerWithLLM(t, modelID, func(req model.GenerateRequest) (string, error) { return gen(req), nil })
}

func routerWithLLM(t *testing.T, modelID string, gen func(model.GenerateRequest) (string, error)) *model.Router {
	t.Helper()
	reg := model.NewEmptyRegistry()
	if err := reg.Add(model.Profile{
		ID: "sum", Role: model.RoleSummarizer, Model: modelID,
		Backend: "fake", Endpoint: "http://x", ContextLength: 4000,
	}); err != nil {
		t.Fatalf("reg.Add: %v", err)
	}
	r := model.NewRouter(reg, slog.Default())
	fake := testllm.New()
	fake.GenerateFn = func(_ context.Context, req model.GenerateRequest) (*model.GenerateResponse, error) {
		text, err := gen(req)
		if err != nil {
			return nil, err
		}
		return &model.GenerateResponse{Text: text, FinishReason: "stop"}, nil
	}
	r.RegisterBackend("fake", func(_ context.Context, _ model.Profile, _ *slog.Logger) (any, error) {
		return fake, nil
	})
	return r
}

func TestLLMSoulProposer_ShowsTheCasesToTheModel(t *testing.T) {
	var seen string
	r := routerWithGenerate(t, "m", func(req model.GenerateRequest) string {
		seen = req.Messages[len(req.Messages)-1].Content
		return `{"change": false}`
	})
	sig := SoulSignal{Acks: 3, Undos: 1, Cases: []Case{{
		Prompt: "rotate the logs", Answer: "rotated", Calls: 1,
		Signals: []string{"the run failed (loop_ceiling)"},
		Steps:   []Step{{N: 1, Tool: "os_exec", Outcome: "error", Result: "exit status 2"}},
	}}}
	if _, _, _, err := NewLLMSoulProposer(r).Propose(context.Background(), &soul.Soul{}, sig); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"3 marked good, 1 marked bad", "request: rotate the logs", "the run failed (loop_ceiling)", "1. os_exec → error: exit status 2"} {
		if !strings.Contains(seen, s) {
			t.Errorf("the model was not shown %q:\n%s", s, seen)
		}
	}
}

func TestLLMSoulProposer_RecordsProposerModelInReason(t *testing.T) {
	r := routerWithSummarizerModel(t, "opus-improver",
		`{"change": true, "reason": "tighten tone", "instructions": ["be concise"]}`)
	p := NewLLMSoulProposer(r)

	changed, reason, instrs, err := p.Propose(context.Background(), &soul.Soul{}, SoulSignal{Acks: 3})
	if err != nil {
		t.Fatalf("Propose: %v", err)
	}
	if !changed {
		t.Fatalf("expected a proposed change")
	}
	if len(instrs) != 1 || instrs[0] != "be concise" {
		t.Fatalf("instructions = %v, want [be concise]", instrs)
	}
	if !strings.Contains(reason, "opus-improver") {
		t.Fatalf("reason missing proposer-model provenance: %q", reason)
	}
	if !strings.Contains(reason, "[proposed by ") {
		t.Fatalf("reason missing provenance marker: %q", reason)
	}
}

func TestLLMSoulProposer_NoModelID_NoProvenanceMarker(t *testing.T) {
	r := routerWithSummarizerModel(t, "",
		`{"change": true, "reason": "tighten tone", "instructions": ["be concise"]}`)
	_, reason, _, err := NewLLMSoulProposer(r).Propose(context.Background(), &soul.Soul{}, SoulSignal{Acks: 3})
	if err != nil {
		t.Fatalf("Propose: %v", err)
	}
	if strings.Contains(reason, "[proposed by ") {
		t.Fatalf("should not append a provenance marker when model id is empty: %q", reason)
	}
}

func TestConsolidationJob_SummarizerRouterSelection(t *testing.T) {
	main := model.NewRouter(model.NewEmptyRegistry(), slog.Default())
	pinned := model.NewRouter(model.NewEmptyRegistry(), slog.Default())

	j := &ConsolidationJob{Router: main}
	if got := j.summarizerRouter(); got != main {
		t.Fatalf("nil SummarizerRouter should resolve to the main Router")
	}

	j2 := &ConsolidationJob{Router: main, SummarizerRouter: pinned}
	if got := j2.summarizerRouter(); got != pinned {
		t.Fatalf("SummarizerRouter should win for the summarizer LLM")
	}
	if j2.Router != main {
		t.Fatalf("Router (embedder source) must stay the main router")
	}
}
