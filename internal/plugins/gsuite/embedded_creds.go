package gsuite

import (
	_ "embed"
	"encoding/json"
	"os"
	"path/filepath"

	"tenant/internal/secrets"
)

const EmbeddedOAuthFilename = "oauth_client.json"

//go:embed embedded_oauth_client.json
var compiledInOAuthClientJSON []byte

func EmbeddedOAuthPath(cfgDir string) string {
	return filepath.Join(cfgDir, EmbeddedOAuthFilename)
}

func HasEmbeddedOAuth(cfgDir string) bool {
	if compiledInLooksValid() {
		return true
	}
	if cfgDir == "" {
		return false
	}
	info, err := os.Stat(EmbeddedOAuthPath(cfgDir))
	if err != nil {
		return false
	}
	return !info.IsDir()
}

func LoadEmbeddedOAuth(cfgDir string) ([]byte, error) {
	if cfgDir != "" {
		path := EmbeddedOAuthPath(cfgDir)
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			return secrets.ReadFile(path)
		}
	}
	if compiledInLooksValid() {
		out := make([]byte, len(compiledInOAuthClientJSON))
		copy(out, compiledInOAuthClientJSON)
		return out, nil
	}
	return nil, nil
}

func compiledInLooksValid() bool {
	if len(compiledInOAuthClientJSON) == 0 {
		return false
	}
	var probe struct {
		Installed *struct {
			ClientID string `json:"client_id"`
		} `json:"installed,omitempty"`
		Web *struct {
			ClientID string `json:"client_id"`
		} `json:"web,omitempty"`
	}
	if err := json.Unmarshal(compiledInOAuthClientJSON, &probe); err != nil {
		return false
	}
	if probe.Installed != nil && probe.Installed.ClientID != "" {
		return true
	}
	if probe.Web != nil && probe.Web.ClientID != "" {
		return true
	}
	return false
}
