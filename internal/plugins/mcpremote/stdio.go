package mcpremote

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"tenant/internal/logs/event"
)

type StdioConfig struct {
	Label   string
	Record  string
	Connect func(ctx context.Context) (stdout io.ReadCloser, stdin io.WriteCloser, err error)
}

var StdioHandshake = 60 * time.Second

func OpenStdio(ctx context.Context, cfg StdioConfig, trustAnnotations bool, policy Policy) (*Dispatcher, func(), error) {
	if cfg.Connect == nil {
		return nil, nil, errors.New("mcpremote: OpenStdio needs Connect")
	}
	stdout, stdin, err := cfg.Connect(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("mcpremote: start %s: %w", cfg.Label, err)
	}
	ctx, act := event.Start(WithServerLog(ctx, cfg.Label), Connection, "server", cfg.Label)
	hctx, cancel := context.WithTimeout(ctx, StdioHandshake)
	defer cancel()
	relistTo := &relistHook{}
	session, err := newClient(relistTo).Connect(hctx, &mcp.IOTransport{Reader: stdout, Writer: stdin},
		&mcp.ClientSessionOptions{ProtocolVersion: "2025-11-25"})
	if err != nil {
		_ = stdin.Close()
		err = fmt.Errorf("mcpremote: connect %s: %w", cfg.Label, err)
		act.End(&err)
		return nil, nil, err
	}
	cleanup := func() { _ = session.Close() }
	d, err := newDispatcher(hctx, cfg.Label, session, trustAnnotations, nil, policy, recordRef{path: cfg.Record, server: cfg.Label})
	if err != nil {
		cleanup()
		err = fmt.Errorf("mcpremote: list tools of %s: %w", cfg.Label, err)
		act.End(&err)
		return nil, nil, err
	}
	relistTo.set(d)
	return d, d.live(ctx, act, cleanup), nil
}
