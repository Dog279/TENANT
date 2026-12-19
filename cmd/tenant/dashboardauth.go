package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/mattn/go-isatty"

	"tenant/internal/dashboard"
	"tenant/internal/secrets"
)

const dashboardAuthTokenFile = "dashboard-auth-token"

func dashboardAuthTokenPath(cfgDir string) string {
	return filepath.Join(cfgDir, dashboardAuthTokenFile)
}

func dashboardServingLine(addr, cfgDir string, lc *launchConfig) string {
	return "dashboard: serving on http://" + addr + "; " + dashboardTokenHint(cfgDir, lc)
}

func dashboardTokenBanner(token, cfgDir string, lc *launchConfig, tty bool) string {
	if tty {
		return "dashboard auth token: " + token
	}
	return "dashboard: " + dashboardTokenHint(cfgDir, lc)
}

func dashboardTokenHint(cfgDir string, lc *launchConfig) string {
	if lc != nil && lc.Dashboard.Auth != "" {
		return "the auth token is dashboard.auth in " + launchConfigPath(cfgDir)
	}
	path := dashboardAuthTokenPath(cfgDir)
	show := "cat"
	if runtime.GOOS == "windows" {
		show = "type"
	}
	return "the auth token is in " + path + " (show it: " + show + ` "` + path + `")`
}

func stdoutIsTerminal() bool {
	fd := os.Stdout.Fd()
	return isatty.IsTerminal(fd) || isatty.IsCygwinTerminal(fd)
}

func resolveDashboardAuth(cfgDir, configured string) (string, error) {
	if configured != "" {
		return configured, nil
	}
	path := dashboardAuthTokenPath(cfgDir)
	token, err := readDashboardAuthToken(path)
	if err == nil || !errors.Is(err, fs.ErrNotExist) {
		return token, err
	}
	token = dashboard.GenerateToken()
	created, err := secrets.CreateExclusive(path, []byte(token+"\n"))
	if err != nil {
		return "", fmt.Errorf("persist dashboard auth token: %w", err)
	}
	if !created {
		return readDashboardAuthToken(path)
	}
	return token, nil
}

func dashboardClientToken(cfgDir string, lc *launchConfig, audit bool) (string, error) {
	if lc != nil && lc.Dashboard.Auth != "" {
		return lc.Dashboard.Auth, nil
	}
	read := secrets.ReadFile
	if audit {
		read = secrets.Peek
	}
	b, err := readClaimed(dashboardAuthTokenPath(cfgDir), read)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read dashboard auth token: %w", err)
	}
	return strings.TrimSpace(string(b)), nil
}

func readDashboardAuthToken(path string) (string, error) {
	b, err := readClaimed(path, secrets.ReadFile)
	if errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	if err != nil {
		return "", fmt.Errorf("read dashboard auth token: %w", err)
	}
	token := strings.TrimSpace(string(b))
	if token == "" {
		return "", fmt.Errorf("dashboard auth token file %q is empty", path)
	}
	return token, nil
}
