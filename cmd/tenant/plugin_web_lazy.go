package main

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"strings"
	"sync"

	"tenant/internal/agent"
	"tenant/internal/model"
	"tenant/internal/plugins/web"
)

func readerActivityEvent(a web.ReaderActivity) agent.Event {
	type auditArgs struct {
		Provider   string `json:"provider"`
		TargetHost string `json:"target_host"`
	}
	b, _ := json.Marshal(auditArgs{Provider: a.Provider, TargetHost: a.TargetHost})
	return agent.Event{
		Kind:   agent.EventToolCall,
		Tool:   "web_reader_remote",
		Args:   string(b),
		Result: a.Provider + " -> " + a.TargetHost,
	}
}

func webConfig(cfgDir, dataDir string, pf *pluginFlags, lc *launchConfig) web.Config {
	return web.Config{
		Headless:       !webFlagsOf(pf).show,
		Closed:         closedBrowser(dataDir),
		ClosedPorts:    closedPorts(),
		NoSandbox:      lc != nil && lc.BrowserNoSandbox,
		ReaderEnabled:  readerEnabled(lc),
		BraveKeyFunc:   func() string { return braveKey(cfgDir) },
		TavilyKeyFunc:  func() string { return credKey(cfgDir, "tavily", "TAVILY_API_KEY", "TAVILY_KEY") },
		JinaKeyFunc:    func() string { return credKey(cfgDir, "jina", "JINA_API_KEY", "JINA_KEY") },
		PrivateNetwork: append([]string(nil), webFlagsOf(pf).privateNetwork...),
	}
}

func braveKey(cfgDir string) string {
	if k := credKey(cfgDir, "brave_search", "BRAVE_SEARCH_API_KEY", "BRAVE_API_KEY"); k != "" {
		return k
	}
	if creds, err := loadCredentials(cfgDir); err == nil {
		return strings.TrimSpace(creds.Get(skillSecretID("web", "brave_key")))
	}
	return ""
}

func credKey(cfgDir, credName string, envVars ...string) string {
	for _, env := range envVars {
		if v := strings.TrimSpace(os.Getenv(env)); v != "" {
			return v
		}
	}
	if cfgDir == "" {
		return ""
	}
	if creds, err := loadCredentials(cfgDir); err == nil {
		if v := strings.TrimSpace(creds.Get(credName)); v != "" {
			return v
		}
	}
	return ""
}

func readerEnabled(lc *launchConfig) bool {
	if raw, ok := os.LookupEnv("TENANT_WEB_READER"); ok && strings.TrimSpace(raw) != "" {
		switch strings.ToLower(strings.TrimSpace(raw)) {
		case "1", "true", "yes", "on":
			return true
		default:
			return false
		}
	}
	if lc != nil && lc.Skills != nil {
		if skill := lc.Skills["web"]; skill != nil && skill.Settings != nil {
			switch strings.ToLower(strings.TrimSpace(skill.Settings["jina_reader"])) {
			case "1", "true", "yes", "on", "enabled":
				return true
			}
		}
	}
	return false
}

type lazyWeb struct {
	cfg     web.Config
	policy  web.Policy
	shotDir string
	onNew   func(func())
	acquire func() (func(), error)
	log     *slog.Logger

	mu      sync.Mutex
	disp    *web.Dispatcher
	failed  bool
	err     error
	cleanup func()
}

func newLazyWeb(cfg web.Config, policy web.Policy, shotDir string, onNew func(func()), acquire func() (func(), error), log *slog.Logger) *lazyWeb {
	return &lazyWeb{cfg: cfg, policy: policy, shotDir: shotDir, onNew: onNew, acquire: acquire, log: log}
}

func (l *lazyWeb) Tools() []model.ToolSpec {
	return web.NewDispatcher(nil, l.policy, "").Tools()
}

func (l *lazyWeb) Dispatch(ctx context.Context, call model.ToolCall) (string, bool, error) {
	if call.Name == "web_search" {
		return web.HandleSearch(ctx, l.cfg, call.Arguments)
	}
	d, err := l.ensure()
	if err != nil {
		return "browser unavailable: " + err.Error() + " (is Chrome installed?)", true, nil
	}
	return d.Dispatch(ctx, call)
}

func (l *lazyWeb) ensure() (*web.Dispatcher, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.disp != nil {
		return l.disp, nil
	}
	if l.failed {
		return nil, l.err
	}
	release := func() {}
	if l.acquire != nil {
		var err error
		release, err = l.acquire()
		if err != nil {
			return nil, err
		}
	}
	sess, err := web.NewSession(l.cfg)
	if err != nil {
		release()
		web.Events.StartFailed.Log(context.Background(), "err", err)
		l.failed, l.err = true, err
		return nil, err
	}
	l.disp = web.NewDispatcher(sess, l.policy, l.shotDir)
	var once sync.Once
	l.cleanup = func() { once.Do(func() { _ = sess.Close(); release() }) }
	if l.onNew != nil {
		l.onNew(l.Close)
	}
	if l.log != nil {
		l.log.Info("orchestra: per-agent browser session started")
	}
	return l.disp, nil
}

func (l *lazyWeb) Close() {
	l.mu.Lock()
	cleanup := l.cleanup
	l.cleanup = nil
	l.disp = nil
	l.mu.Unlock()
	if cleanup != nil {
		cleanup()
	}
}
