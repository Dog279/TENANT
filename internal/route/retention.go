package route

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"time"

	"tenant/internal/datalock"
)

const DefaultLogRetentionDays = 90

const pruneInterval = 24 * time.Hour

func PruneDecisionLog(path string, cutoff time.Time) (kept, dropped int, err error) {
	if path == "" {
		return 0, 0, nil
	}
	lock, err := datalock.File(path, true)
	if err != nil {
		return 0, 0, fmt.Errorf("route: prune: lock decision log: %w", err)
	}
	defer lock.Release()
	raw, err := readDecisionLogForPrune(path)
	if os.IsNotExist(err) {
		return 0, 0, nil
	}
	if err != nil {
		return 0, 0, fmt.Errorf("route: prune: read decision log: %w", err)
	}
	var out bytes.Buffer
	for _, line := range bytes.Split(raw, []byte{'\n'}) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var d Decision
		if unmarshalErr := json.Unmarshal(line, &d); unmarshalErr == nil &&
			!d.Timestamp.IsZero() && d.Timestamp.Before(cutoff) {
			dropped++
			continue
		}
		kept++
		out.Write(line)
		out.WriteByte('\n')
	}
	if dropped == 0 {
		return kept, 0, nil
	}
	if err := replaceDecisionLog(path, out.Bytes()); err != nil {
		return kept, dropped, fmt.Errorf("route: prune: rewrite decision log: %w", err)
	}
	return kept, dropped, nil
}

func readDecisionLogForPrune(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	raw, readErr := io.ReadAll(f)
	closeErr := f.Close()
	if readErr != nil {
		return nil, readErr
	}
	if closeErr != nil {
		return nil, closeErr
	}
	return raw, nil
}

func (e *Engine) SetRetention(days int) {
	if e == nil {
		return
	}
	e.logMu.Lock()
	e.retentionDays = days
	e.logMu.Unlock()
}

func (e *Engine) Prune() (kept, dropped int, err error) {
	if e == nil {
		return 0, 0, nil
	}
	e.logMu.Lock()
	defer e.logMu.Unlock()
	return e.pruneLocked()
}

func (e *Engine) pruneLocked() (kept, dropped int, err error) {
	if e.retentionDays <= 0 || e.path == "" {
		return 0, 0, nil
	}
	now := time.Now()
	if e.now != nil {
		now = e.now()
	}
	e.lastPrune = now
	cutoff := now.AddDate(0, 0, -e.retentionDays)
	if cutoff.After(now) {
		return 0, 0, nil
	}
	return PruneDecisionLog(e.path, cutoff)
}

func (e *Engine) pruneDueLocked() bool {
	if e.retentionDays <= 0 || e.path == "" {
		return false
	}
	now := time.Now()
	if e.now != nil {
		now = e.now()
	}
	if !e.lastPrune.IsZero() && now.Sub(e.lastPrune) < pruneInterval {
		return false
	}
	e.lastPrune = now
	return true
}
