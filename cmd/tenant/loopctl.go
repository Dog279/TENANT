package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"tenant/internal/config"
	"tenant/internal/datalock"
	"tenant/internal/improve"
	"tenant/internal/memory/skills"
	"tenant/internal/memory/soul"
	"tenant/internal/model"
)

const (
	loopRunsMax      = 20
	improveLoopUsage = "usage: tenant improve loop [--check <id>]... [--runs N] [--at-once N] [--yes-apply] | tenant improve loop list | tenant improve loop show|apply|dismiss|revert|keep|widen <time>"
)

func cmdImproveLoop(ctx context.Context, args []string) error {
	verb, when := "", ""
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		verb, args = args[0], args[1:]
	}
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		when, args = args[0], args[1:]
	}
	fs := flag.NewFlagSet("improve loop", flag.ContinueOnError)
	c := bindCommon(fs)
	pf := bindPluginFlags(fs)
	var only []string
	fs.Func("check", "work on this live check only; give it again for more (default: all of them)", func(id string) error {
		only = append(only, id)
		return nil
	})
	runs := fs.Int("runs", skillEffectRuns, "how many times the checks run before the change and with it")
	yes := fs.Bool("yes-apply", false, "make a kept change live at once instead of waiting for you")
	atOnce := fs.Int("at-once", 0, "how many runs of a side go at the same time, 1 to 4 (default: improve.at_once, or 4)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	when = cmp.Or(when, fs.Arg(0))
	named := slices.Contains([]string{"show", "apply", "dismiss", "revert", "keep", "widen"}, verb)
	if !named && verb != "" && verb != "list" || named != (when != "") || *runs < 1 || *runs > loopRunsMax || *atOnce < 0 || *atOnce > config.ImproveAtOnceMax {
		return errors.New(improveLoopUsage)
	}
	decide := map[string]func(*improveLoop, context.Context, string) error{
		"apply": (*improveLoop).applyWaiting, "revert": (*improveLoop).revertWaiting, "widen": (*improveLoop).widen,
	}[verb]
	if verb == "" || decide != nil {
		return runImproveLoop(ctx, c, pf, when, decide, only, *runs, *atOnce, *yes)
	}
	if err := c.resolveDirs(); err != nil {
		return err
	}
	return loopRecords(os.Stdout, filepath.Join(c.dataDir, "eval-artifacts"), verb, when)
}

func loopRecords(w io.Writer, dir, verb, when string) error {
	if verb == "list" {
		loops, err := readLoops(dir)
		for _, r := range loops {
			fmt.Fprintln(w, r.line())
		}
		if len(loops) == 0 && err == nil {
			fmt.Fprintln(w, "no improvement loop has run yet: tenant improve loop runs one")
		}
		return err
	}
	if verb == "show" {
		r, err := findLoop(dir, when)
		if err != nil {
			return err
		}
		r.show(w)
		return nil
	}
	end := dismissLoop
	if verb == "keep" {
		end = keepLoop
	}
	r, err := end(dir, when)
	if err != nil {
		return err
	}
	fmt.Fprintln(w, r.line())
	return nil
}

func loopThat(dir, when, is string, ok func(*loopRecord) bool) (*loopRecord, error) {
	r, err := findLoop(dir, when)
	if err != nil {
		return nil, err
	}
	if !ok(r) || r.Change == nil {
		return nil, fmt.Errorf("the loop %s is not %s: %s", when, is, r.line())
	}
	return r, nil
}

func waitingLoop(dir, when string) (*loopRecord, error) {
	return loopThat(dir, when, loopWaiting, func(r *loopRecord) bool { return r.Outcome == loopWaiting })
}

func endLoop(dir, when, is, was, end string) (*loopRecord, error) {
	lock, err := datalock.File(cronSetups{dataDir: filepath.Dir(dir)}.dir(), true)
	if err != nil {
		return nil, err
	}
	defer func() { _ = lock.Release() }()
	r, err := loopThat(dir, when, is, func(r *loopRecord) bool { return r.Outcome == was })
	if err != nil {
		return nil, err
	}
	r.Outcome, r.Error = end, ""
	return r, r.save(dir)
}

func dismissLoop(dir, when string) (*loopRecord, error) {
	return endLoop(dir, when, loopWaiting, loopWaiting, loopDismissed)
}

func runImproveLoop(ctx context.Context, c *commonFlags, pf *pluginFlags, when string, decide func(*improveLoop, context.Context, string) error, only []string, runs, atOnce int, yes bool) error {
	if err := c.resolve(); err != nil {
		return err
	}
	log := newLogger()
	router, err := buildRouter(c, log)
	if err != nil {
		return err
	}
	st, err := skills.Open(filepath.Join(c.dataDir, "skills.db"))
	if err != nil {
		return err
	}
	defer st.Close()
	l := newImproveLoop(ctx, c, pf, st, router, log)
	l.out, l.only, l.runs, l.atOnce = os.Stdout, only, runs, atOnce
	l.accept = func(context.Context) bool { return yes }
	if decide != nil {
		return decide(l, ctx, when)
	}
	rec, err := l.once(ctx)
	if err == nil && rec == nil {
		fmt.Println(loopNoChecks)
	}
	if rec != nil && rec.Outcome == loopWaiting {
		fmt.Printf("the change waits for you: tenant improve loop show %s, then tenant improve loop apply|dismiss %s\n", rec.Time, rec.Time)
	}
	return err
}

const loopNoChecks = "there are no live checks of your own, so there is nothing to work on: tenant improve check draft or import makes one"

func (l *improveLoop) applyWaiting(ctx context.Context, when string) error {
	rec, err := waitingLoop(l.dir(), when)
	if err != nil {
		return err
	}
	return l.apply(ctx, rec)
}

func newImproveLoop(ctx context.Context, c *commonFlags, pf *pluginFlags, st *skills.Store, router *model.Router, log *slog.Logger) *improveLoop {
	l := &improveLoop{
		dataDir: c.dataDir, cfgDir: c.cfgDir, agentID: c.agent, st: st, runs: skillEffectRuns, out: io.Discard,
		run: func(sl *soul.Soul) skillEffectRun { return skillEffectRunner(c, pf, sl, nil) },
	}
	l.emb, l.embProfile, _ = router.EmbedderForRole(ctx, model.RoleEmbedder)
	l.models = func() string {
		planner, _ := router.ForRole(model.RolePlanner)
		if lc, err := loadLaunchConfig(c.cfgDir); err == nil {
			return planner.Model + "\n" + lc.Improve.QualityModel
		}
		return planner.Model
	}
	l.llm = func(ctx context.Context) (model.LLM, string, error) {
		r, role, note := gradeModel(c, router, log)
		if note != "" {
			l.say("%s", strings.Replace(note, "graded", "reads the work, writes the change and compares", 1))
		}
		llm, prof, err := r.LLMForRole(ctx, cmp.Or(role, model.RolePlanner))
		return llm, prof.Model, err
	}
	return l
}

type loopJob struct{ *improveLoop }

func (loopJob) Name() string { return "improve-loop" }

func (j loopJob) Run(ctx context.Context) (improve.JobResult, error) {
	rec, err := j.once(ctx)
	if err != nil {
		return improve.JobResult{}, err
	}
	if rec == nil {
		return improve.JobResult{Summary: loopNoChecks}, nil
	}
	return improve.JobResult{
		Summary: "loop " + rec.line(), Changed: rec.Outcome != "",
		Details: map[string]any{"loop": rec.Time, "verdict": rec.Verdict, "outcome": rec.Outcome, "gain": rec.Gain, "gain_held_back": rec.GainHidden},
	}, nil
}

func (e evidenceJobs) loop(b *improveBudget) *improveLoop {
	l := newImproveLoop(context.Background(), e.c, e.pf, e.skills, e.router, e.log)
	l.live, l.accept, l.stop = e.soulLive, keptGoesLive(e.c.cfgDir), b.stop
	return l
}
