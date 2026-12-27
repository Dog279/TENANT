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
	"tenant/internal/route"
	"tenant/internal/runtrace"
	"tenant/internal/sandbox"
)

type commonFlags struct {
	backend string
	agent   string
	dataDir string
	cfgDir  string
	logDir  string

	vllmEndpoint string
	vllmModel    string
	vllmToolFmt  string

	embedEndpoint string
	embedModel    string
	embedDim      int

	genKind        string
	reasoning      string
	requestTimeout time.Duration
	vision         string
	maxToolResult  int
	lazyAbove      int
	skillsInline   bool
	scriptTools    bool
	genAPIKey      string
	embedAPIKey    string
	contextLen     int
	planCeiling    int

	fs           *flag.FlagSet
	lc           *launchConfig
	auditOnly    bool
	skipDataLock bool
}

func (c *commonFlags) credentialsLoader() func(string) (*credentials, error) {
	if c.auditOnly {
		return peekCredentials
	}
	return loadCredentials
}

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
	fs.IntVar(&c.planCeiling, "plan-loop-ceiling", 0, "max planner↔tool iterations per turn, per agent (0 = no limit)")
	c.fs = fs
	return c
}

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
		logUnprotected(context.Background(), c)
	}
	return nil
}

func (c *commonFlags) resolve() error {
	if err := c.resolveDirs(); err != nil {
		return err
	}
	return c.resolveConfig()
}

func (c *commonFlags) resolveConfig() error {
	if err := c.loadConfig(); err != nil {
		return err
	}
	sandbox.SetContainerDefaults(containerOptions(c, false))
	return nil
}

func (c *commonFlags) readAgain() error {
	if c.lc == nil {
		return c.resolve()
	}
	return c.loadConfig()
}

func (c *commonFlags) loadConfig() error {
	if err := c.applyLaunchConfig(); err != nil {
		return err
	}
	c.applyDefaults()
	if c.backend == "vllm" && c.vllmEndpoint != "" {
		c.autodetectModel()
	}
	return nil
}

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

func (c *commonFlags) flagSet() map[string]bool {
	set := map[string]bool{}
	if c.fs != nil {
		c.fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	}
	return set
}

func (c *commonFlags) applyLaunchConfig() error {
	lc, err := loadLaunchConfig(c.cfgDir)
	if err != nil {
		var routeErr *routeConfigError
		if errors.As(err, &routeErr) {
			return err
		}
		if errors.Is(err, os.ErrPermission) {
			return fmt.Errorf("config.json is unreadable by this account, refusing to start on defaults: %w", err)
		}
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
		if pk.SupportsReasoning {
			c.reasoning = configuredEffort(lc.Provider, p.Kind, p.Reasoning)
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

func (c *commonFlags) autodetectModel() {
	pk := providerKinds[c.genKind]
	if c.genKind != "" && !pk.Local {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	ms, err := fetchModels(ctx, c.vllmEndpoint, c.genAPIKey)
	if err != nil {
		return
	}
	if m, ok := pickServed(ms, c.vllmModel); ok {
		c.vllmModel = m.ID
		if m.MaxLen > 0 {
			c.contextLen = m.MaxLen
		}
	}
}

func newLogger() *slog.Logger {
	if _, ok := slog.Default().Handler().(*logs.Handler); ok {
		return slog.Default()
	}
	return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: logLevel()}))
}

func logLevel() slog.Level {
	switch strings.ToLower(os.Getenv("TENANT_LOG")) {
	case "debug":
		return slog.LevelDebug
	case "info":
		return slog.LevelInfo
	}
	return slog.LevelWarn
}

func (c *commonFlags) logsRoot() string {
	if c.logDir != "" {
		return expandPath(c.logDir)
	}
	if c.lc != nil && c.lc.Logs.Dir != "" {
		return expandPath(c.lc.Logs.Dir)
	}
	return filepath.Join(c.dataDir, "logs")
}

func (c *commonFlags) logsOptions() logs.Options {
	var opts logs.Options
	var cfg logsConfig
	if c.lc != nil {
		cfg = c.lc.Logs
	}
	opts.Retention = logsRetention(cfg)
	opts.Budget = func() store.Budget {
		if lc, err := loadLaunchConfig(c.cfgDir); err == nil {
			return logsBudget(lc.Logs)
		}
		return logsBudget(cfg)
	}
	opts.RateLimit = func() (float64, int) {
		rl := cfg.RateLimit
		if lc, err := loadLaunchConfig(c.cfgDir); err == nil {
			rl = lc.Logs.RateLimit
		}
		return rl.PerSecond, rl.Burst
	}
	if cfg.MaxFieldBytes != 0 {
		opts.MaxFieldBytes = cfg.MaxFieldBytes
	}
	if lvl, ok := logs.ParseLevel(cfg.Level); ok {
		opts.MinLevel = lvl
	}
	if logLevel() == slog.LevelDebug {
		opts.MinLevel = slog.LevelDebug
	}
	opts.AuditDeny = auditDenies(c.cfgDir, cfg)
	return opts
}

func logsRetention(cfg logsConfig) time.Duration {
	switch {
	case cfg.RetentionDays < 0:
		return -1
	case cfg.RetentionDays > 0:
		return time.Duration(cfg.RetentionDays) * 24 * time.Hour
	}
	return 0
}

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
		var key []byte
		if c.cfgDir != "" {
			var kerr error
			if key, kerr = chainKey(c.cfgDir); kerr != nil {
				h.Logf("logbook", logs.LevelCritical, "logbook: no Security log key; security records can't be written", "err", kerr)
			}
		}
		if st, serr := h.OpenStore(key); serr == nil && c.cfgDir != "" {
			h.Housekeep("anchor", 0, anchorChain(h, st, c.cfgDir))
			h.Housekeep("alerts", 0, alertEvaluator(c.cfgDir, st, h.Notify).Run)
		}
	}
	log := slog.New(h.Handler(tee))
	slog.SetDefault(log)
	return h, log, err
}

func feedLine(hub *logs.Hub, feed chan<- string, source, s string) {
	hub.Logf(source, slog.LevelInfo, s)
	select {
	case feed <- s:
	default:
	}
}

var openCommandLog func(c *commonFlags)

var commandLog *logs.Hub

func openOneShotLog(c *commonFlags) {
	if commandLog != nil {
		return
	}
	cc := *c
	if cc.lc == nil {
		cc.lc, _ = loadLaunchConfig(c.cfgDir)
	}
	opts := cc.logsOptions()
	bridge := runningCommand == "mcp-memory"
	if !bridge {
		opts.MinLevel = max(opts.MinLevel, slog.LevelWarn)
	}
	h, err := logs.Open(cc.logsRoot(), opts)
	if err != nil {
		return
	}
	scrubLogSecrets(h, &cc)
	handler := h.Handler(slog.NewTextHandler(logs.ScrubWriter(os.Stderr), &slog.HandlerOptions{Level: logLevel()}))
	slog.SetDefault(slog.New(handler))
	logs.SetFallback(handler)
	var em event.Emitter = logs.AuditEmitter(h, func() (*store.Store, error) {
		key, err := chainKey(cc.cfgDir)
		if err != nil {
			return nil, err
		}
		return store.Open(filepath.Join(h.Root(), "logbook.db"), store.Options{BootID: runtrace.BootID(), ChainKey: key})
	})
	if bridge {
		em = hubEmitter{Emitter: em, hub: h}
	}
	event.Install(em)
	commandLog = h
}

type hubEmitter struct {
	event.Emitter
	hub *logs.Hub
}

func (e hubEmitter) Emit(ctx context.Context, ev *event.Event) { e.hub.Emit(ctx, ev) }

func closeCommandLog() {
	if commandLog != nil {
		_ = commandLog.Close()
	}
}

var routerBuildQuiet bool

func buildRouter(c *commonFlags, log *slog.Logger) (*model.Router, error) {
	switch c.backend {
	case "echo":
		reg := model.NewEmptyRegistry()
		for _, p := range echoProfilesFor(c) {
			if err := reg.Add(p); err != nil {
				return nil, fmt.Errorf("register echo profile %s: %w", p.ID, err)
			}
		}
		r := model.NewRouter(reg, log)
		r.RegisterBackend("echo", echo.New)
		return r, nil

	case "vllm":
		if c.vllmEndpoint == "" {
			reg, err := model.NewRegistry("")
			if err != nil {
				return nil, fmt.Errorf("load vllm registry: %w", err)
			}
			r := model.NewRouter(reg, log)
			r.RegisterBackend("vllm", vllm.New)
			return r, nil
		}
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
		return finishModelRouter(reg, c, log, map[string]model.BackendFactory{"anthropic": anthropic.New})

	case "claudecode":
		reg := model.NewEmptyRegistry()
		for _, p := range claudecodeGenProfiles(c.vllmEndpoint, c.vllmModel, c.genKind, c.reasoning, c.planCeiling) {
			if err := reg.Add(p); err != nil {
				return nil, fmt.Errorf("register claudecode profile %s: %w", p.ID, err)
			}
		}
		return finishModelRouter(reg, c, log, map[string]model.BackendFactory{"claudecode": claudecode.NewIn(closedRunDir(c.dataDir, "claude"))})

	default:
		return nil, fmt.Errorf("unknown backend %q (use echo, vllm, anthropic or claudecode)", c.backend)
	}
}

type degradeClass int

const (
	degradeNone degradeClass = iota
	degradeReachability
	degradeCredential
	degradeConfig
)

type degradedState struct {
	on    atomic.Bool
	class degradeClass
	cause string
}

func (d *degradedState) Degraded() bool { return d != nil && d.on.Load() }

func (d *degradedState) clear() {
	if d != nil {
		d.on.Store(false)
	}
}

func buildRouterResilient(c *commonFlags, log *slog.Logger) (*model.Router, *degradedState, string, error) {
	r, err := buildRouter(c, log)
	if err == nil {
		return r, nil, "", nil
	}
	cause := err.Error()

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

func finishModelRouter(reg *model.Registry, c *commonFlags, log *slog.Logger, genFactories map[string]model.BackendFactory) (*model.Router, error) {
	if err := applyProviderLimits(reg, c.maxToolResult, c.lazyAbove, c.skillsInline, c.scriptToolsOn()); err != nil {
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
	r.RegisterBackend("vllm", vllm.New)
	if usesEcho {
		r.RegisterBackend("echo", echo.New)
	}
	return r, nil
}

func launchLazyTools(lc *launchConfig) *bool {
	if lc == nil {
		return nil
	}
	return lc.LazyTools
}

func titlesOn(lc *launchConfig) bool {
	return lc == nil || lc.ConversationTitles == nil || *lc.ConversationTitles
}

func followTitles(cfgDir string, lc *launchConfig) func() bool {
	var on atomic.Bool
	on.Store(titlesOn(lc))
	read := followLaunchConfig(cfgDir)
	return func() bool {
		if lc, err := read(); err == nil {
			on.Store(titlesOn(lc))
		}
		return on.Load()
	}
}

func scriptToolsOn(lc *launchConfig, p *providerConfig) bool {
	if p != nil && p.ScriptTools != nil {
		return *p.ScriptTools
	}
	return lc != nil && lc.ScriptTools
}

func scriptToolsSomewhere(lc *launchConfig) bool {
	if lc == nil {
		return false
	}
	for _, p := range lc.Providers {
		if scriptToolsOn(lc, p) {
			return true
		}
	}
	return false
}

func (c *commonFlags) launchNow() *launchConfig {
	if lc, err := loadLaunchConfig(c.cfgDir); err == nil {
		return lc
	}
	return c.lc
}

func (c *commonFlags) scriptsSomewhereNow() bool { return scriptToolsSomewhere(c.launchNow()) }

func (c *commonFlags) hardTurnsRoutedNow() bool {
	rc, err := resolveRouteConfig(c.launchNow())
	if err != nil || !rc.Enabled {
		return false
	}
	for _, a := range rc.Agents {
		if a.Mode == route.ModeActive {
			return true
		}
	}
	return rc.Assist || rc.Mode != route.ModeShadow
}

func echoProfilesFor(c *commonFlags) []model.Profile {
	ps := echoProfiles()
	for i := range ps {
		ps[i].ScriptTools = c.scriptToolsOn()
	}
	return ps
}

func (c *commonFlags) scriptToolsOn() bool {
	if c.lc != nil {
		return scriptToolsOn(c.lc, c.lc.Active())
	}
	return c.scriptTools
}

func applyProviderLimits(reg *model.Registry, tokens, lazyAbove int, skillsInline, scriptTools bool) error {
	if tokens == 0 && lazyAbove == 0 && !skillsInline && !scriptTools {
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
		p.ScriptTools = p.ScriptTools || scriptTools
		if err := reg.Upsert(p); err != nil {
			return fmt.Errorf("set max_tool_result_tokens / lazy_tools_above / skills_inline on %s: %w", id, err)
		}
	}
	return nil
}

func attachEmbedder(reg *model.Registry, c *commonFlags) (usesEcho bool, err error) {
	embedReachable := c.embedEndpoint != "" && c.embedModel != ""
	if embedReachable {
		pctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		if !reachable(pctx, c.embedEndpoint+"/v1/models") {
			embedReachable = false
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
		if c.lc != nil && c.lc.Embed != nil {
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

func semanticMemoryReady(ctx context.Context, c *commonFlags) bool {
	if c.embedEndpoint == "" || c.embedModel == "" {
		return false
	}
	pctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	return reachable(pctx, c.embedEndpoint+"/v1/models")
}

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

type memoryDown struct{ banner, brief string }

func (e *memoryDown) Error() string { return e.banner }
func (e *memoryDown) Brief() string { return e.brief }

func anthropicGenProfiles(endpoint, modelID, apiKey, providerKind string, planCeiling int) []model.Profile {
	if endpoint == "" {
		endpoint = "https://api.anthropic.com"
	}
	if providerKind == "" {
		providerKind = "anthropic"
	}
	ceiling := max(planCeiling, 0)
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
			ToolFormat:               "openai",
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
	if m, ok := servedModelFor(pk, endpoint, apiKey, modelID); ok {
		c.vllmModel, c.contextLen = m.ID, m.MaxLen
	}
	gen, factories, err := genProfiles(c)
	if err != nil {
		return fmt.Errorf("judge %q: %w", kind, err)
	}
	if len(gen) == 0 {
		return fmt.Errorf("judge %q: no profile built", kind)
	}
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

func genProfiles(c *commonFlags) ([]model.Profile, map[string]model.BackendFactory, error) {
	gen, factories, err := buildGenProfiles(c)
	for i := range gen {
		gen[i].Vision = c.vision
		gen[i].MaxToolResultTokens = c.maxToolResult
		gen[i].LazyToolsAbove = c.lazyAbove
		gen[i].SkillsInline = c.skillsInline
		gen[i].ScriptTools = c.scriptToolsOn()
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
			map[string]model.BackendFactory{"claudecode": claudecode.NewIn(closedRunDir(c.dataDir, "claude"))}, nil
	default:
		return nil, nil, fmt.Errorf("unknown backend %q", c.backend)
	}
}

func closedParent(dataDir, name string) string {
	if dataDir == "" {
		_, dataDir = defaultExecProfiles.dirs()
	}
	if dataDir == "" {
		return ""
	}
	return filepath.Join(resolvedPath(dataDir), name)
}

func closedRunDir(dataDir, name string) func() (string, error) {
	return func() (string, error) {
		parent := closedParent(dataDir, name)
		if parent == "" {
			return os.MkdirTemp("", "tenant-"+name+"-")
		}
		return newRunDir(parent, false)
	}
}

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
	ceiling := max(planCeiling, 0)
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

type genProfileOpts struct {
	endpoint, model, toolFmt, apiKey, chatPath string
	providerKind                               string
	reasoning                                  string
	estimateOnly                               bool
	forceHTTP1                                 bool
	requestTimeout                             time.Duration
	contextLen                                 int
	planCeiling                                int
}

func vllmGenProfiles(o genProfileOpts) []model.Profile {
	if o.toolFmt == "" {
		o.toolFmt = "gemma"
	}
	if o.toolFmt == toolfmt.Auto {
		o.toolFmt = firstNonEmpty(toolfmt.ForModel(o.model), "openai")
	}
	if o.providerKind == "" {
		o.providerKind = "vllm"
	}
	ctxLen := o.contextLen
	if ctxLen <= 0 {
		ctxLen = 131072
	}
	opBudget := ctxLen * 8 / 10
	ceiling := max(o.planCeiling, 0)
	base := func(id string, role model.Role, respReserve int) model.Profile {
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
			SupportsGrammar:          !o.estimateOnly,
			MaxToolsPerCall:          12,
			MaxParallelTools:         3,
			PlanLoopCeiling:          ceiling,
		}
	}
	return []model.Profile{
		base("vllm-planner", model.RolePlanner, 80000),
		base("vllm-executor", model.RoleExecutor, 16000),
		base("vllm-summarizer", model.RoleSummarizer, 4096),
	}
}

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
		EstimateTokensOnly:       true,
		ContextLength:            8192,
		OperationalContextBudget: 8192,
		ToolFormat:               "openai",
		EmbedDim:                 dim,
	}
}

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
