//go:build darwin

package imessage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"tenant/internal/logs/capture"

	_ "modernc.org/sqlite"
)

type nativeService struct {
	db *sql.DB
	r  *chatReader
}

func OpenNative(cfg NativeConfig) (Backend, error) {
	path := strings.TrimSpace(cfg.DBPath)
	if path == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, fmt.Errorf("imessage: locate home dir: %w", err)
		}
		path = filepath.Join(home, "Library", "Messages", "chat.db")
	}

	if _, err := os.Stat(path); err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("imessage: chat.db not found at %s (is this a Mac with Messages set up?)", path)
		}
		return nil, mapOpenError(path, err)
	}

	dsn := "file:" + path + "?mode=ro&_pragma=query_only(1)&_pragma=busy_timeout(5000)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("imessage: open chat.db: %w", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := db.ExecContext(ctx, "SELECT 1 FROM sqlite_master LIMIT 1"); err != nil {
		_ = db.Close()
		return nil, mapOpenError(path, err)
	}

	return &nativeService{db: db, r: &chatReader{db: db, contacts: &contacts{load: loadAddressBooks}}}, nil
}

func loadAddressBooks() map[string]string {
	out := map[string]string{}
	home, err := os.UserHomeDir()
	if err != nil {
		return out
	}
	root := filepath.Join(home, "Library", "Application Support", "AddressBook")
	paths, _ := filepath.Glob(filepath.Join(root, "Sources", "*", "AddressBook-v22.abcddb"))
	for _, p := range append(paths, filepath.Join(root, "AddressBook-v22.abcddb")) {
		db, err := sql.Open("sqlite", "file:"+p+"?mode=ro&_pragma=query_only(1)&_pragma=busy_timeout(2000)")
		if err != nil {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = readContacts(ctx, db, out)
		cancel()
		_ = db.Close()
	}
	return out
}

func mapOpenError(path string, err error) error {
	if isPermissionErr(err) {
		return fmt.Errorf("imessage: cannot read %s — grant Full Disk Access to your terminal "+
			"(or the tenant binary) in System Settings → Privacy & Security → Full Disk Access, "+
			"then retry. (underlying: %v)", path, err)
	}
	return fmt.Errorf("imessage: open chat.db: %w", err)
}

func isPermissionErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, os.ErrPermission) {
		return true
	}
	s := strings.ToLower(err.Error())
	return strings.Contains(s, "authorization denied") ||
		strings.Contains(s, "permission denied") ||
		strings.Contains(s, "unable to open database")
}

func (n *nativeService) ListChats(ctx context.Context, limit int) ([]Chat, error) {
	return n.r.ListChats(ctx, limit)
}

func (n *nativeService) ChatMessages(ctx context.Context, chatGUID string, limit int) ([]Message, error) {
	return n.r.ChatMessages(ctx, chatGUID, limit)
}

func (n *nativeService) SearchMessages(ctx context.Context, text string, limit int) ([]Message, error) {
	return n.r.SearchMessages(ctx, text, limit)
}

func (n *nativeService) MessagesSince(ctx context.Context, afterRowID int64, limit int) ([]InboundMessage, error) {
	return n.r.MessagesSince(ctx, afterRowID, limit)
}

func (n *nativeService) AttachmentBytes(ctx context.Context, a Attachment) ([]byte, error) {
	return n.r.AttachmentBytes(ctx, a)
}

func (n *nativeService) LatestRowID(ctx context.Context) (int64, error) {
	return n.r.LatestRowID(ctx)
}

func (n *nativeService) Close() error {
	if n.db == nil {
		return nil
	}
	err := n.db.Close()
	n.db = nil
	return err
}

func (n *nativeService) SendText(ctx context.Context, chatGUID, text string) (string, error) {
	if strings.TrimSpace(chatGUID) == "" {
		return "", fmt.Errorf("imessage: chat guid required")
	}
	if strings.TrimSpace(text) == "" {
		return "", fmt.Errorf("imessage: message text is empty")
	}
	text = sanitizeOutbound(text)
	if text == "" {
		return "", fmt.Errorf("imessage: message text is empty")
	}
	script, argv := sendToChatScript(chatGUID, text)
	return "", runOsascript(ctx, script, argv)
}

func (n *nativeService) NewChat(ctx context.Context, address, text string) (string, error) {
	if strings.TrimSpace(address) == "" {
		return "", fmt.Errorf("imessage: recipient address (phone/email) required")
	}
	if strings.TrimSpace(text) == "" {
		return "", fmt.Errorf("imessage: message text is empty")
	}
	text = sanitizeOutbound(text)
	if text == "" {
		return "", fmt.Errorf("imessage: message text is empty")
	}
	script, argv := sendToBuddyScript(address, text)
	return "", runOsascript(ctx, script, argv)
}

func runOsascript(ctx context.Context, script string, argv []string) error {
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	args := append([]string{"-e", script}, argv...)
	cmd := exec.CommandContext(cctx, "osascript", args...)
	var stderr strings.Builder
	cmd.Stderr = &stderr

	if err := capture.New(cctx, "imessage", "child", "osascript").Run(cmd); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		if errors.Is(cctx.Err(), context.DeadlineExceeded) {
			return fmt.Errorf("imessage: osascript timed out — grant Automation access to control "+
				"Messages in System Settings → Privacy & Security → Automation, then retry (%s)", msg)
		}
		return fmt.Errorf("imessage: osascript send failed: %s", msg)
	}
	return nil
}
