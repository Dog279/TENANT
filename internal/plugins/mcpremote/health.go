package mcpremote

import (
	"path/filepath"
	"strings"
	"time"

	"tenant/internal/secrets"
)

type Health struct {
	NeedsReauth bool
	Err         string
	Since       time.Time
}

func (c *tokenCache) health() Health {
	if c == nil || !c.ReauthNeeded {
		return Health{}
	}
	h := Health{NeedsReauth: true, Err: c.ReauthError}
	if c.ReauthSince > 0 {
		h.Since = time.Unix(c.ReauthSince, 0).UTC()
	}
	return h
}

func TokenCachePath(cacheDir, serverURL string) string { return tokenCachePath(cacheDir, serverURL) }

func ReadHealth(cacheDir, serverURL string) (h Health, ok bool) {
	c, err := readTokenCache(tokenCachePath(cacheDir, serverURL), secrets.Peek)
	if err != nil || c == nil {
		return Health{}, false
	}
	return c.health(), true
}

func FixCommand(cfgDir, serverURL string) string {
	cmd := "tenant mcp connect " + serverURL
	if cfgDir == "" {
		return cmd
	}
	if a, err := filepath.Abs(cfgDir); err == nil {
		cfgDir = a
	}
	if strings.ContainsAny(cfgDir, " \t") {
		cfgDir = `"` + cfgDir + `"`
	}
	return cmd + " --config " + cfgDir
}
