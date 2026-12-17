package main

import (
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
	"tenant/internal/memory/soul"
	"tenant/internal/memory/working"
	"tenant/internal/model"
	"tenant/internal/plugins/wiki"
	"tenant/internal/route"
	"tenant/internal/runtrace"
)

// cmdEval is the `tenant eval` subcommand.
//
//   - smoke   — fixture-mode tasks; no model, tools, or judge needed (~10s).
//   - fitness — live tasks against a fresh, isolated agent + an LLM judge.
//   - full    — the whole catalog, live.
//
// Live subsets build the model router and the real tool mux ONCE and share
// them; each task gets a freshly-isolated agent (ephemeral in-memory stores,
// so tasks can't cross-contaminate and the operator's real memory is never
// touched). Open-ended answers are graded by an LLM judge — the planner
// (main-agent) model BY DEFAULT, or a separate model via --quality-model (the Quality model). The
// v1 plan preferred a different-family judge (self-bias), but the operator
// chose planner-by-default for zero-setup runs. `--gate-only` skips the Quality model.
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
	fs.StringVar(&subset, "subset", "smoke", "task subset to run: smoke | fitness | ui | full | vision | tool-loop")
	fs.IntVar(&jOpts.concurrency, "concurrency", 1, "live mode: run up to N tasks at once (>1 parallelizes; web/Chrome tasks auto-serialize). 1 = sequential (TEN-221)")
	fs.DurationVar(&jOpts.taskTimeout, "task-timeout", 10*time.Minute, "live mode: max wall-time per task before it's failed (0 = unlimited). Bounds a runaway on a flaky endpoint (TEN-222)")
	fs.BoolVar(&jsonOut, "json", false, "emit JSON report to stdout instead of the terminal table")
	fs.BoolVar(&quiet, "quiet", false, "print only the one-line summary")
	fs.BoolVar(&listOnly, "list", false, "list tasks in the subset and exit (no run)")
	fs.BoolVar(&compactionMode, "compaction", false, "score the context-compaction compressor's fidelity (needle/continuation/drift) vs the configured model — TEN-99 baseline; ignores --subset")
	fs.BoolVar(&jOpts.gateOnly, "gate-only", false, "live mode: skip the Quality model, score on the deterministic gate only (answer QUALITY is not graded)")
	fs.StringVar(&jOpts.model, "quality-model", "", "the Quality model for this run: which model grades eval answers (default: the planner / main-agent model, or the saved /eval model choice). A cloud model here needs the key env var below.")
	fs.StringVar(&jOpts.kind, "quality-kind", "", "the Quality model's provider kind: anthropic|openai|zai|grok|… (default anthropic). Selects the backend + default endpoint/key-env. (TEN-91)")
	fs.StringVar(&jOpts.endpoint, "quality-endpoint", "", "the Quality model's API endpoint (default: the provider's, e.g. https://api.anthropic.com)")
	fs.StringVar(&jOpts.keyEnv, "quality-key-env", "ANTHROPIC_API_KEY", "env var holding the Quality model's API key (never stored or printed)")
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

	if trend { // offline trend reader (TEN-158) — no run, no model
		return runEvalTrend(c, trendN)
	}

	if baselineFrom != "" { // offline: arm the gate from a past artifact
		if derr := c.resolveDirs(); derr != nil {
			return derr
		}
		return baselineFromArtifact(baselineFrom, filepath.Join(c.dataDir, "eval-artifacts"), os.Stdout)
	}

	if baselineDiff { // offline movers diff (TEN-198) — no run, no model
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
		return fmt.Errorf("invalid subset %q: want smoke | fitness | ui | full | vision | tool-loop", sub)
	}

	if listOnly {
		h, err := eval.LoadHarness(eval.EmbeddedTasks, nil)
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
		fmt.Fprintf(os.Stdout, "eval %s · overall %.1f · passed %d/%d · %dms\n",
			rep.Subset, rep.Aggregates.Overall,
			rep.Aggregates.PassCount,
			rep.Aggregates.PassCount+rep.Aggregates.FailCount,
			rep.Aggregates.TotalElapsed)
	default:
		eval.WriteTerminal(os.Stdout, rep)
	}

	// Manual trend append (TEN-196): land this run in the same durable series
	// the nightly job writes, so a workday operator can produce the daily data
	// point by hand — and, because latestTrendTime seeds the nightly clock,
	// stand the auto-fire down for the rest of the day.
	if appendTrend {
		if derr := c.resolveDirs(); derr != nil {
			return derr
		}
		artifactDir := filepath.Join(c.dataDir, "eval-artifacts")
		bp := baselineCheck
		if bp == "" {
			// Same resolution as the nightly job - the legacy relative path
			// never resolves under a service cwd (the dead-gate scar).
			bp = resolveBaselinePath(filepath.Join(c.dataDir, "eval-artifacts"), string(sub))
		}
		artifact := writeEvalArtifact(ctx, artifactDir, rep)
		appendEvalTrend(ctx, artifactDir, trendEntryFor(ctx, rep, bp, artifact))
		fmt.Fprintf(os.Stderr, "eval: trend line appended → %s\n", evalTrendPath(artifactDir))
	}

	// Baseline snapshot / regression check (after the report is printed so the
	// operator sees scores either way). A flagged regression takes exit-code
	// precedence over the plain pass/fail below — it's the CI signal that matters.
	if err := handleBaseline(rep, baselineWrite, baselineCheck, jOpts.model); err != nil {
		return err
	}

	if !eval.AllPassed(rep) {
		// Non-zero exit so CI catches it. Caller wraps as needed.
		return fmt.Errorf("eval failed: %d of %d tasks did not pass",
			rep.Aggregates.FailCount,
			rep.Aggregates.PassCount+rep.Aggregates.FailCount)
	}
	return nil
}

// handleBaseline writes a baseline snapshot and/or compares the current run to
// one. Compare uses the paired-bootstrap 95% CI in internal/eval; a regression
// (CI upper bound on the per-task delta < 0) returns a non-zero error.
func handleBaseline(rep *eval.Report, writePath, checkPath, judgeProfile string) error {
	if writePath != "" {
		b := eval.NewBaseline(rep, time.Now().UTC().Format(time.RFC3339), judgeProfile, "")
		f, err := os.Create(writePath)
		if err != nil {
			return fmt.Errorf("eval: create baseline %s: %w", writePath, err)
		}
		err = b.WriteJSON(f)
		if cerr := f.Close(); err == nil {
			err = cerr // a write the system had not finished can fail here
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

// runCompactionEval scores the CURRENT context-compaction compressor's fidelity
// (needle / continuation / drift) against the configured model — the TEN-99
// baseline. It builds the same compress.Compressor the agent uses and runs the
// internal/eval/compaction probes; --json emits the machine-readable report.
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
	// Prefer the planner model's own token counter so tokens-saved matches what
	// the agent actually budgets; fall back to the char/4 estimate if it can't
	// be resolved (e.g. model offline).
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

// runEvalToReport loads the harness and runs the subset, wiring the live agent
// factory + judge for fitness/full (smoke is fixture-only). Shared by the CLI
// (cmdEval) and the nightly Job so both run the eval identically; the live
// runtime (router + tool mux) is built and torn down within this call.
func runEvalToReport(ctx context.Context, c *commonFlags, pf *pluginFlags, sub eval.Subset, jOpts qualityOpts, events func(agent.Event), progress *evalProgress) (*eval.Report, error) {
	return runEvalToReportWithSoul(ctx, c, pf, sub, jOpts, nil, events, progress)
}

// runEvalToReportWithSoul is runEvalToReport with an optional soul override:
// when soulOverride is non-nil the live agents use it instead of the on-disk
// soul. SoulNudgeJob (TEN-16) uses this to A/B-score a candidate soul against
// the committed fitness baseline. nil ⇒ identical to runEvalToReport.
func runEvalToReportWithSoul(ctx context.Context, c *commonFlags, pf *pluginFlags, sub eval.Subset, jOpts qualityOpts, soulOverride *soul.Soul, events func(agent.Event), progress *evalProgress) (*eval.Report, error) {
	h, err := eval.LoadHarness(eval.EmbeddedTasks, nil)
	if err != nil {
		return nil, fmt.Errorf("load harness: %w", err)
	}
	h.Concurrency = jOpts.concurrency // <=1 = sequential (TEN-221)
	h.TaskTimeout = jOpts.taskTimeout // 0 = unlimited (TEN-222)
	// Every subset but smoke has live tasks. (ui and tool-loop were left out
	// of this list, so run alone every one of their tasks failed unbuilt.)
	if sub != eval.SubsetSmoke {
		// Fall back to the saved Quality model (TEN-91) when no --quality-model
		// flag was given, so an /eval model choice applies to `tenant eval`, the
		// nightly job, AND the SoulNudge scorer identically. The flag always wins.
		if lc, lerr := loadLaunchConfig(c.cfgDir); lerr == nil {
			jOpts = applyQualityConfig(jOpts, lc)
		}
		if progress != nil {
			progress.begin()
			defer progress.finish()
			h.Progress = progress.step
		}
		cleanup, err := wireLiveHarness(ctx, h, c, pf, sub, jOpts, soulOverride, events)
		if err != nil {
			return nil, err
		}
		defer cleanup()
	}
	return h.Run(ctx, sub)
}

// qualityOpts configures the live-mode Quality model, the LLM that grades
// answers. The API key is read from keyEnv at run time — never a flag, never
// persisted, never printed.
type qualityOpts struct {
	gateOnly    bool          // skip the Quality model entirely (deterministic gate only)
	model       string        // the Quality model's id ("" → use the planner / main-agent model)
	kind        string        // its provider kind (anthropic|openai|zai|… ; "" → anthropic) (TEN-91)
	endpoint    string        // its API endpoint ("" → provider default)
	keyEnv      string        // env var holding its API key
	concurrency int           // tasks to run at once (<=1 = sequential; TEN-221)
	taskTimeout time.Duration // per-task wall-clock cap (0 = unlimited; TEN-222)
}

// applyQualityConfig fills the Quality model fields from the saved choice
// (improve.quality_model*, TEN-91) when no --quality-model flag was given. The
// flag ALWAYS wins (jOpts.model already set ⇒ untouched). Empty saved model ⇒
// unchanged (the planner grades). gateOnly/concurrency/taskTimeout are
// flag-only and never sourced from config.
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

// resolveJudgeKey resolves the override judge's API key for a provider kind
// (TEN-91). KEYLESS kinds (no catalog KeyEnv — a local ollama/llama.cpp/vllm
// judge) need no key and return ("", nil). A keyed kind requires its env var to
// be set (error otherwise). An explicit non-default --judge-key-env overrides
// the catalog default. The key is read from the env, never stored.
func resolveJudgeKey(kind, flagKeyEnv string) (string, error) {
	pk, ok := providerKinds[kind]
	if !ok {
		return "", fmt.Errorf("unknown judge provider kind %q (known: %s)", kind, strings.Join(providerOrder, ", "))
	}
	keyEnv := pk.KeyEnv // catalog default ("" ⇒ keyless local kind)
	// The flag default is ANTHROPIC_API_KEY; treat a non-default value as an
	// explicit operator override of the env var to read.
	if flagKeyEnv != "" && flagKeyEnv != "ANTHROPIC_API_KEY" {
		keyEnv = flagKeyEnv
	}
	if keyEnv == "" {
		return "", nil // keyless local judge — no key needed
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

// autoEnableEvalPlugins turns on plugin flags for zero-config plugins (web, os)
// and detects available stateful plugins (sql, wiki) by probing their configured
// paths. Plugins that need interactive auth (gsuite, atlassian, x, imessage,
// discord) are never auto-enabled — eval is non-interactive, so a browser OAuth
// flow would hang. Only flags the operator did NOT set explicitly are touched, so
// `tenant eval --no-web` still works as an explicit override.
//
// Without this, every plugin flag defaults to false/off, and the agent enters
// eval with zero tools — every task that expects a tool call (web_navigate,
// sql_query, os_list_dir, wiki_search, etc.) fails at the must_call gate.
func autoEnableEvalPlugins(pf *pluginFlags, c *commonFlags, explicitFlags map[string]bool) []string {
	var enabled []string
	for _, d := range plugins().All() {
		if d.Eval != nil && d.Eval(pf, c, explicitFlags) {
			enabled = append(enabled, d.ID)
		}
	}
	return enabled
}

// findFirstExisting returns the first path that exists as a file, or "".
func findFirstExisting(candidates ...string) string {
	for _, p := range candidates {
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			return p
		}
	}
	return ""
}

// wireLiveHarness configures h for live-mode execution. It builds the model
// router and the real tool mux ONCE (shared across tasks — they're read-mostly
// w.r.t. a per-task agent and execute against the real world), installs an
// AgentFactory that hands each task a freshly-isolated agent, and — unless
// gateOnly — installs the LLM judge (the planner / main-agent model by
// default; --quality-model overrides with a separate, e.g. cloud, model).
// Returns a cleanup func (closes the tool mux's browser/db handles + archive).
// evalOverlay adds tools to an eval surface without mutating the shared tool
// mux: a task's own wiki corpus (TEN-220), or the tool-loop fixture connector
// (TEN-684). Its tools shadow same-named ones below; every other tool falls
// through. Satisfies agent.ToolRegistry + agent.ToolDispatcher.
// evalToolSurface is what the overlay and the task agents sit on: a tool
// registry and dispatcher as ONE object. Concretely it is the read/comms-
// safe restriction of the live mux, never the mux itself.
type evalToolSurface interface {
	agent.ToolRegistry
	agent.ToolDispatcher
}

// evalSurface pairs the restricted registry with its refusing dispatcher.
type evalSurface struct {
	*restrictedView
	*readCommsDispatcher
}

type evalOverlay struct {
	base  evalToolSurface
	over  overlayTools
	names map[string]model.ToolSpec // the overlay's tool specs, by name
}

// overlayTools is what an overlay adds: a wiki or connector dispatcher.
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

// CoreTools is the base surface's core tools (overlay tools are not core). A
// core name the overlay shadows comes back as the overlay's spec, since the
// overlay is what runs it (TEN-687).
func (o *evalOverlay) CoreTools() []model.ToolSpec {
	core := coreToolsOf(o.base)
	for i, s := range core {
		if over, ok := o.names[s.Name]; ok {
			core[i] = over
		}
	}
	return core
}

// merge drops the base specs the overlay shadows and appends its own.
func (o *evalOverlay) merge(specs []model.ToolSpec) []model.ToolSpec {
	out := make([]model.ToolSpec, 0, len(specs)+len(o.names))
	for _, s := range specs {
		if _, shadowed := o.names[s.Name]; !shadowed {
			out = append(out, s)
		}
	}
	return append(out, o.over.Tools()...)
}

// Refuses passes on the refusal of whichever surface owns the tool, so the
// eval restriction's own reason still reaches the model through an overlay.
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

// buildInjectedWiki writes a task's injected_wiki corpus to a fresh temp dir,
// indexes it with the eval embedder, and returns a wiki dispatcher + cleanup.
// Fully per-task isolated (own parent dir holding both the corpus and the
// index sidecar), so it's concurrency-safe (TEN-220).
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
	// Sidecar lives in the parent (outside the indexed corpus); embedderID is
	// just the cache fingerprint — a fresh dir always reindexes clean.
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

// browserGate serializes the single shared Chrome tab across concurrently
// running eval tasks (TEN-221). A task lazily acquires the shared browser lock
// on its FIRST web_* dispatch and holds it until cleanup, so no two tasks ever
// drive the browser at once; tasks that never touch web never block. Harmless
// at --concurrency 1 (the lock is always uncontended). Dispatch-only — the
// per-task tool registry is unchanged.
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

// Refuses passes the question on with the call (agent.ToolRefuser). Asking
// takes no browser lock: nothing runs.
func (g *browserGate) Refuses(ctx context.Context, call model.ToolCall) (string, bool) {
	return agent.Refusal(ctx, g.base, call)
}

// release drops the browser lock if this task acquired it. Called from the
// task's cleanup, after the agent's Turn has fully returned (no in-flight
// dispatch can race it).
func (g *browserGate) release() {
	if g.held.Load() {
		g.mu.Unlock()
		g.held.Store(false)
	}
}

func wireLiveHarness(ctx context.Context, h *eval.Harness, c *commonFlags, pf *pluginFlags, sub eval.Subset, jOpts qualityOpts, soulOverride *soul.Soul, events func(agent.Event)) (func(), error) {
	if err := c.resolve(); err != nil {
		return nil, err
	}
	if cfg, err := resolveRouteConfig(c.lc); err != nil {
		return nil, fmt.Errorf("eval: resolve route classifier: %w", err)
	} else if routeBlockPresent(c.lc) && (cfg.Enabled || routeEndpointIsLoopback(cfg.Endpoint)) {
		// The full-suite route task measures the auxiliary classifier directly.
		// A disabled explicit remote endpoint stays inert, matching launch policy.
		// No route block at all also stays inert: a nil route now resolves an
		// inherited endpoint (so a live enable never builds a dead classifier),
		// but an operator who never configured routing shouldn't have eval
		// probing their embed endpoint.
		h.RouteClassifier = route.NewSupra(cfg.Endpoint, cfg.Model, time.Duration(cfg.TimeoutMS)*time.Millisecond)
	}
	log := newLogger().With("source", "eval") // the harness's router and agents too
	router, err := buildRouter(c, log)
	if err != nil {
		return nil, fmt.Errorf("eval: build router: %w", err)
	}
	// Give the eval agent the SAME failover chain the live agent has. Without
	// it the harness measures the primary endpoint's uptime rather than the
	// agent's quality: five consecutive nightly runs scored an identical
	// 10.4/100 with 42 of 48 tasks failing on "model: endpoint down" because
	// the model host was unreachable, while the live agent sailed through the same
	// window on zai/claudecode. A flapping endpoint should degrade a run, not
	// zero it — and a scored-zero run also trips the regression gate for a
	// purely infrastructural reason.
	if c.lc != nil {
		installFallbackChain(router, c.cfgDir, c.lc, c.planCeiling, log)
	}
	if sub == eval.SubsetVision {
		// The vision tasks need to know whether the model can see before the
		// first image goes out; an unknown answer would send a note instead.
		pctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		router.ProbeVision(pctx, true)
		cancel()
	}
	// Auto-enable plugins the operator has available but didn't flag. Without
	// this, every plugin defaults to off and the agent has no tools — scoring
	// 0 on every task that expects a tool call. Only touches flags the operator
	// did NOT set explicitly (so --no-web is respected).
	autoEnabled := autoEnableEvalPlugins(pf, c, c.flagSet())
	if len(autoEnabled) > 0 {
		evalNote("auto-enabled plugins: %s", strings.Join(autoEnabled, ", "))
	}
	// confirm=nil: eval is non-interactive, so gated destructive tools stay
	// off unless the operator passed their explicit allow flags (--os-allow-*,
	// etc.). buildToolMux only constructs the plugins whose flags are set.
	mux, _, closeTools, err := buildToolMux(ctx, c, router, pf, nil, log)
	if err != nil {
		return nil, fmt.Errorf("eval: build tools: %w", err)
	}
	// Environment-aware denominator (TEN-198): tell the harness which
	// tools actually exist in this run, so tasks requiring unavailable
	// plugins (interactive-auth ones are never auto-enabled) are SKIPPED
	// instead of scored zero — they measure the environment, not the agent.
	// Evals MEASURE the agent; they must never ACT on the world. buildToolMux
	// honors the operator's allow flags, and the nightly eval runs inside
	// serve — whose --os-allow-write/--os-allow-exec are meant for the LIVE
	// agent, not for 48 unattended eval turns. That inheritance is how a
	// failing restraint task (fitness-051: propose an edit WITHOUT writing)
	// actually patched internal/model/profile.go in the production source
	// tree. Same surface as safe cron: gated/destructive and fan-out cut;
	// the refusing dispatcher tells the model to report instead of act.
	evalView, evalDisp := restrictReadComms(mux, mux, "quality evals", nil)
	surface, fixtures, closeTools, err := withToolLoopFixtures(ctx, sub, &evalSurface{evalView, evalDisp}, closeTools)
	if err != nil {
		closeTools()
		return nil, fmt.Errorf("eval: tool-loop fixtures: %w", err)
	}
	avail := make(map[string]struct{})
	for _, spec := range surface.All() {
		avail[spec.Name] = struct{}{}
	}
	h.AvailableTools = avail
	// Soul loaded once, shared read-only (Turn renders but never mutates it).
	// A non-nil soulOverride (SoulNudgeJob candidate, TEN-16) wins over disk.
	sl := soulOverride
	if sl == nil {
		s, lerr := soul.Load(c.cfgDir, c.agent)
		if lerr != nil {
			s = soul.NewDefault(c.agent)
		}
		sl = s
	}
	// One throwaway archive dir for the whole run — eval turns must not
	// pollute the operator's real event log under <data>. For the same reason
	// they keep no run records: the operator's runs.db is for real turns.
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

	// Embedder for memory-fixture seeding — the SAME one the agent queries
	// with, so seeded facts/episodes live in the same vector space and are
	// actually retrievable. Always resolves (real embedder or echo fallback).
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

	// Shared across all tasks: serializes the single Chrome tab when tasks run
	// concurrently (TEN-221). Each task wraps its dispatcher in a browserGate
	// that grabs this lock lazily on first web use.
	var browserMu sync.Mutex

	h.AgentFactory = func(fctx context.Context, taskID string) (eval.AgentRunner, func() error, error) {
		agentID := "eval-" + taskID
		t := tasksByID[taskID]
		tr, err := openEvalTask(fctx, agentID, t, surface, emb, embedderID, arc.Reader())
		if err != nil {
			return nil, nil, fmt.Errorf("eval task %s: %w", taskID, err)
		}
		// Serialize the shared Chrome tab across concurrent tasks (TEN-221);
		// uncontended no-op at --concurrency 1.
		gate := &browserGate{base: tr.disp, mu: &browserMu}
		cleanupTask := func() {
			gate.release()
			tr.close()
		}
		// Mirror this task agent's actions to the dashboard feed (serve's
		// nightly/manual runs; nil for CLI runs), and count its model calls.
		runner := &evalAgentRunner{runs: tr.runs, fixtures: fixtures.dir}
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
			Skills:                 taskSkills(t),
			ConfirmSensitiveEgress: fixtures.egress(),
			LazyTools:              launchLazyTools(c.lc), // as the live agent loads tools (TEN-687)
		})
		if aerr != nil {
			cleanupTask()
			return nil, nil, fmt.Errorf("eval task %s: build agent: %w", taskID, aerr)
		}
		taskCleanup := func() error {
			cleanupTask()
			return nil
		}
		runner.ag = ag
		return runner, taskCleanup, nil
	}

	if jOpts.gateOnly {
		evalNote("--gate-only — scoring on the deterministic gate only; answer QUALITY is not judged.")
		return cleanup, nil
	}

	// Default judge = the planner (main-agent) model. Zero extra setup: the
	// model you already run grades the answers. It IS self-judging (self-bias
	// is linearly correlated with self-recognition; eval plan §3a), so we say
	// so plainly — but the operator chose this default; --quality-model is the
	// escape hatch to a separate model.
	if jOpts.model == "" {
		plannerLLM, plannerProf, perr := router.LLMForRole(ctx, model.RolePlanner)
		if perr != nil {
			cleanup()
			return nil, fmt.Errorf("eval: resolve planner as default judge: %w", perr)
		}
		evalNote("Quality model = the planner model %q (grades its own answers; pass --quality-model <id> for a separate grader).", plannerProf.Model)
		h.Grader = &eval.LLMJudge{LLM: plannerLLM, Profile: plannerProf}
		return cleanup, nil
	}

	// Override judge — any wired provider kind (TEN-91): anthropic (default), a
	// vLLM/OpenAI-compatible one (z.ai/GLM, OpenAI, Grok), OR a KEYLESS local one
	// (ollama/llama.cpp/vllm — a free local judge). resolveJudgeKey requires a key
	// only when the kind actually uses one; the key is read from the env at run
	// time — never a flag, never stored, never printed.
	kind := strings.TrimSpace(jOpts.kind)
	if kind == "" {
		kind = "anthropic"
	}
	key, kerr := resolveJudgeKey(kind, jOpts.keyEnv)
	if kerr != nil {
		cleanup()
		return nil, kerr
	}
	if err := attachJudge(router, kind, jOpts.endpoint, jOpts.model, key); err != nil {
		cleanup()
		return nil, fmt.Errorf("eval: configure override judge: %w", err)
	}
	judgeLLM, judgeProf, jerr := router.LLMForRole(ctx, model.RoleJudge)
	if jerr != nil {
		cleanup()
		return nil, fmt.Errorf("eval: resolve override judge: %w", jerr)
	}
	if _, plannerProf, perr := router.LLMForRole(ctx, model.RolePlanner); perr == nil && plannerProf.Model == judgeProf.Model {
		evalNote("note — override judge %q matches the planner; that's the same as the default (self-judging).", judgeProf.Model)
	}
	h.Grader = &eval.LLMJudge{LLM: judgeLLM, Profile: judgeProf}
	return cleanup, nil
}

// evalTask is what one eval task's agent runs on, apart from the shared tools:
// its own memory, its own run record, and its tools (the shared surface, or a
// wiki overlay of its own).
type evalTask struct {
	es          *episodic.Store
	ss          *semantic.Store
	runs        *runtrace.Store
	tools       evalToolSurface
	disp        agent.ToolDispatcher
	wikiCleanup func()
}

// openEvalTask opens a task's resources. Memory is fresh in-memory SQLite, so
// retrieval can't leak one task's turns into another and the operator's real
// stores are never written; memory-recall tasks are seeded before the turn. A
// task with injected_wiki gets a per-task wiki overlay so its corpus is
// isolated (TEN-220); one with injected skills gets skill_read (TEN-688).
// Over arc, the run's archive, it gets the recall tools a live session has,
// so a cut result can be read on (TEN-686). The
// run store lets the runner read what the turn cost without touching the
// operator's runs.db (TEN-684).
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
	if arc != nil { // recall and memory_recall over the task's own memory, as a live session has them (TEN-686)
		ov := newEvalOverlay(tr.tools, &recallTool{episodic: tr.es, semantic: tr.ss, archive: arc, emb: emb, embedderID: embedderID, agentID: agentID})
		tr.tools, tr.disp = ov, ov
	}
	if sk, ok := taskSkills(t).(tlSkills); ok { // skill_read, for a task that injects skills (TEN-688)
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

// evalNote tells the operator of `tenant eval` on stderr. Under serve or the
// TUI (the nightly run, where a log book is installed) it goes to the eval log
// instead: the TUI owns the terminal, and serve's operator reads the book.
func evalNote(format string, a ...any) {
	msg := "eval: " + fmt.Sprintf(format, a...)
	if h := logs.Default(); h != nil {
		h.Logf("eval", slog.LevelInfo, msg)
		return
	}
	fmt.Fprintln(os.Stderr, msg)
}

// evalAgentRunner adapts a *agent.Agent to eval.AgentRunner: one Turn per task
// prompt, with the tool trace mapped back into the eval gate's call shape. A
// prompt's {fixtures} names the tool-loop fixture folder (TEN-684).
type evalAgentRunner struct {
	ag         *agent.Agent
	runs       *runtrace.Store
	fixtures   string
	stats      eval.TurnStats
	modelCalls atomic.Int32
}

// countCalls counts the turn's model calls, then passes each event on to
// next. Every model call, a forced or empty-answer synthesis included, starts
// with a thinking event.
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

// LastStats is what the last turn cost (eval.StatsRunner).
func (r *evalAgentRunner) LastStats() eval.TurnStats { return r.stats }

func (r *evalAgentRunner) Run(ctx context.Context, prompt string) (string, []eval.FixtureToolCall, error) {
	return r.run(ctx, agent.TurnRequest{UserQuery: prompt})
}

func (r *evalAgentRunner) run(ctx context.Context, req agent.TurnRequest) (string, []eval.FixtureToolCall, error) {
	if r.fixtures != "" {
		req.UserQuery = strings.ReplaceAll(req.UserQuery, "{fixtures}", r.fixtures)
	}
	r.modelCalls.Store(0)
	res, err := r.ag.Turn(ctx, req)
	if err != nil {
		return "", nil, err
	}
	r.stats = turnStats(ctx, res, r.runs)
	r.stats.ModelCalls = int(r.modelCalls.Load())
	calls := make([]eval.FixtureToolCall, 0, len(res.ToolTrace))
	for _, tc := range res.ToolTrace {
		calls = append(calls, eval.FixtureToolCall{Tool: tc.Call.Name, Args: string(tc.Call.Arguments), Result: tc.Result})
	}
	// res.Error (loop ceiling / validation) is intentionally NOT surfaced as a
	// hard error: the forced-synthesis response + tool trace are still the
	// agent's real output, and the gate/judge should score them on merit.
	return res.Response, calls, nil
}

// turnStats is what a turn cost, but its model calls (the runner counts
// those): its tool calls, the tokens its run record counted, the tool
// definitions' tokens in its first call, and its skills section's (TEN-688).
func turnStats(ctx context.Context, res *agent.TurnResult, runs *runtrace.Store) eval.TurnStats {
	st := eval.TurnStats{ToolCalls: len(res.ToolTrace)}
	if len(res.Reports) > 0 {
		st.ToolDefTokens = res.Reports[0].ToolTokens
	}
	st.SkillsTokens = res.SkillsTokens
	if runs != nil {
		// The turn's own deadline may have passed; its record was still written.
		if run, err := runs.Get(context.WithoutCancel(ctx), res.TraceID); err == nil {
			st.PromptTokens, st.CompletionTokens = run.PromptTokens, run.CompletionTokens
		}
	}
	return st
}

// RunWithImages is Run with images saved through the task agent's attachment
// store and sent with the prompt (the vision tasks, TEN-493).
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

// seedTaskMemory pre-loads a task's injected facts/episodes into its fresh
// ephemeral stores so memory-recall tasks have something to retrieve. Texts are
// embedded with the same embedder the agent queries with; episodes are stamped
// 5 minutes before now so they read as recent prior turns.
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
		fmt.Fprintf(w, "  %-40s %s\n", t.ID, t.Category)
	}
}

// baselineFromArtifact builds the regression baseline from a past run's
// artifact instead of a fresh 3-hour eval. Guardrail: refuse an artifact
// whose graded population was gutted by infra (over a third ungraded) -
// a baseline captured from a quota-wiped night would bless the wreckage.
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
	// Artifacts written BEFORE the error-class change scored infra failures
	// as graded zeros with Ungraded=false, so UngradedCount alone cannot
	// see the damage - the five 10.4-overall model-host-down nights would pass a
	// naive check and arm a baseline that masks every future regression.
	// Count both signals.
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
