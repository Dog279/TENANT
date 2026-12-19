//go:build linux

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"text/template"
)

const systemdUnit = `[Unit]
Description={{.What}}
After=network-online.target
Wants=network-online.target

[Service]
ExecStart={{q .Exe}} {{if .Child}}child run --dir {{q .Child}}{{else}}serve --config {{q .CfgDir}} --data {{q .DataDir}} --stop-budget {{secs .StopBudget}}{{end}}
WorkingDirectory={{.DataDir}}
Restart=on-failure
RestartSec=10
TimeoutStopSec=100

[Install]
WantedBy={{if .System}}multi-user.target{{else}}default.target{{end}}
`

var systemdTmpl = template.Must(template.New("unit").Funcs(template.FuncMap{
	"q":    func(s string) string { return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"` },
	"secs": secs,
}).Parse(systemdUnit))

func (s serviceSpec) unitText() string {
	var b strings.Builder
	_ = systemdTmpl.Execute(&b, struct {
		serviceSpec
		What string
	}{s, s.what()})
	return b.String()
}

func (s serviceSpec) unit() string { return s.Label + ".service" }

var unitDir = func() string {
	cfg, _ := os.UserConfigDir()
	return filepath.Join(cfg, "systemd", "user")
}

var systemUnitDir = func() string { return "/etc/systemd/system" }

func (s serviceSpec) unitPath() string {
	if s.System {
		return filepath.Join(systemUnitDir(), s.unit())
	}
	return filepath.Join(unitDir(), s.unit())
}

func (s serviceSpec) install(ctx context.Context) error {
	if err := os.MkdirAll(filepath.Dir(s.unitPath()), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(s.unitPath(), []byte(s.unitText()), 0o644); err != nil {
		return err
	}
	for _, args := range [][]string{{"daemon-reload"}, {"enable", s.unit()}, {"restart", s.unit()}} {
		if err := s.systemctl(ctx, args...); err != nil {
			return err
		}
	}
	if s.System {
		return nil
	}
	name := os.Getenv("USER")
	if u, err := user.Current(); err == nil {
		name = u.Username
	}
	if out, err := runCmd(ctx, "loginctl", "show-user", name, "-p", "Linger", "--value"); err != nil || strings.TrimSpace(out) != "yes" {
		fmt.Printf("note: without lingering the service stops when you log out; to keep it running: loginctl enable-linger %s\n", name)
	}
	return nil
}

func (s serviceSpec) uninstall(ctx context.Context) error {
	if err := s.systemctl(ctx, "disable", "--now", s.unit()); err != nil {
		return err
	}
	if err := os.Remove(s.unitPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return s.systemctl(ctx, "daemon-reload")
}

func (s serviceSpec) removeSelf(ctx context.Context) error {
	if err := s.systemctl(ctx, "disable", s.unit()); err != nil {
		return err
	}
	if err := os.Remove(s.unitPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return s.systemctl(ctx, "daemon-reload")
}

func (s serviceSpec) start(ctx context.Context) error   { return s.systemctl(ctx, "start", s.unit()) }
func (s serviceSpec) stop(ctx context.Context) error    { return s.systemctl(ctx, "stop", s.unit()) }
func (s serviceSpec) restart(ctx context.Context) error { return s.systemctl(ctx, "restart", s.unit()) }

func (s serviceSpec) installed(context.Context) (bool, string) {
	_, err := os.Stat(s.unitPath())
	return err == nil, s.unitPath()
}

func (s serviceSpec) unitCurrent(context.Context) (bool, error) {
	b, err := os.ReadFile(s.unitPath())
	return string(b) == s.unitText(), err
}

func (s serviceSpec) logs() string {
	if s.System {
		return "journalctl -u " + s.Label
	}
	return "journalctl --user -u " + s.Label + " (the log book has the rest: tenant logs)"
}

func (s serviceSpec) systemctl(ctx context.Context, args ...string) error {
	what := "systemctl " + args[0]
	if !s.System {
		args, what = append([]string{"--user"}, args...), "systemctl --user "+args[0]
	}
	out, err := runCmd(ctx, "systemctl", args...)
	if err != nil {
		return cmdErr(what, out, err)
	}
	return nil
}

func ownTaskInstalled(context.Context) bool { return false }
