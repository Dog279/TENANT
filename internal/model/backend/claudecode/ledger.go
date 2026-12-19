package claudecode

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"tenant/internal/fsperm"
	"tenant/internal/model"
)

type ledger struct {
	mu     sync.Mutex
	path   string
	budget int64
}

type ledgerEntry struct {
	TS     time.Time `json:"ts"`
	Tokens int64     `json:"tokens"`
}

type ledgerFile struct {
	Entries []ledgerEntry `json:"entries"`
}

const ledgerWindow = 7 * 24 * time.Hour

func openLedger() *ledger {
	var budget int64
	if v := os.Getenv(budgetEnv); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
			budget = n
		} else {
			model.BudgetInvalid.Log(context.Background(), "env", budgetEnv, "value", v)
		}
	}
	return &ledger{
		path:   LedgerPath(),
		budget: budget,
	}
}

func LedgerPath() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		dir = os.TempDir()
	}
	return filepath.Join(dir, "tenant", "claudecode-usage.json")
}

func (l *ledger) spent() int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	lf := l.load()
	var sum int64
	cutoff := time.Now().Add(-ledgerWindow)
	for _, e := range lf.Entries {
		if e.TS.After(cutoff) {
			sum += e.Tokens
		}
	}
	return sum
}

func (l *ledger) overBudget() bool {
	return l.budget > 0 && l.spent() >= l.budget
}

func (l *ledger) add(tokens int) {
	if tokens <= 0 {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	lf := l.load()
	cutoff := time.Now().Add(-ledgerWindow)
	pruned := lf.Entries[:0]
	for _, e := range lf.Entries {
		if e.TS.After(cutoff) {
			pruned = append(pruned, e)
		}
	}
	lf.Entries = append(pruned, ledgerEntry{TS: time.Now(), Tokens: int64(tokens)})
	if err := l.save(lf); err != nil {
		model.BudgetUnsaved.Log(context.Background(), "path", l.path, "err", err)
	}
}

func (l *ledger) load() ledgerFile {
	var lf ledgerFile
	b, err := os.ReadFile(l.path)
	if err != nil {
		return lf
	}
	if err := json.Unmarshal(b, &lf); err != nil {
		return ledgerFile{}
	}
	return lf
}

func (l *ledger) save(lf ledgerFile) error {
	if err := os.MkdirAll(filepath.Dir(l.path), 0o755); err != nil {
		return err
	}
	b, err := json.Marshal(lf)
	if err != nil {
		return err
	}
	return fsperm.ReplaceWithMode(l.path, b, 0o644)
}
