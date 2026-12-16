package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"tenant/internal/agent"
	"tenant/internal/fsperm"
	"tenant/internal/logs"
	"tenant/internal/logs/event"
	"tenant/internal/logs/store"
	"tenant/internal/memory/archive"
	"tenant/internal/memory/episodic"
	"tenant/internal/memory/semantic"
	"tenant/internal/memory/soul"
	"tenant/internal/model"
	"tenant/internal/model/backend/anthropic"
	"tenant/internal/model/backend/claudecode"
	"tenant/internal/model/backend/echo"
	"tenant/internal/model/backend/vllm"
	"tenant/internal/model/toolfmt"
	"tenant/internal/runtrace"
	"tenant/internal/sandbox"
)

// commonFlags holds the flags every subcommand shares.
type commonFlags struct {
	backend string
	agent   string
	dataDir string
	cfgDir  string
	logDir  string // log book root override (default <data>/logs, or config logs.dir)

	// vLLM overrides. When backend=vllm and these are set, the CLI
	// builds an in-memory registry: generation roles point at this
	// endpoint, the embedder role falls back to echo (a generation-
	// only vLLM has no /v1/embeddings — the role-routing design
	// handles heterogeneous backends per role).
	vllmEndpoint string
	vllmModel    string
	vllmToolFmt  string

	// Embedder overrides. When set (backend=vllm), the embedder role
	// points at this OpenAI-compatible /v1/embeddings endpoint
	// (vLLM OR Ollama — same wire shape) instead of the echo stand-in.
	// Real vectors → meaningful semantic retrieval.
	embedEndpoint string
	embedModel    string
	embedDim      int

	// Resolved at config-merge time (not raw flags):
	genKind        string        // active provider kind (vllm|openai|ollama|…); "" = raw --backend
	reasoning      string        // active provider's reasoning-effort hint ("" = off); reasoning kinds only
	requestTimeout time.Duration // providers.<name>.request_timeout; 0 = none
	vision         string        // active provider's vision setting: on | off | "" (probe); TEN-493
	maxToolResult  int           // providers.<name>.max_tool_result_tokens; 0 = backend default (TEN-686)
	lazyAbove      int           // providers.<name>.lazy_tools_above; 0 = default 40 (TEN-687)
	skillsInline   bool          // providers.<name>.skills_inline (TEN-688)
	genAPIKey      string        // resolved generation API key (env ref or stored secret or --api-key)
	embedAPIKey    string        // resolved embeddings API key (usually empty — local)
	contextLen     int           // served model's max_model_len (auto-detected); 0 = use default
	planCeiling    int           // planner↔tool iteration cap per turn; 0 = defaultPlanCeiling

	// fs is the FlagSet these flags were bound to. resolve() uses
	// fs.Visit to tell which flags the operator set EXPLICITLY, so the
	// precedence is: explicit flag > persisted config.json > default.
	fs *flag.FlagSet
	// lc is the persisted launch config, loaded once by resolve(). May be
	// empty (first run). Cached so callers (e.g. mcp-memory's --sse-addr)
	// can read it without re-reading the file.
	lc *launchConfig
	// auditOnly makes resolve() read-only: the data dir is neither created
	// nor tightened, and credentials.json is read without being hardened.
	// Plain `tenant doctor` sets it so its audit changes nothing it reports
	// on (TEN-333).
	auditOnly bool
	// skipDataLock leaves the data-dir lock alone. `tenant backup restore`
	// sets it because it takes that lock exclusively itself (TEN-305).
	skipDataLock bool
}

// credentialsLoader is how this command reads credentials.json: hardening it
// like any other secret read, or as-is when auditOnly.
func (c *commonFlags) credentialsLoader() func(string) (*credentials, error) {
	if c.auditOnly {
		return peekCredentials
	}
	return loadCredentials
}

// bindCommon registers the shared flags on fs and returns a pointer
// whose fields are populated after fs.Parse.
func bindCommon(fs *flag.FlagSet) *commonFlags {
	c := &commonFlags{}
	fs.StringVar(&c.backend, "backend", "echo", "inference backend: echo|vllm|anthropic|claudecode")
	fs.StringVar(&c.agent, "agent", "main", "agent id")
	fs.StringVar(&c.dataDir, "data", "", "data dir (default OS data dir)")
	fs.StringVar(&c.cfgDir, "config", "", "config dir (default OS config dir)")
	fs.StringVar(&c.logDir, "log-dir", "", "log book root: one folder per subsystem (default <data>/logs; config logs.dir)")
	fs.StringVar(&c.vllmEndpoint, "vllm-endpoint", "", "vLLM base URL, e.g. http://localhost:8000 (backend=vllm)")
	fs.StringVar(&c.vllmModel, "vllm-model", "", "vLLM model id, e.g. gemma-4-26b (backend=vllm)")
	fs.StringVar(&c.vllmToolFmt, "vllm-tool-format", "gemma", "tool format for the vLLM model: qwen|gemma|llama|mistral|glm|openai")
	fs.StringVar(&c.embedEndpoint, "embed-endpoint", "", "OpenAI-compat embeddings base URL, e.g. http://localhost:11434 (Ollama) — backend=vllm")
	fs.StringVar(&c.embedModel, "embed-model", "", "embedding model id, e.g. nomic-embed-text")
	fs.IntVar(&c.embedDim, "embed-dim", defaultEmbedDim, "embedding dimensionality (advisory; nomic-embed-text=768, bge-m3=1024)")
	fs.StringVar(&c.genAPIKey, "api-key", "", "API key for a hosted provider (overrides config/credentials; prefer `tenant setup`)")
	fs.IntVar(&c.planCeiling, "plan-loop-ceiling", 0, "max planner↔tool iterations per turn, per agent (0 = default 16)")
	c.fs = fs
	return c
}

// resolveDirs fills in default OS dirs when not overridden, expanding a
// leading ~ (Go/PowerShell don't always do this). Split out so the setup
// wizard can resolve dirs WITHOUT the config auto-merge.
func (c *commonFlags) resolveDirs() error {
	c.dataDir = expandPath(c.dataDir)
	c.cfgDir = expandPath(c.cfgDir)
	if c.dataDir == "" {
		d, err := archive.DefaultDir()
		if err != nil {
			return fmt.Errorf("resolve data dir: %w", err)
		}
		c.dataDir = d
	}
	if c.cfgDir == "" {
		d, err := soul.DefaultDir()
		if err != nil {
			return fmt.Errorf("resolve config dir: %w", err)
		}
		c.cfgDir = d
	}
	if c.auditOnly {
		return nil
	}
	if err := fsperm.MkdirAll(c.dataDir); err != nil {
		return fmt.Errorf("mkdir data dir: %w", err)
	}
	if !c.skipDataLock {
		if err := holdDataDir(c.dataDir); err != nil {
			return err
		}
	}
	if openCommandLog != nil {
		openCommandLog(c)
		logUnprotected(context.Background(), c) // a control not in force, in the log book (protectiongate.go)
	}
	return nil
}

// resolve fills default dirs, then merges persisted config + smart defaults.
func (c *commonFlags) resolve() error {
	if err := c.resolveDirs(); err != nil {
		return err
	}
	return c.resolveConfig()
}

// resolveConfig is resolve's second half, for a command that has work to do
// even when config.json does not load (`tenant service uninstall`).
func (c *commonFlags) resolveConfig() error {
	// Merge persisted config (explicit flags win), then apply smart
	// defaults, then ask the vLLM server for its model (if unset) and its
	// context length. This is what lets everyday launch be `tenant tui` with
	// no flags.
	if err := c.applyLaunchConfig(); err != nil {
		return err
	}
	c.applyDefaults()
	if c.backend == "vllm" && c.vllmEndpoint != "" {
		c.autodetectModel()
	}
	// Every command reaches the container sandbox's engine the same way: the
	// operator's endpoint, when config.json names one. The install's instance
	// id is serve's to add (it owns the start-up sweep).
	sandbox.SetContainerDefaults(containerOptions(c, false))
	return nil
}

// containerOptions is the container sandbox backend's options for this
// install: the operator's engine endpoint and TLS material from config.json
// (`container`), and, withInstance, the install's instance id, which labels
// its containers for the start-up sweep.
func containerOptions(c *commonFlags, withInstance bool) sandbox.ContainerOptions {
	var o sandbox.ContainerOptions
	if c.lc != nil {
		o.Endpoint = strings.TrimSpace(c.lc.Container.Endpoint)
		o.TLSCertDir = expandPath(strings.TrimSpace(c.lc.Container.TLSCertDir))
	}
	if withInstance {
		o.Instance = sandbox.InstanceID(c.dataDir)
	}
	return o
}

// flagSet reports which flags the operator passed EXPLICITLY on the command
// line (vs left at default), so persisted config doesn't clobber an explicit
// override.
func (c *commonFlags) flagSet() map[string]bool {
	set := map[string]bool{}
	if c.fs != nil {
		c.fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	}
	return set
}

// applyLaunchConfig loads config.json (v2 providers model) and fills any flag
// the operator did not set explicitly from the active provider + embeddings
// provider. Precedence: explicit flag > config.json > default.
func (c *commonFlags) applyLaunchConfig() error {
	lc, err := loadLaunchConfig(c.cfgDir)
	if err != nil {
		var routeErr *routeConfigError
		if errors.As(err, &routeErr) {
			return err
		}
		// A config.json this account may not read is no config at all to
		// the flag defaults below: the echo backend, no relay, no cron. Fail
		// instead of starting as that. On Windows another account protected
		// the config directory (internal/secrets).
		if errors.Is(err, os.ErrPermission) {
			return fmt.Errorf("config.json is unreadable by this account, refusing to start on defaults: %w", err)
		}
		// A corrupt one too: running on the defaults, the first setting saved
		// (a dashboard toggle, a permission preset, a peer's instance id) would
		// write them over the operator's file.
		return fmt.Errorf("%w: fix it, or move it aside and run `tenant setup` for a new one", err)
	}
	c.lc = lc
	set := c.flagSet()

	if p := lc.Active(); p != nil {
		pk := providerKinds[p.Kind]
		c.genKind = p.Kind
		if !set["backend"] && pk.Backend != "" {
			c.backend = pk.Backend
		}
		if !set["vllm-endpoint"] {
			c.vllmEndpoint = firstNonEmpty(p.Endpoint, pk.DefaultEndpoint)
		}
		if !set["vllm-model"] {
			c.vllmModel = p.Model
		}
		if !set["vllm-tool-format"] {
			c.vllmToolFmt = firstNonEmpty(p.ToolFmt, pk.DefaultToolFmt)
		}
		// Reasoning effort is config/command-driven (no flag): honored only for
		// kinds that advertise support, so a stale value on a non-reasoning
		// provider never reaches the wire.
		if pk.SupportsReasoning {
			c.reasoning = p.Reasoning
		}
		c.vision, c.maxToolResult, c.lazyAbove, c.skillsInline = p.Vision, p.MaxToolResultTokens, p.LazyToolsAbove, p.SkillsInline
		d, err := requestTimeoutOf(p)
		if err != nil {
			return fmt.Errorf("providers.%s.%w", lc.Provider, err)
		}
		c.requestTimeout = d
		if !set["api-key"] {
			c.genAPIKey = resolveSecretWith(c.credentialsLoader(), c.cfgDir, lc.Provider, p.Auth)
		}
	}

	if e := lc.Embed; e != nil {
		ek := providerKinds[e.Kind]
		if !set["embed-endpoint"] {
			c.embedEndpoint = firstNonEmpty(e.Endpoint, ek.DefaultEndpoint, defaultEmbedEndpoint)
		}
		if !set["embed-model"] {
			c.embedModel = e.Model
		}
		if !set["embed-dim"] && e.EmbedDim != 0 {
			c.embedDim = e.EmbedDim
		}
		c.embedAPIKey = resolveSecretWith(c.credentialsLoader(), c.cfgDir, "embed", e.Auth)
	}

	if !set["plan-loop-ceiling"] && lc.PlanLoopCeiling != 0 {
		c.planCeiling = lc.PlanLoopCeiling
	}
	agent.SetRepeatGuard(lc.RepeatGuard)
	return nil
}

// applyDefaults fills the zero-config defaults that make a model backend
// usable on its own: a default model for the active provider kind, and
// embeddings pointed at a local Ollama with nomic-embed-text.
func (c *commonFlags) applyDefaults() {
	if c.backend == "echo" {
		return
	}
	pk := providerKinds[c.genKind]
	if c.backend == "vllm" && c.vllmToolFmt == "" {
		c.vllmToolFmt = firstNonEmpty(pk.DefaultToolFmt, defaultVLLMToolFmt)
	}
	if c.vllmModel == "" && pk.DefaultModel != "" {
		c.vllmModel = pk.DefaultModel
	}
	// Embeddings default to a local Ollama for any real generation backend
	// (vLLM, hosted OpenAI-compat, or Anthropic — Claude has no embeddings).
	if c.embedEndpoint == "" {
		c.embedEndpoint = defaultEmbedEndpoint
	}
	if c.embedModel == "" {
		c.embedModel = defaultEmbedModel
	}
	if c.embedDim == 0 {
		c.embedDim = defaultEmbedDim
	}
}

// autodetectModel asks a LOCAL endpoint which model it serves so the operator
// never has to type --vllm-model. Only meaningful for single-model local
// servers (vLLM/Ollama/llama.cpp); hosted providers list dozens of models, so
// we rely on the provider's DefaultModel there instead. Best-effort.
func (c *commonFlags) autodetectModel() {
	pk := providerKinds[c.genKind]
	// genKind=="" means a raw `--backend vllm` with no provider entry — treat
	// as a local single-model server (the original behavior).
	if c.genKind != "" && !pk.Local {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	ms, err := fetchModels(ctx, c.vllmEndpoint, c.genAPIKey)
	if err != nil {
		return
	}
	// A named model keeps its name; either way the context budget follows
	// what the server actually serves, so we never over-pack a smaller-context
	// model (400s on long prompts) or under-use a bigger one (TEN-507: a 500K
	// model held to the 128K default because its name was set).
	if m, ok := pickServed(ms, c.vllmModel); ok {
		c.vllmModel = m.ID // the served casing: vLLM's model lookup is case-sensitive
		if m.MaxLen > 0 {
			c.contextLen = m.MaxLen
		}
	}
}

// logger goes to STDERR always. Stdout is reserved: for mcp-memory it
// is the JSON-RPC channel; for chat it is the conversation. Logs must
// never contaminate it. Once the process has a log book (serve, the TUI,
// a one-shot command with a data directory) it is the process logger,
// which files into the book and prints only where that surface prints.
func newLogger() *slog.Logger {
	if _, ok := slog.Default().Handler().(*logs.Handler); ok {
		return slog.Default()
	}
	// TENANT_LOG=debug|info surfaces the agent/backend internals —
	// essential for diagnosing model tool-format adherence in the field.
	return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: logLevel()}))
}

// logLevel resolves the TENANT_LOG level (default WARN).
func logLevel() slog.Level {
	switch strings.ToLower(os.Getenv("TENANT_LOG")) {
	case "debug":
		return slog.LevelDebug
	case "info":
		return slog.LevelInfo
	}
	return slog.LevelWarn
}

// logsRoot resolves the log book root: --log-dir, else config logs.dir, else
// <data>/logs.
func (c *commonFlags) logsRoot() string {
	if c.logDir != "" {
		return expandPath(c.logDir)
	}
	if c.lc != nil && c.lc.Logs.Dir != "" {
		return expandPath(c.lc.Logs.Dir)
	}
	return filepath.Join(c.dataDir, "logs")
}

// logsOptions maps config logs.* (+ TENANT_LOG=debug) onto hub options.
func (c *commonFlags) logsOptions() logs.Options {
	var opts logs.Options
	var cfg logsConfig
	if c.lc != nil {
		cfg = c.lc.Logs
	}
	opts.Retention = logsRetention(cfg)
	opts.Budget = func() store.Budget { // read every housekeeper tick, so an edit applies live
		if lc, err := loadLaunchConfig(c.cfgDir); err == nil {
			return logsBudget(lc.Logs)
		}
		return logsBudget(cfg)
	}
	opts.RateLimit = func() (float64, int) { // the same
		rl := cfg.RateLimit
		if lc, err := loadLaunchConfig(c.cfgDir); err == nil {
			rl = lc.Logs.RateLimit
		}
		return rl.PerSecond, rl.Burst
	}
	if cfg.MaxFieldBytes != 0 {
		opts.MaxFieldBytes = cfg.MaxFieldBytes
	}
	if lvl, ok := logs.ParseLevel(cfg.Level); ok { // debug|info|warn|error; anything else keeps INFO
		opts.MinLevel = lvl
	}
	if logLevel() == slog.LevelDebug {
		opts.MinLevel = slog.LevelDebug
	}
	opts.AuditDeny = auditDenies(c.cfgDir, cfg) // logs.security.on_failure (securitylog.go)
	return opts
}

// logsRetention maps logs.retention_days onto the hub's retention (0 ⇒ its
// 30-day default, <0 ⇒ never).
func logsRetention(cfg logsConfig) time.Duration {
	switch {
	case cfg.RetentionDays < 0:
		return -1
	case cfg.RetentionDays > 0:
		return time.Duration(cfg.RetentionDays) * 24 * time.Hour
	}
	return 0
}

// logsBudget maps config logs.* onto logbook.db's retention: §6.2's defaults
// (store.DefaultBudget), then retention_days for every operational log,
// budget_mb, diagnostic, security and per_log. A per_log min_level or on_full
// the store doesn't know keeps the default.
func logsBudget(cfg logsConfig) store.Budget {
	b := store.DefaultBudget()
	b.Operational = limits(b.Operational, 0, cfg.RetentionDays)
	b.TotalBytes = limits(store.Policy{MaxBytes: b.TotalBytes}, cfg.BudgetMB, 0).MaxBytes
	b.Diagnostic = limits(b.Diagnostic, cfg.Diagnostic.MaxMB, cfg.Diagnostic.MaxAgeDays)
	b.Logs[store.SecurityLog] = limits(b.Logs[store.SecurityLog], cfg.Security.MaxMB, cfg.Security.MaxAgeDays)
	for name, pl := range cfg.PerLog {
		p := limits(b.For(name), pl.MaxMB, pl.MaxAgeDays)
		if lvl, ok := event.ParseLevel(pl.MinLevel); ok {
			p.MinLevel = lvl
		}
		if pl.OnFull == store.Overwrite || pl.OnFull == store.Archive || pl.OnFull == store.Keep {
			p.OnFull = pl.OnFull
		}
		b.Logs[name] = p
	}
	return b
}

// limits applies a config max_mb / max_age_days pair to p: 0 keeps p's, -1
// lifts the limit.
func limits(p store.Policy, maxMB, maxAgeDays int) store.Policy {
	switch {
	case maxMB < 0:
		p.MaxBytes = 0
	case maxMB > 0:
		p.MaxBytes = int64(maxMB) << 20
	}
	switch {
	case maxAgeDays < 0:
		p.MaxAge = 0
	case maxAgeDays > 0:
		p.MaxAge = time.Duration(maxAgeDays) * 24 * time.Hour
	}
	return p
}

// openLogHub opens the unified log book for a long-running surface (serve,
// tui) and installs it as the process default, so every logs.For(...) logger
// anywhere in the binary starts filing. The returned logger (the hub, teeing
// to tee when non-nil) becomes slog.Default, which also carries the log
// package: nothing a library prints that way reaches the terminal behind
// the surface's back. It also attaches <logs root>/logbook.db, the system
// of record (Hub.OpenStore), which the log book's API and tenant logs read:
// logs.store is ignored since TEN-378, with a warning when it is false. A
// store that won't open leaves a critical logbook event and the text files
// carrying on alone. When the book
// cannot be opened, a memory hub stands in and err says why; the caller
// shows it. The caller Starts the hub (discovery, tailing, retention) once
// it has a lifetime context, and Closes it on exit, which flushes and closes
// the store.
func openLogHub(c *commonFlags, tee slog.Handler) (*logs.Hub, *slog.Logger, error) {
	h, err := logs.Open(c.logsRoot(), c.logsOptions())
	if err != nil {
		h = logs.NewMemory(0)
	}
	logs.Install(h)
	if err == nil && c.lc != nil && c.lc.Logs.Store != nil && !*c.lc.Logs.Store {
		h.Logf("logbook", slog.LevelWarn, `logbook: "logs": {"store": false} is ignored; the log book always keeps logbook.db now (remove the key)`)
	}
	if err == nil {
		var key []byte // the Security log's chain key (TEN-396); without it security records are refused
		if c.cfgDir != "" {
			var kerr error
			if key, kerr = chainKey(c.cfgDir); kerr != nil {
				h.Logf("logbook", logs.LevelCritical, "logbook: no Security log key; security records can't be written", "err", kerr)
			}
		}
		// A store that won't open is logged, and Degraded says why.
		if st, serr := h.OpenStore(key); serr == nil && c.cfgDir != "" {
			h.Housekeep("anchor", 0, anchorChain(h, st, c.cfgDir))
			h.Housekeep("alerts", 0, alertEvaluator(c.cfgDir, st, h.Notify).Run) // TEN-399: in the lease holder alone
		}
	}
	log := slog.New(h.Handler(tee))
	slog.SetDefault(log) // also points log.Print* at the hub
	return h, log, err
}

// feedLine files a status line under source, then offers it to the status
// feed without blocking: a full channel (a slow UI or stdout) costs only the
// feed's copy, never the log line.
func feedLine(hub *logs.Hub, feed chan<- string, source, s string) {
	hub.Logf(source, slog.LevelInfo, s)
	select {
	case feed <- s:
	default:
	}
}

// openCommandLog, installed by main for one-shot commands, gives the command
// a log book once resolveDirs knows its data directory. Tests leave it nil.
var openCommandLog func(c *commonFlags)

// commandLog is the one-shot command's log book; main closes it on exit.
var commandLog *logs.Hub

// openOneShotLog files a one-shot command's warnings and errors into the log
// book as well as printing them on stderr at the TENANT_LOG level: a hub with
// no background loops, whose day file opens on the first warning. A book
// that cannot be opened leaves stderr as it was.
func openOneShotLog(c *commonFlags) {
	if commandLog != nil {
		return
	}
	cc := *c
	if cc.lc == nil { // resolve loads config.json after the dirs; logs.* is needed now
		cc.lc, _ = loadLaunchConfig(c.cfgDir)
	}
	opts := cc.logsOptions()
	opts.MinLevel = max(opts.MinLevel, slog.LevelWarn)
	h, err := logs.Open(cc.logsRoot(), opts)
	if err != nil {
		return
	}
	scrubLogSecrets(h, &cc) // TEN-361: credentials never reach a log line
	handler := h.Handler(slog.NewTextHandler(logs.ScrubWriter(os.Stderr), &slog.HandlerOptions{Level: logLevel()}))
	slog.SetDefault(slog.New(handler))
	logs.SetFallback(handler) // logs.For loggers: no hub is installed, so no feed either
	// A command's Security records (a config change, a secret stored, a job
	// removed) go to logbook.db and the chain, opened only when the first one
	// is written; its other events keep the path above.
	event.Install(logs.AuditEmitter(h, func() (*store.Store, error) {
		key, err := chainKey(cc.cfgDir)
		if err != nil {
			return nil, err
		}
		return store.Open(filepath.Join(h.Root(), "logbook.db"), store.Options{BootID: runtrace.BootID(), ChainKey: key})
	}))
	commandLog = h
}

// closeCommandLog closes the one-shot command's log book, if it has one.
func closeCommandLog() {
	if commandLog != nil {
		_ = commandLog.Close()
	}
}

// buildRouter constructs a model.Router for the chosen backend.
//
//   - echo: in-memory registry, echo profile per role (offline).
//   - vllm + --vllm-endpoint set: generation roles point at that
//     endpoint/model; the embedder role uses echo (a gen-only vLLM
//     has no embeddings endpoint). Both backend factories registered;
//     the Router resolves each role to its profile's backend. This is
//     the heterogeneous role-routing the eng review designed.
//   - vllm without --vllm-endpoint: shipped embedded profiles
//     (localhost defaults), vllm backend only.
//
// routerBuildQuiet suppresses buildRouter's embed-unreachable warning to
// os.Stderr. Set true around a live /model swap (the TUI owns the screen).
var routerBuildQuiet bool

func buildRouter(c *commonFlags, log *slog.Logger) (*model.Router, error) {
	switch c.backend {
	case "echo":
		reg := model.NewEmptyRegistry()
		for _, p := range echoProfiles() {
			if err := reg.Add(p); err != nil {
				return nil, fmt.Errorf("register echo profile %s: %w", p.ID, err)
			}
		}
		r := model.NewRouter(reg, log)
		r.RegisterBackend("echo", echo.New)
		return r, nil

	case "vllm":
		// No endpoint configured at all → fall back to the shipped
		// embedded profiles (localhost defaults). Keeps zero-arg dev working.
		if c.vllmEndpoint == "" {
			reg, err := model.NewRegistry("")
			if err != nil {
				return nil, fmt.Errorf("load vllm registry: %w", err)
			}
			r := model.NewRouter(reg, log)
			r.RegisterBackend("vllm", vllm.New)
			return r, nil
		}
		// Endpoint set but model still unknown (auto-detect failed) → a
		// clear, actionable error beats silently loading wrong profiles.
		if c.vllmModel == "" {
			return nil, fmt.Errorf("could not determine vLLM model at %s — is the server up? "+
				"pass --vllm-model, or run `tenant setup`", c.vllmEndpoint)
		}
		pk := providerKinds[c.genKind]
		reg := model.NewEmptyRegistry()
		gen := genProfileOpts{
			endpoint:       c.vllmEndpoint,
			model:          c.vllmModel,
			toolFmt:        c.vllmToolFmt,
			providerKind:   c.genKind,
			apiKey:         c.genAPIKey,
			chatPath:       pk.ChatPath,
			reasoning:      c.reasoning,
			estimateOnly:   pk.EstimateTokens,
			forceHTTP1:     pk.ForceHTTP1,
			contextLen:     c.contextLen,
			planCeiling:    c.planCeiling,
			requestTimeout: c.requestTimeout,
		}
		for _, p := range vllmGenProfiles(gen) {
			if err := reg.Add(p); err != nil {
				return nil, fmt.Errorf("register vllm profile %s: %w", p.ID, err)
			}
		}
		// Generation is vLLM; the embedder backend is also vLLM (Ollama).
		return finishModelRouter(reg, c, log, map[string]model.BackendFactory{"vllm": vllm.New})

	case "anthropic":
		if c.genAPIKey == "" {
			return nil, fmt.Errorf("Anthropic provider needs an API key — run `tenant setup` " +
				"(paste a key or reference an env var like ANTHROPIC_API_KEY)")
		}
		if c.vllmModel == "" {
			return nil, fmt.Errorf("Anthropic provider needs a model — run `tenant setup` (e.g. claude-sonnet-4-20250514)")
		}
		reg := model.NewEmptyRegistry()
		for _, p := range anthropicGenProfiles(c.vllmEndpoint, c.vllmModel, c.genAPIKey, c.genKind, c.planCeiling) {
			if err := reg.Add(p); err != nil {
				return nil, fmt.Errorf("register anthropic profile %s: %w", p.ID, err)
			}
		}
		// Generation is Anthropic; embeddings still come from the local
		// OpenAI-compatible server (vLLM/Ollama), so register both factories.
		return finishModelRouter(reg, c, log, map[string]model.BackendFactory{"anthropic": anthropic.New})

	case "claudecode":
		// Subscription path — no API key gate; auth is the logged-in Claude
		// Code CLI, and a missing/logged-out binary surfaces as a classified
		// per-call error (so the resilient TUI launch still opens).
		reg := model.NewEmptyRegistry()
		for _, p := range claudecodeGenProfiles(c.vllmEndpoint, c.vllmModel, c.genKind, c.reasoning, c.planCeiling) {
			if err := reg.Add(p); err != nil {
				return nil, fmt.Errorf("register claudecode profile %s: %w", p.ID, err)
			}
		}
		return finishModelRouter(reg, c, log, map[string]model.BackendFactory{"claudecode": claudecode.New})

	default:
		return nil, fmt.Errorf("unknown backend %q (use echo, vllm, anthropic or claudecode)", c.backend)
	}
}

// --- resilient launch (interactive only) --------------------------------
//
// buildRouter aborts the process when the configured model can't be built (down
// server, missing key, corrupt config). That's correct for headless commands
// (eval/serve/research/doctor) but wrong for the interactive TUI, where the
// operator has /model to fix it live. buildRouterResilient degrades to the
// pure-Go echo backend so the TUI still opens. NEVER call it from a headless
// command — buildRouter stays fail-fast there.

// degradeClass describes why generation degraded: it drives banner wording and
// whether reconnect polling can ever recover (a missing key won't).
type degradeClass int

const (
	degradeNone         degradeClass = iota
	degradeReachability              // server down / auto-detect failed → poll to recover
	degradeCredential                // missing API key → operator must add a key; do NOT poll
	degradeConfig                    // unknown backend / missing model → fix config; do NOT poll
)

// degradedState is the SINGLE source of truth for "running on the echo fallback
// because the real model couldn't be built." One instance is shared by the TUI
// model display, the self-improve scheduler, the cron engine, and the relay —
// so autonomous actors suppress destructive work while it's set. Cleared only on
// a reachable /model use.
type degradedState struct {
	on    atomic.Bool
	class degradeClass // written once at boot, read-only thereafter
	cause string       // original buildRouter error, for the banner
}

// Degraded reports whether we're on the echo fallback. Nil-safe so a normal
// (non-degraded) launch can pass a nil *degradedState everywhere.
func (d *degradedState) Degraded() bool { return d != nil && d.on.Load() }

func (d *degradedState) clear() {
	if d != nil {
		d.on.Store(false)
	}
}

// buildRouterResilient wraps buildRouter for INTERACTIVE launch only. On a
// model-related failure it degrades to an echo router so the TUI still opens,
// returning a shared *degradedState (nil when healthy) and a banner. It returns
// an error ONLY for a non-model failure the echo branch can't paper over (e.g.
// embedder registry I/O) — those still abort.
func buildRouterResilient(c *commonFlags, log *slog.Logger) (*model.Router, *degradedState, string, error) {
	r, err := buildRouter(c, log)
	if err == nil {
		return r, nil, "", nil
	}
	cause := err.Error()

	// Degrade to echo (pure-Go, no network). Copy c so we don't mutate the
	// caller's backend here — the call site sets c.backend="echo" deliberately
	// for the status bar, but the real provider must stay in config.json.
	ec := *c
	ec.backend = "echo"
	er, eerr := buildRouter(&ec, log)
	if eerr != nil {
		return nil, nil, "", fmt.Errorf("model unavailable and echo fallback failed: %w (cause: %s)", eerr, cause)
	}

	ds := &degradedState{class: classifyDegrade(cause), cause: cause}
	ds.on.Store(true)
	return er, ds, degradeBanner(c.genKind, ds.class, cause), nil
}

// classifyDegrade buckets a buildRouter error (by its stable, operator-facing
// message) so the banner + reconnect policy match the fault. An unrecognized
// cause defaults to reachability (degrade + poll) — safe, since polling is
// read-only.
func classifyDegrade(cause string) degradeClass {
	switch {
	case strings.Contains(cause, "needs an API key"):
		return degradeCredential
	case strings.Contains(cause, "unknown backend"), strings.Contains(cause, "needs a model"):
		return degradeConfig
	case strings.Contains(cause, "is the server up"), strings.Contains(cause, "could not determine"):
		return degradeReachability
	default:
		return degradeReachability
	}
}

// degradeBanner is the un-missable startup notice. It is explicit that this is
// echo (no real LLM, no tool execution) and gives the class-specific fix.
func degradeBanner(genKind string, class degradeClass, cause string) string {
	const head = "⚠ model %q unavailable — running on ECHO (no real LLM, no tool execution). "
	switch class {
	case degradeCredential:
		return fmt.Sprintf(head+"Credential missing: add a key with `/model add` or re-run `tenant setup`, then `/model use`. Reason: %s", genKind, cause)
	case degradeConfig:
		return fmt.Sprintf(head+"Config error: fix config.json or re-run `tenant setup`, then `/model use`. Reason: %s", genKind, cause)
	default:
		return fmt.Sprintf(head+"Endpoint unreachable: start the server, then `/model use <provider>` (auto-reconnect is polling). Reason: %s", genKind, cause)
	}
}

// finishModelRouter attaches the embedder profile (probing the local
// OpenAI-compatible embeddings server, falling back to echo with a stern
// warning), then builds the Router and registers the generation factories
// plus the vLLM factory the embedder needs. Shared by the vllm + anthropic
// generation paths.
func finishModelRouter(reg *model.Registry, c *commonFlags, log *slog.Logger, genFactories map[string]model.BackendFactory) (*model.Router, error) {
	if err := applyProviderLimits(reg, c.maxToolResult, c.lazyAbove, c.skillsInline); err != nil {
		return nil, err
	}
	usesEcho, err := attachEmbedder(reg, c)
	if err != nil {
		return nil, err
	}
	r := model.NewRouter(reg, log)
	for name, f := range genFactories {
		r.RegisterBackend(name, f)
	}
	// The embedder role always runs on the OpenAI-compatible vllm backend.
	r.RegisterBackend("vllm", vllm.New)
	if usesEcho {
		r.RegisterBackend("echo", echo.New)
	}
	return r, nil
}

// launchLazyTools is config.json's lazy_tools for an agent built from the
// launch config: nil (automatic) when there is no config (TEN-687).
func launchLazyTools(lc *launchConfig) *bool {
	if lc == nil {
		return nil
	}
	return lc.LazyTools
}

// applyProviderLimits sets the provider's max_tool_result_tokens (TEN-686),
// lazy_tools_above (TEN-687) and skills_inline (TEN-688) on every generation
// profile in reg, the launch-time twin of genProfiles. 0 or false leaves each
// profile's own setting.
func applyProviderLimits(reg *model.Registry, tokens, lazyAbove int, skillsInline bool) error {
	if tokens == 0 && lazyAbove == 0 && !skillsInline {
		return nil
	}
	for _, id := range reg.IDs() {
		p, _ := reg.ByID(id)
		if tokens != 0 {
			p.MaxToolResultTokens = tokens
		}
		if lazyAbove != 0 {
			p.LazyToolsAbove = lazyAbove
		}
		p.SkillsInline = p.SkillsInline || skillsInline
		if err := reg.Upsert(p); err != nil {
			return fmt.Errorf("set max_tool_result_tokens / lazy_tools_above / skills_inline on %s: %w", id, err)
		}
	}
	return nil
}

// attachEmbedder adds the embedder profile to reg. Embeddings default to a
// local Ollama (set in applyDefaults); we probe it and, if it's down, warn
// with setup instructions and fall back to the echo embedder so the agent
// still runs (degraded semantic recall) rather than failing outright.
func attachEmbedder(reg *model.Registry, c *commonFlags) (usesEcho bool, err error) {
	embedReachable := c.embedEndpoint != "" && c.embedModel != ""
	if embedReachable {
		pctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		if !reachable(pctx, c.embedEndpoint+"/v1/models") {
			embedReachable = false
			// During a live /model swap we must not write to os.Stderr (it
			// would corrupt the TUI alt-screen) — the warning is irrelevant to
			// a gen-only swap anyway, since embeddings don't change.
			if !routerBuildQuiet {
				fmt.Fprintf(os.Stderr, "\n"+embedSetupHint+"\n\n", c.embedEndpoint, c.embedModel)
			}
		}
		cancel()
	}
	if embedReachable {
		embedKind := "vllm"
		if c.lc != nil && c.lc.Embed != nil && c.lc.Embed.Kind != "" {
			embedKind = c.lc.Embed.Kind
		}
		ep := vllmEmbedderProfile(c.embedEndpoint, c.embedModel, c.embedDim, c.embedAPIKey, embedKind)
		if c.lc != nil && c.lc.Embed != nil { // embed.request_timeout: the same knob, the same struct
			d, err := requestTimeoutOf(c.lc.Embed)
			if err != nil {
				return false, fmt.Errorf("embed.%w", err)
			}
			ep.RequestTimeout = d
		}
		if err := reg.Add(ep); err != nil {
			return false, fmt.Errorf("register vllm embedder: %w", err)
		}
		return false, nil
	}
	for _, p := range echoProfiles() {
		if p.Role == model.RoleEmbedder {
			if err := reg.Add(p); err != nil {
				return false, fmt.Errorf("register echo embedder: %w", err)
			}
		}
	}
	return true, nil
}

// semanticMemoryReady reports whether the REAL vector embedder is configured AND
// reachable — i.e. NOT the hash stand-in (TEN-254). The long-running memory-backed
// sessions (TUI + serve) refuse to start when this is false unless the operator
// passes --allow-no-memory. Mirrors attachEmbedder's reachability probe exactly so
// the guard and the actual embedder selection agree.
func semanticMemoryReady(ctx context.Context, c *commonFlags) bool {
	if c.embedEndpoint == "" || c.embedModel == "" {
		return false
	}
	pctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	return reachable(pctx, c.embedEndpoint+"/v1/models")
}

// memoryDownError is the refuse-to-start error when semantic memory is down and
// the operator hasn't forced it (TEN-254). It reuses the stern embedSetupHint so
// the fix is identical to the warning, then adds the override.
func memoryDownError(c *commonFlags) error {
	var b strings.Builder
	brief := "no embedding endpoint is configured. Tenant does not start without semantic memory: set --embed-endpoint and --embed-model, or pass --allow-no-memory to run without recall"
	if c.embedEndpoint != "" {
		fmt.Fprintf(&b, embedSetupHint+"\n\n", c.embedEndpoint, c.embedModel)
		brief = fmt.Sprintf("the embedding server at %s did not answer (model %s). Tenant does not start without semantic memory: start that server, or pass --allow-no-memory to run without recall", c.embedEndpoint, c.embedModel)
	} else {
		b.WriteString("EMBEDDINGS DOWN — SEMANTIC MEMORY IS DISABLED\n\n" +
			"No embedding endpoint is configured, so memory falls back to a hash stand-in " +
			"(no real vector recall). Point at one with --embed-endpoint http://HOST:PORT " +
			"--embed-model NAME.\n\n")
	}
	b.WriteString("Refusing to start: semantic memory is a core pillar, not optional. " +
		"To start anyway and run amnesiac, pass --allow-no-memory. For offline dev, use --backend echo.")
	return &memoryDown{banner: b.String(), brief: brief}
}

// memoryDown is the refusal to start without semantic memory. Error is the
// banner a terminal shows. Brief is the same in one line, for a log record:
// a service that did not start says why there (reportNotStarted).
type memoryDown struct{ banner, brief string }

func (e *memoryDown) Error() string { return e.banner }
func (e *memoryDown) Brief() string { return e.brief }

// anthropicGenProfiles builds planner/executor/summarizer profiles for the
// Anthropic Messages API. Claude models carry a 200K context window; the
// operational budget is ~80% of that. ToolFormat is irrelevant (Anthropic
// returns structured tool_use blocks, not text the toolfmt layer parses).
func anthropicGenProfiles(endpoint, modelID, apiKey, providerKind string, planCeiling int) []model.Profile {
	if endpoint == "" {
		endpoint = "https://api.anthropic.com"
	}
	if providerKind == "" {
		providerKind = "anthropic"
	}
	ceiling := planCeiling
	if ceiling <= 0 {
		ceiling = defaultPlanCeiling
	}
	base := func(id string, role model.Role, respReserve int) model.Profile {
		return model.Profile{
			ID:                       id,
			Role:                     role,
			Backend:                  "anthropic",
			ProviderKind:             providerKind,
			Endpoint:                 endpoint,
			Model:                    modelID,
			APIKey:                   apiKey,
			EstimateTokensOnly:       true,
			ContextLength:            200000,
			OperationalContextBudget: 160000,
			ReserveSoul:              2048,
			ReserveSystemPrompt:      3072,
			ReserveToolDefs:          4096,
			ReserveResponse:          respReserve,
			ToolFormat:               "openai", // unused by this backend
			SupportsGrammar:          false,
			MaxToolsPerCall:          12,
			MaxParallelTools:         3,
			PlanLoopCeiling:          ceiling,
		}
	}
	return []model.Profile{
		base("anthropic-planner", model.RolePlanner, 8192),
		base("anthropic-executor", model.RoleExecutor, 8192),
		base("anthropic-summarizer", model.RoleSummarizer, 4096),
	}
}

// attachJudge binds RoleJudge on an EXISTING router to any configured provider
// kind (TEN-91): anthropic (Claude) or a vLLM/OpenAI-compatible one (z.ai/GLM,
// OpenAI, Grok, …), so the eval CLI can add a cloud judge to a local-planner
// router without rebuilding it. It reuses genProfiles so the judge inherits
// every per-provider quirk (ChatPath, ForceHTTP1, tokenizer mode) instead of
// re-deriving them, then re-roles the planner-shaped profile to RoleJudge.
// endpoint "" ⇒ the catalog default for that kind.
func attachJudge(r *model.Router, kind, endpoint, modelID, apiKey string) error {
	kind = strings.TrimSpace(kind)
	pk, ok := providerKinds[kind]
	if !ok {
		return fmt.Errorf("unknown judge provider kind %q (known: %s)", kind, strings.Join(providerOrder, ", "))
	}
	if !pk.Wired {
		return fmt.Errorf("%s judge backend is in the catalog but not implemented", pk.Label)
	}
	if endpoint == "" {
		endpoint = pk.DefaultEndpoint
	}
	c := &commonFlags{
		backend:      pk.Backend,
		genKind:      kind,
		vllmEndpoint: endpoint,
		vllmModel:    modelID,
		vllmToolFmt:  pk.DefaultToolFmt,
		genAPIKey:    apiKey,
	}
	if m, ok := servedModelFor(pk, endpoint, apiKey, modelID); ok { // TEN-507
		c.vllmModel, c.contextLen = m.ID, m.MaxLen
	}
	gen, factories, err := genProfiles(c)
	if err != nil {
		return fmt.Errorf("judge %q: %w", kind, err)
	}
	if len(gen) == 0 {
		return fmt.Errorf("judge %q: no profile built", kind)
	}
	// Re-role the planner-shaped profile (same backend/endpoint/model/key/quirks)
	// to RoleJudge — the judge makes short grading calls, so the gen budgets are
	// harmless.
	jp := gen[0]
	for _, p := range gen {
		if p.Role == model.RolePlanner {
			jp = p
			break
		}
	}
	jp.Role = model.RoleJudge
	jp.ID = "judge-" + kind
	for name, f := range factories {
		r.RegisterBackend(name, f)
	}
	return r.SetProfiles([]model.Profile{jp})
}

// genProfiles builds JUST the generation-role profiles (planner/executor/
// summarizer) + the backend factories for c's active provider — the pieces a
// live model swap replaces in the shared router. Embeddings are deliberately
// left untouched (they stay on the local server across a gen swap). Mirrors
// buildRouter's per-backend gen-profile construction.
func genProfiles(c *commonFlags) ([]model.Profile, map[string]model.BackendFactory, error) {
	gen, factories, err := buildGenProfiles(c)
	for i := range gen {
		gen[i].Vision = c.vision // the provider's vision setting reaches every role (TEN-493)
		gen[i].MaxToolResultTokens = c.maxToolResult
		gen[i].LazyToolsAbove = c.lazyAbove
		gen[i].SkillsInline = c.skillsInline
	}
	return gen, factories, err
}

func buildGenProfiles(c *commonFlags) ([]model.Profile, map[string]model.BackendFactory, error) {
	switch c.backend {
	case "echo":
		var gen []model.Profile
		for _, p := range echoProfiles() {
			if p.Role != model.RoleEmbedder {
				gen = append(gen, p)
			}
		}
		return gen, map[string]model.BackendFactory{"echo": echo.New}, nil
	case "vllm":
		if c.vllmEndpoint == "" || c.vllmModel == "" {
			return nil, nil, fmt.Errorf("vLLM provider needs an endpoint + model (server reachable for auto-detect, or set the model)")
		}
		pk := providerKinds[c.genKind]
		gen := vllmGenProfiles(genProfileOpts{
			endpoint: c.vllmEndpoint, model: c.vllmModel, toolFmt: c.vllmToolFmt,
			providerKind: c.genKind,
			apiKey:       c.genAPIKey, chatPath: pk.ChatPath, reasoning: c.reasoning,
			estimateOnly: pk.EstimateTokens,
			forceHTTP1:   pk.ForceHTTP1,
			contextLen:   c.contextLen, planCeiling: c.planCeiling,
			requestTimeout: c.requestTimeout,
		})
		return gen, map[string]model.BackendFactory{"vllm": vllm.New}, nil
	case "anthropic":
		if c.genAPIKey == "" {
			return nil, nil, fmt.Errorf("Anthropic provider needs an API key")
		}
		if c.vllmModel == "" {
			return nil, nil, fmt.Errorf("Anthropic provider needs a model")
		}
		return anthropicGenProfiles(c.vllmEndpoint, c.vllmModel, c.genAPIKey, c.genKind, c.planCeiling),
			map[string]model.BackendFactory{"anthropic": anthropic.New}, nil
	case "claudecode":
		return claudecodeGenProfiles(c.vllmEndpoint, c.vllmModel, c.genKind, c.reasoning, c.planCeiling),
			map[string]model.BackendFactory{"claudecode": claudecode.New}, nil
	default:
		return nil, nil, fmt.Errorf("unknown backend %q", c.backend)
	}
}

// claudecodeGenProfiles builds planner/executor/summarizer profiles for the
// Claude Code CLI subprocess backend (subscription-billed `claude -p`).
// Endpoint is the binary-discovery sentinel unless the operator configured an
// explicit path; Model is a Claude Code alias (opus | sonnet | haiku | fable)
// or a full model ID, defaulting to opus — the escalation workhorse at half
// Fable's burn rate. reasoning ("" = CLI default) becomes the profile's
// ReasoningEffort, which the backend forwards as `--effort <level>` (full
// Claude ladder low→max; operator-tuned live via /reasoning, persisted
// per-provider like Fugu's). ToolFormat "qwen" is LOAD-BEARING: the CLI has
// no native tool_calls wire field in -p mode, so tenant tools ride the
// toolfmt text path (rendered into the system prompt, parsed back out of
// the result). Claude models carry a 200K window; budgets mirror the
// anthropic profiles.
func claudecodeGenProfiles(endpoint, modelID, providerKind, reasoning string, planCeiling int) []model.Profile {
	if endpoint == "" {
		endpoint = claudecode.AutoEndpoint
	}
	if modelID == "" {
		modelID = "opus"
	}
	if providerKind == "" {
		providerKind = "claudecode"
	}
	ceiling := planCeiling
	if ceiling <= 0 {
		ceiling = defaultPlanCeiling
	}
	base := func(id string, role model.Role, respReserve int) model.Profile {
		return model.Profile{
			ID:                       id,
			Role:                     role,
			Backend:                  "claudecode",
			ProviderKind:             providerKind,
			Endpoint:                 endpoint,
			Model:                    modelID,
			ReasoningEffort:          reasoning,
			EstimateTokensOnly:       true,
			ContextLength:            200000,
			OperationalContextBudget: 160000,
			ReserveSoul:              2048,
			ReserveSystemPrompt:      3072,
			ReserveToolDefs:          4096,
			ReserveResponse:          respReserve,
			ToolFormat:               "qwen",
			SupportsGrammar:          false,
			MaxToolsPerCall:          12,
			MaxParallelTools:         3,
			PlanLoopCeiling:          ceiling,
		}
	}
	return []model.Profile{
		base("claudecode-planner", model.RolePlanner, 8192),
		base("claudecode-executor", model.RoleExecutor, 8192),
		base("claudecode-summarizer", model.RoleSummarizer, 4096),
	}
}

// requestTimeoutOf parses a provider's request_timeout: "" is none, anything
// else a positive Go duration such as "90s".
func requestTimeoutOf(pc *providerConfig) (time.Duration, error) {
	s := strings.TrimSpace(pc.RequestTimeout)
	if s == "" {
		return 0, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("request_timeout: %q is not a duration like \"90s\"", s)
	}
	return d, nil
}

// genProfileOpts bundles what vllmGenProfiles needs — grew past a sensible
// positional arg count once hosted providers added api keys + path overrides.
type genProfileOpts struct {
	endpoint, model, toolFmt, apiKey, chatPath string
	providerKind                               string // providerKinds key; distinguishes hosted APIs from self-hosted vLLM
	reasoning                                  string // reasoning.effort hint ("" = off; reasoning kinds only)
	estimateOnly                               bool
	forceHTTP1                                 bool          // disable HTTP/2 (GOAWAY-prone hosted LBs, TEN-218)
	requestTimeout                             time.Duration // bounds one request; 0 = none
	contextLen                                 int           // 0 = default (131072)
	planCeiling                                int           // 0 = defaultPlanCeiling
}

// vllmGenProfiles builds planner/executor/summarizer profiles pointing
// at one vLLM endpoint+model. ContextLength 131072 matches the probed
// gemma-4-26b max_model_len; operational budget = 80% of that.
func vllmGenProfiles(o genProfileOpts) []model.Profile {
	if o.toolFmt == "" {
		o.toolFmt = "gemma"
	}
	// tool_format "auto" (a server added with its model found automatically)
	// reads tool calls the way the model served now writes them. A family
	// toolfmt has no adapter for returns native tool_calls: the pass-through.
	if o.toolFmt == toolfmt.Auto {
		o.toolFmt = firstNonEmpty(toolfmt.ForModel(o.model), "openai")
	}
	if o.providerKind == "" {
		o.providerKind = "vllm"
	}
	// Context window: the server-reported max_model_len when known, else the
	// 128K default. Operational budget is ~80% of it.
	ctxLen := o.contextLen
	if ctxLen <= 0 {
		ctxLen = 131072
	}
	opBudget := ctxLen * 8 / 10
	ceiling := o.planCeiling
	if ceiling <= 0 {
		ceiling = defaultPlanCeiling
	}
	base := func(id string, role model.Role, respReserve int) model.Profile {
		// Cap the response reserve so a small-context model keeps a positive
		// writable budget (the planner's 80K reserve is nonsense at 32K).
		if respReserve > ctxLen/4 {
			respReserve = ctxLen / 4
		}
		return model.Profile{
			ID:                       id,
			Role:                     role,
			Backend:                  "vllm",
			ProviderKind:             o.providerKind,
			Endpoint:                 o.endpoint,
			Model:                    o.model,
			APIKey:                   o.apiKey,
			ChatPath:                 o.chatPath,
			ReasoningEffort:          o.reasoning,
			EstimateTokensOnly:       o.estimateOnly,
			ForceHTTP11:              o.forceHTTP1,
			RequestTimeout:           o.requestTimeout,
			ContextLength:            ctxLen,
			OperationalContextBudget: opBudget,
			ReserveSoul:              2048,
			ReserveSystemPrompt:      3072,
			ReserveToolDefs:          4096,
			ReserveResponse:          respReserve,
			ToolFormat:               o.toolFmt,
			// Only real vLLM exposes guided_json; hosted APIs + Ollama +
			// llama.cpp do not (they'd 400 on the field). estimateOnly is the
			// same set that lacks /tokenize, so reuse it as the discriminator.
			SupportsGrammar: !o.estimateOnly,
			// Upper bound for relevance-ranked registries. The TUI's
			// toolMux ignores this — it surfaces the full curated enabled
			// set (see toolMux.Search), since an order-based cap silently
			// dropped late-registered tools like web. gemma-4-26b handles a
			// plugin's full cohesive toolset (web = 8) without drowning.
			MaxToolsPerCall:  12,
			MaxParallelTools: 3,
			PlanLoopCeiling:  ceiling,
		}
	}
	return []model.Profile{
		base("vllm-planner", model.RolePlanner, 80000),
		base("vllm-executor", model.RoleExecutor, 16000),
		base("vllm-summarizer", model.RoleSummarizer, 4096),
	}
}

// vllmEmbedderProfile points the embedder role at an OpenAI-compatible
// /v1/embeddings endpoint (real vLLM embed server OR Ollama — identical
// wire shape). The vllm backend's Embed() is all that's exercised for
// this role; /tokenize is never called on an embedder.
func vllmEmbedderProfile(endpoint, modelID string, dim int, apiKey, providerKind string) model.Profile {
	if dim <= 0 {
		dim = 768
	}
	if providerKind == "" {
		providerKind = "vllm"
	}
	return model.Profile{
		ID:                       "vllm-embedder",
		Role:                     model.RoleEmbedder,
		Backend:                  "vllm",
		ProviderKind:             providerKind,
		Endpoint:                 endpoint,
		Model:                    modelID,
		APIKey:                   apiKey,
		EstimateTokensOnly:       true, // embedders never call /tokenize
		ContextLength:            8192,
		OperationalContextBudget: 8192,
		ToolFormat:               "openai",
		EmbedDim:                 dim,
	}
}

// echoProfiles returns one echo-backed profile per role so the Router
// can resolve planner/executor/summarizer/embedder offline.
func echoProfiles() []model.Profile {
	base := func(id string, role model.Role) model.Profile {
		return model.Profile{
			ID:                       id,
			Role:                     role,
			Backend:                  "echo",
			ProviderKind:             "echo",
			Endpoint:                 "echo://local",
			Model:                    "echo",
			ContextLength:            32000,
			OperationalContextBudget: 25600,
			ReserveSoul:              1024,
			ReserveSystemPrompt:      1024,
			ReserveToolDefs:          1024,
			ReserveResponse:          8000,
			ToolFormat:               "openai",
			SupportsGrammar:          true,
			MaxToolsPerCall:          3,
			MaxParallelTools:         1,
			PlanLoopCeiling:          3,
		}
	}
	planner := base("echo-planner", model.RolePlanner)
	executor := base("echo-executor", model.RoleExecutor)
	summarizer := base("echo-summarizer", model.RoleSummarizer)
	embedder := base("echo-embedder", model.RoleEmbedder)
	embedder.EmbedDim = echo.EmbedDim
	embedder.ReserveResponse = 0
	return []model.Profile{planner, executor, summarizer, embedder}
}

// stores bundles the open persistence handles for a subcommand.
type stores struct {
	episodic *episodic.Store
	semantic *semantic.Store
	runs     *runtrace.Store
	archive  *archive.Writer
	soul     *soul.Soul
}

func openStores(c *commonFlags) (*stores, func(), error) {
	es, err := episodic.Open(filepath.Join(c.dataDir, "episodes.db"))
	if err != nil {
		return nil, nil, fmt.Errorf("open episodic: %w", err)
	}
	ss, err := semantic.Open(filepath.Join(c.dataDir, "facts.db"))
	if err != nil {
		_ = es.Close()
		return nil, nil, fmt.Errorf("open semantic: %w", err)
	}
	rs, err := runtrace.Open(filepath.Join(c.dataDir, "runs.db"), effectiveRunTraceConfig(c.lc))
	if err != nil {
		_ = es.Close()
		_ = ss.Close()
		return nil, nil, fmt.Errorf("open run traces: %w", err)
	}
	sl, lerr := soul.Load(c.cfgDir, c.agent)
	if lerr != nil {
		sl = soul.NewDefault(c.agent)
	}
	st := &stores{episodic: es, semantic: ss, runs: rs, archive: archive.NewWriter(c.dataDir), soul: sl}
	closer := func() { _ = es.Close(); _ = ss.Close(); _ = rs.Close() }
	return st, closer, nil
}

func effectiveRunTraceConfig(lc *launchConfig) runtrace.Config {
	maxAgeDays, maxCount := 90, 10000
	redact := false
	if lc != nil {
		if lc.Runs.MaxAgeDays != 0 {
			maxAgeDays = lc.Runs.MaxAgeDays
		}
		if lc.Runs.MaxCount != 0 {
			maxCount = lc.Runs.MaxCount
		}
		redact = lc.Runs.RedactToolBodies
	}
	cfg := runtrace.Config{RedactBodies: redact}
	if maxAgeDays > 0 {
		cfg.MaxAge = time.Duration(maxAgeDays) * 24 * time.Hour
	}
	if maxCount > 0 {
		cfg.MaxCount = maxCount
	}
	return cfg
}
