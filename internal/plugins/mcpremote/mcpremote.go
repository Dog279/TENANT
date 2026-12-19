package mcpremote

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"tenant/internal/logs/event"
)

type Config struct {
	ServerURL    string
	Label        string
	ClientName   string
	CallbackAddr string
	OpenBrowser  func(string) error
	CacheDir     string
	Interactive  bool
	OnAuthChange func(needsReauth bool, err string)
}

func (c Config) callbackAddr() string {
	if c.CallbackAddr != "" {
		return c.CallbackAddr
	}
	return "127.0.0.1:8765"
}

func (c Config) clientName() string {
	if c.ClientName != "" {
		return c.ClientName
	}
	return "Tenant"
}

func connect(ctx context.Context, cfg Config) (*mcp.ClientSession, *persistentHandler, func(), error) {
	if cfg.ServerURL == "" {
		return nil, nil, nil, fmt.Errorf("mcpremote: ServerURL required")
	}
	redirect := "http://" + cfg.callbackAddr() + "/callback"
	httpClient := newRewritingClient()

	var fetcher auth.AuthorizationCodeFetcher
	if cfg.Interactive {
		fetcher = newLazyCodeFetcher(cfg.callbackAddr(), cfg.OpenBrowser, cfg.Label)
	}

	handler := newPersistentHandler(
		cfg.ServerURL, redirect, cfg.clientName(),
		tokenCachePath(cfg.CacheDir, cfg.ServerURL),
		cfg.Interactive, fetcher, httpClient, context.WithoutCancel(ctx),
	)
	handler.label = cfg.Label
	handler.onAuthChange = cfg.OnAuthChange
	transport := &mcp.StreamableClientTransport{
		Endpoint:             cfg.ServerURL,
		HTTPClient:           httpClient,
		DisableStandaloneSSE: true,
		OAuthHandler:         handler,
	}
	session, err := newClient(nil).Connect(withSignInTry(ctx), transport, nil)
	handler.mu.Lock()
	handler.interactive = false
	handler.mu.Unlock()
	if err != nil {
		return nil, nil, nil, fmt.Errorf("mcpremote: connect %s: %w", bareURL(cfg.ServerURL), err)
	}
	cleanup := func() { _ = session.Close() }
	return session, handler, cleanup, nil
}

func Open(ctx context.Context, cfg Config, trustAnnotations bool, policy Policy) (*Dispatcher, func(), error) {
	ctx, act := event.Start(WithServerLog(ctx, cfg.Label), Connection, "server", cfg.Label, "url", cfg.ServerURL, "interactive", cfg.Interactive)
	session, handler, cleanup, err := connect(ctx, cfg)
	if err != nil {
		if strings.Contains(err.Error(), errNoCachedSession.Error()) {
			NoSavedSignIn.Log(ctx, "server", cfg.Label, "url", cfg.ServerURL)
			act.End(nil)
		} else {
			act.End(&err)
		}
		return nil, nil, err
	}
	d, err := newDispatcher(ctx, cfg.Label, session, trustAnnotations, nil, policy, ToolRecordPath(cfg.CacheDir, cfg.ServerURL))
	if err != nil {
		cleanup()
		err = fmt.Errorf("mcpremote: list tools: %w", err)
		act.End(&err)
		return nil, nil, err
	}
	d.auth = handler
	return d, d.live(ctx, act, cleanup), nil
}

func newClient(h *relistHook) *mcp.Client {
	var opts *mcp.ClientOptions
	if h != nil {
		opts = &mcp.ClientOptions{ToolListChangedHandler: func(context.Context, *mcp.ToolListChangedRequest) { h.notice() }}
	}
	return mcp.NewClient(&mcp.Implementation{Name: "tenant", Version: "0.1"}, opts)
}

type relistHook struct {
	mu     sync.Mutex
	d      *Dispatcher
	missed bool
}

func (h *relistHook) notice() {
	h.mu.Lock()
	d := h.d
	h.missed = d == nil
	h.mu.Unlock()
	if d != nil {
		d.noticeChanged()
	}
}

func (h *relistHook) set(d *Dispatcher) {
	h.mu.Lock()
	h.d = d
	missed := h.missed
	h.mu.Unlock()
	if missed {
		d.noticeChanged()
	}
}

func (d *Dispatcher) live(ctx context.Context, act *event.Activity, closeSession func()) func() {
	specs := d.Tools()
	names, gated := make([]string, 0, len(specs)), 0
	for _, s := range specs {
		names = append(names, s.Name)
		if s.Gated {
			gated++
		}
	}
	Connected.Log(ctx, "server", d.label, "tools", len(names), "gated", gated, "names", strings.Join(names, ","))
	d.ownLog = true
	return sync.OnceFunc(func() {
		d.stop()
		closeSession()
		act.End(nil)
	})
}

func bareURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return "<url>"
	}
	u.User, u.RawQuery, u.Fragment = nil, "", ""
	return u.String()
}
