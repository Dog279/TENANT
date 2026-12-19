package peering

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"tenant/internal/httplimits"
)

func TestPeerHTTPServerLimitsConfigured(t *testing.T) {
	srv := newPeerHTTPServer(http.NotFoundHandler())
	if srv.ReadHeaderTimeout != httplimits.ReadHeaderTimeout {
		t.Errorf("ReadHeaderTimeout = %v, want %v", srv.ReadHeaderTimeout, httplimits.ReadHeaderTimeout)
	}
	if srv.IdleTimeout != httplimits.IdleTimeout {
		t.Errorf("IdleTimeout = %v, want %v", srv.IdleTimeout, httplimits.IdleTimeout)
	}
	if srv.MaxHeaderBytes != httplimits.MaxHeaderBytes {
		t.Errorf("MaxHeaderBytes = %d, want %d", srv.MaxHeaderBytes, httplimits.MaxHeaderBytes)
	}
	if srv.WriteTimeout != 0 {
		t.Errorf("WriteTimeout = %v, want zero for streaming MCP responses", srv.WriteTimeout)
	}
}

func TestPairOversizedBodyRejectedBeforeApproval(t *testing.T) {
	store, err := LoadStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	approved := false
	l, err := NewListener(ListenerConfig{
		Store:  store,
		SelfID: "self",
		PairApprover: func(context.Context, string) bool {
			approved = true
			return true
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, pairPath, strings.NewReader(strings.Repeat("x", maxPairBody+1)))
	req.ContentLength = -1
	rec := httptest.NewRecorder()
	l.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusRequestEntityTooLarge)
	}
	if approved {
		t.Fatal("oversized unauthenticated body reached the approval prompt")
	}
}

func dialClient(t *testing.T, ctx context.Context, url, token string) (*mcp.ClientSession, error) {
	t.Helper()
	httpClient := &http.Client{Transport: bearerRoundTripper{token: token, base: http.DefaultTransport}}
	transport := &mcp.StreamableClientTransport{Endpoint: url, HTTPClient: httpClient, DisableStandaloneSSE: true}
	client := mcp.NewClient(&mcp.Implementation{Name: "tenant", Version: "test"}, nil)
	return client.Connect(ctx, transport, nil)
}

func pairedListener(t *testing.T, reg ToolRegistrar) (*httptest.Server, string, *Store) {
	t.Helper()
	dir := t.TempDir()
	store, _ := LoadStore(dir)
	if _, err := store.CreateInvite("hub", "hub-id", "https://hub", "", time.Hour, "spoke"); err != nil {
		t.Fatal(err)
	}
	p, _ := store.Get("spoke")
	l, err := NewListener(ListenerConfig{Store: store, SelfID: "hub-id", SelfVersion: "1.0", Registrar: reg})
	if err != nil {
		t.Fatal(err)
	}
	return httptest.NewServer(l.Handler()), p.Token, store
}

func TestListener_AuthAndHandshake(t *testing.T) {
	srv, token, _ := pairedListener(t, nil)
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	sess, err := dialClient(t, ctx, srv.URL, token)
	if err != nil {
		t.Fatalf("connect with good token: %v", err)
	}
	defer sess.Close()
	res, err := sess.CallTool(ctx, &mcp.CallToolParams{Name: "peer_hello"})
	if err != nil {
		t.Fatalf("peer_hello: %v", err)
	}
	hr, _ := res.StructuredContent.(map[string]any)
	if hr["instance_id"] != "hub-id" {
		t.Errorf("hello instance_id = %v, want hub-id", hr["instance_id"])
	}
	if pv := fmt.Sprint(hr["protocol_version"]); pv != fmt.Sprint(PeerProtocolVersion) {
		t.Errorf("hello protocol_version = %v, want %d", hr["protocol_version"], PeerProtocolVersion)
	}
	if hr["you"] != "spoke" {
		t.Errorf("hello should echo the caller name 'spoke', got %v", hr["you"])
	}

	if bad, err := dialClient(t, ctx, srv.URL, "nope"); err == nil {
		bad.Close()
		t.Error("connect with wrong token must fail")
	}
}

func TestListener_RevokeLandsNextCall(t *testing.T) {
	srv, token, store := pairedListener(t, nil)
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	sess, err := dialClient(t, ctx, srv.URL, token)
	if err != nil {
		t.Fatalf("precondition connect: %v", err)
	}
	sess.Close()

	if _, err := store.Revoke("spoke"); err != nil {
		t.Fatal(err)
	}
	touch(t, store.path)

	if bad, err := dialClient(t, ctx, srv.URL, token); err == nil {
		bad.Close()
		t.Error("revoked token must be rejected on the next call")
	}
}

func TestListener_ScopedShareGate(t *testing.T) {
	dir := t.TempDir()
	store, _ := LoadStore(dir)
	store.CreateInvite("hub", "hub-id", "https://hub", "", time.Hour, "spoke")
	store.SetShare("spoke", "memory", true)
	p, _ := store.Get("spoke")

	reg := func(s *mcp.Server, pc PeerContext) {
		if pc.Share.Memory {
			mcp.AddTool(s, &mcp.Tool{Name: "peer_memory_search", Description: "scoped"},
				func(_ context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
					return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "ok for " + pc.Name}}}, nil, nil
				})
		}
	}
	l, _ := NewListener(ListenerConfig{Store: store, SelfID: "hub-id", SelfVersion: "1.0", Registrar: reg})
	srv := httptest.NewServer(l.Handler())
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	sess, err := dialClient(t, ctx, srv.URL, p.Token)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	tools, _ := sess.ListTools(ctx, nil)
	hasMem := false
	for _, tl := range tools.Tools {
		if tl.Name == "peer_memory_search" {
			hasMem = true
		}
	}
	if !hasMem {
		t.Error("memory=true peer should see peer_memory_search in the scoped server")
	}
}

func TestPeerContext_CurrentShareIsLive(t *testing.T) {
	dir := t.TempDir()
	store, _ := LoadStore(dir)
	store.CreateInvite("hub", "hub-id", "https://hub", "", time.Hour, "spoke")
	store.SetShare("spoke", "memory", true)

	pc := PeerContext{Name: "spoke", Share: SharePolicy{Memory: true}, store: store}
	if !pc.CurrentShare().Memory {
		t.Fatal("precondition: memory should be on")
	}
	store.SetShare("spoke", "memory", false)
	if pc.CurrentShare().Memory {
		t.Error("CurrentShare must reflect the live downgrade, not the connect-time snapshot")
	}
	if !pc.Share.Memory {
		t.Error("the connect-time snapshot is intentionally unchanged (used only for tools/list visibility)")
	}
}

func TestCheckBindPolicy(t *testing.T) {
	cases := []struct {
		addr    string
		overlay bool
		tls     bool
		ok      bool
	}{
		{"127.0.0.1:9100", false, false, true},
		{"localhost:9100", false, false, true},
		{"[::1]:9100", false, false, true},
		{"0.0.0.0:9100", false, false, false},
		{":9100", false, false, false},
		{"", false, false, false},
		{":9100", true, false, true},
		{"0.0.0.0:9100", false, true, true},
		{"192.168.1.5:9100", false, false, false},
		{"192.168.1.5:9100", false, true, true},
		{"192.168.1.5:9100", true, false, true},
	}
	for _, tc := range cases {
		err := CheckBindPolicy(tc.addr, tc.overlay, tc.tls)
		if tc.ok && err != nil {
			t.Errorf("CheckBindPolicy(%q, overlay=%v, tls=%v) = %v, want ok", tc.addr, tc.overlay, tc.tls, err)
		}
		if !tc.ok && err == nil {
			t.Errorf("CheckBindPolicy(%q, overlay=%v, tls=%v) = nil, want refusal", tc.addr, tc.overlay, tc.tls)
		}
	}
}

func touch(t *testing.T, path string) {
	t.Helper()
	future := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(path, future, future); err != nil {
		t.Fatal(err)
	}
}
