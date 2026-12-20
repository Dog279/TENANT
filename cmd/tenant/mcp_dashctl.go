package main

import "tenant/internal/dashboard"

type dashMCP struct{ m mcpTUIControl }

func (d dashMCP) Servers() []dashboard.MCPServerView {
	in := d.m.List()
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
		}
		if !s.AuthSince.IsZero() {
			v.AuthSince = s.AuthSince.UTC().Format("2006-01-02 15:04 UTC")
		}
		out = append(out, v)
	}
	return out
}

func (d dashMCP) Connect(url string) error {
	_, err := d.m.Add(url)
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
	return done, err
}
