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
	"tenant/internal/model"
)

const checkDraftTimeout = 30 * time.Minute

type ownChecks struct {
	drafter checkDrafter
	intake  checkIntake
	base    context.Context

	mu      sync.Mutex
	running string
	last    string
	failed  string
}

func newOwnChecks(ctx context.Context, c *commonFlags, pf *pluginFlags, st *stores, router *model.Router, log *slog.Logger) *ownChecks {
	k := newCheckIntake(c, pf, st, router, log, io.Discard)
	return &ownChecks{base: ctx, drafter: k.checkDrafter, intake: k}
}

func (d dashEval) OwnChecks() *dashboard.OwnChecksView { return d.checks.view() }
func (d dashEval) DraftChecks() (string, error)        { return d.checks.draft() }
func (d dashEval) IntakeChecks() (string, error)       { return d.checks.takeIn() }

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
	v.Drafting, v.TakingIn, v.Done, v.Failed = m.running == originDraft, m.running == originIntake, m.last, m.failed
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
	return "Drafting from your good answers.", m.start(originDraft, func(ctx context.Context) (string, error) {
		tally, err := m.drafter.fromMarked(ctx, checkDraftMax)
		if err == nil && tally == (draftTally{}) {
			return "No good answer is waiting for a check", nil
		}
		if tally == (draftTally{}) {
			return "", err
		}
		return tally.String(), err
	})
}

func (m *ownChecks) takeIn() (string, error) {
	return "Taking in today's work.", m.start(originIntake, func(ctx context.Context) (string, error) {
		tally, err := m.intake.run(ctx, intakeWindow, intakeMax, false)
		return tally.String(), err
	})
}

func (m *ownChecks) start(what string, work func(context.Context) (string, error)) error {
	if m == nil {
		return dashboard.PlainError("Checks from your work aren't available on this Tenant.")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	switch m.running {
	case originDraft:
		return dashboard.PlainError("Already drafting.")
	case originIntake:
		return dashboard.PlainError("Already taking in work.")
	}
	m.running, m.last, m.failed = what, "", ""
	go m.run(work)
	return nil
}

func (m *ownChecks) run(work func(context.Context) (string, error)) {
	ctx, cancel := context.WithTimeout(m.base, checkDraftTimeout)
	defer cancel()
	done, err := work(ctx)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.running, m.last = "", done
	if err != nil {
		m.failed = err.Error()
	}
}
