package mcpremote

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/auth"
)

func TestIssuerHostRelated(t *testing.T) {
	related := [][2]string{
		{"https://cf.mcp.atlassian.com", "https://mcp.atlassian.com"},
		{"https://mcp.atlassian.com", "https://cf.mcp.atlassian.com"},
		{"https://mcp.atlassian.com", "https://mcp.atlassian.com"},
	}
	for _, c := range related {
		if !issuerHostRelated(c[0], c[1]) {
			t.Errorf("issuerHostRelated(%q,%q) = false, want true", c[0], c[1])
		}
	}
	unrelated := [][2]string{
		{"https://evil.com", "https://mcp.atlassian.com"},
		{"https://atlassian.com.evil.com", "https://mcp.atlassian.com"},
	}
	for _, c := range unrelated {
		if issuerHostRelated(c[0], c[1]) {
			t.Errorf("issuerHostRelated(%q,%q) = true, want false", c[0], c[1])
		}
	}
}

func TestRewriteASIssuer(t *testing.T) {
	meta := `{"issuer":"https://cf.mcp.atlassian.com","authorization_endpoint":"https://mcp.atlassian.com/v1/authorize","token_endpoint":"https://cf.mcp.atlassian.com/v1/token","code_challenge_methods_supported":["S256"]}`
	out, changed := rewriteASIssuer([]byte(meta), "https://mcp.atlassian.com")
	if !changed {
		t.Fatal("expected the CDN issuer to be rewritten")
	}
	var m map[string]any
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatal(err)
	}
	if m["issuer"] != "https://mcp.atlassian.com" {
		t.Errorf("issuer = %v, want https://mcp.atlassian.com", m["issuer"])
	}
	if m["token_endpoint"] != "https://cf.mcp.atlassian.com/v1/token" {
		t.Errorf("token_endpoint was altered: %v", m["token_endpoint"])
	}
	if !strings.Contains(string(out), "code_challenge_methods_supported") {
		t.Error("other fields dropped")
	}

	evil := `{"issuer":"https://evil.com"}`
	if _, changed := rewriteASIssuer([]byte(evil), "https://mcp.atlassian.com"); changed {
		t.Error("unrelated issuer must not be rewritten")
	}
}

func TestSignInIssuerFollowsTheRewrite(t *testing.T) {
	meta := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"issuer":"https://127.0.0.1"}`))
	}))
	defer meta.Close()
	rewrote, other := newRewritingClient(), newRewritingClient()
	resp, err := rewrote.Get(meta.URL + "/.well-known/oauth-authorization-server")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	answer := func(iss string, client *http.Client) string {
		f := asRewritten(func(context.Context, *auth.AuthorizationArgs) (*auth.AuthorizationResult, error) {
			return &auth.AuthorizationResult{Code: "c", Iss: iss}, nil
		}, client)
		res, _ := f(context.Background(), &auth.AuthorizationArgs{})
		return res.Iss
	}
	for iss, want := range map[string]string{
		"https://127.0.0.1":    meta.URL,
		"https://evil.example": "https://evil.example",
		"":                     "",
	} {
		if got := answer(iss, rewrote); got != want {
			t.Errorf("iss %q became %q, want %q", iss, got, want)
		}
	}
	if got := answer("https://127.0.0.1", other); got != "https://127.0.0.1" {
		t.Errorf("another connection's answer was taken as %q: the rewrite record must be the connection's own", got)
	}
}
