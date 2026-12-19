package main

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"tenant/internal/memory/semantic"
	"tenant/internal/model"
	"tenant/internal/peering"
	"tenant/internal/plugins/mcpremote"
)

func TestPeerKnowledge_EndToEnd(t *testing.T) {
	ctx := context.Background()

	dir := t.TempDir()
	ss, err := semantic.Open(dir + "/facts.db")
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	mustInsert(t, ss, &semantic.Fact{AgentID: "main", EmbedderID: "test/0", Fact: "the zebra deployment runbook lives in the ops vault", Visibility: semantic.VisibilityShared, Confidence: 0.9, Embedding: []float32{0.1, 0.2, 0.3}})
	mustInsert(t, ss, &semantic.Fact{AgentID: "main", EmbedderID: "test/0", Fact: "the zebra root password is hunter2", Visibility: semantic.VisibilityPrivate, Confidence: 0.9, Embedding: []float32{0.1, 0.2, 0.3}})

	store, _ := peering.LoadStore(dir)
	store.CreateInvite("hub", "hub-id", "https://hub", "", time.Hour, "spoke")
	store.SetShare("spoke", "memory", true)
	p, _ := store.Get("spoke")

	deps := peerToolDeps{selfName: "hubtest", semantic: ss}
	l, _ := peering.NewListener(peering.ListenerConfig{
		Store: store, SelfID: "hub-id", SelfVersion: "test",
		Registrar: peerKnowledgeRegistrar(deps),
	})
	srv := httptest.NewServer(l.Handler())
	defer srv.Close()

	d, cleanup, err := mcpremote.OpenStatic(ctx, mcpremote.StaticConfig{
		ServerURL: srv.URL, Token: p.Token, Label: "peer:hub",
		UngateTools: peerFederationTools,
	}, mcpremote.Policy{})
	if err != nil {
		t.Fatalf("OpenStatic: %v", err)
	}
	defer cleanup()

	out, isErr, err := d.Dispatch(ctx, model.ToolCall{Name: "peer_memory_search", Arguments: []byte(`{"query":"zebra"}`)})
	if err != nil || isErr {
		t.Fatalf("peer_memory_search errored: isErr=%v err=%v out=%q", isErr, err, out)
	}
	if !strings.Contains(out, "runbook") {
		t.Errorf("shared fact should be returned; got %q", out)
	}
	if strings.Contains(out, "hunter2") || strings.Contains(strings.ToLower(out), "root password") {
		t.Fatalf("PRIVATE memory leaked across the peer boundary: %q", out)
	}
	if !strings.Contains(out, "hubtest") {
		t.Errorf("result should carry provenance (serving instance name); got %q", out)
	}

	store.SetShare("spoke", "memory", false)
	out2, isErr2, _ := d.Dispatch(ctx, model.ToolCall{Name: "peer_memory_search", Arguments: []byte(`{"query":"zebra"}`)})
	if !isErr2 || !strings.Contains(strings.ToLower(out2), "denied") {
		t.Errorf("after memory=off the query must be DENIED at call time; got isErr=%v out=%q", isErr2, out2)
	}
}

func mustInsert(t *testing.T, ss *semantic.Store, f *semantic.Fact) {
	t.Helper()
	if _, err := ss.Insert(context.Background(), f); err != nil {
		t.Fatalf("seed fact: %v", err)
	}
}
