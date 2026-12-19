package backup

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"tenant/internal/datalock"
	"tenant/internal/logs/event"
	"tenant/internal/secrets"
)

type RestoreOptions struct {
	ConfigDir string
	DataDir   string
	Keys      Keys
	Checks    Checks
	Secrets   []string
	Force     bool
	DryRun    bool
	Now       func() time.Time
}

type RestoreResult struct {
	Report      *Report
	Aside       []string
	KeptSecrets []string
	Restored    bool
}

var ErrRunning = errors.New("backup: Tenant is running on this data dir (serve, the TUI or another command); stop it and try again")

var ErrNewer = errors.New("backup: the backup was made by a newer Tenant; upgrade Tenant, or restore anyway with --force")

func Restore(ctx context.Context, path string, opts RestoreOptions) (_ *RestoreResult, err error) {
	ctx, act := event.Start(ctx, RestoreRun, "path", path, "dry_run", opts.DryRun)
	defer act.End(&err)
	cfg, data, err := cleanRoots(opts.ConfigDir, opts.DataDir)
	if err != nil {
		return nil, err
	}
	shared := samePath(cfg, data)
	now := time.Now
	if opts.Now != nil {
		now = opts.Now
	}
	stamp := now().Format("20060102-150405")

	var lock *datalock.Lock
	if _, err := os.Stat(data); err == nil {
		lock, err = datalock.Exclusive(data)
		if errors.Is(err, datalock.ErrBusy) {
			return nil, ErrRunning
		}
		if err != nil {
			return nil, err
		}
	}
	defer lock.Release()

	stageData := data + ".restore-" + stamp
	stageCfg := cfg + ".restore-" + stamp
	if shared {
		stageCfg = stageData
	}
	cleanup := []string{stageData}
	if !shared {
		cleanup = append(cleanup, stageCfg)
	}
	restored := false
	defer func() {
		if !restored {
			for _, dir := range cleanup {
				_ = os.RemoveAll(dir)
			}
		}
	}()
	for _, dir := range cleanup {
		if _, err := os.Lstat(dir); err == nil {
			return nil, fmt.Errorf("backup: %s already exists; remove it or wait a second and retry", dir)
		}
	}
	roots := map[string]string{RootConfig: stageCfg, RootData: stageData}
	rep, err := readAndCheck(ctx, path, opts.Keys, opts.Checks, roots)
	if err != nil {
		return nil, err
	}
	logReport(ctx, path, rep)
	res := &RestoreResult{Report: rep}
	if !rep.OK() {
		return res, fmt.Errorf("backup: the backup failed verification; nothing was changed")
	}
	if len(rep.Newer) > 0 && !opts.Force && !opts.DryRun {
		return res, ErrNewer
	}

	for _, e := range rep.Manifest.Entries {
		if e.Kind != KindSecret {
			continue
		}
		root, rel, _ := strings.Cut(e.Path, "/")
		if err := secrets.Harden(filepath.Join(roots[root], filepath.FromSlash(rel))); err != nil {
			return res, fmt.Errorf("backup: protect restored secret %s: %w", e.Path, err)
		}
	}
	if !rep.Manifest.Secrets {
		kept, err := carrySecrets(opts.Secrets, cfg, data, roots)
		if err != nil {
			return res, err
		}
		res.KeptSecrets = kept
	}
	if opts.DryRun {
		return res, nil
	}

	swaps := []*dirSwap{{target: data, staged: stageData, aside: data + ".pre-restore-" + stamp}}
	if !shared {
		swaps = append([]*dirSwap{{target: cfg, staged: stageCfg, aside: cfg + ".pre-restore-" + stamp}}, swaps...)
	}
	if runtime.GOOS == "windows" {
		_ = lock.Release()
	}
	if err := swapDirs(swaps); err != nil {
		return res, err
	}
	restored = true
	res.Restored = true
	for _, s := range swaps {
		if s.movedAside {
			res.Aside = append(res.Aside, s.aside)
		}
	}
	Restored.Log(ctx, "path", path, "aside", strings.Join(res.Aside, ", "), "kept_secrets", len(res.KeptSecrets))
	return res, nil
}

func carrySecrets(live []string, cfg, data string, roots map[string]string) ([]string, error) {
	var kept []string
	for _, p := range live {
		abs, err := filepath.Abs(p)
		if err != nil {
			continue
		}
		var root, base string
		switch {
		case within(abs, cfg) && !samePath(cfg, data):
			root, base = RootConfig, cfg
		case within(abs, data):
			root, base = RootData, data
		default:
			continue
		}
		rel, err := filepath.Rel(base, abs)
		if err != nil || !filepath.IsLocal(rel) {
			continue
		}
		body, err := secrets.Peek(abs)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return kept, fmt.Errorf("backup: read live secret %s: %w", abs, err)
		}
		dst := filepath.Join(roots[root], rel)
		if _, err := os.Lstat(dst); err == nil {
			continue
		}
		if err := secrets.WriteFile(dst, body); err != nil {
			return kept, fmt.Errorf("backup: carry over %s: %w", abs, err)
		}
		kept = append(kept, root+"/"+filepath.ToSlash(rel))
	}
	return kept, nil
}
