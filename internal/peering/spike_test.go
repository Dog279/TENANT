package peering

import (
	"context"
	"crypto/subtle"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type pingArgs struct{}

func TestSpike_GoSDKServerLoop(t *testing.T) {
	const goodToken = "peer-secret-abc123"

	newServer := func(*http.Request) *mcp.Server {
		s := mcp.NewServer(&mcp.Implementation{Name: "tenant-peer", Version: "spike"}, nil)
		mcp.AddTool(s,
			&mcp.Tool{Name: "peer_ping", Description: "spike stub"},
			func(_ context.Context, _ *mcp.CallToolRequest, _ pingArgs) (*mcp.CallToolResult, any, error) {
				return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "pong"}}}, nil, nil
			},
		)
		return s
	}
	handler := mcp.NewStreamableHTTPHandler(newServer, nil)

	verifier := func(_ context.Context, token string, _ *http.Request) (*auth.TokenInfo, error) {
		if subtle.ConstantTimeCompare([]byte(token), []byte(goodToken)) != 1 {
			return nil, auth.ErrInvalidToken
		}
		return &auth.TokenInfo{Expiration: time.Now().Add(24 * time.Hour)}, nil
	}
	authed := auth.RequireBearerToken(verifier, nil)(handler)

	srv := httptest.NewServer(authed)
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	connect := func(token string) (*mcp.ClientSession, error) {
		httpClient := &http.Client{Transport: bearerRoundTripper{token: token, base: http.DefaultTransport}}
		transport := &mcp.StreamableClientTransport{
			Endpoint:             srv.URL,
			HTTPClient:           httpClient,
			DisableStandaloneSSE: true,
		}
		client := mcp.NewClient(&mcp.Implementation{Name: "tenant", Version: "spike"}, nil)
		return client.Connect(ctx, transport, nil)
	}

	session, err := connect(goodToken)
	if err != nil {
		t.Fatalf("connect with good token failed: %v", err)
	}
	defer session.Close()

	tools, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	found := false
	for _, tl := range tools.Tools {
		if tl.Name == "peer_ping" {
			found = true
		}
	}
	if !found {
		t.Fatalf("peer_ping not in tools list: %+v", tools.Tools)
	}

	res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "peer_ping"})
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	if len(res.Content) == 0 {
		t.Fatal("CallTool returned no content")
	}
	if txt, ok := res.Content[0].(*mcp.TextContent); !ok || txt.Text != "pong" {
		t.Fatalf("CallTool content = %+v, want text 'pong'", res.Content[0])
	}

	if bad, err := connect("wrong-token"); err == nil {
		bad.Close()
		t.Fatal("connect with WRONG token should have failed, but succeeded")
	}
}

type bearerRoundTripper struct {
	token string
	base  http.RoundTripper
}

func (b bearerRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	r := req.Clone(req.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return b.base.RoundTrip(r)
}
