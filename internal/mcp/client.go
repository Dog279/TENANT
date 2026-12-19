package mcp

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"tenant/internal/mcp/transport"
)

var DefaultInitializeTimeout = 30 * time.Second

type ClientState int32

const (
	StateCreated ClientState = iota
	StateInitializing
	StateReady
	StateClosed
)

var ErrNotReady = errors.New("mcp: client not initialized")

type Client struct {
	session *Session
	info    Implementation
	caps    ClientCapabilities

	state atomic.Int32

	serverInfo         Implementation
	serverCaps         ServerCapabilities
	serverInstructions string
}

type ClientOption func(*Client)

func WithClientInfo(info Implementation) ClientOption {
	return func(c *Client) { c.info = info }
}

func WithCapabilities(caps ClientCapabilities) ClientOption {
	return func(c *Client) { c.caps = caps }
}

func NewClient(t transport.Transport, opts ...ClientOption) *Client {
	c := &Client{
		info: Implementation{Name: "tenant", Version: LibraryVersion},
		caps: ClientCapabilities{},
	}
	for _, opt := range opts {
		opt(c)
	}
	c.session = NewSession(t, nil)
	c.state.Store(int32(StateCreated))
	return c
}

func (c *Client) Start(ctx context.Context) {
	c.session.Start(ctx)
}

func (c *Client) Initialize(ctx context.Context) (*InitializeResult, error) {
	if !c.state.CompareAndSwap(int32(StateCreated), int32(StateInitializing)) {
		switch ClientState(c.state.Load()) {
		case StateReady:
			return &InitializeResult{
				ProtocolVersion: ProtocolVersion,
				Capabilities:    c.serverCaps,
				ServerInfo:      c.serverInfo,
				Instructions:    c.serverInstructions,
			}, nil
		case StateClosed:
			return nil, ErrSessionClosed
		default:
			return nil, fmt.Errorf("mcp: initialize already in progress")
		}
	}

	timedOut := false
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, DefaultInitializeTimeout)
		defer cancel()
		timedOut = true
	}

	params := InitializeParams{
		ProtocolVersion: ProtocolVersion,
		Capabilities:    c.caps,
		ClientInfo:      c.info,
	}
	result, err := CallTyped[InitializeResult](ctx, c.session, MethodInitialize, params)
	if err != nil {
		c.state.Store(int32(StateCreated))
		if timedOut && errors.Is(err, context.DeadlineExceeded) {
			return nil, fmt.Errorf("mcp: initialize timed out after %s (peer unresponsive)", DefaultInitializeTimeout)
		}
		return nil, err
	}

	if result.ProtocolVersion != ProtocolVersion {
		c.state.Store(int32(StateClosed))
		_ = c.session.Close()
		return nil, fmt.Errorf("mcp: protocol mismatch: client=%s server=%s",
			ProtocolVersion, result.ProtocolVersion)
	}

	c.serverInfo = result.ServerInfo
	c.serverCaps = result.Capabilities
	c.serverInstructions = result.Instructions

	if err := c.session.Notify(ctx, MethodInitialized, nil); err != nil {
		c.state.Store(int32(StateClosed))
		_ = c.session.Close()
		return nil, fmt.Errorf("mcp: send initialized: %w", err)
	}

	c.state.Store(int32(StateReady))
	return &result, nil
}

func (c *Client) Ping(ctx context.Context) error {
	if ClientState(c.state.Load()) != StateReady {
		return ErrNotReady
	}
	_, err := c.session.Call(ctx, MethodPing, nil)
	return err
}

func (c *Client) ServerInfo() Implementation { return c.serverInfo }

func (c *Client) ServerCapabilities() ServerCapabilities { return c.serverCaps }

func (c *Client) Close() error {
	c.state.Store(int32(StateClosed))
	return c.session.Close()
}

func (c *Client) Session() *Session { return c.session }
