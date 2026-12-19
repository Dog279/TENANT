package main

import "tenant/internal/toolmux"

type (
	toolMux         = toolmux.Mux
	plugin          = toolmux.Plugin
	stubPlugin      = toolmux.Stub
	mcpRuntimeDeps  = toolmux.MCPDeps
	mcpServerStatus = toolmux.ServerStatus
	toolStats       = toolmux.Stats
)

var (
	errNotConfigured    = toolmux.ErrNotConfigured
	peerFederationTools = toolmux.PeerFederationTools
)

func newToolMux() *toolMux {
	m := toolmux.New()
	m.SetOnToggle(logPluginToggle)
	return m
}

func newToolStats(dataDir, role string) *toolStats { return toolmux.NewStats(dataDir, role) }

func mcpLabel(rawURL string) string { return toolmux.MCPLabel(rawURL) }
