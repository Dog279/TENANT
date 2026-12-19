package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"tenant/internal/memory/episodic"
	"tenant/internal/memory/ftsutil"
	"tenant/internal/memory/semantic"
	"tenant/internal/model"
)

type memorySearchDispatcher struct {
	selfName string
	semantic *semantic.Store
	episodic *episodic.Store
	embedder model.Embedder
}

func newMemorySearchDispatcher(name string, sem *semantic.Store, epi *episodic.Store, emb model.Embedder) *memorySearchDispatcher {
	if name == "" {
		name = "this tenant"
	}
	return &memorySearchDispatcher{selfName: name, semantic: sem, episodic: epi, embedder: emb}
}

func (d *memorySearchDispatcher) Tools() []model.ToolSpec {
	return []model.ToolSpec{{
		Name:         "memory_search",
		Description:  "Recall from your own long-term memory — stored facts + past episodes — by semantic + keyword search. Covers your FULL memory (private included). Use when asked what you know/remember or about earlier conversations. With host, searches that fleet machine's memory instead (after a fleet call to it in this conversation).",
		Parameters:   json.RawMessage(`{"type":"object","properties":{"query":{"type":"string"},"k":{"type":"integer","description":"max results per store (default 8)"},"host":{"type":"string","description":"a fleet machine's name: search its memory instead of yours"}},"required":["query"]}`),
		ResultLabels: []model.InfoFlowLabel{{Sensitivity: model.SensitivitySensitive, Provenance: model.ProvenanceMemory}},
		Outbound:     true,
	}}
}

func (d *memorySearchDispatcher) Dispatch(ctx context.Context, call model.ToolCall) (string, bool, error) {
	if call.Name != "memory_search" {
		return "unknown tool: " + call.Name, true, nil
	}
	var a struct {
		peerSearchArgs
		Host string `json:"host"`
	}
	if len(call.Arguments) > 0 {
		_ = json.Unmarshal(call.Arguments, &a)
	}
	q := strings.TrimSpace(a.Query)
	if q == "" {
		return "query is required", true, nil
	}
	k := clampK(a.K)
	if host := strings.TrimSpace(a.Host); host != "" {
		out, isErr := fleetMemorySearch(ctx, host, q, k, d.embedder)
		return out, isErr, nil
	}

	var embedding []float32
	if d.embedder != nil {
		if vecs, err := d.embedder.Embed(ctx, []string{q}); err == nil && len(vecs) == 1 {
			embedding = vecs[0]
		}
	}
	kw := ftsutil.Sanitize(q)

	var facts, episodes strings.Builder
	nFacts, nEps := 0, 0
	if d.semantic != nil {
		if hits, err := d.semantic.Search(ctx, semantic.Query{Embedding: embedding, Keywords: kw, K: k}); err == nil {
			nFacts = len(hits)
			for _, h := range hits {
				fmt.Fprintf(&facts, "- %s (%s, confidence %.2f)\n", capSnippet(h.Fact.Fact), h.Fact.Visibility, h.Fact.Confidence)
			}
		}
	}
	if d.episodic != nil {
		if hits, err := d.episodic.Search(ctx, episodic.Query{Embedding: embedding, Keywords: kw, K: k}); err == nil {
			nEps = len(hits)
			for _, h := range hits {
				e := h.Episode
				fmt.Fprintf(&episodes, "[%s, %s] %s -> %s\n", e.Timestamp.Format("2006-01-02"), e.Visibility, capSnippet(e.Prompt), capSnippet(e.Response))
			}
		}
	}
	if nFacts == 0 && nEps == 0 {
		return "(no results)", false, nil
	}

	var b strings.Builder
	fmt.Fprintf(&b, "## Memory from %s\n", d.selfName)
	if nFacts > 0 {
		fmt.Fprintf(&b, "### Facts (%d)\n%s", nFacts, facts.String())
	}
	if nEps > 0 {
		fmt.Fprintf(&b, "### Episodes (%d)\n%s", nEps, episodes.String())
	}
	return strings.TrimRight(b.String(), "\n"), false, nil
}
