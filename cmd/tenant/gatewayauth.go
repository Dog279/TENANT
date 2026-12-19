package main

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"runtime"
	"strings"

	"tenant/internal/dashboard"
	"tenant/internal/secrets"
)

const gatewayAuthTokenFile = "gateway-auth-token"

func gatewayAuthTokenPath(cfgDir string) string {
	return filepath.Join(cfgDir, gatewayAuthTokenFile)
}

func resolveGatewayAuth(cfgDir string) (string, error) {
	path := gatewayAuthTokenPath(cfgDir)
	token, err := readGatewayAuthToken(path)
	if err == nil || !errors.Is(err, fs.ErrNotExist) {
		return token, err
	}
	token = dashboard.GenerateToken()
	created, err := secrets.CreateExclusive(path, []byte(token+"\n"))
	if err != nil {
		return "", fmt.Errorf("persist gateway auth token: %w", err)
	}
	if !created {
		return readGatewayAuthToken(path)
	}
	return token, nil
}

func readGatewayAuthToken(path string) (string, error) {
	b, err := readClaimed(path, secrets.ReadFile)
	if errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	if err != nil {
		return "", fmt.Errorf("read gateway auth token: %w", err)
	}
	token := strings.TrimSpace(string(b))
	if token == "" {
		return "", fmt.Errorf("gateway auth token file %q is empty: delete it and start the gateway again to generate one", path)
	}
	return token, nil
}

func gatewayTokenHint(cfgDir string) string {
	path := gatewayAuthTokenPath(cfgDir)
	show := "cat"
	if runtime.GOOS == "windows" {
		show = "type"
	}
	return "clients send it as \"Authorization: Bearer <token>\"; the token is in " + path + " (show it: " + show + ` "` + path + `")`
}
