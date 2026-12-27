package main

import (
	"context"
	"flag"
	"log/slog"
	"os"
	"path/filepath"
	types "reflect"

	"tenant/internal/model"
	"tenant/internal/script"
	"tenant/internal/uicomp"
)

type pluginFlags struct {
	of map[string]any

	mcpRemotes          []string
	mcpTrustAnnotations bool
	mcpAllowWrite       bool
	mcpCallback         string
}

func flagsOf[T any](pf *pluginFlags, id string) *T {
	if pf == nil {
		return new(T)
	}
	if v, ok := pf.of[id].(*T); ok {
		return v
	}
	v := new(T)
	if pf.of == nil {
		pf.of = map[string]any{}
	}
	pf.of[id] = v
	return v
}

func (pf *pluginFlags) clone() *pluginFlags {
	if pf == nil {
		return nil
	}
	own := *pf
	own.of = make(map[string]any, len(pf.of))
	for id, v := range pf.of {
		flags := types.New(types.TypeOf(v).Elem())
		flags.Elem().Set(types.ValueOf(v).Elem())
		own.of[id] = flags.Interface()
	}
	return &own
}

func bindPluginFlags(fs *flag.FlagSet) *pluginFlags {
	p := &pluginFlags{of: map[string]any{}}
	for _, d := range plugins().All() {
		if d.Flags != nil {
			p.of[d.ID] = d.Flags(fs)
		}
	}
	fs.Func("mcp-remote", "remote MCP server URL to connect as a client (repeatable; OAuth2.1+DCR browser sign-in via `/enable`)", func(s string) error {
		p.mcpRemotes = append(p.mcpRemotes, s)
		return nil
	})
	fs.BoolVar(&p.mcpTrustAnnotations, "mcp-trust-annotations", false, "trust remote servers' read-only tool annotations (relax the deny-by-default gate)")
	fs.BoolVar(&p.mcpAllowWrite, "mcp-allow-write", false, "permit remote MCP write tools without per-action confirm")
	fs.StringVar(&p.mcpCallback, "mcp-callback", "", "localhost OAuth callback for --mcp-remote (default 127.0.0.1:8765)")
	return p
}

func buildToolMux(ctx context.Context, c *commonFlags, router *model.Router, pf *pluginFlags, confirm func(context.Context, string, string) bool, log *slog.Logger) (*toolMux, *wikiLive, func(), error) {
	mux := newToolMux()
	fail := func(err error) (*toolMux, *wikiLive, func(), error) {
		mux.Close()
		return nil, nil, nil, err
	}
	e := &pluginEnv{c: c, pf: pf, confirm: confirm, log: log, router: router, wiki: &wikiLive{}}

	if mst, mclose, merr := openStores(c); merr == nil {
		mux.AddCleanup(mclose)
		hostName, _ := os.Hostname()
		var memEmb model.Embedder
		if router != nil {
			if e, _, eerr := router.EmbedderForRole(ctx, model.RoleEmbedder); eerr == nil {
				memEmb = e
			}
		}
		mux.Add("memory", newMemorySearchDispatcher(hostName, mst.semantic, mst.episodic, memEmb))
		mux.Add("memory", newMemoryHistoryDispatcher(hostName, mst.semantic))
	} else if log != nil {
		log.Debug("memory_search: store open failed; tool unavailable", "err", merr.Error())
	}

	mux.Add("ui", uicomp.Dispatcher{})
	mux.Add("script", script.Dispatcher{})

	if err := launchPlugins(ctx, mux, e); err != nil {
		return fail(err)
	}

	registerPluginStubs(ctx, mux, e)

	deps := mcpRuntimeDeps{
		Ctx:              ctx,
		Callback:         pf.mcpCallback,
		OpenBrowser:      openBrowser,
		TrustAnnotations: pf.mcpTrustAnnotations,
		AllowWrite:       e.gateAllow(pf.mcpAllowWrite),
		Confirm:          confirm,
		Rule:             defaultToolRules.Mode,
		Locked:           offsiteLocked,
		CacheDir:         filepath.Join(c.cfgDir, "mcp"),
		Log:              log,
	}
	if c.lc != nil {
		deps.Trust = c.lc.MCPTrust
	}
	mux.SetMCPDeps(deps)
	mcpURLs := append([]string{}, pf.mcpRemotes...)
	if c.lc != nil {
		mcpURLs = append(mcpURLs, c.lc.MCPRemotes...)
	}
	seenMCP := map[string]bool{}
	for _, url := range mcpURLs {
		if url == "" || seenMCP[mcpLabel(url)] {
			continue
		}
		seenMCP[mcpLabel(url)] = true
		mux.RegisterMCPRemote(url)
		go mux.ReconnectMCPSilently(url)
	}
	registerMCPServers(mux, c.lc, c.cfgDir, c.dataDir)
	mux.ReconnectPeersSilently(c.cfgDir)

	return mux, e.wiki, mux.Close, nil
}
