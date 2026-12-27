package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"tenant/internal/fsperm"
	"tenant/internal/improve"
	"tenant/internal/logs/store"
	"tenant/internal/mcp"
	"tenant/internal/mcpserver"
	"tenant/internal/memory/episodic"
	"tenant/internal/memory/semantic"
	"tenant/internal/memory/skills"
	"tenant/internal/memory/sme"
	"tenant/internal/memory/soul"
	"tenant/internal/model"
	"tenant/internal/model/backend/vllm"
	"tenant/internal/plugins/mcpremote"
	"tenant/internal/research"
	"tenant/internal/sandbox"
	"tenant/internal/secrets"
)

type checkStatus int

const (
	statusOK checkStatus = iota
	statusWarn
	statusFail
	statusSkip
)

func (s checkStatus) tag() string {
	switch s {
	case statusOK:
		return "OK  "
	case statusWarn:
		return "WARN"
	case statusFail:
		return "FAIL"
	default:
		return "SKIP"
	}
}

type doctorCheck struct {
	Name string
	Run  func(context.Context, *doctorEnv) checkResult
}

type checkResult struct {
	Name   string      `json:"name"`
	Status checkStatus `json:"-"`
	Stat   string      `json:"status"`
	Detail string      `json:"detail"`
	Fix    string      `json:"fix,omitempty"`
	Fixed  bool        `json:"fixed,omitempty"`
}

type doctorEnv struct {
	c        *commonFlags
	deep     bool
	fix      bool
	httpc    *http.Client
	router   *model.Router
	episodic *episodic.Store
	semantic *semantic.Store
	skills   *skills.Store
	lc       *launchConfig

	logbook    *store.Store
	logbookErr error
}

func (e *doctorEnv) readCredentials() (*credentials, error) {
	return e.c.credentialsLoader()(e.c.cfgDir)
}

func (e *doctorEnv) resolveSecret(providerID string, auth authCfg) string {
	return resolveSecretWith(e.c.credentialsLoader(), e.c.cfgDir, providerID, auth)
}

func cmdDoctor(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	c := bindCommon(fs)
	deep := fs.Bool("deep", false, "include live network probes (tokenize, tool-calling, MCP self-loop)")
	fix := fs.Bool("fix", false, "apply safe, reversible repairs")
	asJSON := fs.Bool("json", false, "machine-readable output (for CI)")
	contextDebug := fs.String("context-debug", "", "trace what facts/episodes a query would retrieve, then exit (e.g. --context-debug \"what do I prefer\")")
	if err := fs.Parse(args); err != nil {
		return err
	}
	c.auditOnly = !*fix
	if err := c.resolve(); err != nil {
		return err
	}
	env := &doctorEnv{
		c:     c,
		deep:  *deep,
		fix:   *fix,
		httpc: &http.Client{Timeout: 12 * time.Second},
	}
	if r, err := buildRouter(c, newLogger()); err == nil {
		env.router = r
	}
	openEpisodic, openSemantic, openSkills := episodic.OpenExisting, semantic.OpenExisting, skills.OpenExisting
	if *fix {
		openEpisodic, openSemantic, openSkills = episodic.Open, semantic.Open, skills.Open
	}
	if es, err := openEpisodic(filepath.Join(c.dataDir, "episodes.db")); err == nil {
		env.episodic = es
		defer es.Close()
	}
	if ss, err := openSemantic(filepath.Join(c.dataDir, "facts.db")); err == nil {
		env.semantic = ss
		defer ss.Close()
	}
	if sk, err := openSkills(filepath.Join(c.dataDir, "skills.db")); err == nil {
		env.skills = sk
		defer sk.Close()
	}
	if env.logbook, env.logbookErr = store.Open(filepath.Join(c.logsRoot(), "logbook.db"), store.Options{ReadOnly: true}); env.logbook != nil {
		defer env.logbook.Close()
	}

	if strings.TrimSpace(*contextDebug) != "" {
		return runContextDebug(ctx, env, *contextDebug)
	}

	checks := []doctorCheck{
		{"directories", checkDirs},
		{"private data permissions", checkPrivatePermissions},
		{"launch config", checkLaunchConfig},
		{"secret storage protection", checkSecretProtection},
		{"process protection", checkProcessProtection},
		{"fleet memory keys", checkFleetKeys},
		{"credentials", checkCredentials},
		{"profiles/router", checkRouter},
		{"fallback health gating", checkHealthGating},
		{"generation endpoint", checkGenEndpoint},
		{"tokenize endpoint", checkTokenize},
		{"embedding endpoint", checkEmbedEndpoint},
		{"embedding dimension consistency", checkEmbedDim},
		{"sqlite stores", checkStores},
		{"db integrity", checkDBIntegrity},
		{"agent profiles", checkAgentProfiles},
		{"skills store", checkSkillsStore},
		{"research store", checkResearchStore},
		{"soul", checkSoul},
		{"exec sandbox", checkExecSandbox},
		{"container sandbox", checkContainerSandbox},
		{"log book location", checkLogbookLocation},
		{"log book integrity", checkLogbookIntegrity},
		{"log book size", checkLogbookSize},
		{"log book housekeeper", checkLogbookHousekeeper},
		{"log book mirror-only", checkLogbookMirrorOnly},
		{"log book losses", checkLogbookLosses},
	}
	checks = append(checks, pluginDoctorChecks()...)
	checks = append(checks, []doctorCheck{
		{"dashboard (if configured)", checkDashboard},
		{"serve liveness (if running)", checkServe},
		{"background service", checkService},
		{"update", checkUpdate},
		{"distill cursor", checkDistillCursor},
		{"project SME (memory)", checkProjectSME},
		{"tool-calling (deep)", checkToolCalling},
		{"mcp surface (deep)", checkMCPSurface},
		{"remote MCP auth", checkRemoteMCPAuth},
	}...)
	checks = append(checks, fleetDoctorChecks(c.cfgDir)...)

	results := make([]checkResult, 0, len(checks))
	for _, ck := range checks {
		r := ck.Run(ctx, env)
		r.Name = ck.Name
		r.Stat = strings.TrimSpace(r.Status.tag())
		results = append(results, r)
	}

	var nFail, nWarn int
	for _, r := range results {
		if r.Status == statusFail {
			nFail++
		}
		if r.Status == statusWarn {
			nWarn++
		}
	}

	if *asJSON {
		out := map[string]any{
			"checks": results, "fail": nFail, "warn": nWarn,
			"healthy": nFail == 0,
		}
		b, _ := json.MarshalIndent(out, "", "  ")
		fmt.Println(string(b))
	} else {
		fmt.Printf("tenant doctor — backend=%s agent=%s\n", c.backend, c.agent)
		fmt.Printf("  data:   %s\n  config: %s\n\n", c.dataDir, c.cfgDir)
		for _, r := range results {
			fmt.Printf("[%s] %s\n", r.Status.tag(), r.Name)
			if r.Detail != "" {
				fmt.Printf("       %s\n", r.Detail)
			}
			if r.Fix != "" && r.Status != statusOK {
				mark := "fix:"
				if r.Fixed {
					mark = "FIXED:"
				}
				fmt.Printf("       %s %s\n", mark, r.Fix)
			}
		}
		fmt.Printf("\nsummary: %d OK, %d WARN, %d FAIL", len(results)-nWarn-nFail, nWarn, nFail)
		if !*fix && (nFail > 0 || nWarn > 0) {
			fmt.Print("   (run `tenant doctor --fix` to auto-repair safe issues)")
		}
		fmt.Println()
	}

	if nFail > 0 {
		return fmt.Errorf("%d check(s) FAILED", nFail)
	}
	return nil
}

func checkExecSandbox(ctx context.Context, e *doctorEnv) checkResult {
	notes := loadSandboxProfiles(e.c)
	probes := probeExecSurfaces(ctx, e.c.cfgDir, e.c.dataDir)
	r := checkResult{Status: statusOK}
	for _, p := range probes {
		switch {
		case p.down():
			r.Status = statusFail
			r.Fix = "repair what the error names (`tenant sandbox selftest` tries the sandbox); Tenant tries again at the next command"
		case p.failsClosed():
			r.Status = statusFail
			r.Fix = "install what the error names (`tenant sandbox probe`), or set another backend for the surface in exec_profiles"
		case p.Error != "" && r.Status != statusFail:
			r.Status = statusWarn
			r.Fix = "repair what the error names (`tenant sandbox probe` has the detail): until then this dry run's commands run on the host"
		case p.Fallback != "" && r.Status == statusOK:
			r.Status = statusWarn
			r.Fix = "commands run without a sandbox (the built-in one is macOS-only; with Docker installed, set \"backend\": \"container\" under \"default\" in exec_profiles); `tenant sandbox probe` has the detail"
		}
	}
	lines := append(notes, execProfileLines(probes)...)
	lines = append(lines, envSecretLines(probes)...)
	lines = append(lines, ghLoginLines(probes)...)
	if on, off := networkSuggestion(probes); on != "" {
		lines = append(lines, on, off)
	}
	r.Detail = strings.Join(lines, "\n       ")
	return r
}

func checkContainerSandbox(ctx context.Context, e *doctorEnv) checkResult {
	loadSandboxProfiles(e.c)
	var surfaces []string
	for _, p := range probeExecSurfaces(ctx, e.c.cfgDir, e.c.dataDir) {
		if p.Backend == "container" {
			surfaces = append(surfaces, p.Surface)
		}
	}
	if len(surfaces) == 0 {
		return checkResult{Status: statusSkip, Detail: "no surface's exec profile uses the container backend"}
	}
	on := strings.Join(surfaces, ", ")
	be, err := sandbox.For("container")
	if err == nil {
		if a, ok := be.(sandbox.Available); ok {
			err = a.Available(ctx)
		}
	}
	if err != nil {
		r := checkResult{Status: statusFail, Detail: on + ": commands do not run: " + err.Error(),
			Fix: "`tenant sandbox probe` has the detail"}
		var u *sandbox.Unavailable
		if errors.As(err, &u) {
			r.Fix = u.Fix
		}
		return r
	}
	return checkResult{Status: statusOK, Detail: on + ": the engine meets the floors, the sandbox image is built and a container starts"}
}

func checkDirs(_ context.Context, e *doctorEnv) checkResult {
	r := checkResult{Status: statusOK, Detail: "data + config dirs present and writable"}
	for _, d := range []string{e.c.dataDir, e.c.cfgDir} {
		info, err := os.Stat(d)
		if err != nil || !info.IsDir() {
			if e.fix {
				if mkErr := fsperm.MkdirAll(d); mkErr == nil {
					r.Status, r.Fixed, r.Fix = statusWarn, true, "created "+d
					continue
				}
			}
			r.Status = statusFail
			r.Detail = "missing/inaccessible: " + d
			r.Fix = "mkdir -p " + d + " (or run with --fix)"
			return r
		}
		probe := filepath.Join(d, ".doctor-write-probe")
		if err := fsperm.WriteFile(probe, []byte("ok")); err != nil {
			r.Status, r.Detail = statusFail, d+" is not writable: "+err.Error()
			r.Fix = "check permissions / disk space on " + d
			return r
		}
		_ = os.Remove(probe)
	}
	return r
}

func checkPrivatePermissions(_ context.Context, e *doctorEnv) checkResult {
	if !fsperm.Supported() {
		return checkResult{
			Status: statusSkip,
			Detail: "POSIX modes do not represent Windows DACLs; DACL hardening is tracked by TEN-325",
		}
	}

	targets, err := privatePermissionTargets(e.c.dataDir, e.c.cfgDir, e.c.logsRoot())
	if err != nil {
		return checkResult{Status: statusFail, Detail: "permission target discovery failed: " + err.Error()}
	}

	issueCount := 0
	for _, target := range targets {
		var issues []fsperm.Issue
		if target.recursive {
			issues, err = fsperm.AuditTree(target.path)
		} else if issue, auditErr := fsperm.Audit(target.path); auditErr != nil {
			err = auditErr
		} else if issue != nil {
			issues = []fsperm.Issue{*issue}
		}
		if err != nil {
			return checkResult{
				Status: statusFail,
				Detail: "permission audit failed for " + target.path + ": " + err.Error(),
				Fix:    "check ownership and access to " + target.path,
			}
		}
		issueCount += len(issues)
	}
	if issueCount == 0 {
		return checkResult{Status: statusOK, Detail: "config/data directories and artifacts are owner-only"}
	}
	if !e.fix {
		return checkResult{
			Status: statusWarn,
			Detail: fmt.Sprintf("%d config/data path(s) exceed owner-only permissions", issueCount),
			Fix:    "run `tenant doctor --fix` to apply owner-only permissions",
		}
	}

	fixed := 0
	for _, target := range targets {
		n := 0
		if target.recursive {
			n, err = fsperm.RepairTree(target.path)
		} else if changed, repairErr := fsperm.Repair(target.path); repairErr != nil {
			err = repairErr
		} else if changed {
			n = 1
		}
		fixed += n
		if err != nil {
			return checkResult{
				Status: statusFail,
				Detail: fmt.Sprintf("repaired %d path(s), then failed at %s: %v", fixed, target.path, err),
				Fix:    "check ownership and retry `tenant doctor --fix`",
			}
		}
	}
	return checkResult{
		Status: statusWarn,
		Detail: fmt.Sprintf("tightened %d config/data path(s) to owner-only permissions", fixed),
		Fix:    "private permission migration applied",
		Fixed:  true,
	}
}

type permissionTarget struct {
	path      string
	recursive bool
}

func privatePermissionTargets(dataDir, cfgDir, logsRoot string) ([]permissionTarget, error) {
	if strings.TrimSpace(dataDir) == "" || strings.TrimSpace(cfgDir) == "" {
		return nil, errors.New("config and data roots must be resolved")
	}
	targets := []permissionTarget{{path: dataDir}, {path: cfgDir}}
	for _, name := range []string{"archive", "attachments", "research", "wiki", "screenshots", "eval-artifacts", ownChecksRoot, "logs"} {
		targets = append(targets, permissionTarget{path: filepath.Join(dataDir, name), recursive: true})
	}
	if logsRoot != "" && filepath.Clean(logsRoot) != filepath.Join(dataDir, "logs") && logsRootTooBroad(logsRoot, dataDir, cfgDir) == "" {
		targets = append(targets, permissionTarget{path: logsRoot, recursive: true})
	}
	for _, name := range []string{"soul", "mcp"} {
		targets = append(targets, permissionTarget{path: filepath.Join(cfgDir, name), recursive: true})
	}

	dataEntries, err := os.ReadDir(dataDir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	for _, entry := range dataEntries {
		name := entry.Name()
		if !entry.IsDir() && privateDataRootFile(name) {
			targets = append(targets, permissionTarget{path: filepath.Join(dataDir, name)})
		}
	}

	cfgEntries, err := os.ReadDir(cfgDir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	for _, entry := range cfgEntries {
		name := entry.Name()
		if !entry.IsDir() && privateConfigRootFile(name) {
			targets = append(targets, permissionTarget{path: filepath.Join(cfgDir, name)})
		}
	}
	return targets, nil
}

func privateDataRootFile(name string) bool {
	if strings.Contains(name, ".db") || strings.HasPrefix(name, "profile.") {
		return true
	}
	switch name {
	case "cron-history.json", "route-decisions.jsonl", "tui.log", "transcript.txt":
		return true
	}
	return pluginSecretName(pluginDataSecrets, name)
}

func privateConfigRootFile(name string) bool {
	if strings.HasPrefix(name, "settings.") && strings.HasSuffix(name, ".json") {
		return true
	}
	switch name {
	case "config.json", "credentials.json", "peers.json", "peer-cert.pem", "peer-key.pem", "logbook.key", "logbook.anchor":
		return true
	}
	return pluginSecretName(pluginConfigSecrets, name)
}

func checkRouter(_ context.Context, e *doctorEnv) checkResult {
	if e.router == nil {
		return checkResult{Status: statusFail,
			Detail: "router/registry failed to build",
			Fix:    "check --backend and (for vllm) --vllm-endpoint/--vllm-model flags"}
	}
	missing := []string{}
	for _, role := range []model.Role{model.RolePlanner, model.RoleEmbedder} {
		if _, err := e.router.ForRole(role); err != nil {
			missing = append(missing, string(role))
		}
	}
	if len(missing) > 0 {
		return checkResult{Status: statusFail,
			Detail: "no profile bound to role(s): " + strings.Join(missing, ", "),
			Fix:    "add a profile for each role, or use --backend echo for offline dev"}
	}
	return checkResult{Status: statusOK, Detail: "planner + embedder roles resolve"}
}

func checkHealthGating(_ context.Context, e *doctorEnv) checkResult {
	if e.lc == nil {
		return checkResult{Status: statusSkip, Detail: "launch config unavailable (see launch config check)"}
	}
	cfg := e.lc.HealthGating.ModelConfig()
	if cfg.SlowThreshold <= 0 {
		return checkResult{Status: statusSkip,
			Detail: "off (set health_gating.slow_threshold_ms in config.json to skip a slow model in the fallback chain)"}
	}
	desc := describeHealthGating(cfg)
	var chain []string
	for _, name := range e.lc.Fallbacks {
		name = strings.TrimSpace(name)
		if name != "" && name != e.lc.Provider && e.lc.Providers[name] != nil {
			chain = append(chain, name)
		}
	}
	if len(chain) == 0 {
		return checkResult{Status: statusWarn,
			Detail: desc + ", but no fallback provider is configured, so there is nothing to move to",
			Fix:    "`/model fallback <provider...>` or set \"fallbacks\" in config.json"}
	}
	if problems := e.lc.HealthGating.Problems(); len(problems) > 0 {
		return checkResult{Status: statusWarn,
			Detail: desc + "; " + strings.Join(problems, "; "),
			Fix:    "correct health_gating in config.json"}
	}
	return checkResult{Status: statusOK,
		Detail: desc + "; chain: " + firstNonEmpty(e.lc.Provider, "active") + " → " + strings.Join(chain, " → ")}
}

func checkGenEndpoint(ctx context.Context, e *doctorEnv) checkResult {
	if e.c.backend != "vllm" || e.c.vllmEndpoint == "" {
		return checkResult{Status: statusSkip, Detail: "not a remote vLLM backend (nothing to probe)"}
	}
	models, err := e.listModels(ctx, e.c.vllmEndpoint)
	if err != nil {
		return checkResult{Status: statusFail,
			Detail: fmt.Sprintf("%s unreachable: %v", e.c.vllmEndpoint, err),
			Fix:    "is the vLLM server up? check the host/port and network"}
	}
	if e.c.vllmModel != "" && !slices.Contains(models, e.c.vllmModel) {
		return checkResult{Status: statusWarn,
			Detail: fmt.Sprintf("model %q not in served list %v", e.c.vllmModel, models),
			Fix:    "set --vllm-model to one of the served ids"}
	}
	return checkResult{Status: statusOK,
		Detail: fmt.Sprintf("%s serving %v", e.c.vllmEndpoint, models)}
}

var tokenizePlatforms = map[string]string{vllm.DialectVLLM: "vLLM", vllm.DialectLlamaCpp: "llama.cpp"}

func checkTokenize(ctx context.Context, e *doctorEnv) checkResult {
	if e.c.backend != "vllm" || e.c.vllmEndpoint == "" {
		return checkResult{Status: statusSkip, Detail: "no OpenAI-compatible provider (TokenCount estimator used)"}
	}
	kind := e.c.genKind
	pk := providerKinds[kind]
	want := vllm.TokenizeDialect(kind, pk.EstimateTokens)
	if want == "" && !pk.Local {
		return checkResult{Status: statusSkip, Detail: pk.Label + " is hosted: serve budgets with a ~4-chars/token estimate"}
	}
	b, _ := vllm.New(ctx, model.Profile{
		ProviderKind: kind, Endpoint: e.c.vllmEndpoint, Model: e.c.vllmModel,
		APIKey: e.c.genAPIKey, ForceHTTP11: pk.ForceHTTP1,
	}, nil)
	backend, ok := b.(*vllm.Backend)
	if !ok {
		return checkResult{Status: statusSkip, Detail: "no vLLM backend to probe"}
	}
	order := []string{vllm.DialectVLLM, vllm.DialectLlamaCpp}
	if want == vllm.DialectLlamaCpp {
		order = []string{vllm.DialectLlamaCpp, vllm.DialectVLLM}
	}
	var speaks string
	var n int
	var wantErr error
	for _, d := range order {
		probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		got, err := backend.Tokenize(probeCtx, d, "doctor probe")
		cancel()
		if err == nil && got > 0 {
			speaks, n = d, got
			break
		}
		if d == want {
			wantErr = err
		}
		if errors.Is(err, model.ErrEndpointDown) || errors.Is(err, model.ErrCancelled) {
			break
		}
	}
	const estimate = "~4-chars/token estimate"
	switch {
	case speaks != "" && speaks == want:
		return checkResult{Status: statusOK, Detail: fmt.Sprintf("/tokenize OK (%s, probe=%d tok)", tokenizePlatforms[speaks], n)}
	case speaks != "" && want != "":
		return checkResult{Status: statusWarn,
			Detail: fmt.Sprintf("the server answers %s's /tokenize, not %s's, so serve can't count tokens and budgets with a %s",
				tokenizePlatforms[speaks], tokenizePlatforms[want], estimate),
			Fix: fmt.Sprintf("set this provider's kind to %q in config.json", speaks)}
	case speaks != "":
		return checkResult{Status: statusWarn,
			Detail: fmt.Sprintf("the server answers %s's /tokenize, but kind %q budgets with a %s", tokenizePlatforms[speaks], kind, estimate),
			Fix:    fmt.Sprintf("set this provider's kind to %q in config.json for exact token budgets", speaks)}
	case want == "":
		return checkResult{Status: statusSkip, Detail: pk.Label + " has no tokenize endpoint: serve budgets with a " + estimate}
	}
	detail := tokenizePlatforms[want] + "'s /tokenize answered without a count"
	if wantErr != nil {
		detail = tokenizePlatforms[want] + "'s /tokenize failed: " + clip(wantErr.Error(), 160)
	}
	fix := "fine for most use; exact budgets need a vLLM build with /tokenize"
	if want == vllm.DialectLlamaCpp {
		fix = "llama.cpp's server always has /tokenize: check that this endpoint is one"
	}
	return checkResult{Status: statusWarn, Detail: detail + "; budgeting falls back to a " + estimate, Fix: fix}
}

func checkEmbedEndpoint(ctx context.Context, e *doctorEnv) checkResult {
	if e.router == nil {
		return checkResult{Status: statusSkip, Detail: "router unavailable"}
	}
	emb, _, err := e.router.EmbedderForRole(ctx, model.RoleEmbedder)
	if err != nil {
		return checkResult{Status: statusFail, Detail: "embedder role unresolved: " + err.Error(),
			Fix: "set --embed-endpoint/--embed-model, or --backend echo"}
	}
	pctx, cancel := context.WithTimeout(ctx, embedWatchTimeout)
	defer cancel()
	v, err := emb.Embed(pctx, []string{"doctor probe"})
	if errors.Is(pctx.Err(), context.DeadlineExceeded) {
		return checkResult{Status: statusFail,
			Detail: "the embedder took the connection and returned no embedding in " + embedWatchTimeout.String(),
			Fix:    "restart the embedding server (Ollama: restart it, then check `ollama ps`)"}
	}
	if err != nil || len(v) != 1 || len(v[0]) == 0 {
		return checkResult{Status: statusFail,
			Detail: fmt.Sprintf("embedder produced no vector: %v", err),
			Fix:    "is the embeddings endpoint up? (Ollama: `ollama pull nomic-embed-text`)"}
	}
	return checkResult{Status: statusOK, Detail: fmt.Sprintf("embedder OK (dim=%d)", len(v[0]))}
}

func checkEmbedDim(ctx context.Context, e *doctorEnv) checkResult {
	if e.router == nil || e.episodic == nil || e.semantic == nil {
		return checkResult{Status: statusSkip, Detail: "stores/router unavailable"}
	}
	emb, _, err := e.router.EmbedderForRole(ctx, model.RoleEmbedder)
	if err != nil {
		return checkResult{Status: statusSkip, Detail: "embedder unresolved (see embedding endpoint check)"}
	}
	pctx, cancel := context.WithTimeout(ctx, embedWatchTimeout)
	defer cancel()
	v, err := emb.Embed(pctx, []string{"dim probe"})
	if err != nil || len(v) != 1 {
		return checkResult{Status: statusSkip, Detail: "could not get live embedder dim"}
	}
	liveDim := len(v[0])

	mismatches := []string{}
	if eps, _ := e.episodic.List(ctx, episodic.ListFilter{Limit: 1}); len(eps) == 1 && len(eps[0].Embedding) != liveDim {
		mismatches = append(mismatches, fmt.Sprintf("episodes.db stored=%dd", len(eps[0].Embedding)))
	}
	if fs, _ := e.semantic.List(ctx, semantic.ListFilter{Limit: 1}); len(fs) == 1 && len(fs[0].Embedding) != liveDim {
		mismatches = append(mismatches, fmt.Sprintf("facts.db stored=%dd", len(fs[0].Embedding)))
	}
	if len(mismatches) > 0 {
		return checkResult{Status: statusFail,
			Detail: fmt.Sprintf("embedder now produces %dd but %s — cosine returns 0 on length mismatch; retrieval is SILENTLY broken",
				liveDim, strings.Join(mismatches, ", ")),
			Fix: "run `tenant memory reembed` to re-embed stored vectors with the current embedder (recovers retrieval, keeps your data), or use a fresh --data dir to start clean"}
	}
	return checkResult{Status: statusOK, Detail: fmt.Sprintf("stored vectors match live embedder (%dd)", liveDim)}
}

func missingDataFiles(dataDir string, names ...string) []string {
	var missing []string
	for _, name := range names {
		if _, err := os.Stat(filepath.Join(dataDir, name)); os.IsNotExist(err) {
			missing = append(missing, name)
		}
	}
	return missing
}

func checkStores(ctx context.Context, e *doctorEnv) checkResult {
	if e.episodic == nil || e.semantic == nil {
		var unopened []string
		if e.episodic == nil {
			unopened = append(unopened, "episodes.db")
		}
		if e.semantic == nil {
			unopened = append(unopened, "facts.db")
		}
		if missing := missingDataFiles(e.c.dataDir, unopened...); len(missing) == len(unopened) {
			return checkResult{Status: statusSkip,
				Detail: strings.Join(missing, " / ") + " not created yet (Tenant creates them on first run)"}
		}
		return checkResult{Status: statusFail,
			Detail: "could not open episodes.db / facts.db",
			Fix:    "check the --data dir for corruption or permission issues"}
	}
	en, err1 := e.episodic.Count(ctx, true)
	fn, err2 := e.semantic.Count(ctx, true, true)
	if err1 != nil || err2 != nil {
		return checkResult{Status: statusFail,
			Detail: fmt.Sprintf("store query failed (ep=%v fact=%v)", err1, err2),
			Fix:    "the SQLite file may be corrupt — restore from backup or start fresh"}
	}
	return checkResult{Status: statusOK, Detail: fmt.Sprintf("episodes=%d facts=%d, queries OK", en, fn)}
}

func checkSoul(_ context.Context, e *doctorEnv) checkResult {
	_, err := soul.Load(e.c.cfgDir, e.c.agent)
	if err == nil {
		return checkResult{Status: statusOK, Detail: "soul TOML loads"}
	}
	if isNotFound(err) {
		return checkResult{Status: statusOK, Detail: "no saved soul (default scaffold will be used)"}
	}
	return checkResult{Status: statusFail,
		Detail: "soul TOML present but unparseable: " + err.Error(),
		Fix:    "fix the TOML at " + soul.Path(e.c.cfgDir, e.c.agent) + " (or delete it to regenerate)"}
}

func checkProjectSME(ctx context.Context, e *doctorEnv) checkResult {
	if e.semantic == nil {
		return checkResult{Status: statusSkip, Detail: "semantic store unavailable"}
	}
	reflectEvery := ""
	if e.lc != nil {
		reflectEvery = strings.TrimSpace(e.lc.Improve.ReflectEvery)
	}

	var protNote string
	if prot, live, err := e.semantic.MergeProtectedStats(ctx, e.c.agent); err == nil && live > 0 {
		frac := float64(prot) / float64(live)
		protNote = fmt.Sprintf("%d/%d facts merge-protected (%.0f%%)", prot, live, frac*100)
		if frac >= 0.7 {
			return checkResult{Status: statusWarn,
				Detail: protNote + " — consolidation may be starved",
				Fix:    "raise improve protectImportance, review pins, or /memory to inspect protected facts"}
		}
	}

	st, err := sme.New(e.semantic.DB())
	if err != nil {
		return checkResult{Status: statusWarn, Detail: "sme store init failed: " + err.Error()}
	}
	secs, err := st.ActiveSections(ctx, "", e.c.agent)
	if err != nil {
		return checkResult{Status: statusWarn, Detail: "sme query failed: " + err.Error()}
	}
	detail := protNote
	if reflectEvery == "" {
		if len(secs) == 0 {
			return checkResult{Status: statusOK,
				Detail: join(detail, "reflection off — no per-project SME maintained"),
				Fix:    "set improve.reflect_every (e.g. \"6h\") in config.json to synthesize a per-project SME"}
		}
		return checkResult{Status: statusOK, Detail: join(detail, fmt.Sprintf("SME present (%d sections); reflection currently off", len(secs)))}
	}
	if len(secs) == 0 {
		return checkResult{Status: statusWarn,
			Detail: join(detail, "reflect_every set but no SME doc yet"),
			Fix:    "give it a cycle — the ReflectionJob synthesizes the doc on its next run"}
	}
	stale := 7 * 24 * time.Hour
	if d, perr := time.ParseDuration(reflectEvery); perr == nil && d > 0 {
		stale = 5 * d
	}
	var newest time.Time
	for _, s := range secs {
		if s.UpdatedAt.After(newest) {
			newest = s.UpdatedAt
		}
	}
	age := time.Since(newest)
	if age > stale {
		return checkResult{Status: statusWarn,
			Detail: join(detail, fmt.Sprintf("SME doc is stale (%d sections, last updated %s ago)", len(secs), age.Round(time.Hour))),
			Fix:    "check the ReflectionJob is running (self-improve on, model reachable)"}
	}
	return checkResult{Status: statusOK, Detail: join(detail, fmt.Sprintf("SME fresh (%d sections, updated %s ago)", len(secs), age.Round(time.Hour)))}
}

func join(a, b string) string {
	if a == "" {
		return b
	}
	if b == "" {
		return a
	}
	return a + "; " + b
}

func checkDistillCursor(ctx context.Context, e *doctorEnv) checkResult {
	openMeta := improve.OpenMetaExisting
	if e.fix {
		openMeta = improve.OpenMeta
	}
	meta, err := openMeta(filepath.Join(e.c.dataDir, "tenant_meta.db"))
	if err != nil {
		return checkResult{Status: statusSkip, Detail: "meta store unavailable"}
	}
	defer meta.Close()
	key := "distill_cursor:" + e.c.agent
	cursor, ok, _ := meta.GetInt64(ctx, key)
	if !ok || cursor == 0 {
		return checkResult{Status: statusOK, Detail: "cursor unset/zero (distill will process from the start)"}
	}
	if e.episodic == nil {
		return checkResult{Status: statusSkip, Detail: "episodic store unavailable"}
	}
	n, _ := e.episodic.Count(ctx, true)
	if n == 0 {
		res := checkResult{Status: statusWarn,
			Detail: fmt.Sprintf("cursor=%d but episodes.db is empty — distill will skip forever", cursor),
			Fix:    "reset cursor to 0 (run with --fix)"}
		if e.fix {
			_ = meta.Set(ctx, key+":prev", fmt.Sprintf("%d", cursor))
			if err := meta.SetInt64(ctx, key, 0); err == nil {
				res.Fixed, res.Fix = true, fmt.Sprintf("reset cursor %d→0 (old value saved at %s:prev)", cursor, key)
			}
		}
		return res
	}
	return checkResult{Status: statusOK, Detail: fmt.Sprintf("cursor=%d, %d episode(s) in store", cursor, n)}
}

func checkToolCalling(ctx context.Context, e *doctorEnv) checkResult {
	if !e.deep {
		return checkResult{Status: statusSkip, Detail: "run with --deep for the live tool-calling probe"}
	}
	if e.router == nil {
		return checkResult{Status: statusSkip, Detail: "router unavailable"}
	}
	llm, _, err := e.router.LLMForRole(ctx, model.RolePlanner)
	if err != nil {
		return checkResult{Status: statusFail, Detail: "planner unresolved: " + err.Error()}
	}
	resp, err := llm.Generate(ctx, model.GenerateRequest{
		Messages: []model.Message{{Role: "user", Content: "Call the add tool with a=2 b=3."}},
		Tools: []model.ToolSpec{{
			Name: "add", Description: "add two integers",
			Parameters: json.RawMessage(`{"type":"object","properties":{"a":{"type":"integer"},"b":{"type":"integer"}},"required":["a","b"]}`),
		}},
		ToolChoice: model.ToolChoice{Mode: "required"},
	})
	if err != nil {
		return checkResult{Status: statusFail, Detail: "tool probe generate failed: " + err.Error(),
			Fix: "see the generation-endpoint check"}
	}
	if len(resp.ToolCalls) == 0 {
		return checkResult{Status: statusWarn,
			Detail: "model did not emit a tool call (no native parser AND toolfmt safety net missed it)",
			Fix:    "start vLLM with --enable-auto-tool-choice --tool-call-parser <fmt>, or set the right --vllm-tool-format"}
	}
	var m map[string]any
	if json.Unmarshal(resp.ToolCalls[0].Arguments, &m) != nil {
		return checkResult{Status: statusFail,
			Detail: "tool call emitted but arguments are not a usable JSON object",
			Fix:    "this should not happen post-hardening — file a bug with the raw response"}
	}
	return checkResult{Status: statusOK,
		Detail: fmt.Sprintf("native tool call OK: %s(%s)", resp.ToolCalls[0].Name, string(resp.ToolCalls[0].Arguments))}
}

func checkRemoteMCPAuth(_ context.Context, e *doctorEnv) checkResult {
	if e.lc == nil || len(e.lc.MCPRemotes) == 0 {
		return checkResult{Status: statusSkip, Detail: "no remote MCP connectors configured"}
	}
	cacheDir := filepath.Join(e.c.cfgDir, "mcp")
	var dead, unknown []string
	for _, u := range e.lc.MCPRemotes {
		h, ok := mcpremote.ReadHealth(cacheDir, u)
		switch {
		case !ok:
			unknown = append(unknown, u)
		case h.NeedsReauth:
			when := "unknown time"
			if !h.Since.IsZero() {
				when = h.Since.Format("2006-01-02 15:04 UTC")
			}
			dead = append(dead, fmt.Sprintf("%s (since %s) — fix: %s", u, when, mcpremote.FixCommand(e.c.cfgDir, u)))
		}
	}
	switch {
	case len(dead) > 0:
		return checkResult{Status: statusFail, Detail: "needs re-authorization: " + strings.Join(dead, "; ")}
	case len(unknown) > 0:
		return checkResult{Status: statusWarn, Detail: "never connected from this config dir (no cached token): " + strings.Join(unknown, ", ")}
	}
	return checkResult{Status: statusOK, Detail: fmt.Sprintf("%d connector(s) hold a valid cached sign-in", len(e.lc.MCPRemotes))}
}

func checkMCPSurface(ctx context.Context, e *doctorEnv) checkResult {
	if !e.deep {
		return checkResult{Status: statusSkip, Detail: "run with --deep for the in-process MCP self-check"}
	}
	if e.episodic == nil || e.semantic == nil {
		return checkResult{Status: statusSkip, Detail: "stores unavailable"}
	}
	srv, err := mcpserver.New(mcpserver.Config{
		AgentID: e.c.agent, SoulDir: e.c.cfgDir,
		Episodic: e.episodic, Semantic: e.semantic, Logger: newLogger(),
	})
	if err != nil {
		return checkResult{Status: statusFail, Detail: "mcpserver.New failed: " + err.Error()}
	}
	h := srv.Handler()
	if _, err := h.HandleRequest(ctx, mcp.MethodInitialize, nil); err != nil {
		return checkResult{Status: statusFail, Detail: "MCP initialize failed: " + err.Error()}
	}
	raw, err := h.HandleRequest(ctx, "tools/list", nil)
	if err != nil {
		return checkResult{Status: statusFail, Detail: "MCP tools/list failed: " + err.Error()}
	}
	var tl struct {
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
	}
	_ = json.Unmarshal(raw, &tl)
	if len(tl.Tools) == 0 {
		return checkResult{Status: statusWarn, Detail: "MCP responds but exposes no tools"}
	}
	return checkResult{Status: statusOK,
		Detail: fmt.Sprintf("MCP surface intact (initialize + tools/list, %d tool(s))", len(tl.Tools))}
}

func (e *doctorEnv) listModels(ctx context.Context, base string) ([]string, error) {
	var out struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := e.getJSON(ctx, strings.TrimRight(base, "/")+"/v1/models", &out); err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(out.Data))
	for _, d := range out.Data {
		ids = append(ids, d.ID)
	}
	return ids, nil
}

func (e *doctorEnv) getJSON(ctx context.Context, url string, out any) error {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	resp, err := e.httpc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func isNotFound(err error) bool {
	return errors.Is(err, soul.ErrNotFound)
}

func checkLaunchConfig(_ context.Context, e *doctorEnv) checkResult {
	lc, err := loadLaunchConfig(e.c.cfgDir)
	if err != nil {
		return checkResult{Status: statusFail,
			Detail: "config.json present but unparseable: " + err.Error(),
			Fix:    "fix or `rm " + launchConfigPath(e.c.cfgDir) + "` then `tenant setup`"}
	}
	e.lc = lc
	if lc.Provider == "" {
		return checkResult{Status: statusOK,
			Detail: "no active provider configured (defaults / flags used)"}
	}
	pc := lc.Providers[lc.Provider]
	if pc == nil {
		return checkResult{Status: statusFail,
			Detail: fmt.Sprintf("active provider %q is not in the providers map", lc.Provider),
			Fix:    "`tenant setup` or `tenant model use <name>` with a registered name"}
	}
	if _, ok := providerKinds[pc.Kind]; !ok {
		return checkResult{Status: statusFail,
			Detail: fmt.Sprintf("provider %q has unknown kind %q", lc.Provider, pc.Kind),
			Fix:    "edit config.json — kind must be one of: " + strings.Join(providerOrder, ", ")}
	}
	return checkResult{Status: statusOK,
		Detail: fmt.Sprintf("active=%s/%s (%s)", lc.Provider, pc.Kind, firstNonEmpty(pc.Model, "auto-detect"))}
}

func checkSecretProtection(_ context.Context, e *doctorEnv) checkResult {
	paths, err := managedSecrets(e.c.cfgDir, e.c.dataDir)
	if err != nil {
		return checkResult{Status: statusFail, Detail: err.Error()}
	}

	protected := 0
	mechanisms := map[string]bool{}
	var bad []string
	for _, item := range paths {
		report := secrets.Probe(item.path)
		if !report.Exists {
			if report.Detail != "not present" {
				bad = append(bad, item.label+": "+report.Detail)
			}
			continue
		}
		if !report.Protected {
			bad = append(bad, item.label+": "+report.Detail)
			continue
		}
		protected++
		mechanisms[report.Mechanism] = true
	}
	if len(bad) > 0 {
		return checkResult{
			Status: statusFail,
			Detail: "secret files without verified owner-only protection: " + strings.Join(bad, "; "),
			Fix:    "re-save the affected credential/token with Tenant, then rerun `tenant doctor`",
		}
	}
	if protected == 0 {
		return checkResult{Status: statusOK, Detail: "no at-rest secret files present"}
	}
	mechanismNames := make([]string, 0, len(mechanisms))
	for mechanism := range mechanisms {
		mechanismNames = append(mechanismNames, mechanism)
	}
	slices.Sort(mechanismNames)
	return checkResult{Status: statusOK, Detail: fmt.Sprintf("%d secret file(s) protected via %s", protected, strings.Join(mechanismNames, ", "))}
}

func checkCredentials(_ context.Context, e *doctorEnv) checkResult {
	creds, err := e.readCredentials()
	if err != nil {
		return checkResult{Status: statusFail,
			Detail: "credentials.json present but unparseable: " + err.Error(),
			Fix:    "rm " + credentialsPath(e.c.cfgDir) + " then re-run `tenant setup` for any keyed provider"}
	}
	if e.lc == nil {
		return checkResult{Status: statusOK, Detail: "credentials.json OK; no providers to validate"}
	}
	var missing []string
	for name, pc := range e.lc.Providers {
		pk, ok := providerKinds[pc.Kind]
		if !ok || !pk.NeedsKey {
			continue
		}
		if pc.Auth.KeyEnv == "" && !pc.Auth.Stored {
			missing = append(missing, fmt.Sprintf("%s (no auth configured)", name))
			continue
		}
		if pc.Auth.KeyEnv != "" {
			if os.Getenv(pc.Auth.KeyEnv) == "" {
				missing = append(missing, fmt.Sprintf("%s (env %s unset)", name, pc.Auth.KeyEnv))
			}
			continue
		}
		if creds.Get(name) == "" {
			missing = append(missing, fmt.Sprintf("%s (stored secret missing)", name))
		}
	}
	if len(missing) > 0 {
		return checkResult{Status: statusWarn,
			Detail: "keyed providers with missing secrets: " + strings.Join(missing, ", "),
			Fix:    "rerun `/model add-cloud <kind> <key>` (TUI) or `tenant model add <name> --kind <kind> --api-key <key>` (CLI)"}
	}
	return checkResult{Status: statusOK, Detail: fmt.Sprintf("credentials.json OK; %d secret(s) stored", len(creds.Secrets))}
}

func checkDBIntegrity(ctx context.Context, e *doctorEnv) checkResult {
	type dbProbe struct {
		label string
		path  string
		db    *sql.DB
	}
	probes := []dbProbe{}
	if e.episodic != nil {
		probes = append(probes, dbProbe{"episodes.db", filepath.Join(e.c.dataDir, "episodes.db"), e.episodic.DB()})
	}
	if e.semantic != nil {
		probes = append(probes, dbProbe{"facts.db", filepath.Join(e.c.dataDir, "facts.db"), e.semantic.DB()})
	}
	if e.skills != nil {
		probes = append(probes, dbProbe{"skills.db", filepath.Join(e.c.dataDir, "skills.db"), e.skills.DB()})
	}
	if len(probes) == 0 {
		return checkResult{Status: statusSkip, Detail: "no stores opened"}
	}
	var bad []string
	var fixed []string
	for _, p := range probes {
		issue := runIntegrityCheck(ctx, p.db)
		if issue == "" {
			continue
		}
		bad = append(bad, fmt.Sprintf("%s: %s", p.label, clip(issue, 100)))
		if e.fix {
			_ = p.db.Close()
			stamp := time.Now().Format("20060102-150405")
			target := p.path + ".corrupted-" + stamp
			if rerr := os.Rename(p.path, target); rerr == nil {
				_ = os.Rename(p.path+"-wal", target+"-wal")
				_ = os.Rename(p.path+"-shm", target+"-shm")
				fixed = append(fixed, fmt.Sprintf("%s → %s (restart tenant to create fresh)", p.label, filepath.Base(target)))
			}
		}
	}
	if len(bad) == 0 {
		return checkResult{Status: statusOK,
			Detail: fmt.Sprintf("integrity_check OK on %d store(s)", len(probes))}
	}
	r := checkResult{Status: statusFail, Detail: "corrupt: " + strings.Join(bad, "; ")}
	if len(fixed) > 0 {
		r.Status, r.Fixed, r.Fix = statusWarn, true, "renamed corrupt: "+strings.Join(fixed, ", ")
	} else {
		r.Fix = "rerun with --fix to rename the corrupt file(s) (tenant creates a fresh DB on next startup; the old file is preserved as .corrupted-<timestamp>)"
	}
	return r
}

func runIntegrityCheck(ctx context.Context, db *sql.DB) string {
	if db == nil {
		return "db handle nil"
	}
	rows, err := db.QueryContext(ctx, "PRAGMA integrity_check")
	if err != nil {
		return err.Error()
	}
	defer rows.Close()
	var issues []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			return "scan: " + err.Error()
		}
		if strings.TrimSpace(line) != "ok" {
			issues = append(issues, line)
		}
	}
	if err := rows.Err(); err != nil {
		return "iter: " + err.Error()
	}
	if len(issues) == 0 {
		return ""
	}
	return strings.Join(issues, "; ")
}

func checkAgentProfiles(_ context.Context, e *doctorEnv) checkResult {
	if e.lc == nil || len(e.lc.Agents) == 0 {
		return checkResult{Status: statusSkip, Detail: "no named agent profiles configured"}
	}
	var bad []string
	var ok int
	for name, ap := range e.lc.Agents {
		pc := e.lc.Providers[ap.Provider]
		if pc == nil {
			bad = append(bad, fmt.Sprintf("%s → provider %q missing", name, ap.Provider))
			continue
		}
		pk, knownKind := providerKinds[pc.Kind]
		if !knownKind {
			bad = append(bad, fmt.Sprintf("%s → provider %q has unknown kind %q", name, ap.Provider, pc.Kind))
			continue
		}
		mdl := firstNonEmpty(ap.Model, pc.Model, pk.DefaultModel)
		if mdl == "" {
			bad = append(bad, fmt.Sprintf("%s → no model resolvable from provider %q", name, ap.Provider))
			continue
		}
		if pk.NeedsKey {
			key := e.resolveSecret(ap.Provider, pc.Auth)
			if key == "" {
				bad = append(bad, fmt.Sprintf("%s → provider %q has no resolvable API key", name, ap.Provider))
				continue
			}
		}
		ok++
	}
	if len(bad) > 0 {
		return checkResult{Status: statusFail,
			Detail: fmt.Sprintf("%d valid, %d broken: %s", ok, len(bad), strings.Join(bad, "; ")),
			Fix:    "fix or remove the broken profile(s) via `/agents remove <name>` or `tenant agents remove <name>`"}
	}
	return checkResult{Status: statusOK,
		Detail: fmt.Sprintf("%d agent profile(s) valid", ok)}
}

func checkSkillsStore(ctx context.Context, e *doctorEnv) checkResult {
	if e.skills == nil {
		if len(missingDataFiles(e.c.dataDir, "skills.db")) == 1 {
			return checkResult{Status: statusSkip, Detail: "skills.db not created yet (Tenant creates it on first run)"}
		}
		return checkResult{Status: statusWarn,
			Detail: "skills.db could not be opened",
			Fix:    "check perms / disk on " + filepath.Join(e.c.dataDir, "skills.db")}
	}
	n, err := e.skills.Count(ctx, e.c.agent)
	if err != nil {
		return checkResult{Status: statusFail,
			Detail: "skills.Count failed: " + err.Error(),
			Fix:    "see db-integrity check; corrupt skills.db blocks T4 retrieval"}
	}
	gstack := 0
	if list, _ := e.skills.List(ctx, skills.ListFilter{AgentID: e.c.agent, IncludeDisabled: true}); list != nil {
		want := map[string]bool{
			"investigate-systematically": true, "boil-the-lake-completeness": true,
			"structured-ask": true, "founder-voice": true, "status-escalation": true,
		}
		for _, s := range list {
			if want[s.Name] {
				gstack++
			}
		}
	}
	detail := fmt.Sprintf("skills.db OK, %d skill(s) for agent=%s", n, e.c.agent)
	if gstack > 0 {
		detail += fmt.Sprintf(" (GStack bundle: %d/5 installed)", gstack)
	}
	return checkResult{Status: statusOK, Detail: detail}
}

func checkResearchStore(_ context.Context, e *doctorEnv) checkResult {
	openStore := research.OpenExisting
	if e.fix {
		openStore = research.New
	}
	store, err := openStore(e.c.dataDir)
	if err != nil {
		return checkResult{Status: statusFail,
			Detail: "research store: " + err.Error(),
			Fix:    "check perms / disk on " + filepath.Join(e.c.dataDir, "research")}
	}
	runs, err := store.List(0)
	if err != nil {
		return checkResult{Status: statusFail,
			Detail: "research.List failed: " + err.Error(),
			Fix:    "check perms on " + store.Dir()}
	}
	stuck := 0
	for _, r := range runs {
		if r.Status == research.StatusRunning {
			stuck++
		}
	}
	detail := fmt.Sprintf("research store OK, %d run(s) in %s", len(runs), store.Dir())
	if stuck > 0 {
		return checkResult{Status: statusWarn,
			Detail: detail + fmt.Sprintf(" — %d orphaned 'running' run(s) (tenant crashed mid-research?)", stuck),
			Fix:    "`/research history` to inspect; `/research delete <id>` to remove the orphan(s)"}
	}
	return checkResult{Status: statusOK, Detail: detail}
}

func checkDashboard(ctx context.Context, e *doctorEnv) checkResult {
	if e.lc == nil {
		return checkResult{Status: statusSkip, Detail: "dashboard not configured"}
	}
	dc := e.lc.Dashboard
	if !dc.IsEnabled() && dc.Addr == "" {
		return checkResult{Status: statusSkip, Detail: "dashboard disabled"}
	}
	addr := dc.Addr
	if addr == "" {
		addr = "127.0.0.1:9770"
	}

	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	if !isLoopbackAddr(host) {
		if dc.TLSCert == "" || dc.TLSKey == "" {
			return checkResult{Status: statusFail,
				Detail: fmt.Sprintf("dashboard binds non-loopback %q without TLS — launch will refuse to start", addr),
				Fix:    "set dashboard.tls_cert/tls_key, or bind 127.0.0.1"}
		}
	}

	scheme := "http"
	if dc.TLSCert != "" {
		scheme = "https"
	}
	url := fmt.Sprintf("%s://%s/healthz", scheme, addr)
	probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(probeCtx, http.MethodGet, url, nil)
	if dc.Auth != "" {
		req.Header.Set("Authorization", "Bearer "+dc.Auth)
	}
	httpc := e.httpc
	if httpc == nil {
		httpc = http.DefaultClient
	}
	resp, err := httpc.Do(req)
	if err != nil {
		return checkResult{Status: statusWarn,
			Detail: fmt.Sprintf("dashboard configured (%s) but not reachable: %v", addr, err),
			Fix:    "start it with `tenant --dashboard` (or check the addr/firewall)"}
	}
	defer resp.Body.Close()
	if resp.StatusCode == 401 {
		return checkResult{Status: statusFail,
			Detail: "dashboard returned 401 — auth token mismatch",
			Fix:    "ensure dashboard.auth here matches the running server's token"}
	}
	if resp.StatusCode != 200 {
		return checkResult{Status: statusWarn,
			Detail: fmt.Sprintf("dashboard /healthz returned HTTP %d", resp.StatusCode)}
	}
	if key, _ := dashboardClientToken(e.c.cfgDir, e.lc, true); key != "" && len(key) < 32 {
		return checkResult{Status: statusWarn,
			Detail: fmt.Sprintf("dashboard healthy at %s, but its sign-in key is %d characters", addr, len(key)),
			Fix:    "use 32 or more random characters in dashboard.auth, or delete dashboard-auth-token and restart to generate one"}
	}
	return checkResult{Status: statusOK, Detail: "dashboard healthy at " + addr + lanNote(e.c.cfgDir, e.lc)}
}

const serveStuckTurnSecs = 300

func checkServe(ctx context.Context, e *doctorEnv) checkResult {
	var st struct {
		TurnActive       bool `json:"turn_active"`
		TurnAgeSecs      int  `json:"turn_age_secs"`
		PendingApprovals int  `json:"pending_approvals"`
	}
	addr, scheme, none := askHub(ctx, e, &st)
	if none != nil {
		return *none
	}
	if st.PendingApprovals > 0 {
		return checkResult{Status: statusWarn,
			Detail: fmt.Sprintf("%d dangerous-action approval(s) waiting at %s", st.PendingApprovals, addr),
			Fix:    fmt.Sprintf("resolve them: GET %s://%s/api/approvals then POST the decision", scheme, addr)}
	}
	if st.TurnActive && st.TurnAgeSecs >= serveStuckTurnSecs {
		return checkResult{Status: statusWarn,
			Detail: fmt.Sprintf("a turn has been active %ds — possibly stuck", st.TurnAgeSecs),
			Fix:    "check the turns log on the dashboard's Logs page; cancel from the dashboard if it's hung"}
	}
	state := "idle"
	if st.TurnActive {
		state = fmt.Sprintf("turn active %ds", st.TurnAgeSecs)
	}
	return checkResult{Status: statusOK, Detail: fmt.Sprintf("hub healthy at %s (%s, 0 pending approvals)", addr, state)}
}

func askHub(ctx context.Context, e *doctorEnv, st any) (addr, scheme string, none *checkResult) {
	if e.lc == nil {
		return "", "", &checkResult{Status: statusSkip, Detail: "no launch config"}
	}
	dc := e.lc.Dashboard
	if !dc.IsEnabled() && dc.Addr == "" {
		return "", "", &checkResult{Status: statusSkip, Detail: "dashboard disabled — no hub to probe"}
	}
	addr = dc.Addr
	if addr == "" {
		addr = "127.0.0.1:9770"
	}
	scheme = "http"
	if dc.TLSCert != "" {
		scheme = "https"
	}
	tok, err := dashboardClientToken(e.c.cfgDir, e.lc, e.c.auditOnly)
	if err != nil {
		return addr, scheme, &checkResult{Status: statusWarn, Detail: "cannot read the dashboard token: " + err.Error()}
	}
	probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(probeCtx, http.MethodGet, fmt.Sprintf("%s://%s/api/status", scheme, addr), nil)
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	httpc := e.httpc
	if httpc == nil {
		httpc = http.DefaultClient
	}
	resp, err := httpc.Do(req)
	if err != nil {
		return addr, scheme, &checkResult{Status: statusSkip, Detail: "no hub reachable at " + addr + " (not running)"}
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return addr, scheme, &checkResult{Status: statusSkip, Detail: fmt.Sprintf("/api/status returned HTTP %d", resp.StatusCode)}
	}
	if err := json.NewDecoder(resp.Body).Decode(st); err != nil {
		return addr, scheme, &checkResult{Status: statusWarn, Detail: "hub up but /api/status was unparseable: " + err.Error()}
	}
	return addr, scheme, nil
}

func isLoopbackAddr(host string) bool {
	if host == "localhost" {
		return true
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback()
	}
	return false
}

func checkService(ctx context.Context, e *doctorEnv) checkResult {
	spec, err := newServiceSpec(e.c, actsOnSystem(ctx))
	if err != nil {
		return checkResult{Status: statusSkip, Detail: err.Error()}
	}
	ok, where := spec.installed(ctx)
	if !ok {
		return checkResult{Status: statusWarn, Detail: "no background service: Tenant does not start at login",
			Fix: "tenant service install"}
	}
	current, err := spec.unitCurrent(ctx)
	if err != nil {
		return checkResult{Status: statusWarn, Detail: where + ": cannot read its unit: " + err.Error(), Fix: "tenant service install"}
	}
	if !current {
		if e.fix {
			if err := spec.install(ctx); err != nil {
				return checkResult{Status: statusFail, Detail: "rewriting the unit failed: " + err.Error()}
			}
			return checkResult{Status: statusOK, Fixed: true,
				Detail: fmt.Sprintf("unit rewritten for %s --config %s --data %s", spec.Exe, spec.CfgDir, spec.DataDir)}
		}
		return checkResult{Status: statusWarn,
			Detail: fmt.Sprintf("%s does not run %s with --config %s --data %s", where, spec.Exe, spec.CfgDir, spec.DataDir),
			Fix:    "tenant service install (rewrites the unit; --fix does it)"}
	}
	base := attachBaseURL("", e.lc)
	tok, _ := dashboardClientToken(e.c.cfgDir, e.lc, e.c.auditOnly)
	st, err := attachFetchStatus(ctx, e.httpc, base, tok)
	if err != nil {
		return checkResult{Status: statusWarn, Detail: where + " is installed but no hub answers at " + base,
			Fix: "tenant service start, then tenant service status"}
	}
	return checkResult{Status: statusOK, Detail: fmt.Sprintf("%s, running version %s", where, firstNonEmpty(st.Version, "unknown"))}
}
