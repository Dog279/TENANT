package gsuite

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os/exec"
	"runtime"
	"sync"
	"time"

	"golang.org/x/oauth2"

	"tenant/internal/httplimits"
	"tenant/internal/procprotect"
)

type OAuthClientFile struct {
	Installed *oauthClientShape `json:"installed,omitempty"`
	Web       *oauthClientShape `json:"web,omitempty"`
}

type oauthClientShape struct {
	ClientID     string   `json:"client_id"`
	ClientSecret string   `json:"client_secret"`
	AuthURI      string   `json:"auth_uri"`
	TokenURI     string   `json:"token_uri"`
	RedirectURIs []string `json:"redirect_uris"`
}

func ParseOAuthClientFile(b []byte, scopes []string) (*oauth2.Config, error) {
	var f OAuthClientFile
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, fmt.Errorf("gsuite: oauth client JSON parse: %w", err)
	}
	shape := f.Installed
	if shape == nil {
		shape = f.Web
	}
	if shape == nil {
		return nil, errors.New("gsuite: oauth client JSON missing 'installed' or 'web' block — was this a 'Desktop app' OAuth client?")
	}
	if shape.ClientID == "" {
		return nil, errors.New("gsuite: oauth client JSON missing client_id")
	}
	authURL := shape.AuthURI
	if authURL == "" {
		authURL = "https://accounts.google.com/o/oauth2/v2/auth"
	}
	tokURL := shape.TokenURI
	if tokURL == "" {
		tokURL = "https://oauth2.googleapis.com/token"
	}
	return &oauth2.Config{
		ClientID:     shape.ClientID,
		ClientSecret: shape.ClientSecret,
		Endpoint:     oauth2.Endpoint{AuthURL: authURL, TokenURL: tokURL},
		Scopes:       scopes,
	}, nil
}

type OAuthFlowConfig struct {
	Config      *oauth2.Config
	OpenBrowser func(url string) error
	ListenAddr  string
	WaitTimeout time.Duration
	SuccessHTML string
}

func runLoopbackFlow(ctx context.Context, c OAuthFlowConfig) (*oauth2.Token, error) {
	if c.Config == nil {
		return nil, errors.New("oauth flow: nil oauth2.Config")
	}
	if c.OpenBrowser == nil {
		c.OpenBrowser = openBrowserDefault
	}
	if c.ListenAddr == "" {
		c.ListenAddr = "127.0.0.1:0"
	}
	if c.WaitTimeout == 0 {
		c.WaitTimeout = 5 * time.Minute
	}
	if c.SuccessHTML == "" {
		c.SuccessHTML = defaultSuccessHTML
	}

	ln, err := net.Listen("tcp", c.ListenAddr)
	if err != nil {
		return nil, fmt.Errorf("oauth flow: listen: %w", err)
	}
	defer ln.Close()

	addr, ok := ln.Addr().(*net.TCPAddr)
	if !ok {
		return nil, fmt.Errorf("oauth flow: listener addr is not TCP: %T", ln.Addr())
	}
	cfg := *c.Config
	cfg.RedirectURL = fmt.Sprintf("http://127.0.0.1:%d/callback", addr.Port)

	verifier := oauth2.GenerateVerifier()

	stateBytes := make([]byte, 16)
	if _, err := rand.Read(stateBytes); err != nil {
		return nil, fmt.Errorf("oauth flow: random state: %w", err)
	}
	state := base64.RawURLEncoding.EncodeToString(stateBytes)

	authURL := cfg.AuthCodeURL(state,
		oauth2.AccessTypeOffline,
		oauth2.ApprovalForce,
		oauth2.S256ChallengeOption(verifier),
	)

	type result struct {
		token *oauth2.Token
		err   error
	}
	resultCh := make(chan result, 1)

	var once sync.Once
	send := func(r result) {
		once.Do(func() { resultCh <- r })
	}

	handler := http.NewServeMux()
	handler.HandleFunc("/callback", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(state)) != 1 {
			http.Error(w, "this isn't the sign-in Tenant is waiting for", http.StatusBadRequest)
			return
		}
		if e := q.Get("error"); e != "" {
			desc := q.Get("error_description")
			fmt.Fprintf(w, "OAuth error: %s — %s. You can close this window.", e, desc)
			send(result{err: fmt.Errorf("oauth callback error: %s (%s)", e, desc)})
			return
		}
		code := q.Get("code")
		if code == "" {
			http.Error(w, "no code", http.StatusBadRequest)
			send(result{err: errors.New("oauth callback: missing code")})
			return
		}
		tok, err := cfg.Exchange(ctx, code, oauth2.VerifierOption(verifier))
		if err != nil {
			fmt.Fprintf(w, "Exchange failed: %s. You can close this window.", err)
			send(result{err: fmt.Errorf("oauth exchange: %w", err)})
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(c.SuccessHTML))
		send(result{token: tok})
	})

	server := &http.Server{Handler: handler}
	httplimits.Configure(server)
	go func() { _ = server.Serve(ln) }()
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = server.Shutdown(shutCtx)
	}()

	if err := c.OpenBrowser(authURL); err != nil {
		SignInURL.Log(ctx, "url", authURL, "err", err)
	}

	select {
	case r := <-resultCh:
		return r.token, r.err
	case <-time.After(c.WaitTimeout):
		return nil, fmt.Errorf("oauth flow: timed out after %v waiting for browser authorization", c.WaitTimeout)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func openBrowserDefault(rawURL string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", rawURL)
	case "darwin":
		cmd = exec.Command("open", rawURL)
	default:
		cmd = exec.Command("xdg-open", rawURL)
	}
	return procprotect.Start(cmd)
}

const defaultSuccessHTML = `<!DOCTYPE html>
<html><head><meta charset="utf-8"><title>Authorization complete</title></head>
<body style="font-family: system-ui, -apple-system, sans-serif; max-width: 480px; margin: 4em auto; padding: 2em; text-align: center; color: #222;">
  <h1 style="font-weight: 400;">✓ Authorized</h1>
  <p>You can close this window and return to your terminal.</p>
</body></html>`
