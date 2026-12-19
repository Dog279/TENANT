package peering

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"tenant/internal/httplimits"
	"tenant/internal/logs/catalog"
	"tenant/internal/logs/event"
)

const PeerProtocolVersion = 1

const MaxSnippetBytes = 4096

type PeerContext struct {
	Name       string
	InstanceID string
	Share      SharePolicy
	store      *Store
}

func (pc PeerContext) CurrentShare() SharePolicy {
	if pc.store != nil {
		if p, ok := pc.store.Get(pc.Name); ok {
			return p.Share
		}
	}
	return pc.Share
}

type ToolRegistrar func(s *mcp.Server, pc PeerContext)

type Listener struct {
	store        *Store
	selfID       string
	selfName     string
	selfVersion  string
	selfFinger   string
	overlay      bool
	tlsCert      *tls.Certificate
	registrar    ToolRegistrar
	pairApprover func(ctx context.Context, prompt string) bool
	onAuth       func(peerName string)
	onGrant      func(peerName string, grant []string)
	pairLimiter  *pairLimiter

	srv *http.Server
}

type ListenerConfig struct {
	Store        *Store
	SelfID       string
	SelfName     string
	SelfVersion  string
	SelfFinger   string
	Overlay      bool
	TLSCert      *tls.Certificate
	Registrar    ToolRegistrar
	PairApprover func(ctx context.Context, prompt string) bool
	OnAuth       func(peerName string)
	OnGrant      func(peerName string, grant []string)
}

func NewListener(cfg ListenerConfig) (*Listener, error) {
	if cfg.Store == nil {
		return nil, fmt.Errorf("peering: listener requires a peer store")
	}
	ver := cfg.SelfVersion
	if ver == "" {
		ver = "dev"
	}
	return &Listener{
		store:        cfg.Store,
		selfID:       cfg.SelfID,
		selfName:     cfg.SelfName,
		selfVersion:  ver,
		selfFinger:   cfg.SelfFinger,
		overlay:      cfg.Overlay,
		tlsCert:      cfg.TLSCert,
		registrar:    cfg.Registrar,
		pairApprover: cfg.PairApprover,
		onAuth:       cfg.OnAuth,
		onGrant:      cfg.OnGrant,
		pairLimiter:  &pairLimiter{max: 3},
	}, nil
}

const maxPeerRequestBytes = 1 << 20

func (l *Listener) Handler() http.Handler {
	mcpHandler := mcp.NewStreamableHTTPHandler(l.getServer, nil)
	authed := auth.RequireBearerToken(l.verify, nil)(mcpHandler)
	limited := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, maxPeerRequestBytes)
		authed.ServeHTTP(w, r)
	})
	mux := http.NewServeMux()
	mux.Handle(pairPath, httplimits.Protect(http.HandlerFunc(l.handlePair), maxPairBody, httplimits.ResponseWriteTimeout, nil))
	mux.Handle("/", limited)
	return mux
}

func (l *Listener) verify(ctx context.Context, token string, r *http.Request) (*auth.TokenInfo, error) {
	if err := l.store.ReloadIfChanged(); err != nil {
		ReloadFailed.Log(ctx, "err", err)
	}
	p, matchedPending, ok := l.store.VerifyToken(token)
	if !ok {
		TokenRejected.Log(ctx, "remote", r.RemoteAddr)
		_ = catalog.AccessRefused.Audit(context.WithoutCancel(ctx), "reason", "token", "remote", r.RemoteAddr,
			"method", r.Method, "route", r.URL.Path, "actor", r.RemoteAddr, "surface", "peering")
		return nil, auth.ErrInvalidToken
	}
	if err := l.store.MarkAuthenticated(p.Name); err != nil {
		StoreNotUpdated.Log(ctx, "peer", p.Name, "change", "first use", "err", err)
	}
	if matchedPending {
		if err := l.store.ConfirmRotation(p.Name); err != nil {
			StoreNotUpdated.Log(ctx, "peer", p.Name, "change", "rotation confirmed", "err", err)
		}
	}
	if l.onAuth != nil {
		l.onAuth(p.Name)
	}
	return &auth.TokenInfo{
		UserID:     p.Name,
		Expiration: time.Now().Add(24 * time.Hour),
		Extra: map[string]any{
			"instance_id": p.InstanceID,
			"share":       p.Share,
		},
	}, nil
}

func (l *Listener) getServer(req *http.Request) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{
		Name:    "tenant-peer",
		Version: fmt.Sprintf("%s (peer-proto %d)", l.selfVersion, PeerProtocolVersion),
	}, nil)

	pc, ok := peerContextFrom(req.Context())
	if !ok {
		return s
	}
	pc.store = l.store
	s.AddReceivingMiddleware(observe(pc.Name))
	l.registerHello(s, pc)
	if l.registrar != nil {
		l.registrar(s, pc)
	}
	return s
}

func observe(peer string) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			switch method {
			case "initialize":
				if ss, ok := req.GetSession().(*mcp.ServerSession); ok {
					_, act := event.Start(ctx, Connection, "peer", peer)
					go func() {
						_ = ss.Wait()
						act.End(nil)
					}()
				}
			case "tools/call":
				tool := ""
				if p, ok := req.GetParams().(*mcp.CallToolParamsRaw); ok {
					tool = p.Name
				}
				ctx, act := event.Start(ctx, RPC, "peer", peer, "tool", tool)
				res, err := next(ctx, method, req)
				failed := err
				if r, ok := res.(*mcp.CallToolResult); ok && r.IsError && failed == nil {
					failed = errors.New(resultText(r))
				}
				act.End(&failed)
				return res, err
			}
			return next(ctx, method, req)
		}
	}
}

func resultText(r *mcp.CallToolResult) string {
	for _, c := range r.Content {
		if t, ok := c.(*mcp.TextContent); ok {
			return t.Text
		}
	}
	return "the tool returned an error"
}

func peerContextFrom(ctx context.Context) (PeerContext, bool) {
	ti := auth.TokenInfoFromContext(ctx)
	if ti == nil {
		return PeerContext{}, false
	}
	pc := PeerContext{Name: ti.UserID}
	if ti.Extra != nil {
		if id, _ := ti.Extra["instance_id"].(string); id != "" {
			pc.InstanceID = id
		}
		if sp, ok := ti.Extra["share"].(SharePolicy); ok {
			pc.Share = sp
		}
	}
	return pc, true
}

type helloArgs struct {
	Grant []string `json:"grant,omitempty"`
}

type helloResult struct {
	InstanceID      string   `json:"instance_id"`
	Version         string   `json:"version"`
	ProtocolVersion int      `json:"protocol_version"`
	Capabilities    []string `json:"capabilities"`
	You             string   `json:"you"`
}

func (l *Listener) registerHello(s *mcp.Server, pc PeerContext) {
	mcp.AddTool(s,
		&mcp.Tool{
			Name:        "peer_hello",
			Description: "federation handshake: version + capability stamp",
			Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
		},
		func(_ context.Context, _ *mcp.CallToolRequest, args helloArgs) (*mcp.CallToolResult, helloResult, error) {
			if l.onGrant != nil && args.Grant != nil {
				l.onGrant(pc.Name, args.Grant)
			}
			out := helloResult{
				InstanceID:      l.selfID,
				Version:         l.selfVersion,
				ProtocolVersion: PeerProtocolVersion,
				Capabilities:    grantedCapabilities(pc.CurrentShare()),
				You:             pc.Name,
			}
			return nil, out, nil
		},
	)
}

func (sp SharePolicy) Capabilities() []string { return grantedCapabilities(sp) }

func grantedCapabilities(sp SharePolicy) []string {
	caps := []string{}
	for _, f := range []struct {
		k string
		v bool
	}{{"wiki", sp.Wiki}, {"memory", sp.Memory}, {"skills", sp.Skills}, {"exec", sp.Exec}, {"llm", sp.LLM}} {
		if f.v {
			caps = append(caps, f.k)
		}
	}
	return caps
}

func CheckBindPolicy(addr string, overlay, hasTLS bool) error {
	if overlay || hasTLS {
		return nil
	}
	host := addr
	if h, _, err := net.SplitHostPort(addr); err == nil {
		host = h
	}
	if isLoopbackHost(host) {
		return nil
	}
	if host == "" {
		return fmt.Errorf("refusing to bind ALL interfaces %q without TLS or overlay — "+
			"use 127.0.0.1:PORT for local-only, enable a peer cert (TLS), or set peer.transport: overlay (Tailscale/WireGuard)", addr)
	}
	return fmt.Errorf("refusing to bind non-loopback address %q without TLS or overlay — "+
		"enable a peer cert (TLS) or set peer.transport: overlay (Tailscale/WireGuard)", addr)
}

func isLoopbackHost(host string) bool {
	if host == "localhost" {
		return true
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback()
	}
	return false
}

func (l *Listener) Bind(addr string) (net.Listener, error) {
	if err := CheckBindPolicy(addr, l.overlay, l.tlsCert != nil); err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("peering: bind %q: %w", addr, err)
	}
	if l.tlsCert != nil {
		ln = tls.NewListener(ln, ServerTLSConfig(*l.tlsCert))
	}
	return ln, nil
}

func (l *Listener) Serve(ctx context.Context, ln net.Listener) (err error) {
	ctx, act := event.Start(ctx, Listening, "addr", ln.Addr().String(), "tls", l.tlsCert != nil)
	defer act.End(&err)
	l.srv = newPeerHTTPServer(l.Handler())
	srvDone := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			shCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = l.srv.Shutdown(shCtx)
		case <-srvDone:
		}
	}()
	err = l.srv.Serve(ln)
	close(srvDone)
	if err != nil && !isClosed(err) {
		return err
	}
	return nil
}

func newPeerHTTPServer(handler http.Handler) *http.Server {
	srv := &http.Server{Handler: handler}
	httplimits.Configure(srv)
	return srv
}

func isClosed(err error) bool {
	return err == http.ErrServerClosed || strings.Contains(err.Error(), "use of closed network connection")
}
