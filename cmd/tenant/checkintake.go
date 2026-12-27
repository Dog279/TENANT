package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"tenant/internal/agent"
	"tenant/internal/eval"
	"tenant/internal/fsperm"
	"tenant/internal/improve"
	"tenant/internal/model"
	"tenant/internal/runtrace"
)

const (
	checksRetired = "retired"
	originDraft   = "draft"
	originIntake  = "intake"

	intakeWindow  = 24 * time.Hour
	intakeMax     = 6
	intakeLiveMax = 40
	intakeScan    = 1000

	unfitFile     = "intake-seen.jsonl"
	unfitMax      = 5000
	unfitMaxBytes = 16 << 20

	improveIntakeUsage = "usage: tenant improve intake [--since 24h] [--max N] [--accept]"
)

type checkIntake struct {
	checkDrafter
	runs  *runtrace.Store
	tools func(context.Context) (available func(tool string) bool, done func(), err error)
}

type intakeTally struct {
	taken, skipped, unfit int
	runs                  []string
}

func (t intakeTally) String() string {
	out := fmt.Sprintf("%d taken in", t.taken)
	if t.skipped > 0 {
		out += fmt.Sprintf(", %d skipped", t.skipped)
	}
	if t.unfit > 0 {
		out += fmt.Sprintf(", %d not self-contained", t.unfit)
	}
	return out
}

func newCheckIntake(c *commonFlags, pf *pluginFlags, st *stores, router *model.Router, log *slog.Logger, out io.Writer) checkIntake {
	return checkIntake{checkDrafter: newCheckDrafter(c, st.episodic, router, log, out), runs: st.runs, tools: replayTools(c, pf, router, log)}
}

func cmdImproveIntake(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("improve intake", flag.ContinueOnError)
	c := bindCommon(fs)
	pf := bindPluginFlags(fs)
	since := fs.Duration("since", intakeWindow, "take in turns newer than this")
	limit := fs.Int("max", intakeMax, "how many turns at most")
	accept := fs.Bool("accept", false, "make the checks live at once instead of waiting for your OK")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 || *since <= 0 || *limit < 1 {
		return errors.New(improveIntakeUsage)
	}
	if err := c.resolve(); err != nil {
		return err
	}
	st, closeStores, err := openStores(c)
	if err != nil {
		return err
	}
	defer closeStores()
	log := newLogger()
	router, err := buildRouter(c, log)
	if err != nil {
		return err
	}
	tally, err := newCheckIntake(c, pf, st, router, log, os.Stdout).run(ctx, *since, *limit, *accept)
	fmt.Println(tally)
	return err
}

func replayTools(c *commonFlags, pf *pluginFlags, router *model.Router, log *slog.Logger) func(context.Context) (func(string) bool, func(), error) {
	return func(ctx context.Context) (func(string) bool, func(), error) {
		autoEnableEvalPlugins(pf, c, c.flagSet())
		mux, _, closeTools, err := buildToolMux(ctx, c, router, pf, nil, log)
		if err != nil {
			return nil, nil, fmt.Errorf("intake: build the tools of a check run: %w", err)
		}
		surface := evalBaseSurface(mux, evalScriptTools(router))
		return func(tool string) bool {
			_, ok := surface.Get(tool)
			return ok || tool == "recall" || tool == agent.SkillReadTool
		}, closeTools, nil
	}
}

func (k checkIntake) run(ctx context.Context, since time.Duration, limit int, accept bool) (tally intakeTally, err error) {
	picks, err := k.picks(ctx, since, limit, &tally)
	if err != nil || len(picks) == 0 {
		return tally, err
	}
	llm, _, err := k.llm(ctx, "checked")
	if err != nil {
		return tally, err
	}
	for _, c := range picks {
		v, err := improve.JobCheck(ctx, llm, c.Prompt, c.Answer)
		switch {
		case errors.Is(err, improve.ErrDraftUnreadable):
			k.skipped(&tally, c, err.Error())
			continue
		case err != nil:
			return tally, err
		case !v.SelfContained:
			tally.unfit++
			fmt.Fprintf(k.out, "not self-contained (%s): %s\n", cmp.Or(v.WhyNot, "no reason given"), checkLine(c.Prompt, 70))
			if err := noteUnfit(k.dataDir, checkIDFor(c.Prompt, c.At), v.WhyNot); err != nil {
				return tally, err
			}
			continue
		}
		if err := k.take(&tally, c, accept); err != nil {
			return tally, err
		}
	}
	return tally, nil
}

func (k checkIntake) picks(ctx context.Context, since time.Duration, limit int, tally *intakeTally) ([]improve.Case, error) {
	cases, err := improve.Evidence{
		Episodic: k.episodic, Runs: k.runs, AgentID: k.agentID, Scan: intakeScan, Max: intakeScan, Since: time.Now().Add(-since),
	}.Collect(ctx)
	if err != nil {
		return nil, err
	}
	known, err := knownRequests(k.dataDir)
	if err != nil {
		return nil, err
	}
	pick := improve.JobPick{Max: limit, Known: known, OnSkip: func(c improve.Case, why string) { k.skipped(tally, c, why) }}
	if slices.ContainsFunc(cases, func(c improve.Case) bool { return len(c.Tools) > 0 }) {
		available, done, err := k.tools(ctx)
		if err != nil {
			return nil, err
		}
		defer done()
		pick.Available = available
	}
	return improve.PickJobs(cases, pick), nil
}

func (k checkIntake) skipped(tally *intakeTally, c improve.Case, why string) {
	tally.skipped++
	fmt.Fprintf(k.out, "skipped (%s): %s\n", why, checkLine(c.Prompt, 70))
}

func (k checkIntake) take(tally *intakeTally, c improve.Case, accept bool) error {
	t := ownTask(c.Prompt, c.At, c.RunID, originIntake)
	if folder, err := draftedIn(k.dataDir, t.ID); err != nil || folder != "" {
		return err
	}
	folder := checksProposed
	if accept {
		folder = checksOwn
	}
	err := writeCheck(k.dataDir, folder, t)
	if errors.Is(err, errCheckUnusable) {
		k.skipped(tally, c, err.Error())
		return nil
	}
	if err != nil {
		return err
	}
	tally.taken++
	tally.runs = append(tally.runs, c.RunID)
	fmt.Fprintf(k.out, "taken in as %s (%s): %s\n", t.ID, checkState(folder), checkLine(c.Prompt, 70))
	if !accept {
		return nil
	}
	return retireIntake(k.out, k.dataDir, t.ID)
}

func retireIntake(w io.Writer, dataDir, keep string) error {
	tasks, _ := eval.LoadOwnTasks(checksDir(dataDir, checksOwn))
	tasks = slices.DeleteFunc(tasks, func(t *eval.Task) bool { return t.Origin != originIntake })
	over := len(tasks) - intakeLiveMax
	if over <= 0 {
		return nil
	}
	tasks = slices.DeleteFunc(tasks, func(t *eval.Task) bool { return t.ID == keep })
	slices.SortFunc(tasks, func(a, b *eval.Task) int { return strings.Compare(a.ID, b.ID) })
	for _, t := range tasks[:over] {
		if _, err := shiftCheck(dataDir, t.ID, checksRetired, checksOwn); err != nil {
			return err
		}
		fmt.Fprintf(w, "retired %s: more than %d live checks came from the intake\n", t.ID, intakeLiveMax)
	}
	return nil
}

func knownRequests(dataDir string) (map[string]bool, error) {
	known := map[string]bool{}
	add := func(id string) { known[id[strings.LastIndex(id, "-")+1:]] = true }
	for _, folder := range checkFolders {
		entries, err := os.ReadDir(checksDir(dataDir, folder))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		for _, e := range entries {
			if id, ok := strings.CutSuffix(e.Name(), ".yaml"); ok {
				add(id)
			}
		}
	}
	unfit, err := readUnfit(dataDir)
	for _, u := range unfit {
		add(u.ID)
	}
	return known, err
}

type unfitTurn struct {
	ID   string    `json:"id"`
	When time.Time `json:"when"`
	Why  string    `json:"why_not"`
}

func unfitPath(dataDir string) string { return filepath.Join(dataDir, ownChecksRoot, unfitFile) }

func readUnfit(dataDir string) ([]unfitTurn, error) {
	f, err := os.Open(unfitPath(dataDir))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, unfitMaxBytes))
	if err != nil {
		return nil, err
	}
	var out []unfitTurn
	for line := range bytes.Lines(data) {
		var u unfitTurn
		if json.Unmarshal(line, &u) == nil && u.ID != "" {
			out = append(out, u)
		}
	}
	return out, nil
}

func noteUnfit(dataDir, id, why string) error {
	seen, err := readUnfit(dataDir)
	if err != nil {
		return err
	}
	seen = slices.DeleteFunc(seen, func(u unfitTurn) bool { return u.ID == id })
	seen = append(seen, unfitTurn{ID: id, When: time.Now().UTC(), Why: why})
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	for _, u := range seen[max(0, len(seen)-unfitMax):] {
		if err := enc.Encode(u); err != nil {
			return err
		}
	}
	path := unfitPath(dataDir)
	if err := fsperm.MkdirAll(filepath.Dir(path)); err != nil {
		return err
	}
	return fsperm.Replace(path, b.Bytes())
}

type intakeJob struct {
	checkIntake
	since  time.Duration
	max    int
	accept bool
}

func (intakeJob) Name() string { return "improve-intake" }

func (j intakeJob) Run(ctx context.Context) (improve.JobResult, error) {
	tally, err := j.run(ctx, j.since, j.max, j.accept)
	return improve.JobResult{
		Summary: "intake: " + tally.String(), Changed: tally.taken > 0, SourceRuns: tally.runs,
		Details: map[string]any{"taken": tally.taken, "skipped": tally.skipped, "not_self_contained": tally.unfit},
	}, err
}

func (e evidenceJobs) intake(every time.Duration) intakeJob {
	limit := e.cfg.IntakeMax
	if limit < 1 {
		limit = intakeMax
	}
	return intakeJob{
		checkIntake: newCheckIntake(e.c, e.pf, e.stores, e.router, e.log, io.Discard),
		since:       max(intakeWindow, every), max: limit, accept: e.cfg.IntakeAccept,
	}
}
