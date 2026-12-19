package imessage

import (
	"context"
	"errors"
)

var errMacOnly = errors.New("imessage: native iMessage transport is macOS-only — use --bb-url for BlueBubbles on this platform")

type NativeConfig struct {
	DBPath string
}

type Backend interface {
	transport
	MessagesSince(ctx context.Context, afterRowID int64, limit int) ([]InboundMessage, error)
	LatestRowID(ctx context.Context) (int64, error)
	Close() error
}
