package logs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"tenant/internal/fsperm"
	"tenant/internal/logs/catalog"
	"tenant/internal/logs/event"
	"tenant/internal/logs/store"
	"tenant/internal/runtrace"
)

const spoolDir = "spool"

func Spool(root string, evs ...event.Event) error {
	var b bytes.Buffer
	for _, e := range evs {
		j, err := json.Marshal(e)
		if err != nil {
			return err
		}
		b.Write(append(j, '\n'))
	}
	dir := filepath.Join(root, spoolDir)
	if err := fsperm.MkdirAll(dir); err != nil {
		return err
	}
	name := filepath.Join(dir, strconv.FormatInt(time.Now().UnixNano(), 10)+"-"+runtrace.NewID()[:8])
	return fsperm.Replace(name+".ndjson", b.Bytes())
}

func (h *Hub) drainSpool(ctx context.Context, st *store.Store) error {
	dir := filepath.Join(h.root, spoolDir)
	ents, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var errs []error
	for _, e := range ents {
		path := filepath.Join(dir, e.Name())
		switch filepath.Ext(path) {
		case ".ndjson":
			claimed := strings.TrimSuffix(path, ".ndjson") + ".ingesting"
			if os.Rename(path, claimed) != nil {
				continue
			}
			path = claimed
		case ".ingesting":
		default:
			continue
		}
		if err := h.fileSpool(ctx, st, path); err != nil {
			errs = append(errs, err)
			continue
		}
		_ = os.Remove(path)
	}
	return errors.Join(errs...)
}

func (h *Hub) fileSpool(ctx context.Context, st *store.Store, path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	bad, why := 0, ""
	err = scanLines(io.MultiReader(f, strings.NewReader("\n")), func(lines []string, _ int64) error {
		evs := make([]event.Event, 0, len(lines))
		for _, ln := range lines {
			if strings.TrimSpace(ln) == "" {
				continue
			}
			e, err := h.spoolEvent(ln, fi.ModTime())
			if err != nil {
				if bad++; why == "" {
					why = err.Error()
				}
				continue
			}
			evs = append(evs, e)
		}
		_, err := h.commitNew(ctx, st, evs)
		return err
	})
	if err == nil && bad > 0 {
		catalog.SpoolRefused.Log(ctx, "file", filepath.Base(path), "lines", bad, "err", why)
	}
	return err
}

func (h *Hub) spoolEvent(line string, at time.Time) (event.Event, error) {
	var e event.Event
	if err := json.Unmarshal([]byte(line), &e); err != nil {
		return e, err
	}
	if e.Provider == "" {
		e.Provider = e.Log
	}
	switch {
	case !ValidSource(e.Log) || !event.ValidName(e.Provider):
		return e, fmt.Errorf("log %q or provider %q is not a valid name", e.Log, e.Provider)
	case Reserved(e.Log) || Reserved(e.Provider):
		return e, fmt.Errorf("log %q or provider %q is Tenant's own", e.Log, e.Provider)
	}
	if e.Time.IsZero() {
		e.Time = at
	}
	e.Time = e.Time.UTC()
	External(&e)
	h.scrubEvent(&e, h.opts.MaxFieldBytes)
	return e, nil
}
