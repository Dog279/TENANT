package main

import (
	"errors"

	"tenant/internal/dashboard"
	"tenant/internal/plugins/mcpremote"
	"tenant/internal/tui"
)

type dashMCP struct{ m mcpTUIControl }

func (d dashMCP) Servers() []dashboard.MCPServerView {
	return serverViews(serverInfos(d.m.mux.RemoteMCPList()))
}

func (d dashMCP) ServersWithHeld() []dashboard.MCPServerView { return serverViews(d.m.List()) }

func serverViews(in []tui.MCPServerInfo) []dashboard.MCPServerView {
	out := make([]dashboard.MCPServerView, 0, len(in))
	for _, s := range in {
		v := dashboard.MCPServerView{
			Label:       s.Label,
			URL:         s.URL,
			Enabled:     s.Enabled,
			ToolCount:   s.ToolCount,
			Trust:       s.Trust,
			NeedsReauth: s.NeedsReauth,
			AuthErr:     s.AuthErr,
			Held:        s.Held,
			HeldUnasked: s.HeldUnasked,
			HeldDetail:  s.HeldDetail,
			HeldMarks:   s.HeldMarks,
		}
		if !s.AuthSince.IsZero() {
			v.AuthSince = s.AuthSince.UTC().Format("2006-01-02 15:04 UTC")
		}
		out = append(out, v)
	}
	return out
}

func (d dashMCP) Connect(url string) error {
	_, err := d.m.connect(url, false)
	return err
}

func (d dashMCP) Remove(target string) (bool, error) { return d.m.Remove(target) }

func (d dashMCP) SetTrust(target, mode string) error {
	_, err := d.m.SetTrust(target, mode)
	return err
}

func (d dashMCP) Confirm(target string, tools []string) ([]string, error) {
	if len(tools) == 0 {
		return nil, nil
	}
	_, done, err := d.m.Confirm(target, tools)
	if errors.Is(err, mcpremote.ErrHeldChanged) {
		return nil, dashboard.PlainError("Nothing was accepted: the service changed a definition after this page showed it. Read the definitions here again.")
	}
	return done, err
}
