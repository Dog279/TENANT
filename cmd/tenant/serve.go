package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"tenant/internal/agent"
	"tenant/internal/cron"
	"tenant/internal/dashboard"
	"tenant/internal/improve"
	"tenant/internal/lifecycle"
	"tenant/internal/logs"
	"tenant/internal/memory/archive"
	"tenant/internal/memory/compress"
	"tenant/internal/memory/distill"
	"tenant/internal/memory/skills"
	"tenant/internal/memory/sme"
	"tenant/internal/memory/soul"
	usagestore "tenant/internal/memory/usage"
	"tenant/internal/memory/userprofile"
	"tenant/internal/memory/working"
	"tenant/internal/model"
	"tenant/internal/orchestra"
	cronplugin "tenant/internal/plugins/cron"
	"tenant/internal/plugins/web"
	"tenant/internal/sandbox"
)

var serveStopBudget = 5 * time.Second

var serveStopping atomic.Bool

func serveOnce(ctx context.Context, args []string) (err error) {
	began := time.Now()
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	c := bindCommon(fs)
	pf := bindPluginFlags(fs)
	selfImprove := fs.Bool("self-improve", true, "run background self-improvement (distill/consolidate/profile/skills)")
	distillEvery := fs.Duration("distill-every", 10*time.Minute, "distillation + skill-induction cadence")
	profileEvery := fs.Duration("profile-every", 15*time.Minute, "user-profile re-synthesis cadence (LLM call)")
	evalEvery := fs.Duration("eval-every", 0, "nightly eval cadence (0=off; e.g. 24h); needs --self-improve")
	dashboardOn := fs.Bool("dashboard", true, "serve the web control panel (the hub's control + chat + approval surface)")
	dashboardAddr := fs.String("dashboard-addr", "", "dashboard listen address (default 127.0.0.1:9770)")
	var dashboardLAN lanFlag
	fs.Var(&dashboardLAN, "dashboard-lan", "also serve the dashboard to the local network over HTTPS, for this run: --dashboard-lan, or --dashboard-lan=HOST:PORT (default "+defaultDashboardLANAddr+"; off unless set here, by /dashboard serve lan or by dashboard.lan in config.json)")
	allowNoMemory := fs.Bool("allow-no-memory", false, "start even when semantic memory (embeddings) is down — runs amnesiac (no real vector recall)")
	stopBudget := fs.Duration("stop-budget", 5*time.Second, "how long a stop may take before the teardown is cut short (the unit `tenant service install` writes passes the OS's grace)")
	hidden := fs.Bool("hidden", false, "Windows: hide the console window (the logon task passes it)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	serveStopBudget = *stopBudget
	if err := c.resolveDirs(); err != nil {
		return err
	}
	notStarted := func(err error) error {
		if startUnseen(*hidden) {
			reportNotStarted(ctx, c, sysNotStarted, "serve", err)
		}
		return err
	}
	serveDataDir = c.dataDir
	kept := serveKept()
	var sessionEnding <-chan struct{}
	var sessionErr error
	if kept {
		sessionEnding = stdinClosed()
	} else {
		sessionEnding, sessionErr = watchSessionEnd("serve", c.dataDir, *hidden)
		serveSessionEnding = sessionEnding
	}
	if err := startGate(ctx, c, "serve", !*hidden); err != nil {
		return err
	}
	if err := c.resolveConfig(); err != nil {
		return notStarted(err)
	}
	applyPluginConfig(c, pf)
	expandPluginPaths(pf)
	if !*allowNoMemory && c.backend != "echo" && !semanticMemoryReady(ctx, c) {
		return notStarted(memoryDownError(c))
	}

	hub, log, herr := openLogHub(c, slog.NewTextHandler(logs.ScrubWriter(os.Stderr), &slog.HandlerOptions{Level: logLevel()}))
	if herr != nil {
		sysUnavailable.Log(ctx, "component", "the log folder", "effect", "logging to memory only", "err", herr)
		fmt.Println("• logs: " + herr.Error() + " — logging to memory only")
	}
	scrubLogSecrets(hub, c)
	defer hub.Close()
	if sessionErr != nil {
		log.Warn("a logoff or shutdown will end serve without a clean stop", "err", sessionErr)
	}
	sigCtx, stopSignals := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	ctx, cancel := context.WithCancel(context.WithoutCancel(sigCtx))
	stop := func() { stopSignals(); cancel() }
	defer stop()
	var again <-chan struct{}
	if !kept {
		again = watchServeRestart(ctx, c.dataDir, began)
	}
	go func() {
		select {
		case <-sigCtx.Done():
		case <-sessionEnding:
		case <-again:
			serveRestartAsked.Store(true)
		}
		serveStopping.Store(true)
		cancel()
	}()
	hub.Start(ctx)
	startRetention(ctx, c)
	sandbox.SetContainerDefaults(containerOptions(c, true))
	go func() {
		n, serr := sandbox.SweepContainers(ctx)
		switch {
		case serr != nil && ctx.Err() == nil:
			log.Warn("sandbox: could not sweep leftover containers", "err", serr)
		case serr == nil && n > 0:
			log.Info("sandbox: swept leftover containers from a previous run", "count", n)
		}
	}()

	life := lifecycle.New(log)
	defer life.Shutdown()
	run := beginRun(ctx, "serve")
	warnSecretEnvironment(ctx, c.lc)
	defer run.failed(&err)
	stats := newToolStats(c.dataDir, "serve")
	onPanic := startBootRecord(hub, life, "serve", stats.StartPersist(time.Minute))
	defer onPanic()
	startUpdateCheck(ctx, life, c)

	sysCh := make(chan string, 64)
	pushSys := func(s string) { feedLine(hub, sysCh, "system", s) }
	warnUnprotected(ctx, c, hub, sysCh)
	signInNotice = pushSys
	hub.OnAlert(pushSys)
	go func() {
		for {
			select {
			case s := <-sysCh:
				fmt.Println("• " + logs.Scrub(s))
			case <-ctx.Done():
				return
			}
		}
	}()

	for _, ln := range ensureSetup(c, pf) {
		pushSys("setup: " + ln)
	}
	for _, ln := range healthCheck(ctx, c) {
		pushSys(ln)
	}

	router, degraded, degradedBanner, err := buildRouterResilient(c, log.With("source", "model"))
	if err != nil {
		return err
	}
	if degraded.Degraded() {
		pushSys(degradedBanner)
		c.backend = "echo"
		pushSys("echo: responses are deterministic stubs — not a real model.")
	}
	startEmbedWatch(ctx, router, pushSys)

	st, closeStores, err := openStores(c)
	if err != nil {
		return err
	}
	life.AddFunc(lifecycle.Release, "stores", closeStores)

	usageStore, uerr := usagestore.Open(filepath.Join(c.dataDir, "usage.db"))
	if uerr != nil {
		sysUnavailable.Log(ctx, "component", "usage ledger", "effect", "token usage is not recorded", "err", uerr)
	} else {
		life.Add(lifecycle.Release, "usage ledger", usageStore.Close)
	}

	broker := newApprovalBroker(log.With("source", "approvals"))
	life.AddFunc(lifecycle.Unblock, "pending approvals", broker.DenyAll)
	seedFromFlags(broker, pf)
	stg, serr := loadSettings(c.cfgDir, c.agent)
	if serr != nil {
		sysConfigNotLoaded.Log(ctx, "path", settingsPath(c.cfgDir, c.agent), "fallback", "the defaults apply", "err", serr)
		pushSys("settings: " + serr.Error() + " — using defaults")
	}
	broker.LoadModes(stg.Permissions, stg.KnownCategories)
	var stgMu sync.Mutex
	saveSettings := func() {
		stgMu.Lock()
		defer stgMu.Unlock()
		saveSettingsOrTell(stg, c.cfgDir, c.agent, pushSys)
	}
	broker.SetPersist(persistModes(stg, &stgMu, c.cfgDir, c.agent, pushSys))
	if n := newCategoryNotice(broker.NewCategories(), "Review on the dashboard's Approvals & safety page."); n != "" {
		pushSys("permissions: " + n)
	}
	if n, skipped := defaultToolRules.Load(stg.ToolRules); skipped > 0 {
		pushSys(fmt.Sprintf("permissions: %d tool rule(s) loaded, %d invalid skipped", n, skipped))
	}
	defaultToolRules.SetPersist(func(rules map[string]string) {
		stgMu.Lock()
		stg.ToolRules = rules
		stgMu.Unlock()
		saveSettings()
	})
	loadExecSettings(c, pf, stg, &stgMu, pushSys)
	loadFleetSettings(stg, &stgMu, c.cfgDir, c.agent, pushSys)
	go watchSettings(ctx, c.cfgDir, c.agent, broker, defaultToolRules, &stgMu, stg, pushSys)

	teamWeb := webFlagsOf(pf).on
	webCfg := webConfig(c.cfgDir, c.dataDir, pf, c.lc)
	webPolicy := web.Policy{AllowInteract: webFlagsOf(pf).allowInteract}
	webFlagsOf(pf).on = false

	egressConfirm := originConfirm(broker.Confirm)
	mux, wikiIx, cleanupMux, err := buildToolMux(ctx, c, router, pf, egressConfirm, log)
	if err != nil {
		return err
	}
	life.AddFunc(lifecycle.Release, "tool mux", cleanupMux)

	skillStore, serr := skills.Open(filepath.Join(c.dataDir, "skills.db"))
	if serr != nil {
		return serr
	}
	life.Add(lifecycle.Release, "skills store", skillStore.Close)

	prof, _ := userprofile.Load(c.dataDir, c.agent)
	profSynth := &userprofile.Synthesizer{Router: router, Semantic: st.semantic, AgentID: c.agent}
	var profMu sync.Mutex
	refreshProfile := func(ctx context.Context) (bool, error) {
		profMu.Lock()
		defer profMu.Unlock()
		md, changed, err := profSynth.Run(ctx, prof)
		if err != nil || !changed {
			return changed, err
		}
		prof.Update(md)
		return true, prof.Save(c.dataDir)
	}
	noteProfile := func(fact string) {
		profMu.Lock()
		defer profMu.Unlock()
		prof.AppendRemembered(fact)
		if err := prof.Save(c.dataDir); err != nil {
			sysNotSaved.Log(ctx, "what", "the user profile", "err", err)
		}
	}

	skEmb, embProfile, _ := router.EmbedderForRole(ctx, model.RoleEmbedder)
	embedderID := string(embProfile.ID)
	mux.SetEmbedder(embedderID, skEmb)

	if err := installRouteBigRole(router, c.cfgDir, c.lc, c.planCeiling, log.With("source", "route")); err != nil {
		return err
	}
	installFallbackChain(router, c.cfgDir, c.lc, c.planCeiling, log.With("source", "model"))
	router.ProbeVision(context.Background(), false)
	router.SetFailoverObserver(func(ev model.FailoverEvent) {
		from := fallbackLabelToProvider(ev.From, c.lc.Provider)
		to := fallbackLabelToProvider(ev.To, c.lc.Provider)
		msg := fmt.Sprintf("⚠ model fallback: %s %s → using %s", from, ev.Reason, to)
		if errors.Is(ev.Err, model.ErrInsufficientBalance) {
			msg += " (recharge to restore)"
		}
		pushSys(msg)
	})

	for _, note := range mux.Restore(stg.Tools) {
		pushSys("settings: " + note)
	}
	mux.SetOnChange(func(snap map[string]bool) {
		stgMu.Lock()
		stg.Tools = snap
		stgMu.Unlock()
		saveSettings()
	})

	meta, merr := improve.OpenMeta(filepath.Join(c.dataDir, "tenant_meta.db"))
	if merr != nil {
		return merr
	}
	life.Add(lifecycle.Release, "improve meta", meta.Close)
	distiller := &distill.Distiller{Router: router, Episodic: st.episodic, Semantic: st.semantic, AgentID: c.agent}
	distillJob := improve.NewDistillJob(distiller, meta, c.agent)

	soulLive := soul.NewLive(st.soul)
	mainWorking := working.New()
	memCtl := memControl{
		episodic: st.episodic, semantic: st.semantic, skills: skillStore,
		embedder: skEmb, distill: distillJob, cfgDir: c.cfgDir, agentID: c.agent,
		dataDir: c.dataDir, embedderID: embedderID,
		refuse:         ownerReadGuard(c, pf),
		soulLive:       soulLive,
		profile:        prof,
		profileRefresh: refreshProfile,
		working:        mainWorking,
	}

	budgets := configuredBudgets(c.lc)
	bus := orchestra.NewBusWithHistoryCap(budgets.BusHistoryCap)
	life.AddFunc(lifecycle.Release, "team bus", bus.Close)
	bus.Register(c.agent)
	compressor := &compress.Compressor{Router: router}

	evBroker := agent.NewBroker(0)
	emit := func(ev agent.Event) {
		evBroker.Publish(ev)
		if e, ok := agent.EntryFor(ev); ok {
			hub.Log(e)
		}
	}

	subObserve := func(id string, e agent.Event) {
		switch e.Kind {
		case agent.EventToolCall, agent.EventToolResult, agent.EventFinal, agent.EventError, agent.EventTeamBudget:
			ev := e
			ev.Agent = id
			emit(ev)
		}
	}

	_, embProf, _ := router.EmbedderForRole(ctx, model.RoleEmbedder)
	var initialAgentProfiles map[string]*agentProfile
	if lcInit, err := loadLaunchConfig(c.cfgDir); err == nil {
		initialAgentProfiles = effectiveAgents(lcInit)
	} else {
		initialAgentProfiles = effectiveAgents(nil)
	}
	localSave := func(snap map[string]bool) {
		stgMu.Lock()
		if stg.Tools == nil {
			stg.Tools = map[string]bool{}
		}
		for k, v := range snap {
			stg.Tools[k] = v
		}
		stgMu.Unlock()
		saveSettings()
	}
	var routeRT *routeRuntime
	teamCfg := TeamConfig{
		LazyTools: launchLazyTools(c.lc),
		Bus:       bus, Router: router, Stores: st, Shared: mux, Skills: skillStore,
		Embedder: skEmb, EmbedderID: embedderID, Compressor: compressor, Profile: prof,
		OrchID: c.agent, Log: log, Observe: subObserve, Budgets: budgets,
		ConfirmSensitiveEgress: egressConfirm,
		Web:                    teamWeb, WebConfig: webCfg, WebPolicy: webPolicy,
		Shots:         filepath.Join(c.dataDir, "screenshots"),
		AgentProfiles: initialAgentProfiles,
		SpawnRole: func(ctx context.Context, task string) (model.Role, bool) {
			if routeRT == nil {
				return "", false
			}
			return routeRT.SpawnRole(ctx, task)
		},
		CfgDir:        c.cfgDir,
		EmbedProfile:  embProf,
		LocalRestore:  stg.Tools,
		LocalOnChange: localSave,
	}
	rt := newTeamRuntime(teamCfg)
	life.AddFunc(lifecycle.Release, "team runtime", rt.Close)

	mainLocal, mainTools := newToolMux(), composite{}
	mainLocal.Add("orchestrator", spawnTool{rt: rt, own: mainLocal})
	mainLocal.Add("team", orchestra.CommsTool{Bus: bus, Self: c.agent})
	mainLocal.Add("memory", memoryTool{sem: st.semantic, emb: skEmb, embedderID: embedderID, agentID: c.agent, note: noteProfile})
	mainLocal.Add("skills", skillTool{st: skillStore, emb: skEmb, agentID: c.agent, tools: &mainTools})
	mainLocal.Add("recall", &recallTool{episodic: st.episodic, semantic: st.semantic, archive: st.archive.Reader(), emb: skEmb, embedderID: embedderID, agentID: c.agent})
	rt.addWebTool(mainLocal, c.agent)
	mux.EnableStats(stats)
	mainLocal.EnableStats(stats)
	wireFleetTools()
	mainTools = composite{shared: mux, local: mainLocal, budget: rt.budget, agentID: c.agent, refresh: fleetToolSync(mainLocal, mux),
		router: router, scriptsSomewhere: c.scriptsSomewhereNow, hardTurnsRouted: c.hardTurnsRoutedNow}

	go func() {
		cursor := 0
		for {
			select {
			case _, ok := <-bus.Notify():
				if !ok {
					return
				}
				var msgs []orchestra.Message
				msgs, cursor = bus.Since(cursor)
				for _, m := range msgs {
					to := m.To
					if m.Broadcast() {
						to = "team"
					}
					emit(agent.Event{Kind: agent.EventBus, Agent: m.From, Text: "→ " + to + ": " + m.Content})
				}
			case <-ctx.Done():
				return
			}
		}
	}()

	mainPrompt := serveSystemPrompt(nil, len(mainTools.All()) > 0)
	sysPrompt := mainPrompt + renderAgentsForOrchestrator(initialAgentProfiles)

	var smeStore *sme.Store
	smeLive := sme.NewLive()
	if st.semantic != nil {
		if s, serr := sme.New(st.semantic.DB()); serr == nil {
			smeStore = s
			if rendered, rerr := s.RenderActive(ctx, "", c.agent); rerr == nil && rendered != "" {
				smeLive.Set(rendered)
			}
		} else {
			sysUnavailable.Log(ctx, "component", "project SME", "effect", "no project SME in the prompt", "err", serr)
		}
	}

	routeRT, err = newRouteRuntime(c.lc, c.cfgDir, c.dataDir, router, log.With("source", "route"))
	if err != nil {
		return err
	}
	routeRT.feed.Store(&emit)
	if err := routeRT.BindConfiguredForce(); err != nil {
		return err
	}
	observeMain := func(e agent.Event) {
		if e.Kind == agent.EventUsage {
			recordUsage(ctx, usageStore, c, e.PromptTokens, e.CompletionTokens, e.TraceID)
		}
		rt.ObserveMain(e, emit)
	}
	judge := judgeLoopFor(c)
	ag, err := agent.New(agent.Config{
		AgentID:  c.agent,
		Router:   router,
		SoulLive: soulLive,
		Working:  mainWorking,
		Archive:  st.archive,
		Origin:   archive.OriginOperator,
		Episodic: st.episodic,
		Semantic: st.semantic,
		Runs:     st.runs,
		Tools:    mainTools,
		Dispatcher: &agent.RetryDecorator{
			Inner:      mainTools,
			Eligible:   agent.DefaultEligibleTransient,
			Backoff:    time.Second,
			MaxRetries: 1,
			Observer:   emit,
		},
		ConfirmSensitiveEgress: egressConfirm,
		StaysInternal:          rt.spawnStaysInternal,
		Logger:                 log.With("source", "turns"),
		Stream:                 true,
		Observer:               observeMain,
		RouteHook:              routeRT.Hook(),
		Judge:                  judge,
		RouteActive:            routeRT.Active,
		RouteSticky:            routeRT.Sticky,
		LazyTools:              launchLazyTools(c.lc),
		PerTurnToolRanking:     c.lc.PerTurnToolRanking,
		Skills:                 skillRetriever{st: skillStore, agentID: c.agent, tools: mainTools},
		SystemPrompt:           mainPrompt,
		RenderAgents:           func() string { return renderAgentsForOrchestrator(rt.AgentProfiles()) + fleetRoster() },
		OnEpisode:              fleetOnEpisode,
		TitlesUntil:            ctx,
		TitlesOn:               followTitles(c.cfgDir, c.lc),
		OnSessionLoad:          broker.DropSessionGrants,
		Compactor:              compressor,
		UserProfile:            prof,
		Stopping:               serveStopping.Load,
		RenderProjectSME:       smeLive.String,
	})
	if err != nil {
		return err
	}
	memCtl.expand = ag.ExpandLatestCompaction

	turnSchedCfg := turnSchedulerConfig{}
	if c.lc != nil {
		turnSchedCfg = c.lc.TurnScheduler
	}
	gated := newTurnGateConfigured(ag, turnSchedCfg)
	lifecycle.Track(ctx, "turn gate", lifecycle.Subsystem, "turns", lifecycle.Running, nil)

	deliver := newDeliverRouter(c.cfgDir, c.lc, pushSys)

	var (
		cronEngine  *cron.Engine
		dashCronCtl dashboard.CronControl
	)
	var cronCatchup bool
	cronLoc := time.Local
	cronExecGate := &execGate{}
	if c.lc != nil {
		cronExecGate.set(c.lc.Cron.AllowExec)
		cronCatchup = c.lc.Cron.Catchup
		if tz := strings.TrimSpace(c.lc.Cron.Timezone); tz != "" {
			if loc, lerr := time.LoadLocation(tz); lerr != nil {
				pushSys("cron: bad timezone " + tz + " — using server local time")
			} else {
				cronLoc = loc
			}
		}
	}
	if cronRunner, cerr := buildCronRunner(cronAgentDeps{
		lazyTools:     launchLazyTools(c.lc),
		router:        router,
		soulLive:      soulLive,
		runs:          st.runs,
		skills:        skillRetriever{st: skillStore, agentID: c.agent},
		compactor:     compressor,
		userProfile:   prof,
		fullReg:       mainTools,
		fullDisp:      mainTools,
		staysInternal: rt.spawnStaysInternal,
		sysPrompt:     sysPrompt,
		log:           log.With("source", "cron"),
		routeHook:     routeRT.Hook(),
		routeActive:   routeRT.Active,
		routeSticky:   routeRT.Sticky,
		events:        emit,
		cfgDir:        c.cfgDir,
		dataDir:       c.dataDir,
		allowExec:     cronExecGate,
		writeRoots:    cronWriteRoots(wikiIx),
		setups:        newCronSetups(c, skillStore),
		authProblems:  mcpAuthProblemsFn(c.cfgDir, mainTools),
		violations:    sandboxViolationsSince(hub),
		ask:           broker.Ask,
		stopping:      serveStopping.Load,
	}); cerr != nil {
		pushSys("cron: disabled (" + cerr.Error() + ")")
	} else {
		cronEngine = cron.NewEngine(cronJobDefs(c.lc), cronRunner, cronSaveJobs(c.cfgDir, c.lc))
		cronEngine.SetDefaults(cronDefaultsFrom(c.lc))
		cronEngine.SetPaused(degraded.Degraded)
		cronHist := loadCronHistory(c.dataDir)
		cronEngine.Prime(cron.PrimeOptions{
			Location: cronLoc,
			Catchup:  cronCatchup,
			PerRun:   cronPerRun(c.lc),
			History:  cronHist,
			HistoryPersist: func(r cron.RunRecord) error {
				return appendCronHistory(c.dataDir, r)
			},
		})
		cronEngine.SetNotify(deliver.cronRun)
		cronMgr := newCronManager(ctx, cronEngine, cronExecGate, cronSaveExec(c.cfgDir, c.lc))
		cronMgr.useImprove(c, skillStore, st.runs, router)
		cronMgr.usePerms(c.cfgDir, c.lc)
		cronMgr.named = cronSecretNames(c, pf)
		cronMgr.trackFleet(ctx, fleetJobsOptions{dataDir: c.dataDir, perRun: cronPerRun(c.lc), zone: cronLoc.String(),
			tell: deliver.cronRun, history: cronHist, mgr: fleetManager, store: fleetStore})
		mainLocal.Add("cron", cronplugin.NewDispatcher(cronMgr, newCronGate(broker, mux.MCPConfirm(), cronMgr)))
		dashCronCtl = dashCron{cronMgr}
		if serr := cronEngine.Start(ctx); serr != nil {
			pushSys("cron: scheduler did not start (" + serr.Error() + ")")
		}
		life.StartFunc(lifecycle.Drain, "cron", lifecycle.Subsystem, "cron", cronEngine.Stop)
	}

	mcpCtl := newMCPControl(mux, c.cfgDir, c.lc)
	mainLocal.Add("connectors", newMCPToolPlugin(mcpCtl.forModel(), mux.MCPConfirm()))

	modelCtl := &modelControl{cfgDir: c.cfgDir, dataDir: c.dataDir, agentID: c.agent, ag: ag, log: log.With("source", "model"), degraded: degraded, judge: judge}
	modelCtl.reinstallEmbedder = func(ctx context.Context) {
		emb, prof, err := router.EmbedderForRole(ctx, model.RoleEmbedder)
		if err != nil {
			sysUnavailable.Log(ctx, "component", "the new embedder", "effect", "tool ranking keeps the old one", "err", err)
			return
		}
		mux.SetEmbedder(string(prof.ID), emb)
		mux.PrecomputeEmbeddings(ctx)
	}
	go watchCredentials(ctx, c.cfgDir, modelCtl, degraded, pushSys)

	broker.SetEvents(emit)

	dcfg, _ := resolveDashboardConfig(c.lc, true, *dashboardOn, *dashboardAddr)
	dcfg.Auth, err = resolveDashboardAuth(c.cfgDir, dcfg.Auth)
	if err != nil {
		return err
	}
	dashMgr := &dashboardManager{
		base:        ctx,
		cfg:         dcfg,
		runner:      gated,
		transcript:  ag.Conversation,
		chat:        dashChat(c, pf, ag, modelCtl, st.episodic),
		chats:       dashChatSessions{ix: archive.NewSessionIndex(st.archive, c.agent), ag: ag, titles: followTitles(c.cfgDir, c.lc)},
		tools:       dashTools{mainTools},
		mem:         dashMemory{memCtl},
		cron:        dashCronCtl,
		desktop:     desktopCtl{mux: mux, cfgDir: c.cfgDir, lc: c.lc},
		githubRepos: dashGitHubRepos{c: githubTUIControl{cfgDir: c.cfgDir, lc: c.lc}},
		secrets:     dashKeys{cfgDir: c.cfgDir, mc: modelCtl, surface: surfaceDashboard},
		skills:      dashSkill{c: skillControl{st: skillStore, emb: skEmb, agentID: c.agent, cfgDir: c.cfgDir, dataDir: c.dataDir}},
		models:      dashModel{mc: modelCtl},
		approvals:   broker,
		safety:      broker,
		safetyFacts: newSafetyFacts(),
		rules:       dashRules{defaultToolRules},
		fleet:       newDashFleet(c, stg, &stgMu),
		broker:      evBroker,
		logs:        hub,
		runs:        st.runs,
		rates:       tokenRates(c.cfgDir),
		security:    securityLogAPI(c),
		alerts:      alertRulesAPI(c),
		log:         log.With("source", "dashboard"),
		notify:      pushSys,
		lan:         newDashLAN(c, dashboardLAN),
		persist: func(enabled bool) error {
			if c.lc == nil {
				return nil
			}
			return persistLaunchConfig(c.cfgDir, c.lc, func(lc *launchConfig) { lc.Dashboard.Enabled = &enabled })
		},
	}
	life.Add(lifecycle.Intake, "dashboard", dashMgr.Shutdown)
	go dashMgr.followLAN(settingsWatchInterval)
	dashMgr.update = &dashSelfUpdate{c: c, addr: func() string { _, addr := dashMgr.Status(); return addr }}

	relayMgr, tgMgr := buildServeRelay(ctx, serveRelayDeps{
		c: c, router: router, soulLive: soulLive, stores: st, skills: skillStore, compressor: compressor, profile: prof, tools: mainTools,
		sysPrompt: sysPrompt, emit: emit, notify: pushSys, degraded: degraded, log: log.With("source", "discord"),
		routeHook: routeRT.Hook(), routeActive: routeRT.Active, routeSticky: routeRT.Sticky, stopping: serveStopping.Load, deliver: deliver})
	life.AddFunc(lifecycle.Intake, "discord relay", relayMgr.Shutdown)
	life.AddFunc(lifecycle.Intake, "telegram relay", tgMgr.Shutdown)

	imsgAllowMgr := buildServeIMessage(ctx, serveIMessageDeps{
		c: c, pf: pf, router: router, soulLive: soulLive, stores: st, skills: skillStore,
		compressor: compressor, profile: prof, tools: mainTools, sysPrompt: sysPrompt,
		meta: meta, broker: broker, degraded: degraded, emit: emit, notify: pushSys, log: log.With("source", "imessage"),
		routeHook: routeRT.Hook(), routeActive: routeRT.Active, routeSticky: routeRT.Sticky, stopping: serveStopping.Load,
	})
	dashMgr.access = dashAccess{im: imsgAllowMgr, relay: relayMgr, telegram: tgMgr, deliver: deliver}
	go resumeInterrupted(c.dataDir, map[string]sendFunc{"discord": relayMgr.sendTo, "telegram": tgMgr.sendTo, "imessage": imsgAllowMgr.sendTo}, pushSys)

	evalProg := &evalProgress{}
	sched, evalSched := buildServeImprove(ctx, serveImproveDeps{
		c: c, pf: pf, on: *selfImprove, router: router, soulLive: soulLive, distiller: distiller, distillJob: distillJob,
		skills: skillStore, embedder: skEmb, stores: st, sme: smeStore, smeLive: smeLive, refreshProfile: refreshProfile,
		degraded: degraded, feed: sysCh, distillEvery: *distillEvery, profileEvery: *profileEvery,
		evalEvery: *evalEvery, evalEverySet: fsVisited(fs, "eval-every"), log: log.With("source", "improve"),
		events: emit, evalProg: evalProg,
	})
	if sched != nil {
		life.StartFunc(lifecycle.Drain, "improve scheduler", lifecycle.Subsystem, "improve", sched.Stop)
	}
	dashMgr.eval = dashEval{ev: evalTUIControl{sched: evalSched, cfgDir: c.cfgDir, dataDir: c.dataDir}, quality: qualityModelCtl{cfgDir: c.cfgDir, planner: c.vllmModel}, prog: evalProg, effects: &skillEffects{c: c, pf: pf, st: skillStore, prog: evalProg, base: ctx}, checks: newOwnChecks(ctx, c, pf, st, router, log), loops: newDashLoops(ctx, c, pf, skillStore, router, soulLive, log)}
	dashMgr.mcp = dashMCP{m: mcpCtl}
	dashMgr.integrations = dashIntegrations{c: newSkillCfgControl(c.cfgDir, skillKinds, mainTools.SetPluginEnabled)}
	dashMgr.agents = newDashAgents(&agentControl{cfgDir: c.cfgDir, rt: rt})
	dashMgr.research = newServeDashResearch(ctx, life, teamCfg, rt,
		researchControl{ag: ag, wiki: wikiIx, opts: defaultResearchOpts()}, c.dataDir, teamWeb)

	dashAddr := ""
	if *dashboardOn {
		if addr, derr := dashMgr.EnableAtBoot(); derr != nil {
			pushSys("dashboard: " + derr.Error())
		} else {
			dashAddr = addr
			pushSys(dashboardServingLine(addr, c.cfgDir, c.lc))
		}
	}

	if c.lc != nil && c.lc.Tailscale.Serve {
		tsMgr := newTailscaleManager(ctx, dashMgr)
		if url, terr := tsMgr.reassertOnLaunch(); terr != nil {
			pushSys("tailscale: serve not restored — " + terr.Error())
		} else {
			pushSys("tailscale: dashboard republished to your tailnet at " + url)
		}
	}

	peerHostName, _ := os.Hostname()
	if peerHostName == "" {
		peerHostName = "this tenant"
	}
	peerEmb, _, _ := router.EmbedderForRole(ctx, model.RoleEmbedder)
	peerHealth := newPeerHealthRegistry()
	go (&peerHealthMonitor{cfgDir: c.cfgDir, reg: peerHealth}).run(ctx)
	peerDeps := peerToolDeps{
		selfName: peerHostName,
		semantic: st.semantic,
		episodic: st.episodic,
		embedder: peerEmb,
		wiki:     wikiIx,
		onAuth:   peerHealth.markInbound,
		onGrant:  peerHealth.markInboundGrant,
	}
	if c.lc != nil && c.lc.Peer.Listen != "" {
		bound, stopFn, perr := startPeerListenerAt(ctx, c, peerDeps, broker.AskPairing, c.lc.Peer.Listen)
		if perr != nil {
			pushSys("peer: listener not started — " + perr.Error())
		} else {
			life.AddFunc(lifecycle.Intake, "peer listener", stopFn)
			pushSys("peer: federation listener on " + bound)
		}
	}

	setFleetEmbedder(peerEmb)
	life.AddFunc(lifecycle.Intake, "fleet listener", startFleetHub(ctx, c, "serve", broker, pushSys, log.With("source", "fleet")))

	reconnectMon := &reconnectMonitor{cfgDir: c.cfgDir, feed: sysCh, ctx: ctx, log: log.With("source", "model")}
	if degraded.Degraded() && degraded.class == degradeReachability {
		reconnectMon.OnGenerationDown()
	}
	_ = reconnectMon

	fmt.Printf("tenant serve — agent=%s backend=%s; headless hub\n", c.agent, c.backend)
	if dashAddr != "" {
		fmt.Printf("dashboard (control + chat + approvals): http://%s\n", dashAddr)
		fmt.Println(dashboardTokenBanner(dcfg.Auth, c.cfgDir, c.lc, stdoutIsTerminal()))
	}
	fmt.Println("running 24/7; Ctrl-C / SIGTERM to stop")

	run.ready()
	<-ctx.Done()
	fmt.Println("\nshutting down…")
	err = life.ShutdownWithin(serveStopBudget)
	if !errors.Is(err, lifecycle.ErrStopBudget) {
		err = nil
	}
	run.stopped(ctx, err)
	return err
}

func serveSystemPrompt(agents map[string]*agentProfile, hasTools bool) string {
	p := "You are the user's personal assistant with long-term memory. Be concise " +
		"and direct. Use the assembled memory context to personalize your answers. " +
		"When the user asks you to remember something, or states a lasting preference or fact " +
		"about themselves or their work, call memory_remember to persist it as one durable " +
		"sentence — don't just acknowledge it. " +
		"For complex or multi-part work, you can spin up concurrent sub-agents with " +
		"spawn_agent(role, task): they run in parallel and talk over the team bus. Make each sub-agent's " +
		"task INDEPENDENT; YOU synthesize their results after team_await (call it ONCE — it BLOCKS until " +
		"the team finishes). " +
		"Never fabricate: ground claims in what you actually gathered; if a tool fails or you can't find " +
		"something, say so plainly rather than inventing facts or sources. " +
		"Your identity/soul is operator-only: you CANNOT change who you are or your operating rules."
	if hasTools {
		p += " You have tools available — use them when they help, and report plainly if an action is blocked by policy."
		p += searchPolicyPrompt()
	}
	return p + renderAgentsForOrchestrator(agents)
}
