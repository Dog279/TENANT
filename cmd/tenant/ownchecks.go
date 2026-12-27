package main

import (
	"cmp"
	"context"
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

	"gopkg.in/yaml.v3"

	"tenant/internal/eval"
	"tenant/internal/fsperm"
	"tenant/internal/improve"
	"tenant/internal/memory/episodic"
	"tenant/internal/model"
)

const (
	ownChecksRoot   = "eval-checks"
	checksProposed  = "proposed"
	checksOwn       = "own"
	checksDismissed = "dismissed"
	checkDraftMax   = 5

	improveCheckUsage = "usage: tenant improve check draft --run <id> | tenant improve check draft --marked [--max N] | tenant improve check import <folder> | tenant improve check list | tenant improve check show|accept|dismiss <id> | tenant improve check grade <id> --files <folder> [--quality-model M] [--json]"
)

var (
	checkFolders = []string{checksProposed, checksOwn, checksDismissed, checksRetired}

	errCheckUnusable = errors.New("the check would not load as it was written")
)

func checksDir(dataDir, folder string) string {
	return filepath.Join(dataDir, ownChecksRoot, folder)
}

func loadCheckHarness(dataDir string) (*eval.Harness, error) {
	h, err := eval.LoadHarness(eval.EmbeddedTasks, nil)
	if err != nil || dataDir == "" {
		return h, err
	}
	own, bad := eval.LoadOwnTasks(checksDir(dataDir, checksOwn))
	for _, b := range bad {
		evalNote("skipped a check of your own: %v", b)
	}
	h.Tasks = append(h.Tasks, own...)
	return h, nil
}

func loadSubsetHarness(c *commonFlags, sub eval.Subset) (*eval.Harness, error) {
	if sub == eval.SubsetOwn {
		if err := c.resolveDirs(); err != nil {
			return nil, err
		}
	}
	return loadCheckHarness(c.dataDir)
}

func qualityForChecks(c *commonFlags, tasks []*eval.Task, jOpts qualityOpts, lc *launchConfig) qualityOpts {
	used, withheld := graderOf(c, tasks, jOpts, lc)
	if withheld {
		evalNote("the agent's own model grades: these checks hold real requests, and sending them to the quality model needs the saved egress permission set to allow")
	}
	return used
}

func graderOf(c *commonFlags, tasks []*eval.Task, jOpts qualityOpts, lc *launchConfig) (used qualityOpts, withheld bool) {
	saved := applyQualityConfig(jOpts, lc)
	own := slices.ContainsFunc(tasks, func(t *eval.Task) bool { return t.Subset == eval.SubsetOwn })
	if saved.model == jOpts.model || !own || savedEgressAllowed(c.cfgDir, c.agent) {
		return saved, false
	}
	return jOpts, true
}

func skillCheckPool(dataDir string) ([]*eval.Task, error) {
	h, err := loadCheckHarness(dataDir)
	if err != nil {
		return nil, err
	}
	return append(h.FilterSubset(eval.SubsetOwn), h.FilterSubset(eval.SubsetFitness)...), nil
}

func cmdImproveCheck(ctx context.Context, args []string) error {
	if len(args) > 0 && args[0] == "grade" {
		return improveCheckGrade(ctx, args[1:])
	}
	if len(args) == 0 || !slices.Contains([]string{"draft", "import", "list", "show", "accept", "dismiss"}, args[0]) {
		return errors.New(improveCheckUsage)
	}
	verb, rest, id := args[0], args[1:], ""
	if len(rest) > 0 && !strings.HasPrefix(rest[0], "-") {
		id, rest = rest[0], rest[1:]
	}
	fs := flag.NewFlagSet("improve check "+verb, flag.ContinueOnError)
	c := bindCommon(fs)
	run := fs.String("run", "", "draft: the run id of the turn to draft from (tenant runs lists them)")
	marked := fs.Bool("marked", false, "draft: draft from the turns you marked good that have no check yet, newest first")
	limit := fs.Int("max", checkDraftMax, "draft --marked: how many turns at most")
	if err := fs.Parse(rest); err != nil {
		return err
	}
	id = cmp.Or(id, fs.Arg(0))
	if verb == "draft" {
		if id != "" || (*run != "") == *marked || *limit < 1 {
			return errors.New(improveCheckUsage)
		}
		return improveCheckDraft(ctx, c, *run, *limit)
	}
	if (id == "") != (verb == "list") {
		return errors.New(improveCheckUsage)
	}
	if err := c.resolveDirs(); err != nil {
		return err
	}
	switch verb {
	case "import":
		return importCheck(os.Stdout, c.dataDir, id)
	case "show":
		return showCheck(os.Stdout, c.dataDir, id)
	case "accept":
		return moveCheck(os.Stdout, c.dataDir, id, checksOwn, checksProposed)
	case "dismiss":
		return moveCheck(os.Stdout, c.dataDir, id, checksDismissed, checksProposed, checksOwn)
	}
	listChecks(os.Stdout, c.dataDir)
	return nil
}

func improveCheckDraft(ctx context.Context, c *commonFlags, run string, limit int) error {
	if err := c.resolve(); err != nil {
		return err
	}
	st, closeStores, err := openStores(c)
	if err != nil {
		return err
	}
	defer closeStores()
	log := newLogger()
	own, err := buildRouter(c, log)
	if err != nil {
		return err
	}
	d := newCheckDrafter(c, st.episodic, own, log, os.Stdout)
	if run != "" {
		return d.fromRun(ctx, run)
	}
	_, err = d.fromMarked(ctx, limit)
	return err
}

type checkDrafter struct {
	dataDir  string
	agentID  string
	episodic *episodic.Store
	model    func() (router *model.Router, role model.Role, note string)
	withhold func(ep *episodic.Episode, from model.Profile) bool
	out      io.Writer
}

func newCheckDrafter(c *commonFlags, es *episodic.Store, router *model.Router, log *slog.Logger, out io.Writer) checkDrafter {
	return checkDrafter{
		dataDir: c.dataDir, agentID: c.agent, episodic: es, out: out, withhold: toldByInternalJob(c.cfgDir),
		model: func() (*model.Router, model.Role, string) { return gradeModel(c, router, log) },
	}
}

type draftTally struct{ drafted, refused int }

func (t draftTally) String() string {
	if t.refused == 0 {
		return fmt.Sprintf("%d drafted", t.drafted)
	}
	return fmt.Sprintf("%d drafted, %d not drafted", t.drafted, t.refused)
}

func (d checkDrafter) fromRun(ctx context.Context, run string) error {
	ep, err := d.episodic.ByRun(ctx, d.agentID, run)
	if errors.Is(err, episodic.ErrNotFound) {
		return fmt.Errorf("agent %q has no stored turn with the run id %q", d.agentID, run)
	}
	if err != nil {
		return err
	}
	id := checkID(ep)
	switch folder, err := draftedIn(d.dataDir, id); {
	case err != nil:
		return err
	case folder != "":
		fmt.Fprintf(d.out, "%s was already drafted: it is in %s\n", id, checksDir(d.dataDir, folder))
		return nil
	}
	_, err = d.draft(ctx, []*episodic.Episode{ep})
	return err
}

func (d checkDrafter) fromMarked(ctx context.Context, limit int) (draftTally, error) {
	ids, err := d.episodic.AckedEpisodeIDs(ctx, d.agentID)
	if err != nil {
		return draftTally{}, err
	}
	slices.Sort(ids)
	slices.Reverse(ids)
	unfit, err := readUnfit(d.dataDir)
	if err != nil {
		return draftTally{}, err
	}
	seen := map[string]bool{}
	for _, u := range unfit {
		seen[u.ID] = true
	}
	var turns []*episodic.Episode
	for _, epID := range ids {
		if len(turns) == limit {
			break
		}
		ep, err := d.episodic.Get(ctx, epID)
		if err != nil {
			return draftTally{}, err
		}
		id := checkID(ep)
		folder, err := draftedIn(d.dataDir, id)
		if err != nil {
			return draftTally{}, err
		}
		if folder == "" && !seen[id] {
			seen[id] = true
			turns = append(turns, ep)
		}
	}
	if len(turns) == 0 {
		fmt.Fprintln(d.out, "no turn marked good is waiting for a check")
		return draftTally{}, nil
	}
	return d.draft(ctx, turns)
}

func (d checkDrafter) llm(ctx context.Context, did string) (model.LLM, model.Profile, error) {
	router, role, note := d.model()
	if router == nil {
		return nil, model.Profile{}, errors.New("there is no model to read the turns with")
	}
	if note != "" {
		fmt.Fprintln(d.out, strings.Replace(note, "graded", did, 1))
	}
	llm, prof, err := router.LLMForRole(ctx, cmp.Or(role, model.RolePlanner))
	if err != nil {
		return nil, prof, fmt.Errorf("resolve the model: %w", err)
	}
	return llm, prof, nil
}

func (d checkDrafter) draft(ctx context.Context, turns []*episodic.Episode) (tally draftTally, err error) {
	llm, prof, err := d.llm(ctx, "drafted")
	if err != nil {
		return tally, err
	}
	for _, ep := range turns {
		if d.withhold != nil && d.withhold(ep, prof) {
			fmt.Fprintf(d.out, "not drafted: %s\n    it holds an internal job's answer, and the model is external\n", checkLine(ep.Prompt, 70))
			tally.refused++
			continue
		}
		draft, err := improve.DraftCheck(ctx, llm, ep.Prompt, ep.Response)
		switch {
		case errors.Is(err, improve.ErrDraftUnreadable):
			fmt.Fprintf(d.out, "not drafted: %s\n    %v\n", checkLine(ep.Prompt, 70), err)
			tally.refused++
			continue
		case err != nil:
			return tally, err
		case !draft.SelfContained:
			fmt.Fprintf(d.out, "not drafted: %s\n    it does not stand on its own: %s\n", checkLine(ep.Prompt, 70), cmp.Or(draft.WhyNot, "no reason given"))
			tally.refused++
			if err := noteUnfit(d.dataDir, checkID(ep), draft.WhyNot); err != nil {
				return tally, err
			}
			continue
		}
		t := ownTask(ep.Prompt, ep.Timestamp, ep.SourceRunID, originDraft)
		t.Expected.Points = draft.Points
		if err := writeCheck(d.dataDir, checksProposed, t); err != nil {
			return tally, err
		}
		tally.drafted++
		fmt.Fprintf(d.out, "drafted %s, %d points: %s\n", t.ID, len(draft.Points), checkLine(ep.Prompt, 70))
	}
	return tally, nil
}

func checkID(ep *episodic.Episode) string {
	return checkIDFor(ep.Prompt, ep.Timestamp)
}

func checkIDFor(request string, at time.Time) string {
	return "own-" + at.UTC().Format("20060102") + "-" + improve.RequestHash(request)
}

func checkLine(prompt string, n int) string {
	line, _, _ := strings.Cut(strings.TrimSpace(prompt), "\n")
	return cut(strings.TrimSpace(line), n)
}

func checkFile(dataDir, folder, id string) string {
	return filepath.Join(checksDir(dataDir, folder), id+".yaml")
}

func draftedIn(dataDir, id string) (string, error) {
	for _, folder := range checkFolders {
		_, err := os.Lstat(checkFile(dataDir, folder, id))
		if err == nil {
			return folder, nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
	}
	return "", nil
}

func ownTask(request string, at time.Time, run, origin string) *eval.Task {
	return &eval.Task{
		ID: checkIDFor(request, at), Category: "own", Subset: eval.SubsetOwn, Mode: eval.ModeLive,
		Description: checkLine(request, 100), Prompt: request, Source: run, Origin: origin,
	}
}

func writeCheck(dataDir, folder string, t *eval.Task) error {
	data, err := yaml.Marshal(t)
	if err != nil {
		return err
	}
	path := checkFile(dataDir, folder, t.ID)
	back, err := eval.LoadOwnTask(data, path)
	if err != nil {
		return fmt.Errorf("%w: %w", errCheckUnusable, err)
	}
	if back.Prompt != t.Prompt || !slices.Equal(back.Expected.Points, t.Expected.Points) {
		return fmt.Errorf("%w: %s reads back changed", errCheckUnusable, t.ID)
	}
	if err := fsperm.MkdirAll(filepath.Dir(path)); err != nil {
		return err
	}
	return fsperm.Replace(path, data)
}

func findCheck(dataDir, id string, folders ...string) (*eval.Task, string, error) {
	var unreadable []error
	for _, folder := range folders {
		tasks, bad := eval.LoadOwnTasks(checksDir(dataDir, folder))
		for _, t := range tasks {
			if t.ID == id {
				return t, folder, nil
			}
		}
		unreadable = append(unreadable, bad...)
	}
	return nil, "", errors.Join(append([]error{fmt.Errorf("there is no check %q in %s", id, strings.Join(folders, " or "))}, unreadable...)...)
}

func shiftCheck(dataDir, id, to string, from ...string) (*eval.Task, error) {
	t, _, err := findCheck(dataDir, id, from...)
	if err != nil {
		return nil, err
	}
	dst := checkFile(dataDir, to, t.ID)
	if _, err := os.Lstat(dst); err == nil {
		return nil, fmt.Errorf("%s is already there", dst)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if err := fsperm.MkdirAll(filepath.Dir(dst)); err != nil {
		return nil, err
	}
	return t, moveCheckFiles(t, dst)
}

func moveCheck(w io.Writer, dataDir, id, to string, from ...string) error {
	t, err := shiftCheck(dataDir, id, to, from...)
	if err != nil {
		return err
	}
	if to == checksOwn {
		fmt.Fprintf(w, "accepted %s: it runs with `tenant eval --subset own` and when a skill is measured\n", t.ID)
		if t.Origin == originIntake {
			return retireIntake(w, dataDir, t.ID)
		}
		return nil
	}
	fmt.Fprintf(w, "dismissed %s\n", t.ID)
	return nil
}

func moveCheckFiles(t *eval.Task, dst string) error {
	from := t.WorkDir()
	if from == "" {
		return os.Rename(t.FilePath, dst)
	}
	to := filepath.Join(filepath.Dir(dst), t.Work.Files)
	if _, err := os.Lstat(to); err == nil {
		return fmt.Errorf("%s is already there", to)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.Rename(from, to); err != nil {
		return err
	}
	if err := os.Rename(t.FilePath, dst); err != nil {
		return errors.Join(err, os.Rename(to, from))
	}
	return nil
}

func showCheck(w io.Writer, dataDir, id string) error {
	t, folder, err := findCheck(dataDir, id, checksProposed, checksOwn)
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "%s (%s)\n", t.ID, checkState(folder))
	if t.Work != nil {
		fmt.Fprintf(w, "work, source files: %s\n", cmp.Or(t.WorkDir(), "none"))
	}
	fmt.Fprintf(w, "\n%s\n\n", t.Prompt)
	for i, p := range t.Expected.Points {
		fmt.Fprintf(w, "%2d. %s\n", i+1, p)
	}
	if t.ByComparison() {
		fmt.Fprintln(w, howGraded(t))
	}
	return nil
}

func howGraded(t *eval.Task) string {
	switch {
	case t.WholeHeldBack():
		return byComparison + ", held back"
	case t.ByComparison():
		return byComparison
	}
	return fmt.Sprintf("%d points", len(t.Expected.Points))
}

func checkState(folder string) string {
	if folder == checksOwn {
		return "live"
	}
	return folder
}

func listChecks(w io.Writer, dataDir string) {
	n := 0
	for _, folder := range []string{checksProposed, checksOwn} {
		tasks, bad := eval.LoadOwnTasks(checksDir(dataDir, folder))
		for _, t := range tasks {
			kind := ""
			if t.Work != nil {
				kind = "work, source files: " + cmp.Or(t.WorkDir(), "none") + "  "
			}
			fmt.Fprintf(w, "%-8s  %-24s  %9s  %s%s\n", checkState(folder), t.ID, howGraded(t), kind, checkLine(t.Prompt, 70))
		}
		for _, b := range bad {
			fmt.Fprintf(w, "%-8s  cannot be used: %v\n", checkState(folder), b)
		}
		n += len(tasks) + len(bad)
	}
	if n == 0 {
		fmt.Fprintln(w, "no checks of your own yet: tenant improve check draft --marked drafts them from the turns you marked good")
	}
}
