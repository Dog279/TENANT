package x

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"tenant/internal/model"
)

type rewriteDoer struct {
	base *url.URL
	c    *http.Client
}

func (d rewriteDoer) Do(r *http.Request) (*http.Response, error) {
	r.URL.Scheme = d.base.Scheme
	r.URL.Host = d.base.Host
	r.Host = d.base.Host
	return d.c.Do(r)
}

func doerTo(t *testing.T, srv *httptest.Server) rewriteDoer {
	t.Helper()
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	return rewriteDoer{base: u, c: srv.Client()}
}

func writeStore(t *testing.T, s tokenStore) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "x-token.json")
	b, _ := json.MarshalIndent(s, "", " ")
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func call(name string, args map[string]any) model.ToolCall {
	b, _ := json.Marshal(args)
	if len(args) == 0 {
		b = []byte(`{}`)
	}
	return model.ToolCall{Name: name, Arguments: b}
}
