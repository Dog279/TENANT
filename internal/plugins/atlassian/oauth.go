package atlassian

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	v2 "github.com/ctreminiom/go-atlassian/v2/jira/v2"
	"github.com/ctreminiom/go-atlassian/v2/pkg/infra/oauth2"
	"github.com/ctreminiom/go-atlassian/v2/service/common"
	"tenant/internal/httplimits"
	"tenant/internal/secrets"
)

var defaultScopes = []string{"read:jira-work", "write:jira-work", "read:jira-user", "offline_access"}

const defaultCallback = "127.0.0.1:8765"

func callbackAddr(cfg Config) string {
	if cfg.OAuthCallback != "" {
		return cfg.OAuthCallback
	}
	return defaultCallback
}

func tokenPath(cfg Config) string {
	if cfg.TokenPath != "" {
		return cfg.TokenPath
	}
	if dir, err := os.UserConfigDir(); err == nil {
		return filepath.Join(dir, "tenant", "atlassian-token.json")
	}
	return "atlassian-token.json"
}

func oauthConfig(cfg Config) *common.OAuth2Config {
	secret := cfg.ClientSecret
	if secret == "" {
		secret = os.Getenv("ATLASSIAN_CLIENT_SECRET")
	}
	scopes := cfg.Scopes
	if len(scopes) == 0 {
		scopes = defaultScopes
	}
	return &common.OAuth2Config{
		ClientID:     cfg.ClientID,
		ClientSecret: secret,
		RedirectURI:  "http://" + callbackAddr(cfg) + "/callback",
		Scopes:       scopes,
	}
}

type fileTokenStore struct{ path string }

var _ oauth2.TokenStore = fileTokenStore{}

func (s fileTokenStore) GetToken(_ context.Context) (*common.OAuth2Token, error) {
	data, err := secrets.ReadFile(s.path)
	if err != nil {
		return nil, err
	}
	var t common.OAuth2Token
	if err := json.Unmarshal(data, &t); err != nil {
		return nil, fmt.Errorf("atlassian: parse token cache %s: %w", s.path, err)
	}
	return &t, nil
}

func (s fileTokenStore) SetToken(_ context.Context, t *common.OAuth2Token) error {
	data, err := json.MarshalIndent(t, "", "  ")
	if err != nil {
		return err
	}
	return secrets.WriteFile(s.path, data)
}

func (s fileTokenStore) GetRefreshToken(ctx context.Context) (string, error) {
	t, err := s.GetToken(ctx)
	if err != nil {
		return "", err
	}
	return t.RefreshToken, nil
}

func (s fileTokenStore) SetRefreshToken(ctx context.Context, refreshToken string) error {
	t, err := s.GetToken(ctx)
	if err != nil || t == nil {
		t = &common.OAuth2Token{}
	}
	t.RefreshToken = refreshToken
	if err := s.SetToken(ctx, t); err != nil {
		TokenNotSaved.Log(ctx, "err", err)
		return err
	}
	TokenRefreshed.Log(ctx)
	return nil
}

func openOAuthClient(ctx context.Context, cfg Config) (*v2.Client, string, error) {
	store := fileTokenStore{path: tokenPath(cfg)}
	tok, err := store.GetToken(ctx)
	if err != nil {
		return nil, "", fmt.Errorf("atlassian: no OAuth token cached at %s — run `tenant atlassian login` first: %w", store.path, err)
	}
	if tok.RefreshToken == "" {
		return nil, "", fmt.Errorf("atlassian: cached token has no refresh_token (re-run login with offline_access scope)")
	}
	config := oauthConfig(cfg)

	boot, err := v2.New(apiClient, "https://api.atlassian.com", v2.WithOAuth(config))
	if err != nil {
		return nil, "", fmt.Errorf("atlassian: oauth bootstrap: %w", err)
	}
	fresh, err := boot.OAuth.RefreshAccessToken(ctx, tok.RefreshToken)
	if err != nil {
		return nil, "", fmt.Errorf("atlassian: refresh failed (re-run login): %w", err)
	}
	if fresh.RefreshToken == "" {
		fresh.RefreshToken = tok.RefreshToken
	}
	if serr := store.SetToken(ctx, fresh); serr != nil {
		return nil, "", fmt.Errorf("atlassian: persist refreshed token: %w", serr)
	}

	cloudID, err := resolveCloudID(ctx, boot, fresh.AccessToken, cfg.SiteURL)
	if err != nil {
		return nil, "", err
	}
	site := "https://api.atlassian.com/ex/jira/" + cloudID

	c, err := v2.New(apiClient, site,
		v2.WithOAuth(config),
		v2.WithTokenStore(store),
		v2.WithAutoRenewalToken(fresh))
	if err != nil {
		return nil, "", fmt.Errorf("atlassian: build oauth client: %w", err)
	}
	return c, site, nil
}

func resolveCloudID(ctx context.Context, c *v2.Client, accessToken, siteURL string) (string, error) {
	resources, err := c.OAuth.GetAccessibleResources(ctx, accessToken)
	if err != nil {
		return "", fmt.Errorf("atlassian: list accessible resources: %w", err)
	}
	if len(resources) == 0 {
		return "", errors.New("atlassian: OAuth token has no accessible Jira sites")
	}
	want := strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(siteURL, "https://"), "http://"), "/")
	for _, r := range resources {
		host := strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(r.URL, "https://"), "http://"), "/")
		if want != "" && host == want {
			return r.ID, nil
		}
	}
	return resources[0].ID, nil
}

func Authorize(ctx context.Context, cfg Config) (string, error) {
	if cfg.ClientID == "" {
		return "", errors.New("atlassian: login requires ClientID (+ ClientSecret)")
	}
	config := oauthConfig(cfg)
	boot, err := v2.New(http.DefaultClient, "https://api.atlassian.com", v2.WithOAuth(config))
	if err != nil {
		return "", fmt.Errorf("atlassian: oauth bootstrap: %w", err)
	}
	state, err := randomState()
	if err != nil {
		return "", err
	}
	authURL, err := boot.OAuth.GetAuthorizationURL(config.Scopes, state)
	if err != nil {
		return "", fmt.Errorf("atlassian: build authorization URL: %w", err)
	}

	code, err := awaitCallbackCode(ctx, callbackAddr(cfg), state, authURL.String(), cfg.OAuthOpenBrowser)
	if err != nil {
		return "", err
	}
	tok, err := boot.OAuth.ExchangeAuthorizationCode(ctx, code)
	if err != nil {
		return "", fmt.Errorf("atlassian: exchange code: %w", err)
	}
	store := fileTokenStore{path: tokenPath(cfg)}
	if err := store.SetToken(ctx, tok); err != nil {
		return "", fmt.Errorf("atlassian: cache token: %w", err)
	}
	site := cfg.SiteURL
	if cid, cerr := resolveCloudID(ctx, boot, tok.AccessToken, cfg.SiteURL); cerr == nil {
		site = "cloudId " + cid
	}
	return site, nil
}

func awaitCallbackCode(ctx context.Context, addr, state, authURL string, open func(string) error) (string, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return "", fmt.Errorf("atlassian: bind callback %s: %w", addr, err)
	}
	return awaitCallbackOn(ctx, ln, state, authURL, open)
}

func awaitCallbackOn(ctx context.Context, ln net.Listener, state, authURL string, open func(string) error) (string, error) {
	type result struct {
		code string
		err  error
	}
	done := make(chan result, 1)
	finish := func(res result) {
		select {
		case done <- res:
		default:
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/callback", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(state)) != 1 {
			http.Error(w, "this isn't the sign-in Tenant is waiting for", http.StatusBadRequest)
			return
		}
		if e := q.Get("error"); e != "" {
			http.Error(w, "authorization denied: "+e, http.StatusBadRequest)
			finish(result{err: fmt.Errorf("atlassian: authorization denied: %s", e)})
			return
		}
		code := q.Get("code")
		if code == "" {
			http.Error(w, "missing code", http.StatusBadRequest)
			finish(result{err: errors.New("atlassian: callback missing authorization code")})
			return
		}
		_, _ = w.Write([]byte("Atlassian connected. You can close this tab and return to Tenant."))
		finish(result{code: code})
	})
	srv := &http.Server{Handler: mux}
	httplimits.Configure(srv)
	go srv.Serve(ln)
	defer func() {
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx)
	}()

	slog.Default().Info("atlassian: waiting for the sign-in callback", "source", "plugin.atlassian", "callback", "http://"+ln.Addr().String()+"/callback")
	if open == nil || open(authURL) != nil {
		SignInURL.Log(ctx, "url", authURL)
	}

	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case <-time.After(5 * time.Minute):
		return "", errors.New("atlassian: login timed out after 5m")
	case res := <-done:
		return res.code, res.err
	}
}

func randomState() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
