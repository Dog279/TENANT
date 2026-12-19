package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strings"
	"time"

	"tenant/internal/logs/capture"
	"tenant/internal/logs/event"
	"tenant/internal/tui"
)

const macOSTailscaleBundle = "/Applications/Tailscale.app/Contents/MacOS/Tailscale"

type tailscaleManager struct {
	base      context.Context
	bin       string
	dashInfo  func() (running bool, addr string)
	run       func(ctx context.Context, bin string, args ...string) (string, error)
	persist   func(serve bool)
	trustHost func(host string)
}

func newTailscaleManager(base context.Context, dash *dashboardManager) *tailscaleManager {
	return &tailscaleManager{
		base:      base,
		bin:       resolveTailscaleBin(),
		dashInfo:  dash.Status,
		run:       execTailscale,
		trustHost: dash.SetTailnetHost,
	}
}

func resolveTailscaleBin() string {
	if v := strings.TrimSpace(os.Getenv("TAILSCALE_CLI")); v != "" {
		return v
	}
	if p, err := exec.LookPath("tailscale"); err == nil {
		return p
	}
	if fi, err := os.Stat(macOSTailscaleBundle); err == nil && !fi.IsDir() {
		return macOSTailscaleBundle
	}
	return ""
}

func execTailscale(ctx context.Context, bin string, args ...string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var out bytes.Buffer
	cmd := exec.CommandContext(cctx, bin, args...)
	cmd.Stdout, cmd.Stderr = &out, &out
	err := capture.New(cctx, "system", "child", "tailscale", "args", strings.Join(args, " ")).Run(cmd)
	return out.String(), err
}

func (m *tailscaleManager) Status() (tui.TailscaleStatus, error) {
	return m.status(m.base), nil
}

func (m *tailscaleManager) status(ctx context.Context) tui.TailscaleStatus {
	if m.bin == "" {
		return tui.TailscaleStatus{Installed: false, Detail: "tailscale CLI not found"}
	}
	st := tui.TailscaleStatus{Installed: true}

	out, err := m.run(ctx, m.bin, "status", "--json")
	if err != nil {
		st.Detail = "tailscale status failed: " + firstLine(out, err)
		return st
	}
	var js struct {
		BackendState string
		Self         struct {
			DNSName string
			Online  bool
		}
	}
	if jerr := json.Unmarshal([]byte(out), &js); jerr != nil {
		st.Detail = "could not parse `tailscale status --json`"
		return st
	}
	st.State = js.BackendState
	st.LoggedIn = js.BackendState == "Running"
	st.DNSName = strings.TrimSuffix(js.Self.DNSName, ".")
	if st.LoggedIn && st.DNSName != "" {
		st.URL = "https://" + st.DNSName + "/"
	}

	if so, serr := m.run(ctx, m.bin, "serve", "status"); serr == nil {
		st.Serving = strings.Contains(so, "https://")
	}
	return st
}

func (m *tailscaleManager) Serve() (_ string, err error) {
	ctx, act := event.Start(m.base, sysTailnetServe)
	defer act.End(&err)
	st := m.status(ctx)
	if !st.Installed {
		return "", fmt.Errorf("tailscale CLI not found — install Tailscale, or on macOS symlink the GUI app's CLI (%s) into your PATH, then retry", macOSTailscaleBundle)
	}
	if !st.LoggedIn {
		return "", fmt.Errorf("tailscale is installed but not connected (state: %s) — run `tailscale up` or open the app and log in, then retry", orUnknown(st.State))
	}
	_, addr := m.dashInfo()
	port := portOf(addr)
	if port == "" {
		return "", fmt.Errorf("could not determine the dashboard port from %q", addr)
	}
	if out, err := m.run(ctx, m.bin, "serve", "--bg", port); err != nil {
		return "", fmt.Errorf("`tailscale serve --bg %s` failed: %s", port, firstLine(out, err))
	}
	if m.trustHost != nil && st.DNSName != "" {
		m.trustHost(st.DNSName)
	}
	if m.persist != nil {
		m.persist(true)
	}
	url := st.URL
	if url == "" {
		url = "https://" + st.DNSName + "/"
	}
	return url, nil
}

func (m *tailscaleManager) Unserve() (err error) {
	ctx, act := event.Start(m.base, sysTailnetReset)
	defer act.End(&err)
	if m.bin == "" {
		return fmt.Errorf("tailscale CLI not found")
	}
	if out, err := m.run(ctx, m.bin, "serve", "reset"); err != nil {
		return fmt.Errorf("`tailscale serve reset` failed: %s", firstLine(out, err))
	}
	if m.trustHost != nil {
		m.trustHost("")
	}
	if m.persist != nil {
		m.persist(false)
	}
	return nil
}

func (m *tailscaleManager) reassertOnLaunch() (string, error) {
	return m.Serve()
}

func portOf(addr string) string {
	if _, port, err := net.SplitHostPort(strings.TrimSpace(addr)); err == nil {
		return port
	}
	return ""
}

func firstLine(out string, err error) string {
	for _, ln := range strings.Split(out, "\n") {
		if s := strings.TrimSpace(ln); s != "" {
			return s
		}
	}
	if err != nil {
		return err.Error()
	}
	return "unknown error"
}

func orUnknown(s string) string {
	if strings.TrimSpace(s) == "" {
		return "unknown"
	}
	return s
}
