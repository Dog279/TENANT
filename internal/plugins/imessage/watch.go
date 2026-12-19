package imessage

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"
)

type messageSource interface {
	MessagesSince(ctx context.Context, afterRowID int64, limit int) ([]InboundMessage, error)
	LatestRowID(ctx context.Context) (int64, error)
}

type cursorStore interface {
	GetInt64(ctx context.Context, key string) (int64, bool, error)
	SetInt64(ctx context.Context, key string, n int64) error
}

type WatchConfig struct {
	Source    messageSource
	Store     cursorStore
	Account   string
	AllowFrom []string
	DedupTTL  time.Duration
}

type Watcher struct {
	src       messageSource
	store     cursorStore
	cursorKey string
	allowFrom map[string]bool
	dedup     *echoCache

	mu     sync.Mutex
	cursor int64
	loaded bool
}

const cursorKeyPrefix = "imessage_cursor:"

func NewWatcher(cfg WatchConfig) (*Watcher, error) {
	if cfg.Source == nil {
		return nil, fmt.Errorf("imessage: watcher requires a message source")
	}
	acct := cfg.Account
	if acct == "" {
		acct = "default"
	}
	allow := map[string]bool{}
	for _, h := range cfg.AllowFrom {
		if n := normalizeHandle(h); n != "" {
			allow[n] = true
		}
	}
	return &Watcher{
		src:       cfg.Source,
		store:     cfg.Store,
		cursorKey: cursorKeyPrefix + acct,
		allowFrom: allow,
		dedup:     newEchoCache(cfg.DedupTTL),
	}, nil
}

func (w *Watcher) RecordSent(chatGUID, text string) {
	w.dedup.record(chatGUID, text)
}

func (w *Watcher) Cursor() int64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.cursor
}

func (w *Watcher) Poll(ctx context.Context, limit int) ([]InboundMessage, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if err := w.ensureCursorLocked(ctx, limit); err != nil {
		return nil, err
	}
	rows, err := w.src.MessagesSince(ctx, w.cursor, limit)
	if err != nil {
		return nil, err
	}

	out := make([]InboundMessage, 0, len(rows))
	maxRow := w.cursor
	for _, m := range rows {
		if m.RowID > maxRow {
			maxRow = m.RowID
		}
		if m.IsFromMe {
			continue
		}
		if len(m.Attachments) == 0 && w.dedup.seen(m.ChatGUID, m.Text) {
			continue
		}
		if len(w.allowFrom) > 0 && !w.allowFrom[normalizeHandle(m.From)] {
			continue
		}
		out = append(out, m)
	}

	if maxRow > w.cursor {
		w.cursor = maxRow
		if w.store != nil {
			if err := w.store.SetInt64(ctx, w.cursorKey, w.cursor); err != nil {
				return out, fmt.Errorf("imessage: persist cursor: %w", err)
			}
		}
	}
	return out, nil
}

func (w *Watcher) ensureCursorLocked(ctx context.Context, limit int) error {
	if w.loaded {
		return nil
	}
	have := false
	if w.store != nil {
		v, ok, err := w.store.GetInt64(ctx, w.cursorKey)
		if err != nil {
			return fmt.Errorf("imessage: load cursor: %w", err)
		}
		if ok {
			w.cursor, have = v, true
		}
	}
	if max, err := w.src.LatestRowID(ctx); err == nil {
		if !have || w.cursor < max-int64(limit) {
			w.cursor = max
			if w.store != nil {
				if serr := w.store.SetInt64(ctx, w.cursorKey, w.cursor); serr != nil {
					return fmt.Errorf("imessage: seed cursor: %w", serr)
				}
			}
		}
	}
	w.loaded = true
	return nil
}

type echoCache struct {
	mu  sync.Mutex
	ttl time.Duration
	m   map[string]time.Time
	now func() time.Time
}

func newEchoCache(ttl time.Duration) *echoCache {
	if ttl <= 0 {
		ttl = 2 * time.Minute
	}
	return &echoCache{ttl: ttl, m: map[string]time.Time{}, now: time.Now}
}

func echoKey(chatGUID, text string) string {
	return strings.TrimSpace(chatGUID) + "\x00" + text
}

func (c *echoCache) record(chatGUID, text string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.gcLocked()
	c.m[echoKey(chatGUID, text)] = c.now().Add(c.ttl)
}

func (c *echoCache) seen(chatGUID, text string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.gcLocked()
	k := echoKey(chatGUID, text)
	exp, ok := c.m[k]
	if !ok {
		return false
	}
	if c.now().After(exp) {
		delete(c.m, k)
		return false
	}
	return true
}

func (c *echoCache) gcLocked() {
	now := c.now()
	for k, exp := range c.m {
		if now.After(exp) {
			delete(c.m, k)
		}
	}
}
