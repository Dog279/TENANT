package main

import (
	"bufio"
	"cmp"
	"context"
	"flag"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/mattn/go-isatty"

	"tenant/internal/version"
)

// cmdSetup is the onboarding wizard — the one place an operator configures
// Tenant so everyday launch is just `tenant tui`. Modeled on OpenClaw's
// `onboard`: existing-config detection, provider + auth, gateway, embeddings,
// and a skills step. Interactive in a terminal; flag/config-driven otherwise.
//
//	tenant setup                       interactive wizard
//	tenant setup --show                print current config and exit
//	tenant setup --reset               start fresh, ignoring existing config
//	tenant setup --provider openai --api-key sk-... --gateway 127.0.0.1:8765
func cmdSetup(ctx context.Context, args []string) error {
	return runSetup(ctx, args, bufio.NewReader(os.Stdin), true)
}

// runSetup is cmdSetup with an injectable stdin reader, so the first-launch
// auto-offer can hand off the SAME reader (two bufio.Readers on os.Stdin would
// race over buffered input). offerService ends an interactive run with the
// background-service question (TEN-498); the auto-offer passes false, since
// the TUI it then launches shares the data dir with the service it would start.
func runSetup(ctx context.Context, args []string, in *bufio.Reader, offerService bool) error {
	fs := flag.NewFlagSet("setup", flag.ContinueOnError)
	c := bindCommon(fs)
	provider := fs.String("provider", "", "preselect a model provider ("+strings.Join(providerOrder, "|")+")")
	gateway := fs.String("gateway", "", "serve mcp-memory over HTTP+SSE on this addr (e.g. 127.0.0.1:8765)")
	local := fs.Bool("local", false, "mcp-memory uses local stdio (clears any saved gateway addr)")
	show := fs.Bool("show", false, "print the current configuration and exit")
	reset := fs.Bool("reset", false, "ignore any existing config and start fresh")
	nonInteractive := fs.Bool("non-interactive", false, "don't prompt; persist flags + config + defaults as-is")
	if err := fs.Parse(args); err != nil {
		return err
	}
	// Resolve dirs only — we don't want resolve()'s auto-merge to mutate the
	// values we're about to (re)configure.
	c.dataDir = expandPath(c.dataDir)
	c.cfgDir = expandPath(c.cfgDir)
	if err := c.resolveDirs(); err != nil {
		return err
	}
	defer fileEvents(c)() // the Security records of what setup changes

	lc, err := loadLaunchConfig(c.cfgDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "warning: %v (starting fresh)\n", err)
		lc = &launchConfig{}
	}
	if *reset {
		lc = &launchConfig{}
	}
	if *show {
		printSetupSummary(c.cfgDir, lc)
		return nil
	}
	creds, _ := loadCredentials(c.cfgDir)

	set := c.flagSet()
	interactive := !*nonInteractive && isatty.IsTerminal(os.Stdin.Fd())

	fmt.Fprintln(os.Stderr, "\n== tenant setup ==")
	fmt.Fprintf(os.Stderr, "config:      %s\ncredentials: %s\n\n", launchConfigPath(c.cfgDir), credentialsPath(c.cfgDir))

	// Existing-config: Keep / Modify / Reset (OpenClaw pattern, arrow-key).
	modify := false
	if lc.Active() != nil && interactive {
		switch selectOne("Existing config found — what now?", []pickOption{
			{Label: "Modify", Value: "modify", Desc: "update the current configuration"},
			{Label: "Keep", Value: "keep", Desc: "use it as-is and exit"},
			{Label: "Reset", Value: "reset", Desc: "start fresh, discard existing"},
		}, "modify") {
		case "keep":
			printSetupSummary(c.cfgDir, lc)
			return nil
		case "reset":
			lc = &launchConfig{}
			creds = &credentials{Secrets: map[string]string{}}
		default:
			modify = true
		}
	}

	if lc.Providers == nil {
		lc.Providers = map[string]*providerConfig{}
	}

	// --- 1. provider + auth ---
	providerStep := func() error {
		kindID := firstNonEmpty(valIf(set["provider"], *provider), lc.Provider, "vllm")
		if interactive {
			kindID = selectOne("Model provider", providerOpts(), kindID)
		}
		pk, ok := providerKinds[kindID]
		if !ok {
			return fmt.Errorf("unknown provider %q (choose one of %s)", kindID, strings.Join(providerOrder, ", "))
		}
		pc := lc.Providers[kindID]
		if pc == nil {
			pc = &providerConfig{Kind: kindID}
		}
		if !pk.Wired {
			fmt.Fprintf(os.Stderr, "  note: %s — config will be saved, but its backend is not implemented yet.\n", pk.Label)
		}

		if pk.Backend != "echo" { // an endpoint-based provider (vllm-compat or anthropic)
			ep := firstNonEmpty(valIf(set["vllm-endpoint"], c.vllmEndpoint), pc.Endpoint, pk.DefaultEndpoint)
			if interactive {
				ep = ask(in, "Endpoint (base URL)", ep)
			}
			ep = strings.TrimRight(strings.TrimSpace(ep), "/")
			if ep == "" {
				return fmt.Errorf("%s needs an endpoint", pk.Label)
			}
			pc.Endpoint = ep

			// auth
			apiKey := valIf(set["api-key"], c.genAPIKey)
			if pk.NeedsKey {
				pc.Auth = configureAuth(in, interactive, kindID, pk, pc.Auth, creds, apiKey)
			}

			// model — auto-detect for local single-model servers, else default.
			key := resolveSecret(c.cfgDir, kindID, pc.Auth)
			if apiKey != "" {
				key = apiKey
			}
			model := firstNonEmpty(valIf(set["vllm-model"], c.vllmModel), pc.Model, pk.DefaultModel)
			if pk.Local {
				if detected := probeModels(ctx, ep, key); len(detected) > 0 {
					fmt.Fprintf(os.Stderr, "  detected model(s): %s\n", strings.Join(detected, ", "))
					if model == "" {
						model = detected[0]
					}
				} else {
					fmt.Fprintf(os.Stderr, "  (could not reach %s/v1/models — model will auto-detect at launch)\n", ep)
				}
			}
			if interactive {
				model = ask(in, "Model (blank = auto-detect at launch)", model)
			}
			pc.Model = strings.TrimSpace(model)

			// Tool format is an OpenAI-compatible concern; Anthropic returns
			// structured tool_use blocks, so skip it for that backend.
			if pk.Backend == "vllm" {
				tf := firstNonEmpty(valIf(set["vllm-tool-format"], c.vllmToolFmt), pc.ToolFmt, pk.DefaultToolFmt, defaultVLLMToolFmt)
				if interactive {
					tf = selectOne("Tool format", toolFormatOpts(), tf)
				}
				pc.ToolFmt = strings.TrimSpace(tf)
			}
		}

		lc.Providers[kindID] = pc
		lc.Provider = kindID
		return nil
	}

	// --- 2. embeddings (skip for echo) ---
	embedStep := func() {
		if lc.Provider != "echo" {
			emb := lc.Embed
			if emb == nil {
				emb = &providerConfig{Kind: "ollama"}
			}
			embEP := firstNonEmpty(valIf(set["embed-endpoint"], c.embedEndpoint), emb.Endpoint, defaultEmbedEndpoint)
			embModel := firstNonEmpty(valIf(set["embed-model"], c.embedModel), emb.Model, defaultEmbedModel)
			if interactive {
				embEP = ask(in, "Embedding endpoint", embEP)
				embModel = ask(in, "Embedding model", embModel)
			}
			emb.Endpoint = strings.TrimRight(strings.TrimSpace(embEP), "/")
			emb.Model = strings.TrimSpace(embModel)
			if emb.EmbedDim == 0 {
				emb.EmbedDim = defaultEmbedDim
			}
			lc.Embed = emb

			pctx, cancel := context.WithTimeout(ctx, 2*time.Second)
			okEmb := reachable(pctx, emb.Endpoint+"/v1/models")
			cancel()
			if okEmb {
				fmt.Fprintf(os.Stderr, "  embeddings OK: %s @ %s\n", emb.Model, emb.Endpoint)
			} else {
				fmt.Fprintf(os.Stderr, "\n"+embedSetupHint+"\n\n", emb.Endpoint, emb.Model)
			}
		}
	}

	// --- 3. gateway (local | sse) ---
	gatewayStep := func() { lc.Gateway = configureGateway(in, interactive, lc.Gateway, set, *gateway, *local) }

	// --- 4. who can open the dashboard (TEN-608) ---
	lanWas := lc.Dashboard.LAN.Enabled
	dashboardStep := func() { configureDashboardReach(interactive, lc) }

	// --- 5. skills ---
	skillsStep := func() {
		if interactive {
			lc.Skills = configureSkills(in, lc.Skills, creds, c.cfgDir)
		}
	}

	if modify {
		// Flags given on the command line still apply: run their sections first.
		if set["provider"] || set["vllm-endpoint"] || set["api-key"] || set["vllm-model"] || set["vllm-tool-format"] {
			if err := providerStep(); err != nil {
				return err
			}
		}
		if set["embed-endpoint"] || set["embed-model"] {
			embedStep()
		}
		if set["gateway"] || set["local"] {
			gatewayStep()
		}
		// TEN-477: Modify edits one section at a time, then comes back here;
		// the sections not opened keep their values.
		if err := modifySections(in, lc, creds, c.cfgDir, providerStep, embedStep, gatewayStep, dashboardStep); err != nil {
			return err
		}
	} else {
		if err := providerStep(); err != nil {
			return err
		}
		embedStep()
		gatewayStep()
		dashboardStep()
		skillsStep()
	}

	// --- save ---
	// The LAN listener's certificate is there before the choice is saved, so a
	// Tenant that is already running finds this one (dashboardctl.go). One
	// that is kept and still good is left as it is.
	if lc.Dashboard.LAN.Enabled {
		if _, _, err := lanCertificate(c.cfgDir, lc); err != nil {
			fmt.Printf("  the dashboard stays on this computer only: %v\n", err)
			lc.Dashboard.LAN.Enabled = false
		}
	}
	if err := saveCredentials(c.cfgDir, creds, surfaceCLI); err != nil {
		return fmt.Errorf("save credentials: %w", err)
	}
	if err := lc.Save(c.cfgDir); err != nil {
		return fmt.Errorf("save config: %w", err)
	}
	printSetupSummary(c.cfgDir, lc)
	// The background service (TEN-498): the newcomer's path ends with a
	// supervised Tenant; a failure here is said, not fatal, since setup's
	// own work is saved.
	if offerService && interactive && yes(ask(in, "\nRun Tenant in the background when you log in? [Y/n]", "y")) {
		spec, err := newServiceSpec(c, false)
		if err == nil { // the service has nobody to ask (protectiongate.go)
			err = acknowledgeProtection(c.cfgDir, c.agent, protection, version.Version, in, os.Stderr, true)
		}
		if err == nil {
			err = installService(ctx, spec)
		}
		if err != nil {
			fmt.Printf("  not installed: %v\n  later: tenant service install\n", err)
		} else if lc.Dashboard.LAN.Enabled { // let it come up, so the lines below are about a Tenant that runs
			awaitTenant(ctx, cmp.Or(lc.Dashboard.Addr, defaultDashboardAddr), dashBootWait)
		}
	}
	// How to get in from another computer, or that nobody else can any more:
	// a Tenant that is already running takes the choice up by itself.
	if interactive && (lc.Dashboard.LAN.Enabled || lanWas) {
		fmt.Println()
		if err := dashboardSaid(ctx, c.cfgDir, lc, os.Stdout); err != nil {
			fmt.Printf("  dashboard: %v\n", err)
		}
	}
	return nil
}

// configureDashboardReach asks who can open the dashboard (TEN-608). A
// Tenant that runs as a service is driven from its dashboard, and until this
// was asked a new machine's could be opened from that machine only, with no
// plain way to change it. Changing it later is this question again, or
// `tenant dashboard serve lan`.
func configureDashboardReach(interactive bool, lc *launchConfig) {
	if !interactive {
		return
	}
	cur := "local"
	if lc.Dashboard.LAN.Enabled {
		cur = "lan"
	}
	lc.Dashboard.LAN.Enabled = selectOne("Open the dashboard from", []pickOption{
		{Label: "This computer only", Value: "local", Desc: "http://" + cmp.Or(lc.Dashboard.Addr, defaultDashboardAddr)},
		{Label: "Other computers on the local network too", Value: "lan",
			Desc: "over HTTPS on " + cmp.Or(lc.Dashboard.LAN.Addr, defaultDashboardLANAddr) + ", with the same sign-in key"},
	}, cur) == "lan"
}

// awaitTenant waits, for up to wait, for a Tenant's dashboard to answer at
// addr: a service that was started a moment ago.
func awaitTenant(ctx context.Context, addr string, wait time.Duration) {
	for deadline := time.Now().Add(wait); !tenantAt(addr) && time.Now().Before(deadline); {
		select {
		case <-ctx.Done():
			return
		case <-time.After(listenRetryEvery):
		}
	}
}

// maybeOfferSetup runs on the first interactive launch of tui/chat when no
// config exists: it offers to run the wizard right then. Non-interactive
// launches just print a one-line hint and proceed with defaults. Returns true
// if setup ran (so the caller should reload config).
func maybeOfferSetup(ctx context.Context, c *commonFlags) (bool, error) {
	if err := c.resolveDirs(); err != nil {
		return false, err
	}
	if _, err := os.Stat(launchConfigPath(c.cfgDir)); err == nil {
		return false, nil // already configured
	}
	if !isatty.IsTerminal(os.Stdin.Fd()) {
		fmt.Fprintln(os.Stderr, "tip: run `tenant setup` to configure providers, gateway, and skills.")
		return false, nil
	}
	in := bufio.NewReader(os.Stdin)
	if !yes(ask(in, "\nNo configuration found. Run setup now? [Y/n]", "y")) {
		return false, nil
	}
	if err := runSetup(ctx, []string{"--config", c.cfgDir, "--data", c.dataDir}, in, false); err != nil {
		return false, err
	}
	return true, nil
}

// configureAuth captures a provider's API key as either an env-var reference
// or a stored secret (OpenClaw's keyRef vs stored distinction).
func configureAuth(in *bufio.Reader, interactive bool, providerID string, pk providerKind, cur authCfg, creds *credentials, flagKey string) authCfg {
	// A key passed via --api-key is stored immediately.
	if flagKey != "" {
		creds.Set(providerID, flagKey)
		return authCfg{Mode: "apikey", Stored: true}
	}
	if !interactive {
		// Keep whatever was configured; default to an env reference if none.
		if cur.KeyEnv == "" && !cur.Stored {
			return authCfg{Mode: "apikey", KeyEnv: pk.KeyEnv}
		}
		return cur
	}
	def := "env"
	if cur.Stored {
		def = "paste"
	}
	switch selectOne(pk.Label+" — API key source", []pickOption{
		{Label: "Paste & store the key", Value: "paste", Desc: "saved to owner-only credentials.json"},
		{Label: "Reference an env var", Value: "env", Desc: "read $" + firstNonEmpty(cur.KeyEnv, pk.KeyEnv) + " at launch"},
	}, def) {
	case "paste", "p", "key":
		k := ask(in, "Paste API key (stored in owner-only credentials.json)", "")
		if strings.TrimSpace(k) != "" {
			creds.Set(providerID, strings.TrimSpace(k))
			return authCfg{Mode: "apikey", Stored: true}
		}
		fallthrough
	default:
		env := ask(in, "Env var name to read the key from", firstNonEmpty(cur.KeyEnv, pk.KeyEnv))
		return authCfg{Mode: "apikey", KeyEnv: strings.TrimSpace(env)}
	}
}

// configureGateway resolves local (stdio) vs SSE.
func configureGateway(in *bufio.Reader, interactive bool, cur gatewayConfig, set map[string]bool, gwFlag string, localFlag bool) gatewayConfig {
	switch {
	case localFlag:
		return gatewayConfig{Mode: "local"}
	case set["gateway"] || gwFlag != "":
		return gatewayConfig{Mode: "sse", SSEAddr: gwFlag}
	case !interactive:
		if cur.Mode == "" {
			return gatewayConfig{Mode: "local"}
		}
		return cur
	}
	def := cur.Mode
	if def == "" {
		def = "local"
	}
	mode := selectOne("mcp-memory transport", []pickOption{
		{Label: "local", Value: "local", Desc: "stdio only"},
		{Label: "sse", Value: "sse", Desc: "HTTP + SSE"},
	}, def)
	switch mode {
	case "sse":
		addr := ask(in, "SSE bind address", firstNonEmpty(cur.SSEAddr, "127.0.0.1:8765"))
		return gatewayConfig{Mode: mode, SSEAddr: strings.TrimSpace(addr)}
	default:
		return gatewayConfig{Mode: "local"}
	}
}

// probeModels best-effort lists served models within a short timeout.
func probeModels(ctx context.Context, endpoint, apiKey string) []string {
	pctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	ids, err := fetchModelIDs(pctx, endpoint, apiKey)
	if err != nil {
		return nil
	}
	return ids
}

// providerOpts builds the arrow-key provider menu from the catalog order.
func providerOpts() []pickOption {
	opts := make([]pickOption, 0, len(providerOrder))
	for _, id := range providerOrder {
		opts = append(opts, pickOption{Label: id, Value: id, Desc: providerKinds[id].Label})
	}
	return opts
}

// toolFormatOpts is the fixed set of supported OpenAI-compatible tool formats.
func toolFormatOpts() []pickOption {
	return []pickOption{
		{Label: "qwen", Value: "qwen"},
		{Label: "gemma", Value: "gemma"},
		{Label: "llama", Value: "llama"},
		{Label: "mistral", Value: "mistral"},
		{Label: "glm", Value: "glm"},
		{Label: "openai", Value: "openai"},
	}
}

// ask prints a prompt with the current value in brackets and returns the
// trimmed reply, or def if the operator hits Enter (or stdin is EOF).
func ask(in *bufio.Reader, prompt, def string) string {
	if def != "" {
		fmt.Fprintf(os.Stderr, "%s [%s]: ", prompt, def)
	} else {
		fmt.Fprintf(os.Stderr, "%s: ", prompt)
	}
	line, err := in.ReadString('\n')
	line = strings.TrimSpace(line)
	if line == "" || err != nil && line == "" {
		return def
	}
	return line
}

// valIf returns v when cond is true, else "". Gives an explicitly-set flag
// priority over the persisted config value.
func valIf(cond bool, v string) string {
	if cond {
		return v
	}
	return ""
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func printSetupSummary(cfgDir string, lc *launchConfig) {
	var b strings.Builder
	fmt.Fprintf(&b, "\nSaved %s\n", launchConfigPath(cfgDir))
	p := lc.Active()
	if p == nil {
		fmt.Fprintf(&b, "  (no provider configured)\n")
		fmt.Fprint(os.Stderr, b.String())
		return
	}
	pk := providerKinds[p.Kind]
	fmt.Fprintf(&b, "  provider      %s (%s)\n", p.Kind, pk.Label)
	if pk.Backend != "echo" {
		fmt.Fprintf(&b, "  endpoint      %s\n", orDash(p.Endpoint))
		model := p.Model
		if model == "" {
			model = "(auto-detect at launch)"
		}
		fmt.Fprintf(&b, "  model         %s\n", model)
		if pk.Backend == "vllm" {
			fmt.Fprintf(&b, "  tool format   %s\n", orDash(p.ToolFmt))
		}
		fmt.Fprintf(&b, "  auth          %s\n", authSummary(p.Auth))
	}
	if lc.Embed != nil {
		fmt.Fprintf(&b, "  embeddings    %s @ %s\n", orDash(lc.Embed.Model), orDash(lc.Embed.Endpoint))
	}
	switch lc.Gateway.Mode {
	case "sse":
		fmt.Fprintf(&b, "  mcp transport HTTP+SSE @ %s\n", lc.Gateway.SSEAddr)
	default:
		fmt.Fprintf(&b, "  mcp transport local (stdio)\n")
	}
	if lc.Dashboard.LAN.Enabled {
		fmt.Fprintf(&b, "  dashboard     this computer, and the local network over HTTPS on %s\n", cmp.Or(lc.Dashboard.LAN.Addr, defaultDashboardLANAddr))
	} else {
		fmt.Fprintf(&b, "  dashboard     this computer only (http://%s)\n", cmp.Or(lc.Dashboard.Addr, defaultDashboardAddr))
	}
	if n := enabledSkills(lc); len(n) > 0 {
		fmt.Fprintf(&b, "  skills        %s\n", strings.Join(n, ", "))
	}
	fmt.Fprintf(&b, "\nLaunch:\n  tenant tui\n  tenant mcp-memory --tools\n")
	if !pk.Wired {
		fmt.Fprintf(&b, "\nNOTE: provider %q is not wired yet — launch will error until you switch providers.\n", p.Kind)
	}
	fmt.Fprint(os.Stderr, b.String())
}

func authSummary(a authCfg) string {
	switch {
	case a.KeyEnv != "":
		return "env $" + a.KeyEnv
	case a.Stored:
		return "stored (credentials.json)"
	default:
		return "none"
	}
}

func enabledSkills(lc *launchConfig) []string {
	var out []string
	for id, s := range lc.Skills {
		if s != nil && s.Enabled {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}

func orDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "—"
	}
	return s
}

// modifySections is `tenant setup` → Modify: a picker of the setup sections.
// Each pick runs only that section, then returns to the picker until Save.
// Skills asks which one skill to edit instead of walking the whole list.
func modifySections(in *bufio.Reader, lc *launchConfig, creds *credentials, cfgDir string,
	providerStep func() error, embedStep, gatewayStep, dashboardStep func()) error {
	for {
		switch selectOne("What do you want to change?", []pickOption{
			{Label: "Model provider", Value: "provider", Desc: "provider, endpoint, key, model, tool format"},
			{Label: "Embeddings", Value: "embed", Desc: "embedding endpoint and model"},
			{Label: "Gateway", Value: "gateway", Desc: "local stdio or SSE"},
			{Label: "Dashboard", Value: "dashboard", Desc: "this computer only, or the local network too"},
			{Label: "Skills", Value: "skills", Desc: "edit one skill / integration"},
			{Label: "Save and exit", Value: "save"},
		}, "save") {
		case "provider":
			if err := providerStep(); err != nil {
				return err
			}
			if lc.Embed == nil && lc.Provider != "echo" {
				embedStep() // leaving echo: it never set up embeddings
			}
		case "embed":
			embedStep()
		case "gateway":
			gatewayStep()
		case "dashboard":
			dashboardStep()
		case "skills":
			catalog := wizardCatalog(cfgDir)
			opts := make([]pickOption, 0, len(catalog)+1)
			for _, k := range catalog {
				state := "off"
				if sc := lc.Skills[k.ID]; sc != nil && sc.Enabled {
					state = "on"
				}
				opts = append(opts, pickOption{Label: k.Label, Value: k.ID, Desc: state})
			}
			opts = append(opts, pickOption{Label: "Back", Value: ""})
			id := selectOne("Which skill?", opts, "")
			for _, k := range catalog {
				if k.ID == id {
					lc.Skills = configureSkillCatalog(in, lc.Skills, creds, []skillKind{k})
				}
			}
		default:
			return nil
		}
	}
}
