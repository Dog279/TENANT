package main

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"tenant/internal/approval"
	"tenant/internal/lifecycle"
)

const settingsWatchInterval = 3 * time.Second

func settingsModTime(path string) int64 {
	fi, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return fi.ModTime().UnixNano()
}

func saveSettingsOrTell(stg *settings, cfgDir, agentID string, tell func(string)) {
	if err := stg.Save(cfgDir, agentID); err != nil {
		path := settingsPath(cfgDir, agentID)
		sysNotSaved.Log(context.Background(), "what", filepath.Base(path), "path", path, "err", err)
		tell(errNotSaved("settings: the change", err).Error())
	}
}

func persistModes(stg *settings, mu *sync.Mutex, cfgDir, agentID string, tell func(string)) func(map[string]string, []string) {
	return func(modes map[string]string, known []string) {
		mu.Lock()
		defer mu.Unlock()
		stg.Permissions, stg.KnownCategories = modes, known
		saveSettingsOrTell(stg, cfgDir, agentID, tell)
	}
}

func watchSettings(ctx context.Context, cfgDir, agentID string, broker *approvalBroker, rules *toolRules, mu *sync.Mutex, stg *settings, notify func(string)) {
	comp := lifecycle.Track(ctx, "settings watcher", lifecycle.Subsystem, "system", lifecycle.Running, nil)
	defer comp.Set(lifecycle.Stopped, nil)
	path := settingsPath(cfgDir, agentID)
	last := settingsModTime(path)
	t := time.NewTicker(settingsWatchInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			cur := settingsModTime(path)
			if cur == last {
				continue
			}
			last = cur
			if changed := applySettingsFile(cfgDir, agentID, broker, rules, mu, stg); changed != "" && notify != nil {
				notify("permissions: " + filepath.Base(path) + " edited — " + changed)
			}
		}
	}
}

func applySettingsFile(cfgDir, agentID string, broker *approvalBroker, rules *toolRules, mu *sync.Mutex, stg *settings) string {
	path := settingsPath(cfgDir, agentID)
	mu.Lock()
	fresh, err := loadSettings(cfgDir, agentID)
	savedKnown := slices.Clone(stg.KnownCategories)
	savedModes := maps.Clone(stg.Permissions)
	var fleetChanged int
	var fleetProblems []string
	if err == nil {
		fleetChanged, fleetProblems = defaultFleet.Load(fresh.FleetSchemes, fresh.FleetRules)
		n, more := defaultFleet.LoadLayers(fresh.FleetPermissions, fresh.FleetGroups)
		fleetChanged, fleetProblems = fleetChanged+n, append(fleetProblems, more...)
		stg.FleetSchemes, stg.FleetRules = fresh.FleetSchemes, fresh.FleetRules
		stg.FleetPermissions, stg.FleetGroups = fresh.FleetPermissions, fresh.FleetGroups
	}
	mu.Unlock()
	if err != nil {
		sysConfigNotLoaded.Log(context.Background(), "path", path, "fallback", "the live settings stay as they were", "err", err)
		return "not applied: " + err.Error()
	}
	var parts []string
	if wanted, _ := approval.NormalizeRules(fresh.ToolRules); rules != nil && !maps.Equal(wanted, rules.Snapshot()) {
		n, skipped := rules.Load(fresh.ToolRules)
		mu.Lock()
		stg.ToolRules = rules.Snapshot()
		mu.Unlock()
		s := fmt.Sprintf("%d tool rule(s)", n)
		if skipped > 0 {
			s += fmt.Sprintf(" (%d invalid skipped)", skipped)
		}
		parts = append(parts, s)
	}
	if broker != nil && len(fresh.Permissions) > 0 {
		live := broker.Modes()
		diff := 0
		for cat, mode := range fresh.Permissions {
			pm, ok := parseMode(mode)
			if !ok || live[cat] == "" || live[cat] == pm.String() {
				continue
			}
			if saved, sok := parseMode(savedModes[cat]); sok && saved == pm {
				continue
			}
			diff++
		}
		marker := !slices.Equal(fresh.KnownCategories, savedKnown)
		if diff > 0 || marker {
			broker.LoadModes(fresh.Permissions, fresh.KnownCategories)
			mu.Lock()
			stg.Permissions, stg.KnownCategories = broker.Modes(), fresh.KnownCategories
			mu.Unlock()
		}
		if diff > 0 {
			parts = append(parts, fmt.Sprintf("%d category mode(s)", diff))
		}
		if marker {
			parts = append(parts, "the known categories")
		}
	}
	mu.Lock()
	stg.ExecProfiles, stg.ExecExceptions = fresh.ExecProfiles, fresh.ExecExceptions
	stg.ProtectionAcknowledged = fresh.ProtectionAcknowledged
	mu.Unlock()
	if wanted, _ := validExecProfiles(fresh.ExecProfiles); !execProfilesEqual(wanted, defaultExecProfiles.Snapshot()) {
		n, skipped := defaultExecProfiles.Load(fresh.ExecProfiles)
		s := fmt.Sprintf("%d exec profile(s)", n)
		if len(skipped) > 0 {
			s += fmt.Sprintf(" (%d invalid skipped: %s)", len(skipped), strings.Join(skipped, "; "))
		}
		parts = append(parts, s)
	}
	if wanted, _ := validExecExceptions(fresh.ExecExceptions); !execExceptionsEqual(wanted, defaultExecProfiles.ExceptionsSnapshot()) {
		n, skipped := defaultExecProfiles.LoadExceptions(fresh.ExecExceptions)
		s := fmt.Sprintf("%d sandbox exception(s)", n)
		if len(skipped) > 0 {
			s += fmt.Sprintf(" (%d invalid skipped: %s)", len(skipped), strings.Join(skipped, "; "))
		}
		parts = append(parts, s)
	}
	if fleetChanged > 0 {
		s := fmt.Sprintf("%d fleet scheme change(s)", fleetChanged)
		if len(fleetProblems) > 0 {
			s += " (" + strings.Join(fleetProblems, " ") + ")"
		}
		parts = append(parts, s)
	}
	changed := strings.Join(parts, ", ")
	if changed != "" {
		sysSettingsApplied.Log(context.Background(), "path", path, "changed", changed)
	}
	return changed
}
