package mcpremote

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"

	"golang.org/x/oauth2"
	"tenant/internal/secrets"
)

type tokenCache struct {
	ServerURL    string        `json:"server_url"`
	ClientID     string        `json:"client_id"`
	ClientSecret string        `json:"client_secret,omitempty"`
	AuthURL      string        `json:"auth_url"`
	TokenURL     string        `json:"token_url"`
	Scopes       []string      `json:"scopes,omitempty"`
	Token        *oauth2.Token `json:"token,omitempty"`
	ReauthNeeded bool          `json:"reauth_needed,omitempty"`
	ReauthError  string        `json:"reauth_error,omitempty"`
	ReauthSince  int64         `json:"reauth_since,omitempty"`
}

func tokenCachePath(dir, serverURL string) string {
	if dir == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(serverURL))
	return filepath.Join(dir, "mcp-"+hex.EncodeToString(sum[:8])+".json")
}

func loadTokenCache(path string) (*tokenCache, error) {
	return readTokenCache(path, secrets.ReadFile)
}

func readTokenCache(path string, read func(string) ([]byte, error)) (*tokenCache, error) {
	if path == "" {
		return nil, os.ErrNotExist
	}
	b, err := read(path)
	if err != nil {
		return nil, err
	}
	var c tokenCache
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, err
	}
	return &c, nil
}

func saveTokenCache(path string, c *tokenCache) error {
	if path == "" {
		return nil
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return secrets.WriteFile(path, b)
}
