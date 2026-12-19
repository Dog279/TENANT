package x

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"tenant/internal/httplimits"
	"tenant/internal/secrets"
)

const (
	authorizeURL   = "https://twitter.com/i/oauth2/authorize"
	tokenURL       = "https://api.twitter.com/2/oauth2/token"
	scopeRead      = "tweet.read users.read offline.access"
	scopeReadWrite = "tweet.read tweet.write users.read offline.access"
)

type httpDoer interface {
	Do(*http.Request) (*http.Response, error)
}

type tokenSource interface {
	token(ctx context.Context) (string, error)
}

type bearerSource struct{ tok string }

func (b bearerSource) token(context.Context) (string, error) {
	if b.tok == "" {
		return "", fmt.Errorf("x: no bearer token configured")
	}
	return b.tok, nil
}

const refreshSkew = 60 * time.Second

const TokenFileName = "x-token.json"

func TokenPath(dataDir string) string { return filepath.Join(dataDir, TokenFileName) }

type tokenStore struct {
	ClientID string    `json:"client_id"`
	Access   string    `json:"access_token"`
	Refresh  string    `json:"refresh_token"`
	Expiry   time.Time `json:"expiry"`
	Scopes   string    `json:"scopes"`
}

func loadStore(path string) (*tokenStore, error) {
	b, err := secrets.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var s tokenStore
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, fmt.Errorf("x: token store %s is corrupt: %w", path, err)
	}
	return &s, nil
}

func (s *tokenStore) save(path string) error {
	b, _ := json.MarshalIndent(s, "", " ")
	return secrets.WriteFile(path, b)
}

type pkceSource struct {
	path  string
	http  httpDoer
	clock func() time.Time
	tok   string

	mu sync.Mutex
	st *tokenStore
}

func newPKCESource(path string, h httpDoer, clock func() time.Time) (*pkceSource, error) {
	if clock == nil {
		clock = time.Now
	}
	st, err := loadStore(path)
	if err != nil {
		return nil, fmt.Errorf("x: no cached user token (%v) — run `tenant x --login --client-id …` first", err)
	}
	if st.Refresh == "" {
		return nil, fmt.Errorf("x: token store has no refresh_token — re-run `tenant x --login`")
	}
	return &pkceSource{path: path, http: h, clock: clock, tok: tokenURL, st: st}, nil
}

func (p *pkceSource) token(ctx context.Context) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.st.Access != "" && p.clock().Add(refreshSkew).Before(p.st.Expiry) {
		return p.st.Access, nil
	}
	form := url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {p.st.Refresh},
		"client_id":     {p.st.ClientID},
	}
	tr, err := exchange(ctx, p.http, p.tok, form)
	if err != nil {
		if ctx.Err() == nil {
			TokenRefreshFailed.Log(ctx, "err", err)
		}
		return "", err
	}
	p.st.Access = tr.AccessToken
	if tr.RefreshToken != "" {
		p.st.Refresh = tr.RefreshToken
	}
	p.st.Expiry = p.clock().Add(time.Duration(tr.ttl()) * time.Second)
	if err := p.st.save(p.path); err != nil {
		err = fmt.Errorf("x: persist refreshed token: %w", err)
		TokenRefreshFailed.Log(ctx, "err", err)
		return "", err
	}
	TokenRefreshed.Log(ctx)
	return p.st.Access, nil
}

type tokenResp struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int    `json:"expires_in"`
	Scope        string `json:"scope"`
	Error        string `json:"error"`
	ErrorDesc    string `json:"error_description"`
}

func (t tokenResp) ttl() int {
	if t.ExpiresIn <= 0 {
		return 7200
	}
	return t.ExpiresIn
}

func exchange(ctx context.Context, h httpDoer, tokenURL string, form url.Values) (*tokenResp, error) {
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := h.Do(req)
	if err != nil {
		return nil, fmt.Errorf("x: token endpoint: %w", err)
	}
	defer resp.Body.Close()
	var tr tokenResp
	if err := json.NewDecoder(resp.Body).Decode(&tr); err != nil {
		return nil, fmt.Errorf("x: decode token response: %w", err)
	}
	if resp.StatusCode/100 != 2 || tr.AccessToken == "" {
		return nil, fmt.Errorf("x: token exchange failed: %s %s (status %d)",
			tr.Error, tr.ErrorDesc, resp.StatusCode)
	}
	return &tr, nil
}

func newVerifier() string {
	b := make([]byte, 48)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func challenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func randState() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func authCodeURL(clientID, redirectURI, scopes, state, codeChallenge string) string {
	q := url.Values{
		"response_type":         {"code"},
		"client_id":             {clientID},
		"redirect_uri":          {redirectURI},
		"scope":                 {scopes},
		"state":                 {state},
		"code_challenge":        {codeChallenge},
		"code_challenge_method": {"S256"},
	}
	return authorizeURL + "?" + q.Encode()
}

const DefaultRedirectURI = "http://localhost:8723/callback"

type LoginConfig struct {
	ClientID, RedirectURI, TokenPath string
	AllowPost                        bool
	HTTP                             httpDoer
	Emit                             func(authURL string)
}

func Login(ctx context.Context, cfg LoginConfig) error {
	h := cfg.HTTP
	if h == nil {
		h = http.DefaultClient
	}
	if cfg.RedirectURI == "" {
		cfg.RedirectURI = DefaultRedirectURI
	}
	scopes := scopeRead
	if cfg.AllowPost {
		scopes = scopeReadWrite
	}
	emit := cfg.Emit
	if emit == nil {
		emit = func(u string) { fmt.Fprintln(os.Stderr, "Open this URL to authorize Tenant on X:\n  "+u) }
	}
	st, err := loginPKCE(ctx, h, cfg.ClientID, cfg.RedirectURI, scopes, emit)
	if err != nil {
		return err
	}
	return st.save(cfg.TokenPath)
}

func loginPKCE(ctx context.Context, h httpDoer, clientID, redirectURI, scopes string,
	emit func(authURL string)) (*tokenStore, error) {
	if clientID == "" {
		return nil, fmt.Errorf("x: --client-id is required for OAuth2 PKCE login")
	}
	u, err := url.Parse(redirectURI)
	if err != nil {
		return nil, fmt.Errorf("x: bad redirect URI: %w", err)
	}
	verifier := newVerifier()
	state := randState()
	ln, err := net.Listen("tcp", u.Host)
	if err != nil {
		return nil, fmt.Errorf("x: listen for the sign-in callback on %s: %w", u.Host, err)
	}
	emit(authCodeURL(clientID, redirectURI, scopes, state, challenge(verifier)))

	type result struct {
		code string
		err  error
	}
	resultCh := make(chan result, 1)
	var once sync.Once
	send := func(r result) { once.Do(func() { resultCh <- r }) }
	mux := http.NewServeMux()
	mux.HandleFunc(u.Path, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(state)) != 1 {
			http.Error(w, "this isn't the sign-in Tenant is waiting for", http.StatusBadRequest)
			return
		}
		if e := q.Get("error"); e != "" {
			http.Error(w, e, http.StatusBadRequest)
			send(result{err: fmt.Errorf("x: authorization denied: %s", e)})
			return
		}
		_, _ = w.Write([]byte("Tenant: X authorization complete — you can close this tab."))
		send(result{code: q.Get("code")})
	})
	srv := &http.Server{Handler: mux}
	httplimits.Configure(srv)
	go func() { _ = srv.Serve(ln) }()
	defer func() {
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx)
	}()

	var code string
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case r := <-resultCh:
		if r.err != nil {
			return nil, r.err
		}
		if code = r.code; code == "" {
			return nil, fmt.Errorf("x: the sign-in callback carried no code")
		}
	}

	tr, err := exchange(ctx, h, tokenURL, url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {redirectURI},
		"code_verifier": {verifier},
		"client_id":     {clientID},
	})
	if err != nil {
		return nil, err
	}
	now := time.Now()
	return &tokenStore{
		ClientID: clientID, Access: tr.AccessToken, Refresh: tr.RefreshToken,
		Expiry: now.Add(time.Duration(tr.ttl()) * time.Second), Scopes: scopes,
	}, nil
}
