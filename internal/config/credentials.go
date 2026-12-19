package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"tenant/internal/secrets"
)

type Credentials struct {
	Secrets map[string]string `json:"secrets"`
}

func CredentialsPath(cfgDir string) string { return filepath.Join(cfgDir, "credentials.json") }

func LoadCredentials(cfgDir string) (*Credentials, error) {
	return loadCredentialsWith(cfgDir, secrets.ReadFile)
}

func PeekCredentials(cfgDir string) (*Credentials, error) {
	return loadCredentialsWith(cfgDir, secrets.Peek)
}

func loadCredentialsWith(cfgDir string, read func(string) ([]byte, error)) (*Credentials, error) {
	c := &Credentials{Secrets: map[string]string{}}
	b, err := read(CredentialsPath(cfgDir))
	if os.IsNotExist(err) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(b, c); err != nil {
		return &Credentials{Secrets: map[string]string{}}, fmt.Errorf("credentials.json corrupt: %w", err)
	}
	if c.Secrets == nil {
		c.Secrets = map[string]string{}
	}
	return c, nil
}

func (c *Credentials) Save(cfgDir string) error {
	if c.Secrets == nil {
		c.Secrets = map[string]string{}
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return secrets.WriteFile(CredentialsPath(cfgDir), b)
}

func (c *Credentials) Get(id string) string { return c.Secrets[id] }

func (c *Credentials) Set(id, secret string) {
	if c.Secrets == nil {
		c.Secrets = map[string]string{}
	}
	c.Secrets[id] = secret
}

func ResolveSecret(cfgDir, providerID string, auth Auth) string {
	return ResolveSecretWith(LoadCredentials, cfgDir, providerID, auth)
}

func ResolveSecretWith(load func(string) (*Credentials, error), cfgDir, providerID string, auth Auth) string {
	if auth.KeyEnv != "" {
		if v := os.Getenv(auth.KeyEnv); v != "" {
			return v
		}
	}
	if auth.Stored {
		if creds, err := load(cfgDir); err == nil {
			return creds.Get(providerID)
		}
	}
	return ""
}
