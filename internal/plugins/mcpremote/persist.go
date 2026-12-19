package mcpremote

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
	"golang.org/x/oauth2"

	"tenant/internal/datalock"
)

const proactiveRefreshWindow = 5 * time.Minute

var refreshTimeout = 30 * time.Second

var errNoCachedSession = errors.New("mcpremote: no usable cached session (sign in via /configure atlassian or /mcp add)")

type persistentHandler struct {
	serverURL   string
	redirect    string
	clientName  string
	cachePath   string
	interactive bool
	fetcher     auth.AuthorizationCodeFetcher
	httpClient  *http.Client

	ctx   context.Context
	label string

	onAuthChange func(needsReauth bool, err string)

	mu       sync.Mutex
	cache    *tokenCache
	loaded   bool
	src      *refreshingSource
	lockWarn sync.Once
}

func (h *persistentHandler) Health() Health {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.ensureLoaded()
	return h.cache.health()
}

func (h *persistentHandler) markReauth(errText string) *oauth2.Token {
	h.mu.Lock()
	h.ensureLoaded()
	if h.cache == nil {
		h.cache = &tokenCache{ServerURL: h.serverURL}
	}
	transition := !h.cache.ReauthNeeded
	if transition {
		h.cache.ReauthNeeded, h.cache.ReauthError, h.cache.ReauthSince = true, errText, time.Now().Unix()
	}
	cb := h.onAuthChange
	h.mu.Unlock()
	if !transition {
		return nil
	}
	if fresh := h.saveReauth(); fresh != nil {
		h.mu.Lock()
		fresh.ReauthNeeded, fresh.ReauthError, fresh.ReauthSince = false, "", 0
		h.cache = fresh
		h.mu.Unlock()
		return fresh.Token
	}
	NeedsReauth.Log(h.ctx, "server", h.label, "url", h.serverURL, "err", errText, "fix", h.fixCommand())
	if cb != nil {
		cb(true, errText)
	}
	return nil
}

func (h *persistentHandler) clearReauth() {
	h.mu.Lock()
	if h.cache == nil || !h.cache.ReauthNeeded {
		h.mu.Unlock()
		return
	}
	h.cache.ReauthNeeded, h.cache.ReauthError, h.cache.ReauthSince = false, "", 0
	cb := h.onAuthChange
	h.mu.Unlock()
	h.saveReauth()
	h.reauthorized(cb)
}

func (h *persistentHandler) saveReauth() (fresh *tokenCache) {
	h.mu.Lock()
	mem := *h.cache
	h.mu.Unlock()
	unlock, err := h.lockCache()
	defer unlock()
	var c *tokenCache
	if err == nil {
		c, err = loadTokenCache(h.cachePath)
	}
	if errors.Is(err, os.ErrNotExist) {
		c, err = &mem, nil
	}
	if err == nil && mem.ReauthNeeded && c.Token.Valid() && (mem.Token == nil || c.Token.AccessToken != mem.Token.AccessToken) {
		return c
	}
	if err == nil {
		c.ReauthNeeded, c.ReauthError, c.ReauthSince = mem.ReauthNeeded, mem.ReauthError, mem.ReauthSince
		err = saveTokenCache(h.cachePath, c)
	}
	if err != nil {
		StateNotSaved.Log(h.ctx, "server", h.label, "what", "the re-auth state", "err", err)
	}
	return nil
}

func (h *persistentHandler) lockCache() (release func(), err error) {
	if h.cachePath == "" {
		return func() {}, nil
	}
	deadline := time.Now().Add(refreshTimeout + 5*time.Second)
	l, err := datalock.File(h.cachePath, true)
	for errors.Is(err, datalock.ErrBusy) && time.Now().Before(deadline) {
		l, err = datalock.File(h.cachePath, true)
	}
	if errors.Is(err, datalock.ErrBusy) {
		return func() {}, fmt.Errorf("the saved sign-in stayed locked by another process: %w", err)
	}
	if err != nil {
		h.lockWarn.Do(func() { CacheNotLocked.Log(h.ctx, "server", h.label, "err", err) })
		return func() {}, nil
	}
	return func() { _ = l.Release() }, nil
}

func (h *persistentHandler) fixCommand() string {
	dir := ""
	if h.cachePath != "" {
		dir = filepath.Dir(filepath.Dir(h.cachePath))
	}
	return FixCommand(dir, h.serverURL)
}

func (h *persistentHandler) reauthorized(cb func(bool, string)) {
	Reauthorized.Log(h.ctx, "server", h.label)
	if cb != nil {
		cb(false, "")
	}
}

func newPersistentHandler(serverURL, redirect, clientName, cachePath string, interactive bool, fetcher auth.AuthorizationCodeFetcher, httpClient *http.Client, ctx context.Context) *persistentHandler {
	if ctx == nil {
		ctx = context.Background()
	}
	return &persistentHandler{
		serverURL: serverURL, redirect: redirect, clientName: clientName,
		cachePath: cachePath, interactive: interactive, fetcher: fetcher, httpClient: httpClient,
		ctx: ctx,
	}
}

func (h *persistentHandler) ensureLoaded() {
	if h.loaded {
		return
	}
	h.loaded = true
	if c, err := loadTokenCache(h.cachePath); err == nil {
		h.cache = c
	}
}

func (h *persistentHandler) oauth2Config(c *tokenCache) *oauth2.Config {
	return &oauth2.Config{
		ClientID:     c.ClientID,
		ClientSecret: c.ClientSecret,
		Endpoint:     oauth2.Endpoint{AuthURL: c.AuthURL, TokenURL: c.TokenURL, AuthStyle: oauth2.AuthStyleInParams},
		RedirectURL:  h.redirect,
		Scopes:       c.Scopes,
	}
}

func (h *persistentHandler) TokenSource(ctx context.Context) (oauth2.TokenSource, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.ensureLoaded()
	if h.interactive && h.cache != nil && h.cache.ReauthNeeded && !h.cache.Token.Valid() {
		h.cache.Token, h.src = nil, nil
	}
	if h.cache == nil || h.cache.Token == nil || h.cache.TokenURL == "" || h.cache.ClientID == "" {
		return nil, nil
	}
	if h.src == nil {
		h.src = &refreshingSource{
			ctx: context.WithValue(context.Background(), oauth2.HTTPClient, h.httpClient),
			h:   h,
			cur: h.cache.Token,
		}
	}
	return h.src, nil
}

type refreshingSource struct {
	mu    sync.Mutex
	ctx   context.Context
	h     *persistentHandler
	cur   *oauth2.Token
	spent string
}

func (s *refreshingSource) Token() (*oauth2.Token, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cur != nil && s.cur.AccessToken != "" &&
		(s.cur.Expiry.IsZero() || time.Until(s.cur.Expiry) >= proactiveRefreshWindow) {
		s.h.clearReauth()
		return s.cur, nil
	}
	tok, err := s.refresh()
	if err == nil {
		s.cur = tok
		s.h.clearReauth()
		return tok, nil
	}
	switch {
	case s.cur.Valid():
		RefreshFailed.Log(s.h.ctx, "server", s.h.label, "err", err)
		return s.cur, nil
	case !refused(err):
		RefreshRetry.Log(s.h.ctx, "server", s.h.label, "err", err)
		return nil, err
	}
	if tok := s.h.markReauth(err.Error()); tok != nil {
		s.cur = tok
		return tok, nil
	}
	s.h.mu.Lock()
	defer s.h.mu.Unlock()
	if !s.h.interactive {
		return nil, err
	}
	s.h.cache.Token, s.h.src = nil, nil
	return nil, nil
}

func refused(err error) bool {
	var re *oauth2.RetrieveError
	if !errors.As(err, &re) {
		return false
	}
	if re.ErrorCode == "invalid_grant" || re.ErrorCode == "invalid_client" {
		return true
	}
	st := 0
	if re.Response != nil {
		st = re.Response.StatusCode
	}
	return st >= 400 && st < 500 && st != http.StatusRequestTimeout && st != http.StatusTooManyRequests
}

func (s *refreshingSource) refresh() (*oauth2.Token, error) {
	s.h.mu.Lock()
	mem := *s.h.cache
	s.h.mu.Unlock()
	c, err := s.refreshLocked(&mem)
	if err != nil {
		return nil, err
	}
	s.h.mu.Lock()
	s.h.adopt(c)
	s.h.mu.Unlock()
	return c.Token, nil
}

func (h *persistentHandler) adopt(c *tokenCache) {
	if h.cache != nil {
		c.ReauthNeeded, c.ReauthError, c.ReauthSince = h.cache.ReauthNeeded, h.cache.ReauthError, h.cache.ReauthSince
	}
	h.cache = c
}

func (s *refreshingSource) refreshLocked(mem *tokenCache) (*tokenCache, error) {
	unlock, err := s.h.lockCache()
	defer unlock()
	if err != nil {
		return nil, err
	}
	c, err := loadTokenCache(s.h.cachePath)
	if err != nil || c.Token == nil || s.spent != "" && c.Token.RefreshToken == s.spent {
		c = mem
	}
	if c.Token.Valid() && (s.cur == nil || c.Token.AccessToken != s.cur.AccessToken) {
		return c, nil
	}
	if c.Token == nil || c.Token.RefreshToken == "" {
		return nil, errors.New("mcpremote: no refresh token cached")
	}
	ctx, cancel := context.WithTimeout(s.ctx, refreshTimeout)
	defer cancel()
	refreshed, err := s.h.oauth2Config(c).TokenSource(ctx, &oauth2.Token{
		RefreshToken: c.Token.RefreshToken,
		Expiry:       time.Unix(1, 0),
	}).Token()
	if err != nil {
		return nil, err
	}
	s.spent = c.Token.RefreshToken
	c.Token = refreshed
	c.ReauthNeeded, c.ReauthError, c.ReauthSince = false, "", 0
	if err := saveTokenCache(s.h.cachePath, c); err != nil {
		TokenNotSaved.Log(s.h.ctx, "server", s.h.label, "err", err)
	}
	TokenRefreshed.Log(s.h.ctx, "server", s.h.label, "expires", refreshed.Expiry)
	return c, nil
}

type signInTry struct {
	mu   sync.Mutex
	done bool
	err  error
}

type signInTryKey struct{}

func withSignInTry(ctx context.Context) context.Context {
	return context.WithValue(ctx, signInTryKey{}, &signInTry{})
}

var errRefusedAfterSignIn = errors.New("the server still refuses the session after signing in")

func (h *persistentHandler) Authorize(ctx context.Context, req *http.Request, resp *http.Response) error {
	try, _ := ctx.Value(signInTryKey{}).(*signInTry)
	if try == nil {
		return h.authorize(ctx, req, resp)
	}
	try.mu.Lock()
	defer try.mu.Unlock()
	if try.done && (try.err != nil || resp == nil || resp.StatusCode == http.StatusUnauthorized) {
		if resp != nil && resp.Body != nil {
			resp.Body.Close()
		}
		if try.err != nil {
			return try.err
		}
		return errRefusedAfterSignIn
	}
	try.done, try.err = true, h.authorize(ctx, req, resp)
	return try.err
}

func (h *persistentHandler) authorize(ctx context.Context, req *http.Request, resp *http.Response) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.ensureLoaded()
	if !h.interactive || h.fetcher == nil {
		if resp != nil && resp.Body != nil {
			resp.Body.Close()
		}
		unlock, _ := h.lockCache()
		c, err := loadTokenCache(h.cachePath)
		unlock()
		if err == nil && c.Token.Valid() && (h.cache == nil || h.cache.Token == nil || c.Token.AccessToken != h.cache.Token.AccessToken) {
			h.adopt(c)
			h.src = nil
			return nil
		}
		return errNoCachedSession
	}
	if h.cache == nil {
		h.cache = &tokenCache{ServerURL: h.serverURL}
	}
	if strings.Contains(h.cache.ReauthError, `"invalid_client"`) {
		h.cache.ClientID, h.cache.ClientSecret = "", ""
	}

	if h.cache.AuthURL == "" || h.cache.TokenURL == "" || h.cache.ClientID == "" {
		issuer := originOf(h.serverURL)
		asm, err := auth.GetAuthServerMetadata(ctx, issuer, h.httpClient)
		if err != nil {
			if resp != nil && resp.Body != nil {
				resp.Body.Close()
			}
			return fmt.Errorf("discover auth server: %w", err)
		}
		if asm == nil {
			if resp != nil && resp.Body != nil {
				resp.Body.Close()
			}
			return fmt.Errorf("no authorization server metadata at %s", issuer)
		}
		h.cache.AuthURL = asm.AuthorizationEndpoint
		h.cache.TokenURL = asm.TokenEndpoint
		if len(h.cache.Scopes) == 0 {
			h.cache.Scopes = asm.ScopesSupported
		}
		if h.cache.ClientID == "" {
			if asm.RegistrationEndpoint == "" {
				if resp != nil && resp.Body != nil {
					resp.Body.Close()
				}
				return errors.New("server has no dynamic registration endpoint")
			}
			reg, err := oauthex.RegisterClient(ctx, asm.RegistrationEndpoint, &oauthex.ClientRegistrationMetadata{
				ClientName:    h.clientName,
				RedirectURIs:  []string{h.redirect},
				GrantTypes:    []string{"authorization_code", "refresh_token"},
				ResponseTypes: []string{"code"},
			}, h.httpClient)
			if err != nil {
				if resp != nil && resp.Body != nil {
					resp.Body.Close()
				}
				return fmt.Errorf("dynamic client registration: %w", err)
			}
			h.cache.ClientID = reg.ClientID
			h.cache.ClientSecret = reg.ClientSecret
		}
		if err := saveTokenCache(h.cachePath, h.cache); err != nil {
			StateNotSaved.Log(WithServerLog(ctx, h.label), "server", h.label, "what", "the client registration", "err", err)
		}
	}

	var secretAuth *oauthex.ClientSecretAuth
	if h.cache.ClientSecret != "" {
		secretAuth = &oauthex.ClientSecretAuth{ClientSecret: h.cache.ClientSecret}
	}
	inner, err := auth.NewAuthorizationCodeHandler(&auth.AuthorizationCodeHandlerConfig{
		RedirectURL:              h.redirect,
		AuthorizationCodeFetcher: asRewritten(h.fetcher, h.httpClient),
		Client:                   h.httpClient,
		AcceptUnadvertisedIss:    true,
		PreregisteredClient:      &oauthex.ClientCredentials{ClientID: h.cache.ClientID, ClientSecretAuth: secretAuth},
	})
	if err != nil {
		if resp != nil && resp.Body != nil {
			resp.Body.Close()
		}
		return fmt.Errorf("build auth handler: %w", err)
	}
	if err := inner.Authorize(ctx, req, resp); err != nil {
		return err
	}
	ts, err := inner.TokenSource(ctx)
	if err != nil {
		return err
	}
	if ts == nil {
		return nil
	}
	tok, err := ts.Token()
	if err != nil {
		return err
	}
	h.cache.Token = tok
	h.src = nil
	unlock, _ := h.lockCache()
	err = saveTokenCache(h.cachePath, h.cache)
	unlock()
	if err != nil {
		return fmt.Errorf("persist token: %w", err)
	}
	SignedIn.Log(WithServerLog(ctx, h.label), "server", h.label)
	return nil
}

func originOf(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return rawURL
	}
	return u.Scheme + "://" + u.Host
}
