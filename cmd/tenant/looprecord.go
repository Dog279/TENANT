package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"tenant/internal/datalock"
	"tenant/internal/fsperm"
	"tenant/internal/improve"
)

const (
	loopsKept      = 200
	loopPassesMax  = 2
	loopTimeFormat = "20060102T150405.000Z"

	loopBaseline  = "baseline"
	loopReading   = "reading"
	loopProposing = "proposing"
	loopMeasuring = "measuring"
	loopDone      = "done"

	loopKept       = "kept"
	loopWorse      = "worse"
	loopNoGain     = "no clear gain"
	loopDropped    = "dropped after one run"
	loopRefused    = "refused"
	loopNothing    = "nothing to try"
	loopStale      = "stopped: the checks, the skills, the standing instructions, the models, the configuration or Tenant changed since it began"
	loopUnmeasured = "could not be measured"
	loopWaiting    = "waiting for you"
	loopApplied    = "applied"
	loopDismissed  = "dismissed"

	jobSuggested = "suggested, not tested"
	jobNothing   = "nothing to suggest"
)

var loopStates = []string{loopBaseline, loopReading, loopProposing, loopMeasuring, loopDone}

type loopCount struct {
	Shown      int `json:"shown"`
	ShownOf    int `json:"shown_of"`
	HeldBack   int `json:"held_back"`
	HeldBackOf int `json:"held_back_of"`
}

func (c loopCount) String() string {
	if c.ShownOf+c.HeldBackOf == 0 {
		return byComparison
	}
	return fmt.Sprintf("shown %d of %d, held back %d of %d", c.Shown, c.ShownOf, c.HeldBack, c.HeldBackOf)
}

type loopNote struct {
	Check string `json:"check"`
	Text  string `json:"text"`
}

type loopRecord struct {
	Time         string             `json:"time"`
	Began        time.Time          `json:"began,omitzero"`
	Agent        string             `json:"agent"`
	State        string             `json:"state"`
	Checks       []string           `json:"checks"`
	Job          string             `json:"job,omitempty"`
	JobName      string             `json:"job_name,omitempty"`
	Prompt       string             `json:"prompt_digest,omitempty"`
	Read         []jobRun           `json:"read,omitempty"`
	Undo         *jobUndo           `json:"undo,omitempty"`
	Live         time.Time          `json:"live,omitzero"`
	Later        []jobRun           `json:"later,omitempty"`
	Unjudged     bool               `json:"answers_not_compared,omitempty"`
	Ended        time.Time          `json:"ended,omitzero"`
	Runs         int                `json:"runs"`
	Baseline     string             `json:"baseline"`
	Skills       map[string]string  `json:"baseline_skills"`
	Instructions []string           `json:"baseline_instructions"`
	Before       []loopCount        `json:"before,omitempty"`
	After        []loopCount        `json:"after,omitempty"`
	Notes        []loopNote         `json:"notes,omitempty"`
	Change       *improve.Change    `json:"change,omitempty"`
	Gain         float64            `json:"gain"`
	GainHidden   float64            `json:"gain_held_back"`
	Pairs        []loopPair         `json:"pairs,omitempty"`
	Compared     *loopTallies       `json:"compared,omitempty"`
	Verdict      string             `json:"verdict,omitempty"`
	Outcome      string             `json:"outcome,omitempty"`
	Seconds      map[string]float64 `json:"seconds"`
	Error        string             `json:"error,omitempty"`
	FailedPasses int                `json:"failed_passes,omitempty"`
}

func loopsDir(artifactDir string) string { return filepath.Join(artifactDir, "loops") }

func (r *loopRecord) save(artifactDir string) error {
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	dir := loopsDir(artifactDir)
	if err := fsperm.MkdirAll(dir); err != nil {
		return err
	}
	return fsperm.Replace(filepath.Join(dir, r.Time+".json"), data)
}

func (r *loopRecord) saveNew(artifactDir string) error {
	lock, err := datalock.File(filepath.Join(loopsDir(artifactDir), "names"), true)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Release() }()
	taken, err := loopFiles(artifactDir)
	if err != nil {
		return err
	}
	at := r.Began
	for r.Time = at.Format(loopTimeFormat); slices.Contains(taken, r.Time); r.Time = at.Format(loopTimeFormat) {
		at = at.Add(time.Millisecond)
	}
	return r.save(artifactDir)
}

func (r *loopRecord) made() time.Time {
	if r.Began.IsZero() {
		at, _ := time.Parse(loopTimeFormat, r.Time)
		return at
	}
	return r.Began
}

func loopFiles(artifactDir string) ([]string, error) {
	entries, err := os.ReadDir(loopsDir(artifactDir))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if name, ok := strings.CutSuffix(e.Name(), ".json"); ok && !e.IsDir() {
			if _, err := time.Parse(loopTimeFormat, name); err == nil {
				names = append(names, name)
			}
		}
	}
	slices.Sort(names)
	slices.Reverse(names)
	return names, nil
}

func readLoops(artifactDir string) ([]*loopRecord, error) {
	names, err := loopFiles(artifactDir)
	if err != nil {
		return nil, err
	}
	var out []*loopRecord
	var bad []error
	for _, name := range names {
		r, err := readLoop(artifactDir, name)
		if err != nil {
			bad = append(bad, err)
			continue
		}
		out = append(out, r)
	}
	return out, errors.Join(bad...)
}

func readLoop(artifactDir, name string) (*loopRecord, error) {
	r := &loopRecord{}
	data, err := os.ReadFile(filepath.Join(loopsDir(artifactDir), name+".json"))
	if err == nil {
		err = json.Unmarshal(data, r)
	}
	if err != nil {
		return nil, fmt.Errorf("the loop record %s cannot be read: %w", name, err)
	}
	r.Time = name
	return r, nil
}

func findLoop(artifactDir, when string) (*loopRecord, error) {
	loops, bad := readLoops(artifactDir)
	for _, r := range loops {
		if r.Time == when {
			return r, nil
		}
	}
	return nil, errors.Join(fmt.Errorf("there is no loop %q: tenant improve loop list shows them", when), bad)
}

func pruneLoops(artifactDir string) error {
	names, err := loopFiles(artifactDir)
	if err != nil {
		return err
	}
	var errs []error
	for _, name := range names[min(len(names), loopsKept):] {
		if r, err := readLoop(artifactDir, name); err == nil && r.open() {
			continue
		}
		errs = append(errs, os.Remove(filepath.Join(loopsDir(artifactDir), name+".json")))
	}
	return errors.Join(errs...)
}

func (r *loopRecord) changedNames() string {
	if r.Change == nil {
		return ""
	}
	var names []string
	for _, sk := range r.Change.Skills {
		names = append(names, sk.Name)
	}
	if r.Change.Instructions != nil {
		names = append(names, "standing instructions")
	}
	return strings.Join(names, ", ")
}

func (r *loopRecord) jobLabel() string { return cmp.Or(r.JobName, r.Job) }

func (r *loopRecord) measured() bool {
	return len(r.After)+len(r.Later) > 0 && slices.Contains([]string{loopKept, loopNoGain, loopWorse, loopDropped}, r.Verdict)
}

func triedChanges(loops []*loopRecord, agentID, job string, checks []string) []improve.TriedChange {
	var out []improve.TriedChange
	for _, r := range loops {
		refused := strings.HasPrefix(r.Verdict, loopRefused) || r.Verdict == jobNothing
		unmeasured := strings.HasPrefix(r.Verdict, loopUnmeasured)
		if r.Agent != agentID || r.Job != job || r.Change == nil || !slices.Equal(r.Checks, checks) ||
			r.Verdict == jobNothing && r.Change.Empty() || !refused && !unmeasured && !r.measured() && r.Verdict != jobSuggested {
			continue
		}
		t := improve.TriedChange{Why: r.Change.Why, Instructions: len(r.Change.Instructions), Verdict: loopRefused}
		if unmeasured {
			t.Verdict = loopUnmeasured
		} else if !refused {
			t.Verdict, t.Lacked = r.Verdict, r.lostLacks()
			if r.measured() {
				t.Result = r.results(false)
			}
			if r.Outcome != "" {
				t.Verdict += ", " + r.Outcome
			}
		}
		for _, sk := range r.Change.Skills {
			t.Skills = append(t.Skills, sk.Name)
		}
		out = append(out, t)
	}
	return out
}

func (r *loopRecord) onPoints() bool {
	return r.Compared == nil || slices.ContainsFunc(r.Before, func(c loopCount) bool { return c.ShownOf+c.HeldBackOf > 0 })
}

func (r *loopRecord) results(heldBackPairs bool) string {
	if r.Job != "" {
		return r.figures(", ")
	}
	var parts []string
	if r.onPoints() {
		parts = append(parts, fmt.Sprintf("%+.1f shown, %+.1f held back", r.Gain, r.GainHidden))
	}
	if r.Compared != nil {
		t := *r.Compared
		if !heldBackPairs {
			t.HeldBack = loopTally{}
		}
		if text := t.text(", "); text != "" {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, "; ")
}

func (r *loopRecord) line() string {
	verdict := cmp.Or(r.Verdict, "unfinished: "+r.State)
	if r.Outcome != "" {
		verdict += ", " + r.Outcome
	}
	parts := []string{r.Time, verdict}
	if r.Job != "" {
		parts = []string{r.Time, "job " + r.jobLabel(), verdict}
	}
	if r.measured() {
		parts = append(parts, r.results(true))
	}
	if names := r.changedNames(); names != "" {
		parts = append(parts, names)
	}
	return strings.Join(parts, "  ")
}

func (r *loopRecord) show(w io.Writer) {
	fmt.Fprintf(w, "%s\nagent: %s\n", r.line(), r.Agent)
	if r.Job != "" {
		fmt.Fprintf(w, "job: %s\n", r.Job)
	} else {
		fmt.Fprintf(w, "checks: %s\nbaseline setup: %s\n", strings.Join(r.Checks, ", "), r.Baseline)
	}
	for _, run := range r.Read {
		fmt.Fprintf(w, "read the run of %s\n", run.facts())
	}
	for _, run := range r.Later {
		fmt.Fprintf(w, "with the change, the run of %s\n", run.facts())
	}
	for _, side := range []struct {
		name string
		runs []loopCount
	}{{"before", r.Before}, {"with the change", r.After}} {
		for i, c := range side.runs {
			fmt.Fprintf(w, "%s, run %d of %d: %s\n", side.name, i+1, r.Runs, c)
		}
	}
	for _, p := range r.Pairs {
		held := ""
		if p.HeldBack {
			held = " (held back)"
		}
		fmt.Fprintf(w, "%s, pair %d of %d: %s%s\n", p.Check, p.Run, r.Runs, p.result(), held)
	}
	for _, state := range loopStates {
		if s, ok := r.Seconds[state]; ok {
			fmt.Fprintf(w, "%s took %s\n", state, time.Duration(s*float64(time.Second)).Round(time.Second))
		}
	}
	if r.Error != "" {
		fmt.Fprintf(w, "error: %s\n", r.Error)
	}
	if c := r.Change; c != nil {
		fmt.Fprintf(w, "\nWHY\n%s\n", c.Why)
		if c.Instructions != nil {
			fmt.Fprintln(w, "\nSTANDING INSTRUCTIONS (the full new list)")
			for _, it := range c.Instructions {
				fmt.Fprintf(w, "- %s\n", it)
			}
		}
		for _, sk := range c.Skills {
			fmt.Fprintf(w, "\nSKILL %s\n%s\n\n%s\n", sk.Name, sk.Description, sk.Recipe)
		}
	}
	for _, p := range r.Pairs {
		if !p.HeldBack {
			fmt.Fprintf(w, "\nCOMPARISON ON %s, PAIR %d: %s\n%s\n", p.Check, p.Run, p.result(), strings.Join(p.said(), "\n"))
		}
	}
	for _, n := range r.Notes {
		fmt.Fprintf(w, "\nREADER'S NOTES ON %s\n%s\n", n.Check, n.Text)
	}
}
