package main

import (
	"context"
	"maps"
	"path/filepath"
	"slices"

	"tenant/internal/logs"
	"tenant/internal/logs/catalog"
	"tenant/internal/logs/event"
	"tenant/internal/logs/store"
	"tenant/internal/runtrace"
)

const (
	actorOperator = "operator"
	actorAgent    = "agent"
	actorTenant   = "tenant"

	surfaceTUI             = "tui"
	surfaceDashboard       = "dashboard"
	surfaceDashboardRemote = "dashboard-remote"
	surfaceCLI             = "cli"
	surfaceConfigFile      = "config-file"
	surfaceEnrollCode      = "enroll-code"
)

func saveCredentials(cfgDir string, creds *credentials, surface string) error {
	before, _ := peekCredentials(cfgDir)
	if err := creds.Save(cfgDir); err != nil {
		return err
	}
	auditSecrets(context.Background(), before.Secrets, creds.Secrets, surface)
	return nil
}

func auditSecrets(ctx context.Context, before, after map[string]string, surface string) {
	ids := slices.Collect(maps.Keys(after))
	for id := range before {
		if _, ok := after[id]; !ok {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	for _, id := range ids {
		old, had := before[id]
		cur, has := after[id]
		var d *event.Def
		switch {
		case !has:
			d = catalog.SecretDeleted
		case !had:
			d = catalog.SecretStored
		case old != cur:
			d = catalog.SecretChanged
		default:
			continue
		}
		_ = d.Audit(ctx, "secret", id, "actor", actorOperator, "surface", surface)
	}
}

func attachCommandStore(h *logs.Hub, c *commonFlags) {
	readKey := chainKey
	if c.auditOnly {
		readKey = readChainKey
	}
	key, _ := readKey(c.cfgDir)
	st, err := store.Open(filepath.Join(h.Root(), "logbook.db"), store.Options{BootID: runtrace.BootID(), ChainKey: key})
	if err != nil {
		return
	}
	h.AttachStore(st)
}
