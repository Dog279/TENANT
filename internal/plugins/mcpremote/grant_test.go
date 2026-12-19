package mcpremote

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/oauth2"
	"tenant/internal/model"
)

const grantURL = "https://srv.example/v1/mcp"

type grantServer struct {
	*httptest.Server
	strict    bool
	refreshes atomic.Int32
	fail503   atomic.Int32
	hang      atomic.Bool

	mu        sync.Mutex
	cur, prev string
	revoked   bool
	n         int
}

func newGrantServer(t *testing.T, strict bool) *grantServer {
	a := &grantServer{strict: strict, cur: "rt-0"}
	a.Server = httptest.NewServer(http.HandlerFunc(a.token))
	t.Cleanup(a.Close)
	return a
}

func (a *grantServer) token(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	a.refreshes.Add(1)
	if a.hang.Load() {
		<-r.Context().Done()
		return
	}
	if a.fail503.Load() > 0 {
		a.fail503.Add(-1)
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	rt := r.FormValue("refresh_token")
	a.mu.Lock()
	defer a.mu.Unlock()
	ok := false
	switch {
	case a.revoked:
	case rt == a.cur:
		a.prev, ok = a.cur, true
	case rt == a.prev && !a.strict:
		ok = true
	case rt == a.prev:
		a.revoked = true
	}
	w.Header().Set("Content-Type", "application/json")
	if !ok {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
		return
	}
	a.n++
	a.cur = fmt.Sprintf("rt-%d", a.n)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"access_token": fmt.Sprintf("at-%d", a.n), "refresh_token": a.cur,
		"token_type": "bearer", "expires_in": 28800,
	})
}

func (a *grantServer) live(rt string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return !a.revoked && (rt == a.cur || !a.strict && rt == a.prev)
}

func seedGrant(t *testing.T, path, tokenURL string, expiry time.Time, reauth bool) {
	t.Helper()
	if err := saveTokenCache(path, &tokenCache{
		ServerURL: grantURL, ClientID: "cid", TokenURL: tokenURL, AuthURL: tokenURL,
		Token:        &oauth2.Token{AccessToken: "at-0", RefreshToken: "rt-0", Expiry: expiry},
		ReauthNeeded: reauth,
	}); err != nil {
		t.Fatal(err)
	}
}

func process(path string, announced *[]bool) *persistentHandler {
	h := newPersistentHandler(grantURL, "http://127.0.0.1:1/callback", "Tenant", path, false, nil, http.DefaultClient, nil)
	var mu sync.Mutex
	h.onAuthChange = func(needs bool, _ string) { mu.Lock(); *announced = append(*announced, needs); mu.Unlock() }
	return h
}

func source(t *testing.T, h *persistentHandler) *refreshingSource {
	t.Helper()
	ts, err := h.TokenSource(context.Background())
	if err != nil || ts == nil {
		t.Fatalf("TokenSource: nil=%v err=%v", ts == nil, err)
	}
	return ts.(*refreshingSource)
}

func onDisk(t *testing.T, path string) *tokenCache {
	t.Helper()
	c, err := loadTokenCache(path)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestSharedGrant_ProcessesDoNotStrandIt(t *testing.T) {
	for _, strict := range []bool{false, true} {
		t.Run(fmt.Sprintf("strict=%v", strict), func(t *testing.T) {
			a := newGrantServer(t, strict)
			path := tokenCachePath(t.TempDir(), grantURL)
			seedGrant(t, path, a.URL, time.Now().Add(-time.Minute), false)
			var announced []bool
			serve, tui := source(t, process(path, &announced)), source(t, process(path, &announced))

			var wg sync.WaitGroup
			toks := make([]*oauth2.Token, 2)
			for i, s := range []*refreshingSource{serve, tui} {
				wg.Add(1)
				go func() {
					defer wg.Done()
					toks[i], _ = s.Token()
				}()
			}
			wg.Wait()
			if toks[0] == nil || toks[1] == nil || toks[0].AccessToken != toks[1].AccessToken || a.refreshes.Load() != 1 {
				t.Fatalf("want one refresh, adopted by the other process: got %d refreshes, tokens equal=%v",
					a.refreshes.Load(), toks[0] != nil && toks[1] != nil && toks[0].AccessToken == toks[1].AccessToken)
			}

			for _, s := range []*refreshingSource{serve, tui, serve, tui} {
				s.cur.Expiry = time.Now().Add(-time.Minute)
				if _, err := s.Token(); err != nil {
					t.Fatalf("refresh after rotation: %v", err)
				}
			}
			if a.refreshes.Load() != 3 {
				t.Errorf("want 3 refreshes (every other expiry adopts), got %d", a.refreshes.Load())
			}
			c := onDisk(t, path)
			if !a.live(c.Token.RefreshToken) || c.ReauthNeeded || len(announced) != 0 {
				t.Fatalf("grant stranded: disk token live=%v reauth_needed=%v announced=%v", a.live(c.Token.RefreshToken), c.ReauthNeeded, announced)
			}
		})
	}
}

func TestMarkReauth_KeepsNewerDiskToken(t *testing.T) {
	path := tokenCachePath(t.TempDir(), grantURL)
	seedGrant(t, path, "https://as.example/token", time.Now().Add(-time.Hour), false)
	var announced []bool
	h := process(path, &announced)
	h.Health()

	newer := onDisk(t, path)
	newer.Token = &oauth2.Token{AccessToken: "at-9", RefreshToken: "rt-9", Expiry: time.Now().Add(-time.Minute)}
	if err := saveTokenCache(path, newer); err != nil {
		t.Fatal(err)
	}
	h.markReauth("invalid_grant")
	if c := onDisk(t, path); c.Token.RefreshToken != "rt-9" || !c.ReauthNeeded {
		t.Fatalf("markReauth: newer token kept=%v reauth_needed=%v", c.Token.RefreshToken == "rt-9", c.ReauthNeeded)
	}
	h.clearReauth()
	if c := onDisk(t, path); c.Token.RefreshToken != "rt-9" || c.ReauthNeeded {
		t.Fatalf("clearReauth: newer token kept=%v reauth_needed=%v", c.Token.RefreshToken == "rt-9", c.ReauthNeeded)
	}

	newer.Token = &oauth2.Token{AccessToken: "at-10", RefreshToken: "rt-10", Expiry: time.Now().Add(time.Hour)}
	if err := saveTokenCache(path, newer); err != nil {
		t.Fatal(err)
	}
	tok := h.markReauth("invalid_grant")
	if c := onDisk(t, path); tok == nil || tok.RefreshToken != "rt-10" || c.ReauthNeeded || h.Health().NeedsReauth || len(announced) != 2 {
		t.Fatalf("signed in elsewhere: took it=%v reauth_needed=%v/%v announced=%v", tok != nil && tok.RefreshToken == "rt-10", c.ReauthNeeded, h.Health().NeedsReauth, announced)
	}
}

func TestRefresh_FailedSaveDoesNotStrand(t *testing.T) {
	a := newGrantServer(t, true)
	path := tokenCachePath(t.TempDir(), grantURL)
	seedGrant(t, path, a.URL, time.Now().Add(-time.Minute), false)
	stale := onDisk(t, path)
	var announced []bool
	s := source(t, process(path, &announced))
	if _, err := s.Token(); err != nil {
		t.Fatal(err)
	}
	if err := saveTokenCache(path, stale); err != nil {
		t.Fatal(err)
	}
	s.cur.Expiry = time.Now().Add(-time.Minute)
	if _, err := s.Token(); err != nil || a.refreshes.Load() != 2 || len(announced) != 0 {
		t.Fatalf("second refresh: err=%v refreshes=%d announced=%v", err, a.refreshes.Load(), announced)
	}
	if c := onDisk(t, path); !a.live(c.Token.RefreshToken) {
		t.Fatal("grant stranded: the disk token is dead")
	}
}

func TestRefresh_TransientFailureRaisesNoAlarm(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(*testing.T, *grantServer)
	}{
		{"503", func(_ *testing.T, a *grantServer) { a.fail503.Store(1) }},
		{"timeout", func(_ *testing.T, a *grantServer) {
			a.hang.Store(true)
			refreshTimeout = 100 * time.Millisecond
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prev := refreshTimeout
			t.Cleanup(func() { refreshTimeout = prev })
			a := newGrantServer(t, true)
			path := tokenCachePath(t.TempDir(), grantURL)
			seedGrant(t, path, a.URL, time.Now().Add(-time.Hour), false)
			var announced []bool
			s := source(t, process(path, &announced))
			tc.setup(t, a)

			start := time.Now()
			if _, err := s.Token(); err == nil {
				t.Fatal("want the refresh error")
			}
			if time.Since(start) > 10*time.Second {
				t.Fatalf("the refresh hung for %v", time.Since(start))
			}
			if c := onDisk(t, path); c.ReauthNeeded || c.Token.RefreshToken != "rt-0" || len(announced) != 0 {
				t.Fatalf("transient failure: reauth_needed=%v token kept=%v announced=%v", c.ReauthNeeded, c.Token.RefreshToken == "rt-0", announced)
			}
			a.hang.Store(false)
			refreshTimeout = prev
			if _, err := s.Token(); err != nil || len(announced) != 0 {
				t.Fatalf("next call: err=%v announced=%v", err, announced)
			}
		})
	}
}

func TestRefresh_InvalidGrantMarksReauth(t *testing.T) {
	a := newGrantServer(t, true)
	a.mu.Lock()
	a.revoked = true
	a.mu.Unlock()
	path := tokenCachePath(t.TempDir(), grantURL)
	seedGrant(t, path, a.URL, time.Now().Add(-time.Hour), false)
	var announced []bool
	s := source(t, process(path, &announced))
	var re *oauth2.RetrieveError
	if _, err := s.Token(); !errors.As(err, &re) || re.ErrorCode != "invalid_grant" {
		t.Fatalf("want invalid_grant, got %v", err)
	}
	if _, err := s.Token(); err == nil {
		t.Fatal("a dead grant must keep failing in a non-interactive handler")
	}
	if c := onDisk(t, path); !c.ReauthNeeded || len(announced) != 1 || !announced[0] {
		t.Fatalf("invalid_grant: reauth_needed=%v announced=%v", c.ReauthNeeded, announced)
	}
}

func TestRefused(t *testing.T) {
	for _, tc := range []struct {
		code   string
		status int
		want   bool
	}{
		{"invalid_grant", 400, true}, {"invalid_client", 401, true}, {"", 401, true}, {"unauthorized_client", 400, true},
		{"", 503, false}, {"", 429, false}, {"", 408, false},
	} {
		err := fmt.Errorf("refresh: %w", &oauth2.RetrieveError{ErrorCode: tc.code, Response: &http.Response{StatusCode: tc.status}})
		if refused(err) != tc.want {
			t.Errorf("%q %d: refused=%v", tc.code, tc.status, !tc.want)
		}
	}
	if refused(context.DeadlineExceeded) {
		t.Error("a timeout is not a refusal")
	}
}

func mcpAuthServer(t *testing.T, registered *atomic.Int32, tokenErr string) *httptest.Server {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/token":
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": tokenErr})
		case "/.well-known/oauth-authorization-server":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"issuer": srv.URL, "authorization_endpoint": srv.URL + "/authorize", "token_endpoint": srv.URL + "/token",
				"registration_endpoint": srv.URL + "/register", "response_types_supported": []string{"code"},
				"code_challenge_methods_supported": []string{"S256"},
			})
		case "/register":
			registered.Add(1)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"client_id": "new-cid", "redirect_uris": []string{"http://127.0.0.1:1/callback"}})
		case "/v1/mcp":
			w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
			w.WriteHeader(http.StatusUnauthorized)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func connectWith(t *testing.T, endpoint string, h *persistentHandler) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tr := &mcp.StreamableClientTransport{Endpoint: endpoint, DisableStandaloneSSE: true, OAuthHandler: h}
	s, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "0"}, nil).Connect(withSignInTry(ctx), tr, nil)
	if s != nil {
		_ = s.Close()
	}
	return err
}

func TestDeadGrant_InteractiveReachesBrowser(t *testing.T) {
	for _, tc := range []struct {
		name       string
		flagged    bool
		tokenErr   string
		client     string
		registered int32
	}{
		{"flagged", true, "invalid_grant", "cid", 0},
		{"grant refused", false, "invalid_grant", "cid", 0},
		{"client refused", false, "invalid_client", "new-cid", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			flagged := tc.flagged
			var registered, fetched atomic.Int32
			srv := mcpAuthServer(t, &registered, tc.tokenErr)
			endpoint := srv.URL + "/v1/mcp"
			path := tokenCachePath(t.TempDir(), endpoint)
			if err := saveTokenCache(path, &tokenCache{ServerURL: endpoint, ClientID: "cid", TokenURL: srv.URL + "/token", AuthURL: srv.URL + "/authorize",
				Token:        &oauth2.Token{AccessToken: "at-old", RefreshToken: "rt-dead", Expiry: time.Now().Add(-time.Hour)},
				ReauthNeeded: flagged}); err != nil {
				t.Fatal(err)
			}
			fetcher := func(context.Context, *auth.AuthorizationArgs) (*auth.AuthorizationResult, error) {
				fetched.Add(1)
				return nil, errors.New("browser step reached")
			}
			h := newPersistentHandler(endpoint, "http://127.0.0.1:1/callback", "Tenant", path, true, fetcher, srv.Client(), nil)
			if flagged {
				if ts, _ := h.TokenSource(context.Background()); ts != nil {
					t.Fatal("a flagged dead grant must give an interactive handler a nil TokenSource")
				}
			}
			_ = connectWith(t, endpoint, h)
			h.mu.Lock()
			client := h.cache.ClientID
			h.mu.Unlock()
			if fetched.Load() != 1 || registered.Load() != tc.registered || client != tc.client {
				t.Fatalf("browser fetches=%d registrations=%d client=%s", fetched.Load(), registered.Load(), client)
			}
		})
	}
}

func TestAuthorize_Plain403DoesNotPanic(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer srv.Close()
	endpoint := srv.URL + "/v1/mcp"
	path := tokenCachePath(t.TempDir(), endpoint)
	if err := saveTokenCache(path, &tokenCache{ServerURL: endpoint, ClientID: "cid", TokenURL: srv.URL + "/token", AuthURL: srv.URL + "/authorize",
		Token: &oauth2.Token{AccessToken: "at", RefreshToken: "rt", Expiry: time.Now().Add(4 * time.Hour)}}); err != nil {
		t.Fatal(err)
	}
	fetcher := func(context.Context, *auth.AuthorizationArgs) (*auth.AuthorizationResult, error) {
		return nil, errors.New("no browser expected")
	}
	h := newPersistentHandler(endpoint, "http://127.0.0.1:1/callback", "Tenant", path, true, fetcher, srv.Client(), nil)
	if err := connectWith(t, endpoint, h); err == nil {
		t.Fatal("a 403 must fail the connect")
	}
}

func bearerMCP(t *testing.T, live *atomic.Value) *httptest.Server {
	srv := mcp.NewServer(&mcp.Implementation{Name: "fake", Version: "1"}, nil)
	mcp.AddTool(srv, &mcp.Tool{Name: "ping", Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}}, func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, struct{}, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "pong"}}}, struct{}{}, nil
	})
	h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil)
	ms := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+live.Load().(string) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(ms.Close)
	return ms
}

func TestConnectedGrant_DiesLoudAndHealsFromDisk(t *testing.T) {
	a := newGrantServer(t, true)
	var live atomic.Value
	live.Store("at-0")
	ms := bearerMCP(t, &live)
	dir := t.TempDir()
	path := tokenCachePath(dir, ms.URL)
	save := func(at, rt string, expiry time.Time) {
		t.Helper()
		c := &tokenCache{ServerURL: ms.URL, ClientID: "cid", TokenURL: a.URL, AuthURL: a.URL,
			Token: &oauth2.Token{AccessToken: at, RefreshToken: rt, Expiry: expiry}}
		if old, err := loadTokenCache(path); err == nil {
			c.ReauthNeeded, c.ReauthError, c.ReauthSince = old.ReauthNeeded, old.ReauthError, old.ReauthSince
		}
		if err := saveTokenCache(path, c); err != nil {
			t.Fatal(err)
		}
	}
	save("at-0", "rt-0", time.Now().Add(time.Hour))
	var mu sync.Mutex
	var announced []bool
	var opened atomic.Int32
	d, cleanup, err := Open(context.Background(), Config{
		ServerURL: ms.URL, Label: "mcp:test", CacheDir: dir, Interactive: true, CallbackAddr: freePort(t),
		OpenBrowser:  func(string) error { opened.Add(1); return nil },
		OnAuthChange: func(needs bool, _ string) { mu.Lock(); announced = append(announced, needs); mu.Unlock() },
	}, true, Policy{})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	call := func() (string, bool) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		out, isErr, _ := d.Dispatch(ctx, model.ToolCall{Name: "ping"})
		return out, isErr
	}
	got := func() []bool { mu.Lock(); defer mu.Unlock(); return append([]bool(nil), announced...) }

	a.mu.Lock()
	a.revoked = true
	a.mu.Unlock()
	save("at-0", "rt-0", time.Now().Add(-time.Minute))
	d.auth.mu.Lock()
	d.auth.src.mu.Lock()
	d.auth.src.cur = &oauth2.Token{AccessToken: "at-0", RefreshToken: "rt-0", Expiry: time.Now().Add(-time.Minute)}
	d.auth.src.mu.Unlock()
	d.auth.mu.Unlock()
	for range 2 {
		if out, isErr := call(); !isErr || !strings.Contains(out, "NOT AUTHORIZED") {
			t.Fatalf("a dead grant must fail the call, naming the fix: %q", out)
		}
	}
	if c := onDisk(t, path); !c.ReauthNeeded || !slices.Equal(got(), []bool{true}) || opened.Load() != 0 {
		t.Fatalf("dead: reauth_needed=%v announced=%v browsers=%d", c.ReauthNeeded, got(), opened.Load())
	}

	live.Store("at-9")
	save("at-9", "rt-9", time.Now().Add(time.Hour))
	if out, isErr := call(); isErr || !slices.Equal(got(), []bool{true, false}) {
		t.Fatalf("after a sign-in elsewhere: %q announced=%v", out, got())
	}

	live.Store("at-10")
	save("at-10", "rt-10", time.Now().Add(time.Hour))
	if out, isErr := call(); isErr || opened.Load() != 0 {
		t.Fatalf("on a 401 with a sign-in elsewhere: %q browsers=%d", out, opened.Load())
	}
}
