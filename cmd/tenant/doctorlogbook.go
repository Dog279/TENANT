package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"tenant/internal/logs"
	"tenant/internal/logs/catalog"
	"tenant/internal/logs/store"
)

func (e *doctorEnv) logbookStore() (*store.Store, checkResult) {
	switch {
	case e.logbook != nil:
		return e.logbook, checkResult{}
	case errors.Is(e.logbookErr, fs.ErrNotExist):
		return nil, checkResult{Status: statusSkip, Detail: "logbook.db not created yet (serve and the TUI create it)"}
	}
	return nil, checkResult{Status: statusFail, Detail: fmt.Sprintf("logbook.db could not be opened: %v", e.logbookErr),
		Fix: "check permissions and disk space on " + e.c.logsRoot()}
}

const indexFix = "run `tenant doctor --fix`: it sets a copy of logbook.db aside (logbook.db.corrupt-<time>-index, as large as logbook.db), then rebuilds the search index from the events; a running Tenant keeps writing meanwhile"

func checkLogbookIntegrity(ctx context.Context, e *doctorEnv) checkResult {
	st, none := e.logbookStore()
	if st == nil {
		return none
	}
	v, _ := st.Meta(ctx, "schema_version")
	schema := fmt.Sprintf("schema version %s (this build's: %d)", v, store.SchemaVersion())
	switch err := st.Check(ctx); {
	case errors.Is(err, store.ErrIndex) && e.fix:
		return rebuildLogbookIndex(ctx, e, err)
	case errors.Is(err, store.ErrIndex):
		return checkResult{Status: statusFail, Detail: err.Error(), Fix: indexFix}
	case errors.Is(err, store.ErrCorrupt):
		return checkResult{Status: statusFail, Detail: err.Error(),
			Fix: "stop every Tenant process, then start one: it moves logbook.db aside (logbook.db.corrupt-<time>) and starts a new store; the text files keep every event"}
	case err != nil:
		return checkResult{Status: statusWarn, Detail: "quick_check could not run: " + err.Error()}
	}
	return checkResult{Status: statusOK, Detail: "quick_check OK; " + schema}
}

func rebuildLogbookIndex(ctx context.Context, e *doctorEnv, found error) checkResult {
	st, err := store.Open(filepath.Join(e.c.logsRoot(), "logbook.db"), store.Options{})
	if err != nil {
		return indexNotFixed(found.Error(), "logbook.db could not be opened for writing, so nothing was changed: "+err.Error())
	}
	defer st.Close()
	res, err := st.Reindex(ctx)
	if res.Copy == "" {
		return indexNotFixed(found.Error(), fmt.Sprintf("nothing was changed: %v", err))
	}
	recordReindex(ctx, res, err)
	kept := filepath.Base(res.Copy)
	if err != nil {
		return indexNotFixed(found.Error(), fmt.Sprintf("the rebuild stopped after %d event(s): %v; run `tenant doctor` again, and `tenant doctor --fix` if it still fails (text search misses older events until a rebuild finishes); logbook.db as it was is kept as %s",
			res.Events, err, kept))
	}
	if err := st.Check(ctx); err != nil {
		return indexNotFixed("the search index was rebuilt, and the check still fails: "+err.Error(), "logbook.db as it was is kept as "+kept)
	}
	return checkResult{Status: statusWarn, Fixed: true, Detail: found.Error(),
		Fix: "rebuilt the search index: " + reindexDetails(res) + "; delete that file once you no longer need it"}
}

func indexNotFixed(detail, fix string) checkResult {
	return checkResult{Status: statusFail, Detail: detail, Fix: fix}
}

func reindexDetails(res store.Reindexed) string {
	return fmt.Sprintf("%d event(s) indexed; logbook.db as it was is kept as %s", res.Events, filepath.Base(res.Copy))
}

func recordReindex(ctx context.Context, res store.Reindexed, stopped error) {
	details := reindexDetails(res)
	if stopped != nil {
		details += "; the rebuild stopped: " + stopped.Error()
	}
	_ = catalog.AuditLogAdmin(context.WithoutCancel(ctx), catalog.LogReindexed, "*", details, actorOperator, surfaceCLI)
}

func checkLogbookSize(ctx context.Context, e *doctorEnv) checkResult {
	st, none := e.logbookStore()
	if st == nil {
		return none
	}
	var cfg logsConfig
	if e.c.lc != nil {
		cfg = e.c.lc.Logs
	}
	b := logsBudget(cfg)
	db, wal, err := st.Size(ctx)
	fill, ferr := st.Fill(ctx, b)
	pols, perr := st.Policies(ctx, b)
	if err = errors.Join(err, ferr, perr); err != nil {
		return checkResult{Status: statusWarn, Detail: "could not measure logbook.db: " + err.Error()}
	}
	total := db + wal
	detail := fmt.Sprintf("logbook.db %s + WAL %s", humanBytes(db), humanBytes(wal))
	if b.TotalBytes > 0 {
		detail += fmt.Sprintf(" = %s of the %s budget (%.0f%%)", humanBytes(total), humanBytes(b.TotalBytes), 100*float64(total)/float64(b.TotalBytes))
	} else {
		detail += " (logs.budget_mb -1: no budget)"
	}
	names := slices.SortedFunc(maps.Keys(fill), func(a, b string) int { return cmp.Or(cmp.Compare(fill[b], fill[a]), strings.Compare(a, b)) })
	var parts, kept []string
	for _, n := range names {
		parts = append(parts, fmt.Sprintf("%s %.0f%% of %s", n, 100*fill[n], humanBytes(pols[n].MaxBytes)))
		if fill[n] > 1 && pols[n].OnFull == store.Keep {
			kept = append(kept, n)
		}
	}
	if len(parts) > 0 {
		detail += "; fullest logs: " + strings.Join(parts[:min(len(parts), 5)], ", ")
	}
	switch {
	case b.TotalBytes > 0 && total > b.TotalBytes:
		return checkResult{Status: statusWarn, Detail: detail + "; over its budget",
			Fix: "retention runs in the process holding the housekeeper lease (see the log book housekeeper check); or raise logs.budget_mb"}
	case len(kept) > 0:
		return checkResult{Status: statusWarn, Detail: detail + "; past its limit, kept (on_full keep): " + strings.Join(kept, ", "),
			Fix: "raise its max_mb, or set its on_full to overwrite or archive (logs.per_log)"}
	}
	return checkResult{Status: statusOK, Detail: detail}
}

func checkLogbookHousekeeper(ctx context.Context, e *doctorEnv) checkResult {
	st, none := e.logbookStore()
	if st == nil {
		return none
	}
	root := e.c.logsRoot()
	holder, expires, err := st.Lease(ctx, logs.HousekeeperLease)
	if err != nil {
		return checkResult{Status: statusWarn, Detail: err.Error()}
	}
	if holder == "" {
		return checkResult{Status: statusOK, Detail: "no process has held it yet (serve or the TUI takes it)"}
	}
	who := describeBoot(ctx, st, holder)
	left := time.Until(expires).Round(time.Second)
	switch alive := logs.BootAlive(root, holder); {
	case left > 0 && alive:
		return checkResult{Status: statusOK, Detail: fmt.Sprintf("held by %s; runs out in %s unless renewed", who, left)}
	case left > 0:
		return checkResult{Status: statusOK, Detail: fmt.Sprintf("held by %s, which has exited; another process takes it over in %s", who, left)}
	}
	var running []string
	if boots, err := st.Unfinished(ctx, ""); err == nil {
		for _, b := range boots {
			if logs.BootAlive(root, b.ID) {
				running = append(running, describeBoot(ctx, st, b.ID))
			}
		}
	}
	if len(running) > 0 {
		return checkResult{Status: statusWarn,
			Detail: fmt.Sprintf("expired %s ago (last held by %s) while %s runs: nothing applies retention or checkpoints the WAL", -left, who, strings.Join(running, ", ")),
			Fix:    "see the log book mirror-only check and the logbook log (`tenant logs`); restarting the process takes the lease again"}
	}
	return checkResult{Status: statusOK, Detail: fmt.Sprintf("expired %s ago, last held by %s; no Tenant process that keeps the log book is running", -left, who)}
}

func describeBoot(ctx context.Context, st *store.Store, id string) string {
	short := id[:min(len(id), 8)]
	b, err := st.Boot(ctx, id)
	if err != nil {
		return "boot " + short
	}
	return fmt.Sprintf("%s pid %d on %s (boot %s)", firstNonEmpty(b.Role, "a process"), b.PID, b.Host, short)
}

func checkLogbookMirrorOnly(_ context.Context, e *doctorEnv) checkResult {
	marks, err := logs.MirrorOnlyProcesses(e.c.logsRoot())
	if err != nil {
		return checkResult{Status: statusWarn, Detail: "could not read the mirror-only markers: " + err.Error()}
	}
	var live, gone []string
	cleared := 0
	for _, m := range marks {
		who := fmt.Sprintf("pid %d on %s (boot %s) since %s", m.PID, m.Host, m.Boot[:8], m.Since.Local().Format(time.DateTime))
		switch {
		case m.Running:
			live = append(live, who+": "+m.Why)
		case e.fix && os.Remove(m.Path) == nil:
			cleared++
		default:
			gone = append(gone, who)
		}
	}
	switch {
	case len(live) > 0:
		return checkResult{Status: statusWarn,
			Detail: "running on the text files alone, logbook.db not written: " + strings.Join(live, "; "),
			Fix:    "fix the cause the reason names: the process retries every 30 s and imports the outage's lines once a commit succeeds; one whose logbook.db never opened needs a restart"}
	case len(gone) > 0:
		return checkResult{Status: statusWarn,
			Detail: "exited while on the text files alone (their outage's lines are in the text files only): " + strings.Join(gone, "; "),
			Fix:    "run `tenant doctor --fix` to clear the stale marker(s)"}
	case cleared > 0:
		return checkResult{Status: statusWarn, Fixed: true, Detail: fmt.Sprintf("%d process(es) had exited while on the text files alone", cleared),
			Fix: fmt.Sprintf("cleared %d stale marker(s)", cleared)}
	}
	return checkResult{Status: statusOK, Detail: "no process runs on the text files alone"}
}

func checkLogbookLosses(ctx context.Context, e *doctorEnv) checkResult {
	st, none := e.logbookStore()
	if st == nil {
		return none
	}
	infos, err := st.Logs(ctx)
	if err != nil {
		return checkResult{Status: statusWarn, Detail: err.Error()}
	}
	var dropped, suppressed int64
	var lossy []store.LogInfo
	for _, l := range infos {
		dropped, suppressed = dropped+l.Dropped, suppressed+l.Suppressed
		if l.Dropped+l.Suppressed > 0 {
			lossy = append(lossy, l)
		}
	}
	detail := fmt.Sprintf("%d event(s) dropped (a full queue or low disk), %d suppressed by rate limits, since logbook.db was created", dropped, suppressed)
	slices.SortFunc(lossy, func(a, b store.LogInfo) int { return cmp.Compare(b.Dropped+b.Suppressed, a.Dropped+a.Suppressed) })
	var parts []string
	for _, l := range lossy[:min(len(lossy), 5)] {
		parts = append(parts, fmt.Sprintf("%s %d/%d", l.Name, l.Dropped, l.Suppressed))
	}
	if len(parts) > 0 {
		detail += "; most (dropped/suppressed): " + strings.Join(parts, ", ")
	}
	return checkResult{Status: statusOK, Detail: detail}
}

func checkLogbookLocation(_ context.Context, e *doctorEnv) checkResult {
	root := e.c.logsRoot()
	if filepath.Clean(root) == filepath.Join(e.c.dataDir, "logs") {
		return checkResult{Status: statusOK, Detail: root + " (the default, <data>/logs)"}
	}
	detail := "logs.dir moves the log book to " + root
	if _, err := os.Stat(root); err != nil {
		return checkResult{Status: statusOK, Detail: detail + " (not created yet)"}
	}
	if !isInside(root, e.c.dataDir) {
		detail += "; it is outside the data dir, so `tenant backup` leaves it out"
	}
	if why := logsRootTooBroad(root, e.c.dataDir, e.c.cfgDir); why != "" {
		return checkResult{Status: statusWarn, Detail: detail + "; it " + why + ", so doctor leaves its permissions alone",
			Fix: "give logs.dir a folder of its own"}
	}
	return checkResult{Status: statusOK, Detail: detail + "; the private data permissions check covers it"}
}

func logsRootTooBroad(root, dataDir, cfgDir string) string {
	home, _ := os.UserHomeDir()
	for _, d := range []struct{ path, what string }{{home, "your home directory"}, {dataDir, "the data dir"}, {cfgDir, "the config dir"}} {
		if d.path != "" && isInside(d.path, root) {
			return "holds " + d.what
		}
	}
	return ""
}
