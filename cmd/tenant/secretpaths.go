package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"tenant/internal/fleet"
	"tenant/internal/peering"
)

type managedSecret struct {
	label string
	path  string
}

func managedSecrets(cfgDir, dataDir string) ([]managedSecret, error) {
	var out []managedSecret
	var listErr error
	add := func(root, path string) {
		label, err := filepath.Rel(root, path)
		if err != nil {
			label = filepath.Base(path)
		}
		out = append(out, managedSecret{label: filepath.ToSlash(label), path: path})
	}
	if cfgDir != "" {
		for _, path := range []string{
			credentialsPath(cfgDir),
			dashboardAuthTokenPath(cfgDir),
			gatewayAuthTokenPath(cfgDir),
			chainKeyPath(cfgDir),
		} {
			add(cfgDir, path)
		}
		for _, path := range pluginConfigSecrets(cfgDir) {
			add(cfgDir, path)
		}
		for _, path := range peering.AtRestPaths(cfgDir) {
			add(cfgDir, path)
		}
		for _, path := range fleet.AtRestPaths(cfgDir) {
			add(cfgDir, path)
		}
		child := filepath.Join(cfgDir, "child")
		for _, path := range []string{fleet.ChildPath(child), fleet.ChildIdentityPath(child), fleet.ChildNextIdentityPath(child), fleet.ChildStatusPath(child), fleet.ChildJobsPath(child)} {
			add(cfgDir, path)
		}
		entries, err := os.ReadDir(mcpCacheDir(cfgDir))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			listErr = fmt.Errorf("enumerate MCP OAuth caches: %w", err)
		}
		for _, entry := range entries {
			if name := entry.Name(); strings.HasPrefix(name, "mcp-") && strings.HasSuffix(name, ".json") {
				add(cfgDir, filepath.Join(mcpCacheDir(cfgDir), name))
			}
		}
	}
	if dataDir != "" {
		for _, path := range pluginDataSecrets(dataDir) {
			add(dataDir, path)
		}
	}
	return out, listErr
}

func mcpCacheDir(cfgDir string) string { return filepath.Join(cfgDir, "mcp") }
