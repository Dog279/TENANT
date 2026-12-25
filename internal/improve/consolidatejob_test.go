package improve

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"

	"tenant/internal/memory/semantic"
	"tenant/internal/model"
	"tenant/internal/model/backend/vllm"
	"tenant/internal/model/testllm"
)

func TestClusterFacts_GroupsSimilarSeparatesDistinct(t *testing.T) {
	mk := func(id int64, v []float32) *semantic.Fact { return &semantic.Fact{ID: id, Embedding: v} }
	facts := []*semantic.Fact{
		mk(1, []float32{1, 0, 0}),
		mk(2, []float32{0.99, 0.1, 0}),
		mk(3, []float32{0, 1, 0}),
		mk(4, []float32{0.98, 0.05, 0}),
	}
	var multi, singles int
	for _, c := range clusterFacts(facts, 0.9, 8) {
		if len(c) > 1 {
			multi++
		} else {
			singles++
		}
	}
	if multi != 1 || singles != 1 {
		t.Fatalf("got multi=%d singles=%d, want 1 multi + 1 single", multi, singles)
	}
}

func TestClusterFacts_RespectsMaxSize(t *testing.T) {
	var facts []*semantic.Fact
	for i := 0; i < 5; i++ {
		facts = append(facts, &semantic.Fact{ID: int64(i), Embedding: []float32{1, 0}})
	}
	clusters := clusterFacts(facts, 0.9, 2)
	for _, c := range clusters {
		if len(c) > 2 {
			t.Fatalf("cluster of %d exceeds maxSize 2", len(c))
		}
	}
}

func TestUnionSourcesAndMaxConfidence(t *testing.T) {
	cluster := []*semantic.Fact{
		{SourceEpisodes: []int64{1, 2}, Confidence: 0.7},
		{SourceEpisodes: []int64{2, 3}, Confidence: 0.9},
	}
	if got := unionSources(cluster); len(got) != 3 {
		t.Fatalf("unionSources = %v, want 3 unique", got)
	}
	if mc := maxConfidence(cluster); mc != 0.9 {
		t.Fatalf("maxConfidence = %v, want 0.9", mc)
	}
}

func TestFirstJSONObject(t *testing.T) {
	cases := map[string]string{
		`{"a":1}`:                         `{"a":1}`,
		"prefix {\"a\":{\"b\":2}} tail":   `{"a":{"b":2}}`,
		"```json\n{\"merge\":false}\n```": `{"merge":false}`,
		"no json here":                    "no json here",
	}
	for in, want := range cases {
		if got := firstJSONObject(in); got != want {
			t.Errorf("firstJSONObject(%q) = %q, want %q", in, got, want)
		}
	}
}

func consolidateScaffold(t *testing.T) (*semantic.Store, *model.Router, *testllm.Fake, *testllm.Fake) {
	t.Helper()
	ss, err := semantic.Open(filepath.Join(t.TempDir(), "fact.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	reg, err := model.NewRegistry("")
	if err != nil {
		t.Fatal(err)
	}
	router := model.NewRouter(reg, slog.Default())
	fakeLLM, fakeEmb := testllm.New(), testllm.New()
	router.RegisterBackend("vllm", func(_ context.Context, p model.Profile, _ *slog.Logger) (any, error) {
		if p.Role == model.RoleEmbedder {
			return fakeEmb, nil
		}
		return fakeLLM, nil
	})
	return ss, router, fakeLLM, fakeEmb
}

func TestConsolidationJob_MergesDuplicateCluster(t *testing.T) {
	ctx := context.Background()
	ss, router, fakeLLM, fakeEmb := consolidateScaffold(t)

	seed := func(text string, v []float32, runs ...string) {
		if _, err := ss.Insert(ctx, &semantic.Fact{
			AgentID: "main", Fact: text, EmbedderID: "e", Embedding: v, Confidence: 0.8, SourceRunIDs: runs,
		}); err != nil {
			t.Fatal(err)
		}
	}
	seed("Tenant is a Go MCP framework", []float32{1, 0, 0, 0}, "run-b")
	seed("Tenant: an MCP framework written in Go", []float32{0.99, 0.08, 0, 0}, "run-a", "run-b")
	seed("Go-based project Tenant implements MCP", []float32{0.98, 0.05, 0.02, 0})
	seed("User develops on Windows", []float32{0, 1, 0, 0}, "run-c")

	fakeLLM.GenerateFn = func(_ context.Context, _ model.GenerateRequest) (*model.GenerateResponse, error) {
		return &model.GenerateResponse{Text: `{"merge":true,"fact":"Tenant is a Go MCP framework"}`, FinishReason: "stop"}, nil
	}
	fakeEmb.EmbedFn = func(_ context.Context, texts []string) ([][]float32, error) {
		out := make([][]float32, len(texts))
		for i := range texts {
			out[i] = []float32{0.97, 0.06, 0.01, 0}
		}
		return out, nil
	}

	if before, _ := ss.Count(ctx, false, false); before != 4 {
		t.Fatalf("seeded live=%d, want 4", before)
	}

	job := &ConsolidationJob{Semantic: ss, Router: router, AgentID: "main", ClusterThreshold: 0.9}
	res, err := job.Run(ctx)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if after, _ := ss.Count(ctx, false, false); after != 2 {
		t.Fatalf("live after consolidate = %d, want 2; summary=%q", after, res.Summary)
	}
	if !res.Changed {
		t.Fatalf("expected Changed=true; summary=%q", res.Summary)
	}
	live, err := ss.List(ctx, semantic.ListFilter{AgentIDs: []string{"main"}})
	if err != nil {
		t.Fatal(err)
	}
	_, sumProf, err := router.LLMForRole(ctx, job.summarizerRole())
	if err != nil {
		t.Fatal(err)
	}
	merged := 0
	for _, f := range live {
		o, ok, err := ss.Origin(ctx, f.ID)
		if err != nil {
			t.Fatal(err)
		}
		if ok {
			merged++
			if o.Job != "consolidate" || o.Model != sumProf.Model || o.Model == "" {
				t.Fatalf("merged fact origin = %+v, want consolidate by %q", o, sumProf.Model)
			}
			if !slices.Equal(f.SourceRunIDs, []string{"run-b", "run-a"}) || !slices.Equal(res.SourceRuns, []string{"run-a", "run-b"}) {
				t.Fatalf("merged fact runs %v, job source runs %v; want run-b, run-a and run-a, run-b", f.SourceRunIDs, res.SourceRuns)
			}
		}
	}
	if merged != 1 {
		t.Fatalf("%d live facts carry an origin, want the 1 merged fact", merged)
	}

	res2, err := job.Run(ctx)
	if err != nil {
		t.Fatalf("second Run: %v", err)
	}
	if res2.Changed {
		t.Fatalf("second run mutated: %q", res2.Summary)
	}
}

func TestConsolidationJob_DryRunWritesNothing(t *testing.T) {
	ctx := context.Background()
	ss, router, fakeLLM, _ := consolidateScaffold(t)
	for _, tc := range []struct {
		text string
		v    []float32
	}{{"A claim", []float32{1, 0, 0}}, {"A claim reworded", []float32{0.99, 0.05, 0}}} {
		if _, err := ss.Insert(ctx, &semantic.Fact{AgentID: "main", Fact: tc.text, EmbedderID: "e", Embedding: tc.v, Confidence: 0.8}); err != nil {
			t.Fatal(err)
		}
	}
	fakeLLM.GenerateFn = func(_ context.Context, _ model.GenerateRequest) (*model.GenerateResponse, error) {
		return &model.GenerateResponse{Text: `{"merge":true,"fact":"A merged claim"}`, FinishReason: "stop"}, nil
	}
	job := &ConsolidationJob{Semantic: ss, Router: router, AgentID: "main", ClusterThreshold: 0.9, DryRun: true}
	res, err := job.Run(ctx)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if after, _ := ss.Count(ctx, false, false); after != 2 {
		t.Fatalf("dry-run mutated store: live=%d, want 2", after)
	}
	if res.Changed {
		t.Fatalf("dry-run should report Changed=false; summary=%q", res.Summary)
	}
}

func TestConsolidationJob_DistinctClusterNotMerged(t *testing.T) {
	ctx := context.Background()
	ss, router, fakeLLM, _ := consolidateScaffold(t)
	_, _ = ss.Insert(ctx, &semantic.Fact{AgentID: "main", Fact: "User likes Go", EmbedderID: "e", Embedding: []float32{1, 0, 0}, Confidence: 0.8})
	_, _ = ss.Insert(ctx, &semantic.Fact{AgentID: "main", Fact: "User likes Rust", EmbedderID: "e", Embedding: []float32{0.99, 0.05, 0}, Confidence: 0.8})
	fakeLLM.GenerateFn = func(_ context.Context, _ model.GenerateRequest) (*model.GenerateResponse, error) {
		return &model.GenerateResponse{Text: `{"merge":false}`, FinishReason: "stop"}, nil
	}
	job := &ConsolidationJob{Semantic: ss, Router: router, AgentID: "main", ClusterThreshold: 0.9}
	res, err := job.Run(ctx)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if after, _ := ss.Count(ctx, false, false); after != 2 {
		t.Fatalf("distinct facts merged anyway: live=%d, want 2", after)
	}
	if res.Changed {
		t.Fatalf("nothing should change; summary=%q", res.Summary)
	}
}

func TestConsolidationJob_HolisticGroupsByMeaning(t *testing.T) {
	ctx := context.Background()
	ss, router, fakeLLM, fakeEmb := consolidateScaffold(t)
	seed := func(text string, v []float32) {
		if _, err := ss.Insert(ctx, &semantic.Fact{AgentID: "main", Fact: text, EmbedderID: "e", Embedding: v, Confidence: 0.8}); err != nil {
			t.Fatal(err)
		}
	}
	seed("Tenant is a Go MCP framework", []float32{1, 0, 0})
	seed("Tenant: an MCP framework written in Go", []float32{0, 1, 0})
	seed("User develops on Windows", []float32{0, 0, 1})

	fakeLLM.GenerateFn = func(_ context.Context, _ model.GenerateRequest) (*model.GenerateResponse, error) {
		return &model.GenerateResponse{Text: `{"groups":[{"members":[1,2],"fact":"Tenant is a Go MCP framework"}]}`, FinishReason: "stop"}, nil
	}
	fakeEmb.EmbedFn = func(_ context.Context, texts []string) ([][]float32, error) {
		out := make([][]float32, len(texts))
		for i := range texts {
			out[i] = []float32{0.5, 0.5, 0}
		}
		return out, nil
	}

	job := &ConsolidationJob{Semantic: ss, Router: router, AgentID: "main", Holistic: true}
	res, err := job.Run(ctx)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if after, _ := ss.Count(ctx, false, false); after != 2 {
		t.Fatalf("holistic live=%d, want 2; summary=%q", after, res.Summary)
	}
	if !res.Changed {
		t.Fatalf("expected Changed=true; summary=%q", res.Summary)
	}
}

type schemaRefusingServer struct{ asked, bare atomic.Int32 }

func (s *schemaRefusingServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var body map[string]json.RawMessage
	_ = json.NewDecoder(r.Body).Decode(&body)
	if body["guided_json"] != nil || body["response_format"] != nil {
		if body["response_format"] != nil {
			s.asked.Add(1)
		}
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"error":{"message":"guided_json is not supported"}}`)
		return
	}
	s.bare.Add(1)
	reply, _ := json.Marshal(`Here are the groups: {"groups":[{"members":[1,2],"fact":"Tenant is a Go MCP framework"}]} Done.`)
	_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":`+string(reply)+`},"finish_reason":"stop"}]}`)
}

func TestConsolidationJob_CompletesWhenTheServerRefusesTheSchema(t *testing.T) {
	ctx := context.Background()
	ss, router, _, fakeEmb := consolidateScaffold(t)
	srv := &schemaRefusingServer{}
	ts := httptest.NewServer(srv)
	defer ts.Close()
	router.RegisterBackend("vllm", func(ctx context.Context, p model.Profile, log *slog.Logger) (any, error) {
		if p.Role == model.RoleEmbedder {
			return fakeEmb, nil
		}
		if !p.SupportsGrammar {
			t.Errorf("profile %s does not support a grammar, so it would send no shape field", p.ID)
		}
		p.Endpoint = ts.URL
		return vllm.New(ctx, p, log)
	})
	fakeEmb.EmbedFn = func(_ context.Context, texts []string) ([][]float32, error) {
		out := make([][]float32, len(texts))
		for i := range texts {
			out[i] = []float32{0.5, 0.5, 0}
		}
		return out, nil
	}
	for i, text := range []string{"Tenant is a Go MCP framework", "Tenant: an MCP framework written in Go", "User develops on Windows"} {
		v := make([]float32, 3)
		v[i] = 1
		if _, err := ss.Insert(ctx, &semantic.Fact{AgentID: "main", Fact: text, EmbedderID: "e", Embedding: v, Confidence: 0.8}); err != nil {
			t.Fatal(err)
		}
	}

	job := &ConsolidationJob{Semantic: ss, Router: router, AgentID: "main", Holistic: true}
	res, err := job.Run(ctx)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if after, _ := ss.Count(ctx, false, false); after != 2 || !res.Changed {
		t.Fatalf("live=%d changed=%v, want 2 facts after a merge; summary=%q", after, res.Changed, res.Summary)
	}
	if srv.asked.Load() != 1 || srv.bare.Load() != 1 {
		t.Fatalf("%d requests with response_format and %d without, want one of each", srv.asked.Load(), srv.bare.Load())
	}
}
