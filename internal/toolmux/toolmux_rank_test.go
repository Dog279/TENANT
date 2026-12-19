package toolmux

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"
	"testing"

	"tenant/internal/agent"
	"tenant/internal/model"
)

type rankFakeEmbedder struct {
	mu     sync.Mutex
	byDesc map[string][]float32
	err    error
	calls  int
	lastN  int
}

func (f *rankFakeEmbedder) Embed(_ context.Context, texts []string) ([][]float32, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.lastN = len(texts)
	if f.err != nil {
		return nil, f.err
	}
	out := make([][]float32, len(texts))
	for i, t := range texts {
		if v, ok := f.byDesc[t]; ok {
			out[i] = v
			continue
		}
		out[i] = []float32{0, 0, 0, 1}
	}
	return out, nil
}

type rankFakePlugin struct {
	specs []model.ToolSpec
}

func (p *rankFakePlugin) Tools() []model.ToolSpec { return p.specs }
func (p *rankFakePlugin) Dispatch(_ context.Context, _ model.ToolCall) (string, bool, error) {
	return "ok", false, nil
}

func newRankMux(t *testing.T, n int) *Mux {
	t.Helper()
	m := &Mux{
		byName:     map[string]*toolEntry{},
		activators: map[string]func() (Plugin, func(), error){},
		activated:  map[string]bool{},
	}
	specs := make([]model.ToolSpec, n)
	for i := 0; i < n; i++ {
		specs[i] = model.ToolSpec{
			Name:        fmt.Sprintf("tool_%02d", i),
			Description: fmt.Sprintf("tool %d description", i),
			Parameters:  json.RawMessage(`{"type":"object"}`),
		}
	}
	m.Add("test", &rankFakePlugin{specs: specs})
	return m
}

func toolNames(specs []model.ToolSpec) []string {
	out := make([]string, len(specs))
	for i, s := range specs {
		out[i] = s.Name
	}
	return out
}

func TestToolMuxSearch_BelowThresholdPassesThrough(t *testing.T) {
	m := newRankMux(t, RankActivateThreshold-1)
	m.SetEmbedder("test-emb", &rankFakeEmbedder{})
	got, err := m.Search(context.Background(), []float32{1, 0, 0, 0}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != RankActivateThreshold-1 {
		t.Errorf("below threshold should return all enabled; got %d want %d",
			len(got), RankActivateThreshold-1)
	}
}

func TestToolMuxSearch_NilEmbedderPassesThrough(t *testing.T) {
	m := newRankMux(t, RankActivateThreshold+10)
	got, _ := m.Search(context.Background(), []float32{1, 0, 0, 0}, 0)
	if len(got) != RankActivateThreshold+10 {
		t.Errorf("nil embedder should return all enabled; got %d", len(got))
	}
}

func TestToolMuxSearch_NilQueryEmbeddingPassesThrough(t *testing.T) {
	m := newRankMux(t, RankActivateThreshold+10)
	m.SetEmbedder("test-emb", &rankFakeEmbedder{})
	got, _ := m.Search(context.Background(), nil, 0)
	if len(got) != RankActivateThreshold+10 {
		t.Errorf("nil query emb should return all enabled; got %d", len(got))
	}
}

func TestToolMuxSearch_RanksByCosineAtScale(t *testing.T) {
	const n = 25
	m := newRankMux(t, n)
	m.byName["tool_05"].spec.Description = "HOT match"
	m.byName["tool_20"].spec.Description = "COLD match"
	emb := &rankFakeEmbedder{byDesc: map[string][]float32{
		"HOT match":  {1, 0, 0, 0},
		"COLD match": {0, 1, 0, 0},
	}}
	m.SetEmbedder("test-emb", emb)

	got, err := m.Search(context.Background(), []float32{1, 0, 0, 0}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) >= n {
		t.Fatalf("expected ranking to trim; got %d of %d", len(got), n)
	}
	if len(got) < rankMinKeepFloor {
		t.Fatalf("violated rankMinKeepFloor=%d, got %d", rankMinKeepFloor, len(got))
	}
	names := toolNames(got)
	if got[0].Name != "tool_05" {
		t.Errorf("HOT match should rank first; got %q at top of %v", got[0].Name, names)
	}
	for _, s := range got {
		if s.Name == "tool_20" {
			t.Errorf("COLD match should be dropped; appears in %v", names)
		}
	}
}

func TestToolMuxSearch_FloorPreserved(t *testing.T) {
	const n = rankMinKeepFloor + 2
	if n < RankActivateThreshold {
		t.Skipf("need catalog above threshold to exercise ranking; threshold=%d", RankActivateThreshold)
	}
	m := newRankMux(t, n)
	emb := &rankFakeEmbedder{}
	m.SetEmbedder("test-emb", emb)
	got, _ := m.Search(context.Background(), []float32{1, 0, 0, 0}, 0)
	if len(got) < rankMinKeepFloor {
		t.Errorf("dropped below floor; got %d want >= %d", len(got), rankMinKeepFloor)
	}
}

func TestToolMuxSearch_StableTieBreak(t *testing.T) {
	const n = RankActivateThreshold + 5
	m := newRankMux(t, n)
	emb := &rankFakeEmbedder{byDesc: map[string][]float32{}}
	for i := 0; i < n; i++ {
		emb.byDesc[fmt.Sprintf("tool %d description", i)] = []float32{1, 0, 0, 0}
	}
	m.SetEmbedder("test-emb", emb)

	got1, _ := m.Search(context.Background(), []float32{1, 0, 0, 0}, 0)
	got2, _ := m.Search(context.Background(), []float32{1, 0, 0, 0}, 0)
	if !sortedEqual(toolNames(got1), toolNames(got2)) {
		t.Errorf("non-stable ordering across calls:\n  %v\n  %v", got1, got2)
	}
	names := toolNames(got1)
	want := append([]string(nil), names...)
	sort.Strings(want)
	if !sortedEqual(names, want) {
		t.Errorf("tie-break should be alphabetical; got %v want %v", names, want)
	}
}

func sortedEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestToolMuxSearch_EmbedErrorFallsBackToUnranked(t *testing.T) {
	const n = RankActivateThreshold + 5
	m := newRankMux(t, n)
	emb := &rankFakeEmbedder{err: errors.New("embedder down")}
	m.SetEmbedder("test-emb", emb)
	got, err := m.Search(context.Background(), []float32{1, 0, 0, 0}, 0)
	if err != nil {
		t.Fatalf("Search must not propagate embed errors: %v", err)
	}
	if len(got) != n {
		t.Errorf("embed error should fall back to full enabled set; got %d want %d", len(got), n)
	}
}

func TestToolMuxSearch_PrecomputeRunsOnce(t *testing.T) {
	const n = RankActivateThreshold + 5
	m := newRankMux(t, n)
	emb := &rankFakeEmbedder{}
	m.SetEmbedder("test-emb", emb)
	_, _ = m.Search(context.Background(), []float32{1, 0, 0, 0}, 0)
	_, _ = m.Search(context.Background(), []float32{1, 0, 0, 0}, 0)
	_, _ = m.Search(context.Background(), []float32{1, 0, 0, 0}, 0)
	if emb.calls != 1 {
		t.Errorf("precompute should run exactly once; embedder Embed calls=%d", emb.calls)
	}
}

func TestToolMuxSearch_FingerprintChangeInvalidatesCache(t *testing.T) {
	const n = RankActivateThreshold + 5
	m := newRankMux(t, n)
	emb1 := &rankFakeEmbedder{}
	m.SetEmbedder("emb-v1", emb1)
	_, _ = m.Search(context.Background(), []float32{1, 0, 0, 0}, 0)
	if emb1.calls != 1 {
		t.Fatalf("precompute should run once on emb-v1; got %d", emb1.calls)
	}
	emb2 := &rankFakeEmbedder{}
	m.SetEmbedder("emb-v2", emb2)
	_, _ = m.Search(context.Background(), []float32{1, 0, 0, 0}, 0)
	if emb2.calls != 1 {
		t.Errorf("fingerprint change should trigger re-precompute on new embedder; got %d", emb2.calls)
	}
}

func TestToolMuxSearch_AddInvalidatesCache(t *testing.T) {
	const n = RankActivateThreshold + 5
	m := newRankMux(t, n)
	emb := &rankFakeEmbedder{}
	m.SetEmbedder("test-emb", emb)
	_, _ = m.Search(context.Background(), []float32{1, 0, 0, 0}, 0)
	if emb.calls != 1 {
		t.Fatalf("first Search should precompute; calls=%d", emb.calls)
	}
	m.Add("late", &rankFakePlugin{specs: []model.ToolSpec{{
		Name:        "late_tool",
		Description: "added after initial precompute",
		Parameters:  json.RawMessage(`{"type":"object"}`),
	}}})
	_, _ = m.Search(context.Background(), []float32{1, 0, 0, 0}, 0)
	if emb.calls != 2 {
		t.Errorf("add() should invalidate cache; expected re-precompute (calls=2), got %d", emb.calls)
	}
	if emb.lastN != n+1 {
		t.Errorf("re-precompute should batch ALL tools including the new one; got batch size %d want %d", emb.lastN, n+1)
	}
}

func TestToolMuxSearch_DisabledToolsAbsent(t *testing.T) {
	const n = RankActivateThreshold + 5
	m := newRankMux(t, n)
	emb := &rankFakeEmbedder{}
	m.SetEmbedder("test-emb", emb)
	_, _, _ = m.SetEnabled("tool_03", false)
	got, _ := m.Search(context.Background(), []float32{1, 0, 0, 0}, 0)
	for _, s := range got {
		if s.Name == "tool_03" {
			t.Errorf("disabled tool appeared in ranked output: %v", toolNames(got))
		}
	}
}

func TestToolMux_StillSatisfiesToolRegistry(t *testing.T) {
	var _ agent.ToolRegistry = (*Mux)(nil)
	m := newRankMux(t, 3)
	if _, ok := m.Get("tool_00"); !ok {
		t.Error("Get broken for known tool")
	}
	if len(m.All()) != 3 {
		t.Errorf("All() should return 3; got %d", len(m.All()))
	}
}

func TestToolMuxSearch_SetEmbedderNilDisablesRanking(t *testing.T) {
	const n = RankActivateThreshold + 5
	m := newRankMux(t, n)
	emb := &rankFakeEmbedder{}
	m.SetEmbedder("test-emb", emb)
	_, _ = m.Search(context.Background(), []float32{1, 0, 0, 0}, 0)
	m.SetEmbedder("", nil)
	got, _ := m.Search(context.Background(), []float32{1, 0, 0, 0}, 0)
	if len(got) != n {
		t.Errorf("nil embedder should return all; got %d", len(got))
	}
}

func TestRankConstants_AreSensible(t *testing.T) {
	if rankMinKeepFloor <= 0 {
		t.Errorf("rankMinKeepFloor must be > 0; got %d", rankMinKeepFloor)
	}
	if RankActivateThreshold <= rankMinKeepFloor {
		t.Errorf("rankActivateThreshold (%d) should exceed rankMinKeepFloor (%d) or ranking activates with nothing to drop",
			RankActivateThreshold, rankMinKeepFloor)
	}
	if rankDropFraction < 2 {
		t.Errorf("rankDropFraction=%d would drop ≥50%% of catalog — too aggressive", rankDropFraction)
	}
}
