package main

import (
	"context"
	"fmt"
	"path/filepath"

	"tenant/internal/model"
	"tenant/internal/plugins/simplefin"
)

func simplefinPlugin() *pluginDescriptor {
	return &pluginDescriptor{
		ID:        "simplefin",
		Events:    simplefin.Events,
		Connector: true,
		Forget:    func(_, data string) []string { return []string{filepath.Join(data, "simplefin")} },
		Keys:      []keySpec{{CredID: "skill:simplefin:access_url", Name: "SimpleFIN setup token / access URL", Category: "Integration", Kind: keyDirect}},
		Title:     "SimpleFIN (bank balances and transactions, read-only)",
		Version:   1,
		Tools:     func() []model.ToolSpec { return simplefin.NewDispatcher(nil, nil).Tools() },
		Configure: simplefinSkillKind,
		StubHint:  "run `/configure simplefin <setup-token>` (token from bridge.simplefin.org), then `/enable simplefin`",
		Activate:  activateSimpleFIN,
		CLI: []*cliCommand{
			{Names: []string{"simplefin"}, Section: "plugins", Run: cmdSimpleFIN, Flags: []string{"--days"},
				Summary: "print linked bank balances and recent transactions (read-only)"},
		},
	}
}

func activateSimpleFIN(ctx context.Context, e *pluginEnv) (plugin, func(), error) {
	access, err := resolveSimpleFINAccessURL(ctx, e.c.cfgDir)
	if err != nil {
		return nil, nil, err
	}
	svc, err := simplefin.Open(simplefin.Config{AccessURL: access})
	if err != nil {
		return nil, nil, fmt.Errorf("simplefin plugin: %w", err)
	}
	led, err := simplefin.OpenLedger(filepath.Join(e.c.dataDir, "simplefin"))
	if err != nil {
		return nil, nil, fmt.Errorf("simplefin plugin: %w", err)
	}
	return simplefin.NewDispatcher(svc, led), nil, nil
}
