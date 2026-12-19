package toolmux

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"tenant/internal/model"
)

func TestToolMuxSearch_MaxToolsCapTrimsHard(t *testing.T) {
	const n = 40
	m := newRankMux(t, n)
	m.SetEmbedder("test-emb", &rankFakeEmbedder{})

	got0, _ := m.Search(context.Background(), []float32{1, 0, 0, 0}, 0)
	if len(got0) != 30 {
		t.Errorf("no cap should keep 75%% (30 of 40); got %d", len(got0))
	}
	got12, _ := m.Search(context.Background(), []float32{1, 0, 0, 0}, 12)
	if len(got12) != 12 {
		t.Errorf("MaxToolsPerCall=12 should cap to 12; got %d", len(got12))
	}
}

func TestToolMuxSearch_FloorBeatsTinyCap(t *testing.T) {
	const n = 40
	m := newRankMux(t, n)
	m.SetEmbedder("test-emb", &rankFakeEmbedder{})
	got, _ := m.Search(context.Background(), []float32{1, 0, 0, 0}, 3)
	if len(got) != rankMinKeepFloor {
		t.Errorf("cap below floor should be raised to floor=%d; got %d", rankMinKeepFloor, len(got))
	}
}

func TestToolMuxSearch_CoreSetNeverRankedOut(t *testing.T) {
	const n = 25
	m := newRankMux(t, n)
	m.Add("osplug", &rankFakePlugin{specs: []model.ToolSpec{{
		Name: "os_exec", Description: "COLD core", Parameters: json.RawMessage(`{"type":"object"}`),
	}}})
	emb := &rankFakeEmbedder{byDesc: map[string][]float32{"COLD core": {0, 1, 0, 0}}}
	for i := 0; i < n; i++ {
		emb.byDesc[fmt.Sprintf("tool %d description", i)] = []float32{1, 0, 0, 0}
	}
	m.SetEmbedder("test-emb", emb)

	got, _ := m.Search(context.Background(), []float32{1, 0, 0, 0}, 12)
	found := false
	for _, s := range got {
		if s.Name == "os_exec" {
			found = true
		}
	}
	if !found {
		t.Errorf("core tool os_exec must be force-included despite COLD rank + cap; surfaced=%v", toolNames(got))
	}
}

func TestToolMuxSearch_DimMismatchFallsBack(t *testing.T) {
	const n = RankActivateThreshold + 5
	m := newRankMux(t, n)
	m.SetEmbedder("test-emb", &rankFakeEmbedder{})
	if got := mustSearch(t, m, []float32{1, 0, 0, 0}, 0); len(got) >= n {
		t.Fatalf("4-d query should rank (trim); got %d of %d", len(got), n)
	}
	got := mustSearch(t, m, []float32{1, 0, 0}, 0)
	if len(got) != n {
		t.Errorf("dim mismatch should fall back to the full enabled set; got %d want %d", len(got), n)
	}
	ranked, _, _, reason, _ := m.RankingStatus()
	if ranked || !strings.Contains(reason, "dim mismatch") {
		t.Errorf("dim guard should record a mismatch fallback; ranked=%v reason=%q", ranked, reason)
	}
}

func TestToolMuxSearch_AdoptLiveMCPInvalidatesCache(t *testing.T) {
	const n = RankActivateThreshold + 5
	m := newRankMux(t, n)
	emb := &rankFakeEmbedder{}
	m.SetEmbedder("test-emb", emb)
	_, _ = m.Search(context.Background(), []float32{1, 0, 0, 0}, 0)
	if emb.calls != 1 {
		t.Fatalf("first Search should precompute once; calls=%d", emb.calls)
	}
	m.adoptLiveMCP("mcp:remote", &rankFakePlugin{specs: []model.ToolSpec{{
		Name: "remote_tool", Description: "adopted remote tool", Parameters: json.RawMessage(`{"type":"object"}`),
	}}}, nil)
	_, _ = m.Search(context.Background(), []float32{1, 0, 0, 0}, 0)
	if emb.calls != 2 {
		t.Errorf("adoptLiveMCP should invalidate cache → re-precompute (calls=2); got %d", emb.calls)
	}
	if emb.lastN != n+1 {
		t.Errorf("re-precompute should batch the adopted tool too; lastN=%d want %d", emb.lastN, n+1)
	}
}

func mustSearch(t *testing.T, m *Mux, q []float32, maxTools int) []model.ToolSpec {
	t.Helper()
	got, err := m.Search(context.Background(), q, maxTools)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	return got
}

func TestToolMux_PinnedToolsAreAlwaysInTheWorkingSet(t *testing.T) {
	const n = 25
	m := newRankMux(t, n)
	m.Add("fleet", &rankFakePlugin{specs: []model.ToolSpec{{
		Name: "fleet_status", Description: "COLD pinned", Parameters: json.RawMessage(`{"type":"object"}`),
	}}})
	emb := &rankFakeEmbedder{byDesc: map[string][]float32{"COLD pinned": {0, 1, 0, 0}}}
	for i := 0; i < n; i++ {
		emb.byDesc[fmt.Sprintf("tool %d description", i)] = []float32{1, 0, 0, 0}
	}
	m.SetEmbedder("test-emb", emb)
	has := func(specs []model.ToolSpec) bool {
		return strings.Contains(","+strings.Join(toolNames(specs), ",")+",", ",fleet_status,")
	}
	if got, _ := m.Search(context.Background(), []float32{1, 0, 0, 0}, 12); has(got) || has(m.CoreTools()) {
		t.Fatal("an unpinned cold tool should be ranked out and not core")
	}
	m.Pin("fleet_status")
	if got, _ := m.Search(context.Background(), []float32{1, 0, 0, 0}, 12); !has(got) {
		t.Errorf("a pinned tool must survive ranking; surfaced=%v", toolNames(got))
	}
	if !has(m.CoreTools()) {
		t.Errorf("a pinned tool must be in CoreTools; got %v", toolNames(m.CoreTools()))
	}
	if _, _, err := m.SetEnabled("fleet_status", false); err != nil {
		t.Fatal(err)
	}
	if got, _ := m.Search(context.Background(), []float32{1, 0, 0, 0}, 12); has(got) || has(m.CoreTools()) {
		t.Error("a disabled pinned tool must not be offered")
	}
}
