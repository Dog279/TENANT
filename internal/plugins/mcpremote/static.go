package mcpremote

import (
	"context"
	"crypto/tls"
	"fmt"
	"net/http"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type StaticConfig struct {
	ServerURL   string
	Token       string
	Label       string
	TLS         *tls.Config
	UngateTools map[string]bool
}

func OpenStatic(ctx context.Context, cfg StaticConfig, policy Policy) (*Dispatcher, func(), error) {
	if cfg.ServerURL == "" || cfg.Token == "" {
		return nil, nil, fmt.Errorf("mcpremote: OpenStatic requires ServerURL + Token")
	}
	httpClient := newStaticClient(cfg.Token, cfg.TLS)
	transport := &mcp.StreamableClientTransport{
		Endpoint:             cfg.ServerURL,
		HTTPClient:           httpClient,
		DisableStandaloneSSE: true,
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "tenant", Version: "0.1"}, nil)
	session, err := client.Connect(ctx, transport, nil)
	if err != nil {
		httpClient.CloseIdleConnections()
		return nil, nil, fmt.Errorf("mcpremote: connect peer %s: %w", cfg.ServerURL, err)
	}
	label := cfg.Label
	if label == "" {
		label = "peer"
	}
	d, err := newDispatcher(ctx, label, session, false, cfg.UngateTools, policy, recordRef{})
	if err != nil {
		_ = session.Close()
		httpClient.CloseIdleConnections()
		return nil, nil, fmt.Errorf("mcpremote: list peer tools: %w", err)
	}
	return d, func() { d.stop(); _ = session.Close() }, nil
}

func newStaticClient(token string, tlsCfg *tls.Config) *http.Client {
	base := &http.Transport{}
	if tlsCfg != nil {
		base.TLSClientConfig = tlsCfg
	}
	return &http.Client{
		Transport:     staticBearer{token: token, base: base},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

type staticBearer struct {
	token string
	base  http.RoundTripper
}

func (s staticBearer) CloseIdleConnections() {
	if c, ok := s.base.(interface{ CloseIdleConnections() }); ok {
		c.CloseIdleConnections()
	}
}

func (s staticBearer) RoundTrip(req *http.Request) (*http.Response, error) {
	r := req.Clone(req.Context())
	r.Header.Set("Authorization", "Bearer "+s.token)
	return s.base.RoundTrip(r)
}
