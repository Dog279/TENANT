package logs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"tenant/internal/logs/event"
	"tenant/internal/logs/store"
)

func plenty(string) (uint64, uint64, error) { return 500 << 30, 1 << 40, nil }

func msgs(t *testing.T, st *store.Store, log string) []string {
	t.Helper()
	var out []string
	for _, e := range all(t, st) {
		if e.Log == log {
			out = append(out, e.Msg)
		}
	}
	return out
}

func TestHousekeeperOneHolderAndTakeover(t *testing.T) {
	every := leaseEvery
	leaseEvery = 20 * time.Millisecond
	t.Cleanup(func() { leaseEvery = every })
	path := filepath.Join(t.TempDir(), "logbook.db")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	boot := func(i int) string { return fmt.Sprintf("%032x", i+1) }
	var runs [2]atomic.Int32
	var first [2]atomic.Int64
	hubs, stores := make([]*Hub, 2), make([]*store.Store, 2)
	for i := range hubs {
		h, _, _ := openHub(t, Options{})
		st, err := store.Open(path, store.Options{BootID: boot(i)})
		if err != nil {
			t.Fatal(err)
		}
		h.AttachStore(st)
		h.Housekeep("count", 0, func(context.Context) error {
			first[i].CompareAndSwap(0, time.Now().UnixNano())
			runs[i].Add(1)
			return nil
		})
		h.Housekeep("boom", time.Hour, func(context.Context) error { return errors.New("boom") })
		h.Start(ctx)
		hubs[i], stores[i] = h, st
	}
	waitFor(t, 5*time.Second, func() bool { return runs[0].Load()+runs[1].Load() >= 5 })
	holder := 0
	if runs[1].Load() > 0 {
		holder = 1
	}
	other := 1 - holder
	if runs[other].Load() != 0 {
		t.Fatalf("both processes ran the tasks: %d and %d times", runs[0].Load(), runs[1].Load())
	}
	waitFor(t, 5*time.Second, func() bool {
		ring, _ := hubs[holder].Snapshot()
		return slices.ContainsFunc(ring, func(e Entry) bool { return strings.Contains(e.Msg, "task boom failed") && e.Field("err") == "boom" })
	})

	_ = hubs[holder].Close()
	if who, until, err := stores[other].Lease(ctx, HousekeeperLease); err != nil || who != boot(holder) || !until.After(time.Now()) {
		t.Fatalf("the dead holder's lease: held by %q until %v (%v), want it left in place", who, until, err)
	}
	expires := time.Now().Add(10 * leaseEvery)
	setLeaseExpiry(t, path, expires)
	waitFor(t, 5*time.Second, func() bool { return runs[other].Load() > 0 })
	if at := time.Unix(0, first[other].Load()); at.Before(expires) {
		t.Errorf("took over %v before the lease ran out", expires.Sub(at))
	}
	waitFor(t, 5*time.Second, func() bool {
		ring, _ := hubs[other].Snapshot()
		return slices.ContainsFunc(ring, func(e Entry) bool { return e.Field("event") == "logbook/1007" })
	})
}

func setLeaseExpiry(t *testing.T, path string, at time.Time) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	res, err := db.Exec(`UPDATE leases SET expires_ns = ? WHERE name = ?`, at.UnixNano(), leaseName)
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := res.RowsAffected(); n != 1 {
		t.Fatalf("rewrote %d lease rows, want 1", n)
	}
}

func TestHousekeeperStartsNoTaskAfterItsLeaseRanOut(t *testing.T) {
	every, ttl := leaseEvery, leaseTTL
	leaseEvery, leaseTTL = 20*time.Millisecond, 200*time.Millisecond
	t.Cleanup(func() { leaseEvery, leaseTTL = every, ttl })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	h, _, _ := openHub(t, Options{})
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "logbook.db"), store.Options{BootID: fmt.Sprintf("%032x", 1)})
	if err != nil {
		t.Fatal(err)
	}
	h.AttachStore(st)
	reader := readerAt(t, dir)

	var stick, stuck, entered, returned, after atomic.Bool
	unstick, release := make(chan struct{}), make(chan struct{})
	h.hk.diskSpace = func(string) (uint64, uint64, error) {
		if stick.Load() {
			stuck.Store(true)
			select {
			case <-unstick:
			case <-ctx.Done():
			}
		}
		return plenty("")
	}
	h.Housekeep("slow", 0, func(context.Context) error {
		if entered.CompareAndSwap(false, true) {
			select {
			case <-release:
			case <-ctx.Done():
			}
			returned.Store(true)
		}
		return nil
	})
	h.Housekeep("after", 0, func(context.Context) error { after.Store(true); return nil })
	h.Start(ctx)

	waitFor(t, 5*time.Second, entered.Load)
	stick.Store(true)
	waitFor(t, 5*time.Second, stuck.Load)
	waitFor(t, 5*time.Second, func() bool {
		who, until, err := reader.Lease(ctx, HousekeeperLease)
		return err == nil && who != "" && time.Now().After(until)
	})
	close(release)
	waitFor(t, 5*time.Second, returned.Load)
	time.Sleep(10 * leaseEvery)
	if after.Load() {
		t.Fatal("a task was started after the lease had run out")
	}

	close(unstick)
	stick.Store(false)
	waitFor(t, 5*time.Second, after.Load)
}

func waitFor(t *testing.T, d time.Duration, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(d); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("timed out")
		}
	}
}

func TestLowDiskSheds(t *testing.T) {
	for _, c := range []struct {
		name        string
		free, total uint64
		want        []string
	}{
		{"plenty", 50 << 30, 100 << 30, []string{"info", "warning", "diag"}},
		{"under 5 percent", 4 << 30, 100 << 30, []string{"info", "warning"}},
		{"under 1 GB", 900 << 20, 2 << 30, []string{"info", "warning"}},
		{"under 256 MB", 100 << 20, 100 << 30, []string{"warning"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			h, _, _ := openHub(t, Options{})
			st := attach(t, h)
			h.hk.diskSpace = func(string) (uint64, uint64, error) { return c.free, c.total, nil }
			ctx := context.Background()
			h.refresh(ctx, h.store())
			p := h.pipe.Load()
			for _, e := range []event.Event{
				{Log: "x", Level: event.Info, Msg: "info"},
				{Log: "x", Level: event.Warning, Msg: "warning"},
				{Log: "x", Level: event.Info, Channel: event.Diagnostic, Msg: "diag"},
				{Log: store.SecurityLog, Level: event.Info, Msg: "audit"},
			} {
				p.enqueue(ctx, &e)
			}
			dropped := h.unreportedDrops()["x"]
			h.report(ctx, h.store(), time.Minute)
			_ = h.Close()
			if got := msgs(t, st, "x"); !slices.Equal(got, c.want) {
				t.Errorf("wrote %v, want %v", got, c.want)
			}
			if got := msgs(t, st, store.SecurityLog); !slices.Equal(got, []string{"audit"}) {
				t.Errorf("security wrote %v", got)
			}
			if int(dropped) != 3-len(c.want) {
				t.Errorf("dropped %d", dropped)
			}
			warned := slices.ContainsFunc(msgs(t, st, "logbook"), func(m string) bool { return strings.Contains(strings.ToLower(m), "low disk") })
			if warned != (len(c.want) < 3) {
				t.Errorf("low-disk warning written: %v", warned)
			}
			if slices.ContainsFunc(msgs(t, st, "logbook"), func(m string) bool { return strings.HasPrefix(m, "Dropped") }) {
				t.Errorf("shed events were reported as drops: %v", msgs(t, st, "logbook"))
			}
		})
	}
}

func TestPoliciesApplyLive(t *testing.T) {
	var mu sync.Mutex
	b := store.DefaultBudget()
	budget := func() store.Budget { mu.Lock(); defer mu.Unlock(); return b }
	h, root, _ := openHub(t, Options{Budget: budget})
	other := attach(t, h)
	h.hk.diskSpace = plenty
	ctx := context.Background()
	p := h.pipe.Load()
	emit := func(log string, lvl event.Level, msg string) {
		p.enqueue(ctx, &event.Event{Log: log, Level: lvl, Msg: msg})
	}

	h.refresh(ctx, h.store())
	emit("a", event.Info, "a info before")
	mu.Lock()
	b.Logs = maps.Clone(b.Logs)
	b.Logs["a"] = store.Policy{MaxAge: 7 * 24 * time.Hour, OnFull: store.Overwrite, MinLevel: event.Warning}
	mu.Unlock()
	if err := other.SetPolicy(ctx, "b", store.Policy{OnFull: store.Overwrite, Disabled: true}); err != nil {
		t.Fatal(err)
	}
	h.refresh(ctx, h.store())
	emit("a", event.Info, "a info after")
	emit("a", event.Warning, "a warning after")
	emit("b", event.Critical, "b critical")

	for _, log := range []string{"a", "c"} {
		_ = os.MkdirAll(filepath.Join(root, log), 0o755)
		_ = os.WriteFile(filepath.Join(root, log, "2026-09-01.log"), []byte("x\n"), 0o644)
	}
	h.mu.Lock()
	h.scanLocked()
	h.pruneLocked()
	h.mu.Unlock()
	_, aErr := os.Stat(filepath.Join(root, "a", "2026-09-01.log"))
	_, cErr := os.Stat(filepath.Join(root, "c", "2026-09-01.log"))
	if !os.IsNotExist(aErr) || cErr != nil {
		t.Errorf("after the prune: a's old file %v, c's %v", aErr, cErr)
	}

	_ = h.Close()
	if got := msgs(t, other, "a"); !slices.Equal(got, []string{"a info before", "a warning after"}) {
		t.Errorf("a wrote %v", got)
	}
	if got := msgs(t, other, "b"); len(got) != 0 {
		t.Errorf("disabled b wrote %v", got)
	}
}

func TestKeepWarnsOncePerCrossing(t *testing.T) {
	b := store.DefaultBudget()
	b.Logs["x"] = store.Policy{MaxBytes: 1, OnFull: store.Keep}
	h, _, _ := openHub(t, Options{Budget: func() store.Budget { return b }})
	other := attach(t, h)
	h.hk.diskSpace = plenty
	ctx := context.Background()
	if err := other.Commit(ctx, []event.Event{{Log: "x", Provider: "x", Level: event.Info, Msg: "kept"}}); err != nil {
		t.Fatal(err)
	}
	h.refresh(ctx, h.store())
	for range 3 {
		if err := h.retain(ctx); err != nil {
			t.Fatal(err)
		}
	}
	_ = h.Close()
	var warned int
	for _, m := range msgs(t, other, "logbook") {
		if strings.Contains(m, "Log x is past its size limit") {
			warned++
		}
	}
	if warned != 1 || !slices.Equal(msgs(t, other, "x"), []string{"kept"}) {
		t.Errorf("warned %d times; x holds %v", warned, msgs(t, other, "x"))
	}
}
