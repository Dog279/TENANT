package mcpremote

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/oauth2"
	"tenant/internal/model"
	"tenant/internal/secrets"
)

func TestPersistentHandler_ServesCachedToken(t *testing.T) {
	dir := t.TempDir()
	const server = "https://srv.example/v1/mcp"
	path := tokenCachePath(dir, server)
	if err := saveTokenCache(path, &tokenCache{
		ServerURL: server,
		ClientID:  "client-x",
		AuthURL:   "https://as.example/authorize",
		TokenURL:  "https://as.example/token",
		Token:     &oauth2.Token{AccessToken: "cached-abc", TokenType: "Bearer", Expiry: time.Now().Add(time.Hour)},
	}); err != nil {
		t.Fatal(err)
	}
	if report := secrets.Probe(path); !report.Protected {
		t.Errorf("token cache is not protected: %+v", report)
	}

	h := newPersistentHandler(server, "http://127.0.0.1:8765/callback", "Tenant", path, false, nil, http.DefaultClient, nil)
	ts, err := h.TokenSource(context.Background())
	if err != nil || ts == nil {
		t.Fatalf("expected a token source from cache: ts=%v err=%v", ts, err)
	}
	tok, err := ts.Token()
	if err != nil || tok.AccessToken != "cached-abc" {
		t.Fatalf("cached token not served: tok=%v err=%v", tok, err)
	}
}

func TestPersistentHandler_NonInteractiveFailsClosed(t *testing.T) {
	dir := t.TempDir()
	const server = "https://srv.example/v1/mcp"
	h := newPersistentHandler(server, "http://127.0.0.1:8765/callback", "Tenant", tokenCachePath(dir, server), false, nil, http.DefaultClient, nil)

	ts, err := h.TokenSource(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if ts != nil {
		t.Error("no cache ⇒ TokenSource must be nil (so the transport will call Authorize)")
	}
	if err := h.Authorize(context.Background(), nil, nil); !errors.Is(err, errNoCachedSession) {
		t.Errorf("non-interactive Authorize must fail closed with errNoCachedSession, got %v", err)
	}
}

func TestSilentReconnect_FromCachedToken(t *testing.T) {
	const bearer = "cached-access-xyz"
	srv := mcp.NewServer(&mcp.Implementation{Name: "fake", Version: "1"}, nil)
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "ping",
		Description: "returns pong",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(_ context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, struct{}, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "pong"}}}, struct{}{}, nil
	})
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil)
	authed := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+bearer {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		handler.ServeHTTP(w, r)
	})
	ms := httptest.NewServer(authed)
	defer ms.Close()
	serverURL := ms.URL

	dir := t.TempDir()
	if err := saveTokenCache(tokenCachePath(dir, serverURL), &tokenCache{
		ServerURL: serverURL,
		ClientID:  "client-x",
		AuthURL:   "https://unused/authorize",
		TokenURL:  "https://unused/token",
		Token:     &oauth2.Token{AccessToken: bearer, TokenType: "Bearer", Expiry: time.Now().Add(time.Hour)},
	}); err != nil {
		t.Fatal(err)
	}

	disp, cleanup, err := Open(context.Background(), Config{
		ServerURL: serverURL, Label: "mcp:test", CacheDir: dir, Interactive: false,
	}, true, Policy{})
	if err != nil {
		t.Fatalf("silent reconnect from cached token failed: %v", err)
	}
	defer cleanup()

	found := false
	for _, ts := range disp.Tools() {
		if ts.Name == "ping" {
			found = true
			if !ts.Outbound || len(ts.ResultLabels) != 1 || ts.ResultLabels[0].Provenance != model.ProvenanceRemoteMCP {
				t.Errorf("ping info-flow metadata = outbound:%v labels:%+v", ts.Outbound, ts.ResultLabels)
			}
		}
	}
	if !found {
		t.Fatal("ping tool not surfaced after silent reconnect")
	}
	out, isErr, err := disp.Dispatch(context.Background(), model.ToolCall{Name: "ping"})
	if err != nil || isErr || !strings.Contains(out, "pong") {
		t.Fatalf("dispatch over reconnected session: out=%q isErr=%v err=%v", out, isErr, err)
	}
}
