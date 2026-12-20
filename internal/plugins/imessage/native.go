package imessage

import (
	"context"
	"errors"
	"os"
	"path/filepath"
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

func ChatDBPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, "Library", "Messages", "chat.db")
}
