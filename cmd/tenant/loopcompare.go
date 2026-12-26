package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"tenant/internal/eval"
	"tenant/internal/improve"
	"tenant/internal/model"
)

const (
	comparisonWinsMin = 2
	triedLacksMax     = 6
	byComparison      = "judged by comparison"
)

type loopPair struct {
	Check    string   `json:"check"`
	Run      int      `json:"run"`
	Outcome  string   `json:"outcome"`
	Leaned   string   `json:"leaned,omitempty"`
	Reasons  []string `json:"reasons"`
	Lacks    []string `json:"lacks,omitempty"`
	HeldBack bool     `json:"held_back"`
}

func (p loopPair) result() string {
	switch p.Outcome {
	case improve.PairAfter:
		return "won"
	case improve.PairBefore:
		return "lost"
	}
	return "tied" + map[string]string{improve.PairAfter: ", leaning to the change", improve.PairBefore: ", leaning against it"}[p.Leaned]
}

func (p loopPair) said() []string {
	var out []string
	for i, why := range p.Reasons {
		x := "before"
		if i > 0 {
			x = "with the change"
		}
		out = append(out, "X = "+x+": "+why)
	}
	return out
}

type loopTally struct {
	Won  int `json:"won"`
	Lost int `json:"lost"`
	Tied int `json:"tied"`
}

func (t loopTally) text(sep string) string {
	return fmt.Sprintf("%d won%s%d lost%s%d tied", t.Won, sep, t.Lost, sep, t.Tied)
}

type loopTallies struct {
	Shown    loopTally `json:"shown"`
	HeldBack loopTally `json:"held_back"`
}

func (t loopTallies) text(sep string) string {
	var parts []string
	if t.Shown != (loopTally{}) {
		parts = append(parts, t.Shown.text(sep))
	}
	if t.HeldBack != (loopTally{}) {
		parts = append(parts, "held back: "+t.HeldBack.text(sep))
	}
	return strings.Join(parts, sep)
}

func (r *loopRecord) tallyPairs() *loopTallies {
	if len(r.Pairs) == 0 {
		return nil
	}
	t := &loopTallies{}
	for _, p := range r.Pairs {
		side := &t.Shown
		if p.HeldBack {
			side = &t.HeldBack
		}
		switch p.Outcome {
		case improve.PairAfter:
			side.Won++
		case improve.PairBefore:
			side.Lost++
		default:
			side.Tied++
		}
	}
	return t
}

func (t *loopTallies) verdict() string {
	switch {
	case t == nil:
		return loopKept
	case t.Shown.Lost >= comparisonWinsMin && t.Shown.Won == 0:
		return loopWorse
	case t.HeldBack.Lost > t.HeldBack.Won:
		return loopNoGain
	case t.Shown == (loopTally{}), t.Shown.Won >= comparisonWinsMin && t.Shown.Lost == 0:
		return loopKept
	}
	return loopNoGain
}

func pointsVerdict(e skillEffect) string {
	switch {
	case candidateBetter(e), e.Compared == 0 && e.GainHidden >= -candidateHiddenSlack:
		return loopKept
	case candidateWorse(e):
		return loopWorse
	}
	return loopNoGain
}

func bothVerdicts(points, pairs string) string {
	switch {
	case points == loopWorse || pairs == loopWorse:
		return loopWorse
	case points == loopKept && pairs == loopKept:
		return loopKept
	}
	return loopNoGain
}

func (r *loopRecord) firstRunHolds(first *eval.Report, before []*eval.Report) bool {
	return beatsAverage(first, before) && !slices.ContainsFunc(r.Pairs, func(p loopPair) bool {
		return p.Run == 1 && !p.HeldBack && p.Outcome == improve.PairBefore
	})
}

func (r *loopRecord) lostLacks() []string {
	var out []string
	for _, p := range r.Pairs {
		if p.HeldBack || p.Outcome == improve.PairAfter {
			continue
		}
		for _, lack := range p.Lacks {
			if len(out) < triedLacksMax && !slices.Contains(out, lack) {
				out = append(out, lack)
			}
		}
	}
	return out
}

func lostWork(rep *eval.Report, tasks []*eval.Task) (string, error) {
	for _, t := range tasks {
		i := slices.IndexFunc(rep.Results, func(r eval.TaskResult) bool { return r.TaskID == t.ID })
		if !t.ByComparison() || i < 0 || !rep.Results[i].Passed {
			continue
		}
		if rep.Results[i].Kept == "" {
			return t.ID, nil
		}
		if _, err := os.Stat(filepath.Join(rep.Results[i].Kept, "files")); errors.Is(err, fs.ErrNotExist) {
			return t.ID, nil
		} else if err != nil {
			return "", err
		}
	}
	return "", nil
}

func deliveredBy(rep *eval.Report, id string) ([]improve.ReaderFile, error) {
	i := slices.IndexFunc(rep.Results, func(r eval.TaskResult) bool { return r.TaskID == id })
	if i < 0 || !rep.Results[i].Passed {
		return nil, nil
	}
	kept := rep.Results[i].Kept
	if kept == "" {
		return nil, fmt.Errorf("%s: what the run delivered was not kept", id)
	}
	files, err := readerFiles(filepath.Join(kept, "files"))
	if err == nil && len(files) == 0 {
		err = fmt.Errorf("%s: what the run delivered is no longer in %s", id, kept)
	}
	return files, err
}

func deliveredBySide(tasks []*eval.Task, runs []*eval.Report) (map[string][][]improve.ReaderFile, error) {
	out := map[string][][]improve.ReaderFile{}
	for _, t := range tasks {
		if !t.ByComparison() {
			continue
		}
		for _, rep := range runs {
			files, err := deliveredBy(rep, t.ID)
			if err != nil {
				return nil, err
			}
			out[t.ID] = append(out[t.ID], files)
		}
	}
	return out, nil
}

func (l *improveLoop) comparePairs(ctx context.Context, rec *loopRecord, tasks []*eval.Task, before map[string][][]improve.ReaderFile, after []*eval.Report) error {
	var llm model.LLM
	for _, t := range tasks {
		if !t.ByComparison() {
			continue
		}
		for n, rep := range after {
			if slices.ContainsFunc(rec.Pairs, func(p loopPair) bool { return p.Check == t.ID && p.Run == n+1 }) {
				continue
			}
			if llm == nil {
				var name string
				var err error
				if llm, name, err = l.llm(ctx); err != nil {
					return err
				}
				if len(rec.Pairs) == 0 {
					l.say("comparing: %s judges each pair in both orders", name)
				}
			}
			files, err := deliveredBy(rep, t.ID)
			if err != nil {
				return err
			}
			res, err := improve.CompareBothWays(ctx, llm, t.Prompt, before[t.ID][n], files)
			if err != nil {
				return fmt.Errorf("%s, pair %d: %w", t.ID, n+1, err)
			}
			p := loopPair{Check: t.ID, Run: n + 1, Outcome: res.Outcome, Leaned: res.Leaned, Reasons: res.Reasons, Lacks: res.AfterLacks, HeldBack: t.WholeHeldBack()}
			rec.Pairs = append(rec.Pairs, p)
			l.say("%s, pair %d of %d: %s", t.ID, p.Run, rec.Runs, p.result())
			if err := rec.save(l.dir()); err != nil {
				return err
			}
		}
	}
	return nil
}

func (l *improveLoop) measure(ctx context.Context, rec *loopRecord, tasks []*eval.Task, before []*eval.Report, next loopSetup) ([]*eval.Report, error) {
	old, err := deliveredBySide(tasks, before)
	if err != nil {
		return nil, err
	}
	open := slices.DeleteFunc(slices.Clone(tasks), func(t *eval.Task) bool { return !shown(t) })
	after, err := l.side(ctx, "with the change", tasks, next, rec.Runs, func(first *eval.Report) (bool, error) {
		if !beatsAverage(first, before) {
			return false, nil
		}
		err := l.comparePairs(ctx, rec, open, old, []*eval.Report{first})
		return err == nil && rec.firstRunHolds(first, before), err
	})
	rec.After = countRuns(after)
	if err != nil || !rec.firstRunHolds(after[0], before) {
		return after, err
	}
	return after, l.comparePairs(ctx, rec, tasks, old, after)
}
