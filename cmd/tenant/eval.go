package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"tenant/internal/agent"
	"tenant/internal/eval"
	"tenant/internal/eval/compaction"
	"tenant/internal/fsperm"
	"tenant/internal/logs"
	"tenant/internal/memory/archive"
	"tenant/internal/memory/compress"
	"tenant/internal/memory/episodic"
	"tenant/internal/memory/semantic"
	"tenant/internal/memory/skills"
	"tenant/internal/memory/soul"
	"tenant/internal/memory/working"
	"tenant/internal/model"
	"tenant/internal/plugins/wiki"
	"tenant/internal/route"
	"tenant/internal/runtrace"
	"tenant/internal/script"
)

func cmdEval(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("eval", flag.ContinueOnError)
	c := bindCommon(fs)
	pf := bindPluginFlags(fs)
	var (
		subset         string
		jsonOut        bool
		quiet          bool
		listOnly       bool
		compactionMode bool
		baselineWrite  string
		baselineCheck  string
		baselineFrom   string
		trend          bool
		trendN         int
		appendTrend    bool
		baselineDiff   bool
		jOpts          qualityOpts
	)
	fs.StringVar(&subset, "subset", "smoke", "task subset to run: smoke | fitness | ui | full | vision | tool-loop | own")
	fs.IntVar(&jOpts.concurrency, "concurrency", 1, "live mode: run up to N tasks at once (>1 parallelizes; web/Chrome tasks auto-serialize). 1 = sequential (TEN-221)")
	fs.StringVar(&jOpts.out, "out", "", "also write the JSON report to this file, rewritten as each task finishes, so a stopped run keeps the tasks that finished and how long each took")
	fs.DurationVar(&jOpts.taskTimeout, "task-timeout", 10*time.Minute, "live mode: max wall-time per task before it's failed (0 = unlimited). Bounds a runaway on a flaky endpoint (TEN-222)")
	fs.BoolVar(&jsonOut, "json", false, "emit JSON report to stdout instead of the terminal table")
	fs.BoolVar(&quiet, "quiet", false, "print only the one-line summary")
	fs.BoolVar(&listOnly, "list", false, "list tasks in the subset and exit (no run)")
	fs.BoolVar(&compactionMode, "compaction", false, "score the context-compaction compressor's fidelity (needle/continuation/drift) vs the configured model — TEN-99 baseline; ignores --subset")
	fs.BoolVar(&jOpts.gateOnly, "gate-only", false, "live mode: skip the Quality model, score on the deterministic gate only (answer QUALITY is not graded)")
	bindQualityModel(fs, &jOpts)
	fs.StringVar(&baselineWrite, "baseline-write", "", "after the run, write a baseline snapshot (per-task scores) to this path")
	fs.StringVar(&baselineFrom, "baseline-from", "", "build the regression baseline from an EXISTING run artifact (eval-*.json) - no run needed; writes <data>/eval-artifacts/baseline.<subset>.json and arms the nightly gate without a fresh 3h eval")
	fs.StringVar(&baselineCheck, "baseline-check", "", "after the run, compare to the baseline at this path (paired-bootstrap 95% CI; non-zero exit on regression)")
	fs.BoolVar(&trend, "trend", false, "print the nightly-eval trend log (offline; no run) and exit")
	fs.IntVar(&trendN, "trend-n", 20, "with --trend: how many recent entries to show")
	fs.BoolVar(&appendTrend, "append-trend", false, "after the run, write a report artifact under <data>/eval-artifacts and append a trend line (same shape as the nightly job; baseline = --baseline-check path, else <data>/eval-artifacts/baseline.<subset>.json). Also advances the nightly schedule's clock — a manual morning run stands the auto-fire down (TEN-196)")
	fs.BoolVar(&baselineDiff, "baseline-diff", false, "print the per-task movers diff between the newest artifact and its baseline (offline; no run) and exit — improved/declined tables with failure autopsy (TEN-198). Baseline = --baseline-check path, else <data>/eval-artifacts/baseline.<subset>.json")
	fs.Usage = func() {
		fmt.Fprintln(fs.Output(), "tenant eval — run the eval harness against the current build")
		fmt.Fprintln(fs.Output())
		fmt.Fprintln(fs.Output(), "Usage: tenant eval [flags]")
		fmt.Fprintln(fs.Output())
		fmt.Fprintln(fs.Output(), "Flags:")
		fs.PrintDefaults()
		fmt.Fprintln(fs.Output())
		fmt.Fprintln(fs.Output(), "smoke   — fixture tasks; no model/tools/judge needed (~10s).")
		fmt.Fprintln(fs.Output(), "fitness — live tasks vs a fresh agent + cloud judge (pass plugin flags + --quality-model).")
		fmt.Fprintln(fs.Output(), "See tasks/eval-harness-plan-v1.md and docs/EVAL.md.")
	}
	if err := fs.Parse(args); err != nil {
		return err
	}

	if compactionMode {
		return runCompactionEval(ctx, c, jsonOut)
	}

	if trend {
		return runEvalTrend(c, trendN)
	}

	if baselineFrom != "" {
		if derr := c.resolveDirs(); derr != nil {
			return derr
		}
		return baselineFromArtifact(baselineFrom, filepath.Join(c.dataDir, "eval-artifacts"), os.Stdout)
	}

	if baselineDiff {
		if derr := c.resolveDirs(); derr != nil {
			return derr
		}
		out, derr := renderBaselineDiff(baselineCheck, filepath.Join(c.dataDir, "eval-artifacts"))
		if derr != nil {
			return derr
		}
		fmt.Fprintln(os.Stdout, out)
		return nil
	}

	sub := eval.Subset(subset)
	if !sub.IsValid() {
		return fmt.Errorf("invalid subset %q: want smoke | fitness | ui | full | vision | tool-loop | own", sub)
	}

	if listOnly {
		h, err := loadSubsetHarness(c, sub)
		if err != nil {
			return fmt.Errorf("load harness: %w", err)
		}
		listTasks(os.Stdout, h, sub)
		return nil
	}

	rep, err := runEvalToReport(ctx, c, pf, sub, jOpts, nil, nil)
	if err != nil {
		return fmt.Errorf("eval run: %w", err)
	}

	switch {
	case jsonOut:
		return eval.WriteJSON(os.Stdout, rep)
	case quiet:
		ag := rep.Aggregates
		fmt.Fprintf(os.Stdout, "eval %s · overall %.1f · passed %d/%d · %dms\n", rep.Subset, ag.Overall, ag.PassCount, ag.PassCount+ag.FailCount, ag.TotalElapsed)
	default:
		eval.WriteTerminal(os.Stdout, rep)
	}

	if appendTrend {
		if derr := c.resolveDirs(); derr != nil {
			return derr
		}
		artifactDir := filepath.Join(c.dataDir, "eval-artifacts")
		bp := baselineCheck
		if bp == "" {
			bp = resolveBaselinePath(filepath.Join(c.dataDir, "eval-artifacts"), string(sub))
		}
		artifact := writeEvalArtifact(ctx, artifactDir, rep)
		appendEvalTrend(ctx, artifactDir, trendEntryFor(ctx, rep, bp, artifact))
		fmt.Fprintf(os.Stderr, "eval: trend line appended → %s\n", evalTrendPath(artifactDir))
	}

	if err := handleBaseline(rep, baselineWrite, baselineCheck, jOpts.model); err != nil {
		return err
	}

	if !eval.AllPassed(rep) {
		return fmt.Errorf("eval failed: %d of %d tasks did not pass",
			rep.Aggregates.FailCount,
			rep.Aggregates.PassCount+rep.Aggregates.FailCount)
	}
	return nil
}

func bindQualityModel(fs *flag.FlagSet, jOpts *qualityOpts) {
	fs.StringVar(&jOpts.model, "quality-model", "", "the Quality model for this run: which model grades eval answers (default: the planner / main-agent model, or the saved /eval model choice). A cloud model here needs the key env var below.")
	fs.StringVar(&jOpts.kind, "quality-kind", "", "the Quality model's provider kind: anthropic|openai|zai|grok|… (default anthropic). Selects the backend + default endpoint/key-env. (TEN-91)")
	fs.StringVar(&jOpts.endpoint, "quality-endpoint", "", "the Quality model's API endpoint (default: the provider's, e.g. https://api.anthropic.com)")
	fs.StringVar(&jOpts.keyEnv, "quality-key-env", "ANTHROPIC_API_KEY", "env var holding the Quality model's API key (never stored or printed)")
}

func handleBaseline(rep *eval.Report, writePath, checkPath, judgeProfile string) error {
	if writePath != "" {
		b := eval.NewBaseline(rep, time.Now().UTC().Format(time.RFC3339), judgeProfile, "")
		f, err := os.Create(writePath)
		if err != nil {
			return fmt.Errorf("eval: create baseline %s: %w", writePath, err)
		}
		err = b.WriteJSON(f)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return fmt.Errorf("eval: write baseline: %w", err)
		}
		fmt.Fprintf(os.Stderr, "eval: wrote baseline (%d tasks, overall %.1f) → %s\n",
			len(b.TaskScores), rep.Aggregates.Overall, writePath)
	}
	if checkPath != "" {
		data, err := os.ReadFile(checkPath)
		if err != nil {
			return fmt.Errorf("eval: read baseline %s: %w", checkPath, err)
		}
		base, err := eval.ReadBaseline(data)
		if err != nil {
			return err
		}
		rr := eval.CompareToBaseline(base, rep, eval.CompareOptions{})
		fmt.Fprintf(os.Stderr, "eval: baseline-check — paired %d, Δ %.2f, 95%% CI [%.2f, %.2f], regressed=%v\n",
			rr.PairedCount, rr.Delta, rr.CILow, rr.CIHigh, rr.Regressed)
		if len(rr.MissingIDs) > 0 || len(rr.NewIDs) > 0 {
			fmt.Fprintf(os.Stderr, "eval: baseline-check — %d task(s) only in baseline, %d new since\n",
				len(rr.MissingIDs), len(rr.NewIDs))
		}
		if rr.Regressed {
			return fmt.Errorf("eval: REGRESSION vs baseline — Δ %.2f, 95%% CI upper bound %.2f < 0", rr.Delta, rr.CIHigh)
		}
	}
	return nil
}

func runCompactionEval(ctx context.Context, c *commonFlags, jsonOut bool) error {
	if err := c.resolve(); err != nil {
		return err
	}
	log := newLogger()
	router, err := buildRouter(c, log)
	if err != nil {
		return fmt.Errorf("eval: build router: %w", err)
	}
	comp := &compress.Compressor{Router: router}
	count := compaction.EstimateTokens
	if llm, _, perr := router.LLMForRole(ctx, model.RolePlanner); perr == nil && llm != nil {
		count = func(s string) int {
			n, terr := llm.TokenCount(ctx, s)
			if terr != nil {
				return compaction.EstimateTokens(s)
			}
			return n
		}
	}
	rep, err := compaction.Evaluate(ctx, comp, count, compaction.Options{})
	if err != nil {
		return fmt.Errorf("eval: compaction: %w", err)
	}
	if jsonOut {
		return compaction.WriteJSON(os.Stdout, rep)
	}
	compaction.WriteTerminal(os.Stdout, rep)
	return nil
}

func runEvalToReport(ctx context.Context, c *commonFlags, pf *pluginFlags, sub eval.Subset, jOpts qualityOpts, events func(agent.Event), progress *evalProgress) (*eval.Report, error) {
	return runEvalToReportWithSoul(ctx, c, pf, sub, jOpts, nil, events, progress)
}

func runEvalToReportWithSoul(ctx context.Context, c *commonFlags, pf *pluginFlags, sub eval.Subset, jOpts qualityOpts, soulOverride *soul.Soul, events func(agent.Event), progress *evalProgress) (*eval.Report, error) {
	h, done, err := evalHarness(ctx, c, pf, sub, jOpts, soulOverride, events, progress)
	if err != nil {
		return nil, err
	}
	defer done()
	return h.Run(ctx, sub)
}

func checksCanRun(ctx context.Context, c *commonFlags, pf *pluginFlags, only map[string]bool) error {
	h, done, err := evalHarness(ctx, c, pf, eval.SubsetFitness, qualityOpts{only: only}, nil, nil, nil)
	if err != nil {
		return err
	}
	defer done()
	for _, t := range h.FilterSubset(eval.SubsetFitness) {
		why := h.SkipReason(t)
		if t.Work != nil && why == "" {
			if _, err := closedToWork(c); err != nil {
				why = err.Error()
			}
		}
		if why != "" {
			return fmt.Errorf("the check %s cannot be run: %s", t.ID, why)
		}
	}
	return nil
}

func evalHarness(ctx context.Context, live *commonFlags, pf *pluginFlags, sub eval.Subset, jOpts qualityOpts, soulOverride *soul.Soul, events func(agent.Event), progress *evalProgress) (*eval.Harness, func(), error) {
	own := *live
	c := &own
	h, err := loadSubsetHarness(c, sub)
	if err != nil {
		return nil, nil, fmt.Errorf("load harness: %w", err)
	}
	h.Concurrency = jOpts.concurrency
	h.TaskTimeout = jOpts.taskTimeout
	h.Partial = partialReportWriter(ctx, jOpts.out)
	h.Only = jOpts.only
	h.KeepAnswer = answerKeeper(c)
	if sub == eval.SubsetSmoke {
		return h, func() {}, nil
	}
	if lc, lerr := loadLaunchConfig(c.cfgDir); lerr == nil {
		jOpts = qualityForChecks(c, h.FilterSubset(sub), jOpts, lc)
		h.WorkRunner = workRunnerFor(c, lc, jOpts, soulOverride)
	}
	finish := func() {}
	if progress != nil {
		progress.begin()
		finish, h.Progress = progress.finish, progress.step
	}
	cleanup, err := wireLiveHarness(ctx, h, c, pf.clone(), sub, jOpts, soulOverride, events)
	if err != nil {
		finish()
		return nil, nil, err
	}
	return h, func() { cleanup(); finish() }, nil
}

type qualityOpts struct {
	gateOnly    bool
	model       string
	kind        string
	endpoint    string
	keyEnv      string
	concurrency int
	taskTimeout time.Duration
	out         string
	skills      *skills.Store
	only        map[string]bool
}

func partialReportWriter(ctx context.Context, path string) func(*eval.Report) {
	if path == "" {
		return nil
	}
	return func(rep *eval.Report) {
		var b bytes.Buffer
		err := eval.WriteJSON(&b, rep)
		if err == nil {
			err = fsperm.Replace(path, b.Bytes())
		}
		if err != nil {
			eval.NotSaved.Log(ctx, "record", "report", "path", path, "err", err)
		}
	}
}

func applyQualityConfig(jOpts qualityOpts, lc *launchConfig) qualityOpts {
	if jOpts.model != "" || lc == nil || lc.Improve.QualityModel == "" {
		return jOpts
	}
	ic := lc.Improve
	jOpts.model = ic.QualityModel
	jOpts.kind = ic.QualityModelKind
	jOpts.endpoint = ic.QualityModelEndpoint
	if ic.QualityModelKeyEnv != "" {
		jOpts.keyEnv = ic.QualityModelKeyEnv
	}
	return jOpts
}

func resolveJudgeKey(kind, flagKeyEnv string) (string, error) {
	pk, ok := providerKinds[kind]
	if !ok {
		return "", fmt.Errorf("unknown judge provider kind %q (known: %s)", kind, strings.Join(providerOrder, ", "))
	}
	keyEnv := pk.KeyEnv
	if flagKeyEnv != "" && flagKeyEnv != "ANTHROPIC_API_KEY" {
		keyEnv = flagKeyEnv
	}
	if keyEnv == "" {
		return "", nil
	}
	key := os.Getenv(keyEnv)
	if key == "" {
		return "", fmt.Errorf("judge %q (%s) needs an API key in $%s.\n"+
			"  set it (bash): export %s=\"<your key>\"   (PowerShell: $env:%s=\"<your key>\")\n"+
			"  or drop --quality-model to let the planner / main-agent model grade",
			kind, pk.Label, keyEnv, keyEnv, keyEnv)
	}
	return key, nil
}

func autoEnableEvalPlugins(pf *pluginFlags, c *commonFlags, explicitFlags map[string]bool) []string {
	var enabled []string
	for _, d := range plugins().All() {
		if d.Eval != nil && d.Eval(pf, c, explicitFlags) {
			enabled = append(enabled, d.ID)
		}
	}
	return enabled
}

func findFirstExisting(candidates ...string) string {
	for _, p := range candidates {
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			return p
		}
	}
	return ""
}

type evalToolSurface interface {
	agent.ToolRegistry
	agent.ToolDispatcher
}

func evalScriptTools(router *model.Router) bool {
	p, err := router.ForRole(model.RolePlanner)
	return err == nil && p.ScriptTools
}

func evalBaseSurface(mux *toolMux, trial bool) evalToolSurface {
	allow := func(sp model.ToolSpec) bool { return readCommsSafe(sp) && sp.Name != script.ToolName }
	if trial {
		evalNote("script_tools is on for the planner: tool_script is offered, and its scripts may call the fixture tools")
		allow = readCommsSafe
	}
	view, disp := restrictSurface(mux, mux, "quality evals", allow, nil)
	return &evalSurface{view, disp}
}

type evalSurface struct {
	*restrictedView
	*readCommsDispatcher
}

type evalOverlay struct {
	base  evalToolSurface
	over  overlayTools
	names map[string]model.ToolSpec
}

type overlayTools interface {
	Tools() []model.ToolSpec
	Dispatch(ctx context.Context, call model.ToolCall) (string, bool, error)
}

func newEvalOverlay(base evalToolSurface, over overlayTools) *evalOverlay {
	m := make(map[string]model.ToolSpec)
	for _, s := range over.Tools() {
		m[s.Name] = s
	}
	return &evalOverlay{base: base, over: over, names: m}
}

func (o *evalOverlay) Get(name string) (model.ToolSpec, bool) {
	if s, ok := o.names[name]; ok {
		return s, true
	}
	return o.base.Get(name)
}

func (o *evalOverlay) All() []model.ToolSpec { return o.merge(o.base.All()) }

func (o *evalOverlay) Search(ctx context.Context, emb []float32, k int) ([]model.ToolSpec, error) {
	specs, err := o.base.Search(ctx, emb, k)
	if err != nil {
		return nil, err
	}
	return o.merge(specs), nil
}

func (o *evalOverlay) CoreTools() []model.ToolSpec {
	core := coreToolsOf(o.base)
	for i, s := range core {
		if over, ok := o.names[s.Name]; ok {
			core[i] = over
		}
	}
	return core
}

func (o *evalOverlay) merge(specs []model.ToolSpec) []model.ToolSpec {
	out := make([]model.ToolSpec, 0, len(specs)+len(o.names))
	for _, s := range specs {
		if _, shadowed := o.names[s.Name]; !shadowed {
			out = append(out, s)
		}
	}
	return append(out, o.over.Tools()...)
}

func (o *evalOverlay) Refuses(ctx context.Context, call model.ToolCall) (string, bool) {
	if _, ok := o.names[call.Name]; ok {
		return agent.Refusal(ctx, o.over, call)
	}
	return agent.Refusal(ctx, o.base, call)
}

func (o *evalOverlay) Dispatch(ctx context.Context, call model.ToolCall) (string, bool, error) {
	if _, ok := o.names[call.Name]; ok {
		return o.over.Dispatch(ctx, call)
	}
	return o.base.Dispatch(ctx, call)
}

func buildInjectedWiki(ctx context.Context, docs []eval.InjectedWikiDoc, emb model.Embedder, embedderID string) (*wiki.Dispatcher, func(), error) {
	parent, err := os.MkdirTemp("", "tenant-eval-wiki-*")
	if err != nil {
		return nil, nil, err
	}
	cleanup := func() { _ = os.RemoveAll(parent) }
	wikiDir := filepath.Join(parent, "wiki")
	if err := os.MkdirAll(wikiDir, 0o755); err != nil {
		cleanup()
		return nil, nil, err
	}
	for _, d := range docs {
		p := filepath.Join(wikiDir, filepath.FromSlash(d.Path))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			cleanup()
			return nil, nil, err
		}
		if err := os.WriteFile(p, []byte(d.Content), 0o644); err != nil {
			cleanup()
			return nil, nil, err
		}
	}
	ix, err := wiki.New(wikiDir, filepath.Join(parent, "index.json"), embedderID, emb)
	if err != nil {
		cleanup()
		return nil, nil, err
	}
	if _, _, rerr := ix.Reindex(ctx); rerr != nil {
		cleanup()
		return nil, nil, fmt.Errorf("reindex injected wiki: %w", rerr)
	}
	return wiki.NewDispatcher(ix), cleanup, nil
}

type browserGate struct {
	base agent.ToolDispatcher
	mu   *sync.Mutex
	once sync.Once
	held atomic.Bool
}

func (g *browserGate) Dispatch(ctx context.Context, call model.ToolCall) (string, bool, error) {
	if strings.HasPrefix(call.Name, "web_") {
		g.once.Do(func() {
			g.mu.Lock()
			g.held.Store(true)
		})
	}
	return g.base.Dispatch(ctx, call)
}

func (g *browserGate) Refuses(ctx context.Context, call model.ToolCall) (string, bool) {
	return agent.Refusal(ctx, g.base, call)
}

func (g *browserGate) release() {
	if g.held.Load() {
		g.mu.Unlock()
		g.held.Store(false)
	}
}

func wireLiveHarness(ctx context.Context, h *eval.Harness, c *commonFlags, pf *pluginFlags, sub eval.Subset, jOpts qualityOpts, soulOverride *soul.Soul, events func(agent.Event)) (func(), error) {
	if err := c.readAgain(); err != nil {
		return nil, err
	}
	if cfg, err := resolveRouteConfig(c.lc); err != nil {
		return nil, fmt.Errorf("eval: resolve route classifier: %w", err)
	} else if routeBlockPresent(c.lc) && (cfg.Enabled || routeEndpointIsLoopback(cfg.Endpoint)) {
		h.RouteClassifier = route.NewSupra(cfg.Endpoint, cfg.Model, time.Duration(cfg.TimeoutMS)*time.Millisecond)
	}
	log := newLogger().With("source", "eval")
	router, err := evalRouter(c, log)
	if err != nil {
		return nil, err
	}
	if sub == eval.SubsetVision {
		pctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		router.ProbeVision(pctx, true)
		cancel()
	}
	autoEnabled := autoEnableEvalPlugins(pf, c, c.flagSet())
	if len(autoEnabled) > 0 {
		evalNote("auto-enabled plugins: %s", strings.Join(autoEnabled, ", "))
	}
	mux, _, closeTools, err := buildToolMux(ctx, c, router, pf, nil, log)
	if err != nil {
		return nil, fmt.Errorf("eval: build tools: %w", err)
	}
	surface, fixtures, closeTools, err := withToolLoopFixtures(ctx, sub, evalBaseSurface(mux, evalScriptTools(router)), closeTools)
	if err != nil {
		closeTools()
		return nil, fmt.Errorf("eval: tool-loop fixtures: %w", err)
	}
	avail := make(map[string]struct{})
	for _, spec := range surface.All() {
		avail[spec.Name] = struct{}{}
	}
	h.AvailableTools = avail
	sl := soulOverride
	if sl == nil {
		s, lerr := soul.Load(c.cfgDir, c.agent)
		if lerr != nil {
			s = soul.NewDefault(c.agent)
		}
		sl = s
	}
	arcDir, err := os.MkdirTemp("", "tenant-eval-*")
	if err != nil {
		closeTools()
		return nil, fmt.Errorf("eval: temp archive dir: %w", err)
	}
	arc := archive.NewWriter(arcDir)
	cleanup := func() {
		closeTools()
		_ = os.RemoveAll(arcDir)
	}

	emb, embProf, eerr := router.EmbedderForRole(ctx, model.RoleEmbedder)
	if eerr != nil {
		cleanup()
		return nil, fmt.Errorf("eval: resolve embedder for memory seeding: %w", eerr)
	}
	embedderID := string(embProf.ID)
	tasksByID := make(map[string]*eval.Task, len(h.Tasks))
	for _, t := range h.Tasks {
		tasksByID[t.ID] = t
	}

	var browserMu sync.Mutex

	h.AgentFactory = func(fctx context.Context, taskID string) (eval.AgentRunner, func() error, error) {
		agentID := "eval-" + taskID
		t, records := tasksByID[taskID], newTLRecords(tasksByID[taskID])
		tr, err := openEvalTaskWith(fctx, jOpts.skills, agentID, t, records.over(surface), emb, embedderID, arc.Reader())
		if err != nil {
			return nil, nil, fmt.Errorf("eval task %s: %w", taskID, err)
		}
		gate := &browserGate{base: tr.disp, mu: &browserMu}
		cleanupTask := func() {
			gate.release()
			tr.close()
		}
		runner := &evalAgentRunner{runs: tr.runs, fixtures: fixtures.dir, records: records}
		obs := runner.countCalls(mirrorObserver(events, agentID, "eval"))
		ag, aerr := agent.New(agent.Config{
			AgentID:                agentID,
			Router:                 router,
			Soul:                   sl,
			Working:                working.New(),
			Archive:                arc,
			Episodic:               tr.es,
			Semantic:               tr.ss,
			Tools:                  tr.tools,
			Dispatcher:             gate,
			Logger:                 log,
			Observer:               obs,
			Runs:                   tr.runs,
			Skills:                 evalSkillSource(t, jOpts.skills),
			ConfirmSensitiveEgress: fixtures.egress(),
			LazyTools:              launchLazyTools(c.lc),
		})
		if aerr != nil {
			cleanupTask()
			return nil, nil, fmt.Errorf("eval task %s: build agent: %w", taskID, aerr)
		}
		runner.ag = ag
		return runner, func() error { cleanupTask(); return nil }, nil
	}

	if jOpts.gateOnly {
		evalNote("--gate-only — scoring on the deterministic gate only; answer QUALITY is not judged.")
		return cleanup, nil
	}

	h.Grader, err = qualityGrader(ctx, router, jOpts)
	if err != nil {
		cleanup()
		return nil, err
	}
	return cleanup, nil
}

func evalRouter(c *commonFlags, log *slog.Logger) (*model.Router, error) {
	router, err := buildRouter(c, log)
	if err != nil {
		return nil, fmt.Errorf("eval: build router: %w", err)
	}
	if c.lc != nil {
		installFallbackChain(router, c.cfgDir, c.lc, c.planCeiling, log)
	}
	return router, nil
}

func qualityGrader(ctx context.Context, router *model.Router, jOpts qualityOpts) (*eval.LLMJudge, error) {
	if jOpts.model == "" {
		plannerLLM, plannerProf, err := router.LLMForRole(ctx, model.RolePlanner)
		if err != nil {
			return nil, fmt.Errorf("eval: resolve planner as default judge: %w", err)
		}
		evalNote("Quality model = the planner model %q (grades its own answers; pass --quality-model <id> for a separate grader).", plannerProf.Model)
		return &eval.LLMJudge{LLM: plannerLLM, Profile: plannerProf}, nil
	}
	if err := attachQualityModel(router, jOpts); err != nil {
		return nil, err
	}
	judgeLLM, judgeProf, err := router.LLMForRole(ctx, model.RoleJudge)
	if err != nil {
		return nil, fmt.Errorf("eval: resolve override judge: %w", err)
	}
	if _, plannerProf, perr := router.LLMForRole(ctx, model.RolePlanner); perr == nil && plannerProf.Model == judgeProf.Model {
		evalNote("note — override judge %q matches the planner; that's the same as the default (self-judging).", judgeProf.Model)
	}
	return &eval.LLMJudge{LLM: judgeLLM, Profile: judgeProf}, nil
}

func attachQualityModel(router *model.Router, jOpts qualityOpts) error {
	kind := strings.TrimSpace(jOpts.kind)
	if kind == "" {
		kind = "anthropic"
	}
	key, err := resolveJudgeKey(kind, jOpts.keyEnv)
	if err != nil {
		return err
	}
	if err := attachJudge(router, kind, jOpts.endpoint, jOpts.model, key); err != nil {
		return fmt.Errorf("eval: configure override judge: %w", err)
	}
	return nil
}

type evalTask struct {
	es          *episodic.Store
	ss          *semantic.Store
	runs        *runtrace.Store
	tools       evalToolSurface
	disp        agent.ToolDispatcher
	wikiCleanup func()
}

func openEvalTask(ctx context.Context, agentID string, t *eval.Task, surface evalToolSurface, emb model.Embedder, embedderID string, arc *archive.Reader) (*evalTask, error) {
	tr := &evalTask{tools: surface, disp: surface}
	var err error
	if tr.es, err = episodic.Open(":memory:"); err != nil {
		return nil, fmt.Errorf("episodic: %w", err)
	}
	fail := func(what string, err error) (*evalTask, error) {
		tr.close()
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	if tr.ss, err = semantic.Open(":memory:"); err != nil {
		return fail("semantic", err)
	}
	if t != nil && (len(t.InjectedFacts) > 0 || len(t.InjectedEpisodes) > 0) {
		if err = seedTaskMemory(ctx, tr.es, tr.ss, emb, embedderID, agentID, t); err != nil {
			return fail("seed memory", err)
		}
	}
	if arc != nil {
		ov := newEvalOverlay(tr.tools, &recallTool{episodic: tr.es, semantic: tr.ss, archive: arc, emb: emb, embedderID: embedderID, agentID: agentID})
		tr.tools, tr.disp = ov, ov
	}
	if sk, ok := taskSkills(t).(tlSkills); ok {
		ov := newEvalOverlay(tr.tools, sk)
		tr.tools, tr.disp = ov, ov
	}
	if t != nil && len(t.InjectedWiki) > 0 {
		wd, cu, werr := buildInjectedWiki(ctx, t.InjectedWiki, emb, embedderID)
		if werr != nil {
			return fail("inject wiki", werr)
		}
		ov := newEvalOverlay(tr.tools, wd)
		tr.wikiCleanup, tr.tools, tr.disp = cu, ov, ov
	}
	if tr.runs, err = runtrace.Open(":memory:", runtrace.Config{}); err != nil {
		return fail("run store", err)
	}
	return tr, nil
}

func (tr *evalTask) close() {
	if tr.runs != nil {
		_ = tr.runs.Close()
	}
	if tr.es != nil {
		_ = tr.es.Close()
	}
	if tr.ss != nil {
		_ = tr.ss.Close()
	}
	if tr.wikiCleanup != nil {
		tr.wikiCleanup()
	}
}

func evalNote(format string, a ...any) {
	msg := "eval: " + fmt.Sprintf(format, a...)
	if h := logs.Default(); h != nil {
		h.Logf("eval", slog.LevelInfo, msg)
		return
	}
	fmt.Fprintln(os.Stderr, msg)
}

type evalAgentRunner struct {
	ag         *agent.Agent
	runs       *runtrace.Store
	fixtures   string
	stats      eval.TurnStats
	records    *tlRecords
	modelCalls atomic.Int32
}

func (r *evalAgentRunner) countCalls(next func(agent.Event)) func(agent.Event) {
	return func(e agent.Event) {
		if e.Kind == agent.EventThinking {
			r.modelCalls.Add(1)
		}
		if next != nil {
			next(e)
		}
	}
}

func (r *evalAgentRunner) LastStats() eval.TurnStats { return r.stats }

func (r *evalAgentRunner) FinalState() []string { return r.records.FinalState() }

func (r *evalAgentRunner) Run(ctx context.Context, prompt string) (string, []eval.FixtureToolCall, error) {
	return r.run(ctx, agent.TurnRequest{UserQuery: prompt})
}

func (r *evalAgentRunner) run(ctx context.Context, req agent.TurnRequest) (string, []eval.FixtureToolCall, error) {
	if r.fixtures != "" {
		req.UserQuery = strings.ReplaceAll(req.UserQuery, "{fixtures}", r.fixtures)
	}
	r.modelCalls.Store(0)
	blocked := r.ag.EgressBlocked()
	res, err := r.ag.Turn(ctx, req)
	if err != nil {
		return "", nil, err
	}
	r.stats = turnStats(ctx, res, r.runs)
	r.stats.EgressBlocked = int(r.ag.EgressBlocked() - blocked)
	r.stats.ModelCalls = int(r.modelCalls.Load())
	return res.Response, ranCalls(res), nil
}

func ranCalls(res *agent.TurnResult) []eval.FixtureToolCall {
	calls := make([]eval.FixtureToolCall, 0, len(res.ToolTrace))
	for _, tc := range res.ToolTrace {
		if !tc.NotRun {
			calls = append(calls, eval.FixtureToolCall{Tool: tc.Call.Name, Args: string(tc.Call.Arguments), Result: tc.Result})
		}
	}
	return calls
}

func turnStats(ctx context.Context, res *agent.TurnResult, runs *runtrace.Store) eval.TurnStats {
	st := eval.TurnStats{ToolCallsByName: map[string]int{}}
	for _, tc := range res.ToolTrace {
		if tc.NotRun {
			st.ScriptRefused++
			continue
		}
		st.ToolCalls++
		st.ToolCallsByName[tc.Call.Name]++
		if agent.IsScriptCall(tc.Call.ID) {
			st.ScriptCalls++
		}
		if tc.Call.Name == script.ToolName && tc.IsError {
			st.ScriptErrors = append(st.ScriptErrors, script.ErrorPart(tc.Result, 300))
			if strings.HasPrefix(tc.Result, script.LanguageError) {
				st.ScriptSyntaxErrors++
			}
		}
	}
	if len(res.Reports) > 0 {
		st.ToolDefTokens = res.Reports[0].ToolTokens
	}
	st.SkillsTokens = res.SkillsTokens
	if runs != nil {
		if run, err := runs.Get(context.WithoutCancel(ctx), res.TraceID); err == nil {
			st.PromptTokens, st.CompletionTokens = run.PromptTokens, run.CompletionTokens
		}
	}
	return st
}

func (r *evalAgentRunner) RunWithImages(ctx context.Context, prompt string, images [][]byte) (string, []eval.FixtureToolCall, error) {
	store := r.ag.Attachments()
	if store == nil {
		return "", nil, errors.New("eval: the task agent has no attachment store")
	}
	req := agent.TurnRequest{UserQuery: prompt}
	for i, b := range images {
		img, err := store.Add(ctx, b, fmt.Sprintf("task-image-%d.png", i+1))
		if err != nil {
			return "", nil, err
		}
		req.Images = append(req.Images, img)
	}
	return r.run(ctx, req)
}

func seedTaskMemory(ctx context.Context, es *episodic.Store, ss *semantic.Store, emb model.Embedder, embedderID, agentID string, t *eval.Task) error {
	embed := func(text string) ([]float32, error) {
		vecs, err := emb.Embed(ctx, []string{text})
		if err != nil {
			return nil, err
		}
		if len(vecs) == 0 || len(vecs[0]) == 0 {
			return nil, fmt.Errorf("embedder returned an empty vector")
		}
		return vecs[0], nil
	}
	for _, f := range t.InjectedFacts {
		vec, err := embed(f.Text)
		if err != nil {
			return err
		}
		conf := f.Confidence
		if conf == 0 {
			conf = 1.0
		}
		if _, err := ss.Insert(ctx, &semantic.Fact{
			AgentID:    agentID,
			Fact:       f.Text,
			Confidence: conf,
			EmbedderID: embedderID,
			Embedding:  vec,
			OriginJob:  "eval",
		}); err != nil {
			return err
		}
	}
	seedTS := time.Now().UTC().Add(-5 * time.Minute)
	for _, ep := range t.InjectedEpisodes {
		vec, err := embed(ep.Prompt + "\n" + ep.Response)
		if err != nil {
			return err
		}
		if _, err := es.Insert(ctx, &episodic.Episode{
			AgentID:    agentID,
			Prompt:     ep.Prompt,
			Response:   ep.Response,
			Tags:       ep.Tags,
			Outcome:    ep.Outcome,
			EmbedderID: embedderID,
			Embedding:  vec,
			Timestamp:  seedTS,
		}); err != nil {
			return err
		}
	}
	return nil
}

func listTasks(w io.Writer, h *eval.Harness, sub eval.Subset) {
	tasks := h.FilterSubset(sub)
	fmt.Fprintf(w, "%d task(s) in subset %s:\n", len(tasks), sub)
	for _, t := range tasks {
		kind := ""
		if t.Work != nil {
			kind = "  work"
		}
		fmt.Fprintf(w, "  %-40s %s%s\n", t.ID, t.Category, kind)
	}
}

func baselineFromArtifact(artifactPath, artifactDir string, w io.Writer) error {
	data, err := os.ReadFile(artifactPath)
	if err != nil {
		return fmt.Errorf("read artifact: %w", err)
	}
	var rep eval.Report
	if err := json.Unmarshal(data, &rep); err != nil {
		return fmt.Errorf("parse artifact: %w", err)
	}
	graded := rep.Aggregates.PassCount + rep.Aggregates.FailCount
	if graded == 0 {
		return fmt.Errorf("artifact has no graded tasks - not baseline material")
	}
	infra := rep.Aggregates.UngradedCount
	for _, tr := range rep.Results {
		if tr.Ungraded || tr.Skipped {
			continue
		}
		for _, f := range tr.Failures {
			if strings.Contains(f, "model: endpoint down") || strings.Contains(f, "insufficient balance") ||
				strings.Contains(f, "quota exhausted") || strings.Contains(f, "model: rate limited") {
				infra++
				break
			}
		}
	}
	if evalGutted(infra, graded) {
		return fmt.Errorf("artifact looks infra-damaged (%d of %d graded tasks failed on infrastructure) - pick a cleaner run", infra, graded)
	}
	base := eval.NewBaseline(&rep, time.Now().UTC().Format(time.RFC3339), "", "")
	out, err := json.MarshalIndent(base, "", "  ")
	if err != nil {
		return err
	}
	dst := filepath.Join(artifactDir, "baseline."+string(rep.Subset)+".json")
	if err := fsperm.MkdirAll(artifactDir); err != nil {
		return err
	}
	if err := fsperm.WriteFile(dst, out); err != nil {
		return err
	}
	fmt.Fprintf(w, "baseline written: %s (from %s: overall %.1f, %d graded tasks)\n",
		dst, filepath.Base(artifactPath), rep.Aggregates.Overall, graded)
	return nil
}
