package mcpserver

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync/atomic"

	"tenant/internal/mcp"
	"tenant/internal/mcp/transport"
	"tenant/internal/memory/episodic"
	"tenant/internal/memory/semantic"
	"tenant/internal/model"
)

type Config struct {
	AgentID string

	SoulDir string

	Episodic *episodic.Store
	Semantic *semantic.Store

	Embedder model.Embedder

	AllowWrites bool

	Tools ToolSource

	ServerName    string
	ServerVersion string

	Logger *slog.Logger
}

type ToolSource interface {
	All() []model.ToolSpec
	Dispatch(ctx context.Context, call model.ToolCall) (result string, isError bool, err error)
}

type Server struct {
	h    *handler
	sess atomic.Pointer[mcp.Session]
}

func New(cfg Config) (*Server, error) {
	if cfg.AgentID == "" {
		return nil, errors.New("mcpserver: AgentID required")
	}
	if cfg.Episodic == nil {
		return nil, errors.New("mcpserver: Episodic store required")
	}
	if cfg.Semantic == nil {
		return nil, errors.New("mcpserver: Semantic store required")
	}
	if cfg.ServerName == "" {
		cfg.ServerName = "tenant-memory"
	}
	if cfg.ServerVersion == "" {
		cfg.ServerVersion = mcp.LibraryVersion
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	return &Server{h: &handler{cfg: cfg, log: cfg.Logger}}, nil
}

func (s *Server) Handler() mcp.Handler { return s.h }

func (s *Server) NotifyToolsChanged(ctx context.Context) {
	if sess := s.sess.Load(); sess != nil {
		_ = sess.Notify(ctx, "notifications/tools/list_changed", nil)
	}
}

func (s *Server) Serve(ctx context.Context) error {
	return s.ServeTransport(ctx, transport.NewStdioSelf())
}

func (s *Server) ServeTransport(ctx context.Context, t transport.Transport) error {
	sess := mcp.NewSession(t, s.h)
	s.sess.Store(sess)
	defer s.sess.Store(nil)
	sess.Start(ctx)
	select {
	case <-ctx.Done():
		_ = sess.Close()
		return nil
	case <-sess.Done():
		err := sess.Err()
		if err == nil ||
			errors.Is(err, io.EOF) ||
			errors.Is(err, mcp.ErrSessionClosed) ||
			errors.Is(err, transport.ErrClosed) {
			return nil
		}
		return err
	}
}
