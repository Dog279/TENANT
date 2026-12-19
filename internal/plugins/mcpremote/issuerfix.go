package mcpremote

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/auth"
)

type issuerRewriteTransport struct {
	base      http.RoundTripper
	rewritten sync.Map
}

func asRewritten(f auth.AuthorizationCodeFetcher, client *http.Client) auth.AuthorizationCodeFetcher {
	var t *issuerRewriteTransport
	if client != nil {
		t, _ = client.Transport.(*issuerRewriteTransport)
	}
	return func(ctx context.Context, args *auth.AuthorizationArgs) (*auth.AuthorizationResult, error) {
		res, err := f(ctx, args)
		if err == nil && res != nil && t != nil {
			if to, ok := t.rewritten.Load(res.Iss); ok {
				res.Iss = to.(string)
			}
		}
		return res, err
	}
}

func newRewritingClient() *http.Client {
	return &http.Client{Transport: &issuerRewriteTransport{base: http.DefaultTransport}}
}

func (t *issuerRewriteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	base := t.base
	if base == nil {
		base = http.DefaultTransport
	}
	resp, err := base.RoundTrip(req)
	if err != nil || resp == nil || resp.StatusCode != http.StatusOK || !isASMetadataPath(req.URL.Path) {
		return resp, err
	}
	body, rerr := io.ReadAll(resp.Body)
	resp.Body.Close()
	if rerr != nil {
		resp.Body = io.NopCloser(bytes.NewReader(body))
		return resp, nil
	}
	want := req.URL.Scheme + "://" + req.URL.Host
	if nb, changed := rewriteASIssuer(body, want); changed {
		var m struct {
			Issuer string `json:"issuer"`
		}
		if json.Unmarshal(body, &m) == nil {
			t.rewritten.Store(m.Issuer, want)
		}
		body = nb
		resp.ContentLength = int64(len(body))
		resp.Header.Set("Content-Length", strconv.Itoa(len(body)))
	}
	resp.Body = io.NopCloser(bytes.NewReader(body))
	return resp, nil
}

func isASMetadataPath(p string) bool {
	return strings.Contains(p, "/.well-known/oauth-authorization-server") ||
		strings.Contains(p, "/.well-known/openid-configuration")
}

func rewriteASIssuer(body []byte, wantIssuer string) ([]byte, bool) {
	var m map[string]any
	if json.Unmarshal(body, &m) != nil {
		return body, false
	}
	iss, ok := m["issuer"].(string)
	if !ok || iss == wantIssuer || !issuerHostRelated(iss, wantIssuer) {
		return body, false
	}
	m["issuer"] = wantIssuer
	nb, err := json.Marshal(m)
	if err != nil {
		return body, false
	}
	return nb, true
}

func issuerHostRelated(issuer, want string) bool {
	iu, e1 := url.Parse(issuer)
	wu, e2 := url.Parse(want)
	if e1 != nil || e2 != nil {
		return false
	}
	a, b := iu.Hostname(), wu.Hostname()
	if a == "" || b == "" {
		return false
	}
	return a == b || strings.HasSuffix(a, "."+b) || strings.HasSuffix(b, "."+a)
}
