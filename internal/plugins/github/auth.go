package github

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"tenant/internal/secrets"
)

const TokenFileName = "github-token.json"

type tokenFile struct {
	Token string `json:"token"`
}

func TokenPath(cfgDir string) string { return filepath.Join(cfgDir, TokenFileName) }

func LoadToken(cfgDir string) (string, error) {
	b, err := secrets.ReadFile(TokenPath(cfgDir))
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", err
	}
	var tf tokenFile
	if err := json.Unmarshal(b, &tf); err != nil {
		return "", errors.New("github: token cache is corrupt; re-run `/configure github`")
	}
	return strings.TrimSpace(tf.Token), nil
}

func SaveToken(cfgDir, token string) error {
	token = strings.TrimSpace(token)
	if token == "" {
		return errors.New("github: refusing to save an empty token")
	}
	b, err := json.Marshal(tokenFile{Token: token})
	if err != nil {
		return err
	}
	return secrets.WriteFile(TokenPath(cfgDir), b)
}

func ResolveToken(explicit, cfgDir string) string {
	if t := strings.TrimSpace(explicit); t != "" {
		return t
	}
	for _, env := range []string{"GITHUB_TOKEN", "GITHUB_PAT"} {
		if t := strings.TrimSpace(os.Getenv(env)); t != "" {
			return t
		}
	}
	if cfgDir != "" {
		if t, err := LoadToken(cfgDir); err == nil {
			return t
		}
	}
	return ""
}

var tokenPattern = regexp.MustCompile(`(github_pat_[A-Za-z0-9_]+|gh[pousr]_[A-Za-z0-9_]+|x-access-token:[^@\s]+)`)

func Redact(s string) string { return tokenPattern.ReplaceAllString(s, "[redacted]") }
