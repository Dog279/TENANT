package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"tenant/internal/agent"
	"tenant/internal/dashboard"
	"tenant/internal/datalock"
	"tenant/internal/eval"
	"tenant/internal/fsperm"
	"tenant/internal/memory/archive"
	"tenant/internal/memory/cosine"
	"tenant/internal/memory/skills"
	"tenant/internal/memory/soul"
	"tenant/internal/model"
)

const (
	evalSkillAgent      = "eval"
	skillEffectChecks   = 12
	skillEffectRuns     = 3
	skillEffectsFile    = "skill-effects.jsonl"
	skillEffectRunsFile = "skill-effect-runs.jsonl"
	skillEffectTimeout  = 3 * time.Hour
	effectLineMax       = 8 << 20
	effectRunsKept      = 400
	effectRunsBytes     = 64 << 20
	effectsKept         = 400
	effectsBytes        = 8 << 20
	effectWhyChars      = 300
)

type evalSkills struct{ st *skills.Store }

func (e evalSkills) RetrieveSkills(ctx context.Context, emb []float32, k int) ([]agent.SkillCard, error) {
	return skillRetriever{st: e.st, agentID: evalSkillAgent}.RetrieveSkills(ctx, emb, k)
}

func (e evalSkills) Tools() []model.ToolSpec { return []model.ToolSpec{skillReadSpec()} }

func (e evalSkills) Dispatch(ctx context.Context, call model.ToolCall) (string, bool, error) {
	return skillTool{st: e.st, agentID: evalSkillAgent}.readSkill(ctx, call)
}

func evalSkillSource(t *eval.Task, set *skills.Store) agent.SkillRetriever {
	if set == nil {
		return taskSkills(t)
	}
	return evalSkills{st: set}
}

func openEvalTaskWith(ctx context.Context, set *skills.Store, agentID string, t *eval.Task, surface evalToolSurface, emb model.Embedder, embedderID string, arc *archive.Reader) (*evalTask, error) {
	tr, err := openEvalTask(ctx, agentID, t, surface, emb, embedderID, arc)
	if err != nil || set == nil {
		return tr, err
	}
	ov := newEvalOverlay(tr.tools, evalSkills{st: set})
	tr.tools, tr.disp = ov, ov
	return tr, nil
}

type skillEffect struct {
	Skill          string   `json:"skill"`
	Digest         string   `json:"digest"`
	TS             string   `json:"ts"`
	Without        float64  `json:"without"`
	With           float64  `json:"with"`
	Delta          float64  `json:"delta"`
	Gain           float64  `json:"gain,omitempty"`
	GainHidden     float64  `json:"gain_held_back,omitempty"`
	Compared       int      `json:"compared"`
	ComparedHidden int      `json:"compared_held_back,omitempty"`
	Runs           int      `json:"runs,omitempty"`
	Better         []string `json:"better,omitempty"`
	Worse          []string `json:"worse,omitempty"`
	Refused        string   `json:"refused,omitempty"`
}

type effectRunLine struct {
	TS     string            `json:"ts"`
	Skill  string            `json:"skill"`
	Digest string            `json:"digest"`
	Side   string            `json:"side"`
	N      int               `json:"n"`
	Checks []eval.TaskResult `json:"checks"`
}

func effectRunKey(side string, n int) string { return side + "/" + strconv.Itoa(n) }

func readEffectRuns(artifactDir, skill, digest string) map[string]*eval.Report {
	out := map[string]*eval.Report{}
	if artifactDir == "" {
		return out
	}
	f, err := os.Open(filepath.Join(artifactDir, skillEffectRunsFile))
	if err != nil {
		return out
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), effectLineMax)
	for sc.Scan() {
		var l effectRunLine
		if json.Unmarshal(sc.Bytes(), &l) != nil || l.Skill != skill || l.Digest != digest {
			continue
		}
		if rep := (&eval.Report{Results: l.Checks}); len(ungradedChecks(rep)) == 0 {
			out[effectRunKey(l.Side, l.N)] = rep
		}
	}
	return out
}

func saveEffectRun(artifactDir string, l effectRunLine, rep *eval.Report) error {
	if artifactDir == "" || len(ungradedChecks(rep)) > 0 {
		return nil
	}
	for _, r := range rep.Results {
		points := make([]eval.PointResult, len(r.Points))
		for i, p := range r.Points {
			points[i].Passed, points[i].Hidden = p.Passed, p.Hidden
			if !p.Passed && !p.Hidden {
				points[i].Why = cut(oneLineStr(p.Why), effectWhyChars)
			}
		}
		l.Checks = append(l.Checks, eval.TaskResult{TaskID: r.TaskID, Passed: r.Passed, Score: r.Score, Skipped: r.Skipped, Points: points, Kept: r.Kept, Compared: r.Compared})
	}
	l.TS = time.Now().UTC().Format(time.RFC3339)
	return appendArtifactLine(artifactDir, skillEffectRunsFile, l)
}

func runEffectOnce(ctx context.Context, run skillEffectRun, set *skills.Store, only map[string]bool) (*eval.Report, error) {
	rep, err := run(ctx, set, only)
	if err != nil && ctx.Err() == nil {
		rep, err = run(ctx, set, only)
	} else if err == nil && ctx.Err() == nil {
		if again := ungradedChecks(rep); len(again) > 0 {
			var second *eval.Report
			if second, err = run(ctx, set, again); err == nil {
				replaceResults(rep, second)
			}
		}
	}
	if err == nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return rep, err
}

func ungradedChecks(rep *eval.Report) map[string]bool {
	out := map[string]bool{}
	for _, r := range rep.Results {
		if r.Ungraded {
			out[r.TaskID] = true
		}
	}
	return out
}

func replaceResults(rep, with *eval.Report) {
	for _, r := range with.Results {
		if i := slices.IndexFunc(rep.Results, func(old eval.TaskResult) bool { return old.TaskID == r.TaskID }); i >= 0 {
			rep.Results[i] = r
		}
	}
}

func (e skillEffect) Line() string {
	if e.Refused != "" {
		return e.Skill + ": not checked, " + e.Refused
	}
	list := func(ids []string) string {
		if len(ids) == 0 {
			return "none"
		}
		return strings.Join(ids, ", ")
	}
	times := "once"
	if e.Runs > 1 {
		times = fmt.Sprintf("%d times", e.Runs)
	}
	gains := fmt.Sprintf("%+.1f checks passed a run over %d checks", e.Gain, e.Compared)
	if e.ComparedHidden > 0 {
		gains = fmt.Sprintf("%+.1f checks a run on %d shown, %+.1f on %d held back", e.Gain, e.Compared, e.GainHidden, e.ComparedHidden)
	}
	return fmt.Sprintf("%s: %+.1f points and %s, each side run %s (with it %.1f, without it %.1f); better: %s; worse: %s",
		e.Skill, e.Delta, gains, times, e.With, e.Without, list(e.Better), list(e.Worse))
}

type checkTally struct {
	runs, passed int
	score        float64
	hidden       bool
}

func tallyChecks(reports []*eval.Report) map[string]checkTally {
	out := map[string]checkTally{}
	for _, rep := range reports {
		for _, r := range rep.Results {
			if r.Skipped || r.Ungraded || r.Compared {
				continue
			}
			if len(r.Points) == 0 {
				addTally(out, r.TaskID, r.Passed, false, r.Score)
			}
			for i, p := range r.Points {
				score := 0.0
				if p.Passed {
					score = 100
				}
				addTally(out, fmt.Sprintf("%s#%d", r.TaskID, i+1), p.Passed, p.Hidden, score)
			}
		}
	}
	return out
}

func addTally(tallies map[string]checkTally, id string, passed, hidden bool, score float64) {
	t := tallies[id]
	t.runs++
	t.score += score
	t.hidden = t.hidden || hidden
	if passed {
		t.passed++
	}
	tallies[id] = t
}

func skillDigest(sk *skills.Skill) string {
	sum := sha256.Sum256([]byte(sk.Name + "\x00" + sk.Description + "\x00" + sk.Recipe))
	return hex.EncodeToString(sum[:6])
}

func compareSkillRuns(without, with []*eval.Report) skillEffect {
	a, b := tallyChecks(without), tallyChecks(with)
	ids := make([]string, 0, len(b))
	for id := range b {
		if _, ok := a[id]; ok {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	e := skillEffect{Runs: len(with)}
	for _, id := range ids {
		ta, tb := a[id], b[id]
		e.Without += ta.score / float64(ta.runs)
		e.With += tb.score / float64(tb.runs)
		moved := float64(tb.passed)/float64(tb.runs) - float64(ta.passed)/float64(ta.runs)
		if ta.hidden || tb.hidden {
			e.GainHidden += moved
			e.ComparedHidden++
		} else {
			e.Gain += moved
			e.Compared++
		}
		switch {
		case moved > 0.5:
			e.Better = append(e.Better, id)
		case moved < -0.5:
			e.Worse = append(e.Worse, id)
		}
	}
	e.Gain, e.GainHidden = roundGain(e.Gain), roundGain(e.GainHidden)
	if len(ids) > 0 {
		e.Without /= float64(len(ids))
		e.With /= float64(len(ids))
		e.Delta = e.With - e.Without
	}
	return e
}

func roundGain(sum float64) float64 { return math.Round(sum*1e6) / 1e6 }

func skillSets(ctx context.Context, st *skills.Store, agentID, name string) (without, with *skills.Store, target *skills.Skill, err error) {
	all, err := st.List(ctx, skills.ListFilter{AgentID: agentID, IncludeDisabled: true})
	if err != nil {
		return nil, nil, nil, err
	}
	if without, err = skills.Open(":memory:"); err != nil {
		return nil, nil, nil, err
	}
	if with, err = skills.Open(":memory:"); err != nil {
		_ = without.Close()
		return nil, nil, nil, err
	}
	for _, sk := range all {
		switch {
		case sk.Name == name && sk.Status != skills.StatusTombstoned:
			target = sk
			err = copySkill(ctx, sk, evalSkillAgent, with)
		case sk.Status == skills.StatusLive && sk.Enabled && sk.Trust == skills.TrustTrusted:
			err = copySkill(ctx, sk, evalSkillAgent, without, with)
		}
		if err != nil {
			break
		}
	}
	if err == nil && target == nil {
		err = fmt.Errorf("there is no skill named %q", name)
	}
	if err != nil {
		_ = without.Close()
		_ = with.Close()
		return nil, nil, nil, err
	}
	return without, with, target, nil
}

func copySkill(ctx context.Context, sk *skills.Skill, agentID string, into ...*skills.Store) error {
	for _, st := range into {
		if _, err := st.UpsertWithSource(ctx, &skills.Skill{
			AgentID: agentID, Name: sk.Name, Description: sk.Description, Recipe: sk.Recipe,
			Status: skills.StatusLive, Enabled: true, Trust: skills.TrustTrusted,
			EmbedderID: sk.EmbedderID, Embedding: sk.Embedding,
		}, "effect"); err != nil {
			return err
		}
	}
	return nil
}

func skillEffectTasks(ctx context.Context, dataDir string, emb model.Embedder, skill []float32, limit int) []string {
	tasks, err := skillCheckPool(dataDir)
	if err != nil {
		return nil
	}
	tasks = slices.DeleteFunc(tasks, (*eval.Task).ByComparison)
	if emb != nil && len(skill) > 0 {
		prompts := make([]string, len(tasks))
		for i, t := range tasks {
			prompts[i] = t.Prompt
		}
		if vecs, err := emb.Embed(ctx, prompts); err == nil && len(vecs) == len(tasks) {
			near := map[string]float64{}
			for i, t := range tasks {
				near[t.ID] = cosine.Similarity(vecs[i], skill)
			}
			slices.SortStableFunc(tasks, func(a, b *eval.Task) int {
				switch {
				case near[a.ID] > near[b.ID]:
					return -1
				case near[a.ID] < near[b.ID]:
					return 1
				}
				return 0
			})
		}
	}
	if limit > 0 && len(tasks) > limit {
		tasks = tasks[:limit]
	}
	ids := make([]string, len(tasks))
	for i, t := range tasks {
		ids[i] = t.ID
	}
	return ids
}

type skillEffectRun func(ctx context.Context, set *skills.Store, only map[string]bool) (*eval.Report, error)

func measureSkillEffect(ctx context.Context, artifactDir string, st *skills.Store, agentID, name string, runs int, pick func(*skills.Skill) []string, setup effectSetup, run skillEffectRun) (skillEffect, error) {
	without, with, target, err := skillSets(ctx, st, agentID, name)
	if err != nil {
		return skillEffect{}, err
	}
	defer without.Close()
	defer with.Close()
	only := map[string]bool{}
	for _, id := range pick(target) {
		only[id] = true
	}
	if len(only) == 0 {
		return skillEffect{}, fmt.Errorf("there are no checks to run")
	}
	list, err := trustedSkills(ctx, with, evalSkillAgent)
	if err != nil {
		return skillEffect{}, err
	}
	digest, err := setup(ctx, only, list)
	if err != nil {
		return skillEffect{}, err
	}
	same := func() error {
		now, err := setup(ctx, only, list)
		if err == nil && now != digest {
			err = errSetupChanged
		}
		return err
	}
	done := readEffectRuns(artifactDir, target.Name, digest)
	sides := []struct {
		name string
		set  *skills.Store
	}{{"without", without}, {"with", with}}
	reports := map[string][]*eval.Report{}
	for n := range max(runs, 1) {
		for _, side := range sides {
			rep := done[effectRunKey(side.name, n)]
			if rep == nil {
				if rep, err = runUnchanged(same, func() (*eval.Report, error) { return runEffectOnce(ctx, run, side.set, only) }); err != nil {
					return skillEffect{}, fmt.Errorf("the checks %s the skill: %w", side.name, err)
				}
				if err := saveEffectRun(artifactDir, effectRunLine{Skill: target.Name, Digest: digest, Side: side.name, N: n}, rep); err != nil {
					return skillEffect{}, err
				}
			}
			reports[side.name] = append(reports[side.name], rep)
		}
	}
	e := compareSkillRuns(reports["without"], reports["with"])
	e.Skill, e.Digest, e.TS = target.Name, skillDigest(target), time.Now().UTC().Format(time.RFC3339)
	if e.Compared+e.ComparedHidden == 0 {
		return e, fmt.Errorf("no check was graded in both runs, so there is nothing to compare")
	}
	return e, nil
}

func runUnchanged(same func() error, run func() (*eval.Report, error)) (*eval.Report, error) {
	if err := same(); err != nil {
		return nil, err
	}
	rep, err := run()
	if changed := same(); err == nil || errors.Is(changed, errSetupChanged) {
		err = changed
	}
	return rep, err
}

func appendSkillEffect(artifactDir string, e skillEffect) error {
	return appendArtifactLine(artifactDir, skillEffectsFile, e)
}

func appendArtifactLine(artifactDir, file string, v any) error {
	if err := fsperm.MkdirAll(artifactDir); err != nil {
		return err
	}
	line, err := json.Marshal(v)
	if err != nil {
		return err
	}
	path := filepath.Join(artifactDir, file)
	lock, err := datalock.File(path, true)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Release() }()
	f, err := fsperm.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY)
	if err != nil {
		return err
	}
	_, err = f.Write(append(line, '\n'))
	if err := errors.Join(err, f.Close()); err != nil {
		return err
	}
	if file == skillEffectsFile {
		return trimArtifact(path, effectsKept, effectsBytes)
	}
	return trimArtifact(path, effectRunsKept, effectRunsBytes)
}

func trimArtifact(path string, most, size int) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var kept [][]byte
	seen, lines := map[string]bool{}, bytes.SplitAfter(data, []byte("\n"))
	for _, line := range slices.Backward(lines) {
		key := artifactKey(line)
		if key == "" || seen[key] {
			continue
		}
		if size -= len(line); size < 0 || len(kept) == most {
			break
		}
		seen[key] = true
		kept = append(kept, line)
	}
	if len(kept) == len(lines)-1 {
		return nil
	}
	slices.Reverse(kept)
	return fsperm.Replace(path, bytes.Join(kept, nil))
}

func artifactKey(line []byte) string {
	var l struct {
		Skill, Digest, Side string
		N                   *int
	}
	if json.Unmarshal(line, &l) != nil {
		return ""
	}
	if l.N == nil {
		return l.Skill
	}
	return strings.Join([]string{l.Skill, l.Digest, effectRunKey(l.Side, *l.N)}, "\x00")
}

func readSkillEffects(artifactDir string) map[string]skillEffect {
	out := map[string]skillEffect{}
	f, err := os.Open(filepath.Join(artifactDir, skillEffectsFile))
	if err != nil {
		return out
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for sc.Scan() {
		var e skillEffect
		if json.Unmarshal(sc.Bytes(), &e) == nil && e.Skill != "" {
			out[e.Skill] = e
		}
	}
	return out
}

func skillEffectRunner(c *commonFlags, pf *pluginFlags, sl *soul.Soul, progress *evalProgress) skillEffectRun {
	return func(ctx context.Context, set *skills.Store, only map[string]bool) (*eval.Report, error) {
		return runEvalToReportWithSoul(ctx, c, pf, eval.SubsetFitness, qualityOpts{skills: set, only: only, taskTimeout: 10 * time.Minute}, sl, nil, progress)
	}
}

func skillEffectPicker(ctx context.Context, c *commonFlags, limit int) func(*skills.Skill) []string {
	return func(target *skills.Skill) []string {
		var emb model.Embedder
		if router, err := buildRouter(c, newLogger()); err == nil {
			emb, _, _ = router.EmbedderForRole(ctx, model.RoleEmbedder)
		}
		return skillEffectTasks(ctx, c.dataDir, emb, target.Embedding, limit)
	}
}

type skillEffects struct {
	c    *commonFlags
	pf   *pluginFlags
	st   *skills.Store
	prog *evalProgress
	base context.Context

	mu      sync.Mutex
	running string
	failed  map[string]string
}

func (m *skillEffects) views() map[string]dashboard.SkillEffectView {
	if m == nil || m.st == nil {
		return nil
	}
	out := map[string]dashboard.SkillEffectView{}
	current := map[string]string{}
	if list, err := m.st.List(context.Background(), skills.ListFilter{AgentID: m.c.agent, IncludeDisabled: true}); err == nil {
		for _, sk := range list {
			current[sk.Name] = skillDigest(sk)
		}
	}
	for name, e := range readSkillEffects(filepath.Join(m.c.dataDir, "eval-artifacts")) {
		if current[name] != e.Digest {
			continue
		}
		if e.Refused != "" {
			out[name] = dashboard.SkillEffectView{Failed: "Not checked: " + e.Refused + "."}
			continue
		}
		v := dashboard.SkillEffectView{Measured: true, Delta: e.Delta, Gain: e.Gain, GainHeldBack: e.GainHidden, Compared: e.Compared + e.ComparedHidden, HeldBack: e.ComparedHidden,
			Runs: max(e.Runs, 1), Better: e.Better, Worse: e.Worse, When: e.TS}
		if ts, err := time.Parse(time.RFC3339, e.TS); err == nil {
			v.When = ts.Local().Format("2006-01-02 15:04")
		}
		out[name] = v
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for name, why := range m.failed {
		v := out[name]
		v.Failed = why
		out[name] = v
	}
	if m.running != "" {
		v := out[m.running]
		v.Running = true
		out[m.running] = v
	}
	return out
}

func (m *skillEffects) measure(name string) (string, error) {
	if m == nil || m.st == nil {
		return "", dashboard.PlainError("Skill measurements aren't available on this Tenant.")
	}
	if running, _, _, _, _ := m.prog.view(); running {
		return "", dashboard.PlainError("A quality check is running. Measure the skill when it has finished.")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.running != "" {
		return "", dashboard.PlainError("Already measuring " + m.running + ".")
	}
	m.running = name
	delete(m.failed, name)
	go m.run(name)
	return "Measuring " + name + ": the checks run with it and without it.", nil
}

func (m *skillEffects) run(name string) {
	ctx, cancel := context.WithTimeout(m.base, skillEffectTimeout)
	defer cancel()
	dir := filepath.Join(m.c.dataDir, "eval-artifacts")
	e, err := measureSkillEffect(ctx, dir, m.st, m.c.agent, name, skillEffectRuns, skillEffectPicker(ctx, m.c, skillEffectChecks), skillEffectSetup(m.c), skillEffectRunner(m.c, m.pf, nil, m.prog))
	if err == nil {
		err = appendSkillEffect(dir, e)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.running = ""
	if err != nil {
		if m.failed == nil {
			m.failed = map[string]string{}
		}
		m.failed[name] = err.Error()
	}
}
