package logs

import (
	"context"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"time"

	"tenant/internal/datalock"
	"tenant/internal/fsperm"
	"tenant/internal/logs/catalog"
	"tenant/internal/logs/store"
	"tenant/internal/runtrace"
)

var bootsEvery = time.Minute

type bootRec struct {
	id   string
	lock *datalock.Lock
}

const crashHead = 64 << 10

func (h *Hub) BeginBoot(role string) (stop func()) {
	if h.store() == nil || h.root == "" {
		return nil
	}
	stop, err := h.beginBoot(runtrace.BootID(), role)
	if err != nil {
		h.emit(catalog.NoBootRecord, "err", err)
	}
	_ = h.CheckBoots(context.Background())
	return stop
}

func (h *Hub) beginBoot(id, role string) (func(), error) {
	boots, crashDir := filepath.Join(h.root, "boots"), filepath.Join(h.root, "crash")
	if err := errors.Join(fsperm.MkdirAll(boots), fsperm.MkdirAll(crashDir)); err != nil {
		return nil, err
	}
	lockPath, crashPath := filepath.Join(boots, id+".lock"), filepath.Join(crashDir, id+".txt")
	lock, err := datalock.ExclusiveFile(lockPath)
	if err != nil {
		return nil, err
	}
	f, err := fsperm.OpenFile(crashPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC)
	if err == nil {
		err = debug.SetCrashOutput(f, debug.CrashOptions{})
		_ = f.Close()
	}
	if err == nil {
		p := process()
		err = h.store().BeginBoot(context.Background(), store.Boot{ID: id, PID: p.PID, Role: role,
			Version: p.Version, Host: p.Host, Started: time.Now().UTC()})
	}
	release := func() {
		_ = debug.SetCrashOutput(nil, debug.CrashOptions{})
		removeIfEmpty(crashPath)
		_ = lock.Release()
		_ = os.Remove(lockPath)
	}
	if err != nil {
		release()
		return nil, err
	}
	h.lb.boot.Store(&bootRec{id: id, lock: lock})
	return func() {
		h.lb.boot.Store(nil)
		if st := h.store(); st != nil {
			_ = st.EndBoot(context.Background(), id, time.Now())
		}
		release()
	}, nil
}

func (h *Hub) CheckBoots(ctx context.Context) error {
	st := h.store()
	if st == nil || h.root == "" {
		return nil
	}
	boots, err := st.Unfinished(ctx, runtrace.BootID())
	if err != nil {
		return err
	}
	for _, b := range boots {
		if !ValidID(b.ID) {
			continue
		}
		lockPath := filepath.Join(h.root, "boots", b.ID+".lock")
		lock, err := datalock.ExclusiveFile(lockPath)
		if err != nil {
			continue
		}
		if ok, err := st.MarkReported(ctx, b.ID); err == nil && ok {
			h.reportDead(ctx, st, b)
		}
		_ = lock.Release()
		_ = os.Remove(lockPath)
	}
	return nil
}

func (h *Hub) reportDead(ctx context.Context, st *store.Store, b store.Boot) {
	last, _ := st.LastEvent(ctx, b.ID, b.Heartbeat)
	kv := []any{"last", last, "boot", b.ID, "pid", b.PID, "role", b.Role, "version", b.Version, "host", b.Host, "started", b.Started}
	crashPath := filepath.Join(h.root, "crash", b.ID+".txt")
	if head := readHead(crashPath, crashHead); head != "" {
		first, _, _ := strings.Cut(head, "\n")
		dst := filepath.Join(h.root, "system", "crash-"+b.ID+".txt")
		if fsperm.MkdirAll(filepath.Dir(dst)) == nil && os.Rename(crashPath, dst) == nil {
			crashPath = dst
		}
		h.emit(catalog.Crashed, append(kv, "panic", first, "file", crashPath, "stack", head)...)
		return
	}
	removeIfEmpty(crashPath)
	h.emit(catalog.Unexpected, kv...)
}

func ValidID(id string) bool {
	b, err := hex.DecodeString(id)
	return err == nil && len(b) == 16 && hex.EncodeToString(b) == id
}

func readHead(path string, n int64) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	b, _ := io.ReadAll(io.LimitReader(f, n))
	return string(b)
}

func removeIfEmpty(path string) {
	if st, err := os.Stat(path); err == nil && st.Size() == 0 {
		_ = os.Remove(path)
	}
}
