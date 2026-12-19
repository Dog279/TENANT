package dashboard

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestHealthz(t *testing.T) {
	s := New(Config{Addr: "127.0.0.1:0", Auth: "test-token"}, nil, nil, nil, nil, nil)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	s.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Fatalf("content-type = %q", ct)
	}
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body["status"] != "ok" {
		t.Fatalf("body = %v", body)
	}
	if len(body) != 1 {
		t.Fatalf("health response leaked extra fields: %v", body)
	}
}

func TestRootServesDashboard(t *testing.T) {
	s := New(Config{}, nil, nil, nil, nil, nil)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET / status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{"<!doctype html>", `href="` + ssrCSS.url + `"`, "<h1>Overview</h1>", `src="` + datastarJS.url + `"`} {
		if !strings.Contains(body, want) {
			t.Errorf("dashboard root missing %q", want)
		}
	}
	old := httptest.NewRecorder()
	s.Handler().ServeHTTP(old, httptest.NewRequest(http.MethodGet, "/page/", nil))
	if old.Code != http.StatusNotFound {
		t.Errorf("legacy /page/ should 404 after cutover, got %d", old.Code)
	}
}

func TestServeGracefulShutdown(t *testing.T) {
	s := New(Config{Addr: "127.0.0.1:0", Auth: "test-token"}, nil, nil, nil, nil, nil)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() { errc <- s.Serve(ctx, ln) }()

	time.Sleep(50 * time.Millisecond)
	cancel()
	select {
	case err := <-errc:
		if err != nil {
			t.Fatalf("Serve returned %v, want nil on ctx cancel", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Serve did not return after ctx cancel")
	}
}
