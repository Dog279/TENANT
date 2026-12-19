package gsuite

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"golang.org/x/oauth2"
	calendar "google.golang.org/api/calendar/v3"
	drive "google.golang.org/api/drive/v3"
	gmail "google.golang.org/api/gmail/v1"
	"google.golang.org/api/option"
)

type Config struct {
	Auth      string
	SAJSON    []byte
	Subject   string
	AllowSend bool

	OAuthCreds []byte
	OAuthToken *oauth2.Token
	OAuthSave  func(*oauth2.Token) error

	HTTP             httpDoer
	Run              runner
	Clock            func() time.Time
	OAuthOpenBrowser func(url string) error
}

type Service struct {
	Gmail    *Gmail
	Calendar *Calendar
	Drive    *Drive
}

func Open(cfg Config) (*Service, error) {
	ts, err := tokenSourceFor(cfg)
	if err != nil {
		return nil, err
	}
	var base http.RoundTripper = http.DefaultTransport
	if cfg.HTTP != nil {
		base = doerRT{cfg.HTTP}
	}
	rt := &oauth2.Transport{Source: bearerShim{ts: ts}, Base: Events.Observe(base)}
	return newService(&http.Client{Transport: rt})
}

type doerRT struct{ d httpDoer }

func (r doerRT) RoundTrip(req *http.Request) (*http.Response, error) { return r.d.Do(req) }

func tokenSourceFor(cfg Config) (tokenSource, error) {
	h := cfg.HTTP
	if h == nil {
		h = http.DefaultClient
	}
	switch cfg.Auth {
	case "", "gcloud":
		return newGcloudSource(cfg.Run, cfg.Clock), nil
	case "sa":
		if len(cfg.SAJSON) == 0 {
			return nil, fmt.Errorf("gsuite: auth=sa needs the service-account JSON (--sa-json)")
		}
		return newSASource(cfg.SAJSON, cfg.Subject, scopesFor(cfg.AllowSend), h, cfg.Clock)
	case "oauth":
		if len(cfg.OAuthCreds) == 0 {
			return nil, fmt.Errorf("gsuite: auth=oauth needs OAuthCreds (path to Desktop App OAuth client JSON)")
		}
		return newOAuthSource(cfg.OAuthCreds, cfg.OAuthToken, cfg.OAuthSave, scopesFor(cfg.AllowSend), cfg.OAuthOpenBrowser, cfg.Clock)
	default:
		return nil, fmt.Errorf("gsuite: unknown auth %q (use \"sa\", \"gcloud\", or \"oauth\")", cfg.Auth)
	}
}

func newService(hc *http.Client) (*Service, error) {
	ctx := context.Background()
	gm, err := gmail.NewService(ctx, option.WithHTTPClient(hc))
	if err != nil {
		return nil, fmt.Errorf("gsuite: gmail client: %w", err)
	}
	cal, err := calendar.NewService(ctx, option.WithHTTPClient(hc))
	if err != nil {
		return nil, fmt.Errorf("gsuite: calendar client: %w", err)
	}
	dr, err := drive.NewService(ctx, option.WithHTTPClient(hc))
	if err != nil {
		return nil, fmt.Errorf("gsuite: drive client: %w", err)
	}
	return &Service{
		Gmail:    &Gmail{svc: gm},
		Calendar: &Calendar{svc: cal},
		Drive:    &Drive{svc: dr},
	}, nil
}

type bearerShim struct{ ts tokenSource }

func (s bearerShim) Token() (*oauth2.Token, error) {
	tok, err := s.ts.token(context.Background())
	if err != nil {
		return nil, err
	}
	return &oauth2.Token{AccessToken: tok, TokenType: "Bearer"}, nil
}
