package main

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"tenant/internal/plugins/mcpremote"
	"tenant/internal/tui"
)

func connectorLog(label string) context.Context {
	return mcpremote.WithServerLog(context.Background(), label)
}

func mcpAuthNotifier(cfgDir string, feed func(string), dm func(string) error) func(label, url string, needsReauth bool, err string) {
	send := func(label, msg string) {
		if dm == nil {
			return
		}
		if derr := dm(msg); derr != nil {
			mcpremote.NotifyFailed.Log(connectorLog(label), "server", label, "err", derr)
		}
	}
	return func(label, url string, needsReauth bool, err string) {
		if needsReauth {
			fix := mcpremote.FixCommand(cfgDir, url)
			if feed != nil {
				feed("⚠ " + label + " needs re-authorization — its tools fail until you reconnect at the host:  " + fix)
			}
			send(label, "⚠ **"+label+"** needs re-authorization (its sign-in expired and could not be refreshed: "+err+"). Its tools — Jira/Confluence if this is Atlassian — fail until you reconnect at the host:\n`"+fix+"`\nor the dashboard's Remote services page.")
			return
		}
		if feed != nil {
			feed("✅ " + label + " re-authorized — its tools are back")
		}
		send(label, "✅ **"+label+"** re-authorized — its tools are back.")
	}
}

func mcpAuthProblemsFn(cfgDir string, m interface{ RemoteMCPAuthProblems() []mcpServerStatus }) func() []string {
	return func() []string {
		var out []string
		for _, s := range m.RemoteMCPAuthProblems() {
			out = append(out, s.Label+" (fix: "+mcpremote.FixCommand(cfgDir, s.URL)+")")
		}
		return out
	}
}

type mcpTUIControl struct {
	mux    *toolMux
	cfgDir string
	lc     *launchConfig
	model  bool
}

func (a mcpTUIControl) forModel() mcpTUIControl {
	a.model = true
	return a
}

func newMCPControl(mux *toolMux, cfgDir string, lc *launchConfig) mcpTUIControl {
	return mcpTUIControl{mux: mux, cfgDir: cfgDir, lc: lc}
}

func (a mcpTUIControl) List() []tui.MCPServerInfo {
	if a.model {
		return serverInfos(a.mux.RemoteMCPList())
	}
	return serverInfos(a.mux.RemoteMCPListWithHeld())
}

func serverInfos(servers []mcpServerStatus) []tui.MCPServerInfo {
	out := make([]tui.MCPServerInfo, 0, len(servers))
	for _, s := range servers {
		out = append(out, tui.MCPServerInfo{
			Label: s.Label, URL: s.URL, Enabled: s.Enabled, ToolCount: s.ToolCount, Trust: s.Trust,
			NeedsReauth: s.NeedsReauth, AuthErr: s.AuthErr, AuthSince: s.AuthSince, Held: s.Held, HeldUnasked: s.HeldUnasked, HeldDetail: s.HeldDetail, HeldMarks: s.HeldMarks,
		})
	}
	return out
}

func (a mcpTUIControl) Add(url string) (tui.MCPServerInfo, error) { return a.connect(url, !a.model) }

func (a mcpTUIControl) connect(url string, acceptHeld bool) (tui.MCPServerInfo, error) {
	if a.model {
		if err := mcpremote.SeedHostRecord(filepath.Join(a.cfgDir, "mcp"), url); err != nil {
			return tui.MCPServerInfo{}, fmt.Errorf("not connected: the tools accepted from this server's host could not be read: %w", err)
		}
	}
	label, n, err := a.mux.AddRemoteMCP(url)
	if err != nil {
		return tui.MCPServerInfo{}, err
	}
	if acceptHeld {
		_, _ = a.mux.ConfirmMCPTools(label)
	}
	if err := a.persist(url, true); err != nil {
		return tui.MCPServerInfo{}, errNotSaved("mcp: adding "+label, err)
	}
	trust := a.mux.MCPTrust(label)
	mcpremote.ConnectorAdded.Log(connectorLog(label), "server", label, "url", url, "tools", n, "trust", trust)
	return tui.MCPServerInfo{Label: label, URL: url, Enabled: true, ToolCount: n, Trust: trust}, nil
}

func (a mcpTUIControl) SetTrust(target, mode string) (tui.MCPServerInfo, error) {
	m, ok := mcpremote.ParseTrust(mode)
	if !ok {
		return tui.MCPServerInfo{}, fmt.Errorf("trust must be ask | allow | deny")
	}
	label, url := a.resolve(target)
	if label == "" {
		return tui.MCPServerInfo{}, fmt.Errorf("no remote MCP server matched %q", target)
	}
	if err := a.mux.SetMCPTrust(label, m); err != nil {
		return tui.MCPServerInfo{}, err
	}
	if err := a.persistTrust(url, m); err != nil {
		return tui.MCPServerInfo{}, errNotSaved("mcp: trust "+m+" for "+label, err)
	}
	if m == mcpremote.TrustAllow {
		mcpremote.TrustAllowed.Log(connectorLog(label), "server", label, "url", url)
	} else {
		mcpremote.TrustChanged.Log(connectorLog(label), "server", label, "url", url, "trust", m)
	}
	for _, s := range serverInfos(a.mux.RemoteMCPList()) {
		if s.Label == label {
			return s, nil
		}
	}
	return tui.MCPServerInfo{Label: label, URL: url, Trust: m}, nil
}

func (a mcpTUIControl) ToolNames(label string) []string {
	var out []string
	for _, t := range a.mux.ToolList() {
		if t.Plugin == label {
			out = append(out, t.Name)
		}
	}
	return out
}

func (a mcpTUIControl) Remove(target string) (bool, error) {
	label, url := a.resolve(target)
	if label == "" {
		return false, nil
	}
	if strings.HasPrefix(url, "stdio:") {
		return false, fmt.Errorf("%s is a local MCP server configured in config.json (mcp_servers): remove it there; /mcp trust %s deny stops its tools now", label, label)
	}
	a.mux.SetEnabled(label, false)
	a.mux.ForgetPlugin(label)
	var forget error
	if !a.model {
		forget = mcpremote.RemoveToolRecord(filepath.Join(a.cfgDir, "mcp"), url)
	}
	if err := errors.Join(a.persist(url, false), a.persistTrust(url, ""), forget); err != nil {
		return true, errNotSaved("mcp: removing "+label, err)
	}
	mcpremote.ConnectorRemoved.Log(connectorLog(label), "server", label, "url", url)
	return true, nil
}

func (a mcpTUIControl) Confirm(target string, tools []string) (string, []string, error) {
	label, _ := a.resolve(target)
	if label == "" {
		return "", nil, fmt.Errorf("no MCP server matched %q", target)
	}
	done, err := a.mux.ConfirmMCPTools(label, tools...)
	return label, done, err
}

func (a mcpTUIControl) persistTrust(url, mode string) error {
	if a.lc == nil {
		return nil
	}
	return persistLaunchConfig(a.cfgDir, a.lc, func(lc *launchConfig) {
		if mode == "" || mode == mcpremote.TrustAsk {
			delete(lc.MCPTrust, url)
			return
		}
		if lc.MCPTrust == nil {
			lc.MCPTrust = map[string]string{}
		}
		lc.MCPTrust[url] = mode
	})
}

func (a mcpTUIControl) resolve(target string) (label, url string) {
	servers := a.mux.RemoteMCPList()
	for _, s := range servers {
		if s.Label == target || s.URL == target {
			return s.Label, s.URL
		}
	}
	want := mcpLabel(target)
	for _, s := range servers {
		if s.Label == want {
			return s.Label, s.URL
		}
	}
	return "", ""
}

func (a mcpTUIControl) persist(url string, add bool) error {
	if a.lc == nil {
		return nil
	}
	return persistLaunchConfig(a.cfgDir, a.lc, func(lc *launchConfig) {
		if add {
			for _, u := range lc.MCPRemotes {
				if u == url {
					return
				}
			}
			lc.MCPRemotes = append(lc.MCPRemotes, url)
			return
		}
		kept := lc.MCPRemotes[:0]
		for _, u := range lc.MCPRemotes {
			if u != url {
				kept = append(kept, u)
			}
		}
		lc.MCPRemotes = kept
	})
}
