package main

import (
	"cmp"
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"tenant/internal/dashboard"
	"tenant/internal/eval"
	"tenant/internal/memory/episodic"
	"tenant/internal/model"
)

const checkDraftTimeout = 30 * time.Minute

type ownChecks struct {
	drafter checkDrafter
	base    context.Context

	mu      sync.Mutex
	running bool
	last    string
	failed  string
}

func newOwnChecks(ctx context.Context, c *commonFlags, es *episodic.Store, router *model.Router, log *slog.Logger) *ownChecks {
	return &ownChecks{base: ctx, drafter: checkDrafter{
		dataDir: c.dataDir, agentID: c.agent, episodic: es, out: io.Discard,
		model: func() (*model.Router, model.Role, string) { return gradeModel(c, router, log) },
	}}
}

func (d dashEval) OwnChecks() *dashboard.OwnChecksView { return d.checks.view() }
func (d dashEval) DraftChecks() (string, error)        { return d.checks.draft() }

func (d dashEval) AcceptCheck(id string) error {
	return d.checks.move(id, checksOwn, checksProposed)
}

func (d dashEval) DismissCheck(id string) error {
	return d.checks.move(id, checksDismissed, checksProposed, checksOwn)
}

func (m *ownChecks) view() *dashboard.OwnChecksView {
	if m == nil {
		return nil
	}
	v := &dashboard.OwnChecksView{}
	for _, folder := range []string{checksProposed, checksOwn} {
		v.Checks = append(v.Checks, ownCheckRows(m.drafter.dataDir, folder)...)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	v.Drafting, v.Drafted, v.Failed = m.running, m.last, m.failed
	return v
}

func ownCheckRows(dataDir, folder string) []dashboard.OwnCheckView {
	tasks, bad := eval.LoadOwnTasks(checksDir(dataDir, folder))
	slices.SortFunc(tasks, func(a, b *eval.Task) int { return cmp.Compare(b.ID, a.ID) })
	var rows []dashboard.OwnCheckView
	for _, t := range tasks {
		rows = append(rows, dashboard.OwnCheckView{
			ID: t.ID, Title: checkLine(t.Prompt, 100), Request: t.Prompt, Points: t.Expected.Points, Work: t.Work != nil, Live: folder == checksOwn,
		})
	}
	root := filepath.Join(dataDir, ownChecksRoot) + string(filepath.Separator)
	for _, b := range bad {
		rows = append(rows, dashboard.OwnCheckView{Broken: strings.ReplaceAll(strings.TrimPrefix(b.Error(), "eval: "), root, "")})
	}
	return rows
}

func (m *ownChecks) move(id, to string, from ...string) error {
	if m == nil {
		return dashboard.PlainError("Checks from your work aren't available on this Tenant.")
	}
	return moveCheck(io.Discard, m.drafter.dataDir, id, to, from...)
}

func (m *ownChecks) draft() (string, error) {
	if m == nil {
		return "", dashboard.PlainError("Checks from your work aren't available on this Tenant.")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.running {
		return "", dashboard.PlainError("Already drafting.")
	}
	m.running, m.last, m.failed = true, "", ""
	go m.run()
	return "Drafting from your good answers.", nil
}

func (m *ownChecks) run() {
	ctx, cancel := context.WithTimeout(m.base, checkDraftTimeout)
	defer cancel()
	tally, err := m.drafter.fromMarked(ctx, checkDraftMax)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.running = false
	if err != nil {
		m.failed = err.Error()
	}
	switch {
	case tally != draftTally{}:
		m.last = tally.String()
	case err == nil:
		m.last = "No good answer is waiting for a check"
	}
}
