package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"tenant/internal/dashboard"
	"tenant/internal/lifecycle"
	"tenant/internal/tui"
)

const credsWatchInterval = 20 * time.Second

type dashKeys struct {
	cfgDir  string
	mc      *modelControl
	surface string
}

var _ dashboard.SecretsControl = dashKeys{}

type tuiKeys struct{ dk dashKeys }

var _ tui.SecretsControl = tuiKeys{}

func (k tuiKeys) List() []tui.SecretItem {
	views := k.dk.List()
	out := make([]tui.SecretItem, 0, len(views))
	for _, v := range views {
		out = append(out, tui.SecretItem{CredID: v.CredID, Name: v.Name, Category: v.Category, Set: v.Set})
	}
	return out
}

func (k tuiKeys) Set(credID, value string) error { return k.dk.SetSecret(credID, value) }
func (k tuiKeys) Remove(credID string) error     { return k.dk.RemoveSecret(credID) }

func (k dashKeys) List() []dashboard.ServiceKeyView {
	creds, _ := loadCredentials(k.cfgDir)
	out := make([]dashboard.ServiceKeyView, 0, len(keyCatalog()))
	for _, spec := range keyCatalog() {
		var envVar string
		for _, ev := range spec.EnvVars {
			if os.Getenv(ev) != "" {
				envVar = ev
				break
			}
		}
		set := creds != nil && creds.Get(spec.CredID) != ""
		out = append(out, dashboard.ServiceKeyView{
			CredID:      spec.CredID,
			Name:        spec.Name,
			Category:    spec.Category,
			Set:         set,
			EnvDetected: envVar != "",
			EnvVar:      envVar,
			Required:    spec.Required,
		})
	}
	return out
}

func (k dashKeys) SetSecret(credID, value string) error {
	spec, ok := lookupKeySpec(credID)
	if !ok {
		return fmt.Errorf("unknown key")
	}
	switch spec.Kind {
	case keyProvider:
		if _, err := k.mc.addCloudModel(spec.CredID, value, k.surface); err != nil {
			return err
		}
		k.maybeReloadProvider(spec.CredID)
		return nil
	default:
		creds, err := loadCredentials(k.cfgDir)
		if err != nil {
			return err
		}
		creds.Set(spec.CredID, value)
		return saveCredentials(k.cfgDir, creds, k.surface)
	}
}

func (k dashKeys) RemoveSecret(credID string) error {
	spec, ok := lookupKeySpec(credID)
	if !ok {
		return fmt.Errorf("unknown key")
	}
	switch spec.Kind {
	case keyProvider:
		if err := forgetProviderSecret(k.cfgDir, spec.CredID, k.surface); err != nil {
			return err
		}
		if err := clearProviderStored(k.cfgDir, spec.CredID); err != nil {
			return err
		}
		k.maybeReloadProvider(spec.CredID)
		return nil
	default:
		creds, err := loadCredentials(k.cfgDir)
		if err != nil {
			return err
		}
		delete(creds.Secrets, spec.CredID)
		return saveCredentials(k.cfgDir, creds, k.surface)
	}
}

func (k dashKeys) maybeReloadProvider(credID string) {
	if k.mc == nil {
		return
	}
	lc, err := loadLaunchConfig(k.cfgDir)
	if err != nil || lc.Provider != credID {
		return
	}
	go func() {
		if _, err := k.mc.ReloadKeys(); err != nil {
			sysKeyNotReloaded.Log(context.Background(), "provider", credID, "source", "the settings page", "err", err)
		}
	}()
}

func watchCredentials(ctx context.Context, cfgDir string, mc *modelControl, degraded *degradedState, notify func(string)) {
	if mc == nil {
		return
	}
	comp := lifecycle.Track(ctx, "credentials watcher", lifecycle.Subsystem, "system", lifecycle.Running, nil)
	defer comp.Set(lifecycle.Stopped, nil)
	path := credentialsPath(cfgDir)
	last := credsModTime(path)
	t := time.NewTicker(credsWatchInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			refreshLogSecrets()
			cur := credsModTime(path)
			if cur == last {
				continue
			}
			last = cur
			if degraded.Degraded() {
				continue
			}
			status, err := mc.ReloadKeys()
			if err != nil {
				sysKeyNotReloaded.Log(ctx, "source", "credentials.json", "err", err)
				if notify != nil {
					notify("keys: reload after credentials change failed: " + err.Error())
				}
				continue
			}
			if status == "" {
				continue
			}
			sysKeysReloaded.Log(ctx)
			if notify != nil {
				notify("keys: credentials.json changed — " + status)
			}
		}
	}
}

func credsModTime(path string) int64 {
	fi, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return fi.ModTime().UnixNano()
}

func clearProviderStored(cfgDir, kindID string) error {
	lc, err := loadLaunchConfig(cfgDir)
	if err != nil {
		return err
	}
	pc := lc.Providers[kindID]
	if pc == nil || !pc.Auth.Stored {
		return nil
	}
	pc.Auth.Stored = false
	return lc.Save(cfgDir)
}
