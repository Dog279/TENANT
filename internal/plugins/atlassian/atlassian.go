package atlassian

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	v2 "github.com/ctreminiom/go-atlassian/v2/jira/v2"
)

type Config struct {
	SiteURL string
	Project string

	Email    string
	APIToken string

	ClientID         string
	ClientSecret     string
	TokenPath        string
	OAuthCallback    string
	Scopes           []string
	OAuthOpenBrowser func(string) error
}

type AuthPath string

const (
	PathAPIToken AuthPath = "API token (Path A)"
	PathOAuth    AuthPath = "OAuth (Path B)"
)

type Service struct {
	Jira    *JiraClient
	Auth    AuthPath
	siteURL string
	project string
}

func Open(ctx context.Context, cfg Config) (*Service, error) {
	token := cfg.APIToken
	if token == "" {
		token = os.Getenv("ATLASSIAN_TOKEN")
	}
	switch {
	case token != "":
		if cfg.SiteURL == "" {
			return nil, errors.New("atlassian: Path A (API token) requires SiteURL")
		}
		if cfg.Email == "" {
			return nil, errors.New("atlassian: Path A (API token) requires Email")
		}
		c, err := v2.New(apiClient, cfg.SiteURL)
		if err != nil {
			return nil, fmt.Errorf("atlassian: build jira client: %w", err)
		}
		c.Auth.SetBasicAuth(cfg.Email, token)
		return &Service{
			Jira:    &JiraClient{c: c, project: cfg.Project},
			Auth:    PathAPIToken,
			siteURL: cfg.SiteURL,
			project: cfg.Project,
		}, nil

	case cfg.ClientID != "" && (cfg.ClientSecret != "" || os.Getenv("ATLASSIAN_CLIENT_SECRET") != ""):
		c, site, err := openOAuthClient(ctx, cfg)
		if err != nil {
			return nil, err
		}
		return &Service{
			Jira:    &JiraClient{c: c, project: cfg.Project},
			Auth:    PathOAuth,
			siteURL: site,
			project: cfg.Project,
		}, nil

	default:
		return nil, errors.New("atlassian: configure Email+APIToken (Path A) or ClientID+ClientSecret (Path B)")
	}
}

func (s *Service) SiteURL() string { return s.siteURL }

func (s *Service) Project() string { return s.project }

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
