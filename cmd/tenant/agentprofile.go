package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"tenant/internal/model"
	"tenant/internal/model/backend/echo"
	"tenant/internal/model/backend/vllm"
)

func buildProfileRouter(profileName string, ap *agentProfile, lc *launchConfig, cfgDir string,
	sharedEmbedProfile model.Profile, log *slog.Logger) (*model.Router, error) {

	if ap == nil {
		return nil, fmt.Errorf("agent profile %q is nil", profileName)
	}
	pc := lc.Providers[ap.Provider]
	if pc == nil {
		return nil, fmt.Errorf("agent %q references unknown provider %q (configure it via /model add-cloud or tenant setup)",
			profileName, ap.Provider)
	}
	pk, ok := providerKinds[pc.Kind]
	if !ok {
		return nil, fmt.Errorf("agent %q: provider %q has unknown kind %q", profileName, ap.Provider, pc.Kind)
	}

	apiKey := resolveSecret(cfgDir, ap.Provider, pc.Auth)
	if pk.NeedsKey && apiKey == "" {
		return nil, fmt.Errorf("agent %q: provider %q needs an API key but none is configured (set %s env var or rerun /model add-cloud %s <key>)",
			profileName, ap.Provider, pk.KeyEnv, ap.Provider)
	}

	mdl := strings.TrimSpace(ap.Model)
	if mdl == "" {
		mdl = pc.Model
	}
	if mdl == "" {
		mdl = pk.DefaultModel
	}
	served, found := servedModelFor(pk, pc.Endpoint, apiKey, mdl)
	if found && mdl != "" && served.ID != mdl {
		sysProfileModelCased.Log(context.Background(), "profile", profileName, "configured", mdl, "served", served.ID)
	}
	if found {
		mdl = served.ID
	}
	if mdl == "" {
		return nil, fmt.Errorf("agent %q: provider %q has no Model configured and the profile didn't override one", profileName, ap.Provider)
	}
	if !found && pk.Backend == "vllm" && strings.TrimSpace(pc.Endpoint) != "" {
		mdl = reconcileServedModel(pc.Endpoint, apiKey, mdl, profileName)
	}

	c := &commonFlags{
		cfgDir:        cfgDir,
		backend:       pk.Backend,
		genKind:       pc.Kind,
		vllmEndpoint:  pc.Endpoint,
		vllmModel:     mdl,
		vllmToolFmt:   firstNonEmpty(pc.ToolFmt, pk.DefaultToolFmt),
		genAPIKey:     apiKey,
		contextLen:    served.MaxLen,
		planCeiling:   lc.PlanLoopCeiling,
		vision:        pc.Vision,
		maxToolResult: pc.MaxToolResultTokens,
		lazyAbove:     pc.LazyToolsAbove,
		skillsInline:  pc.SkillsInline,
		scriptTools:   scriptToolsOn(lc, pc),
	}
	if d, err := requestTimeoutOf(pc); err != nil {
		return nil, fmt.Errorf("agent %q: provider %q: %w", profileName, ap.Provider, err)
	} else {
		c.requestTimeout = d
	}
	gen, factories, err := genProfiles(c)
	if err != nil {
		return nil, fmt.Errorf("agent %q: build profiles: %w", profileName, err)
	}

	reg := model.NewEmptyRegistry()
	for _, p := range gen {
		if err := reg.Add(p); err != nil {
			return nil, fmt.Errorf("agent %q: register %s: %w", profileName, p.ID, err)
		}
	}
	if sharedEmbedProfile.ID != "" {
		if err := reg.Add(sharedEmbedProfile); err != nil {
			return nil, fmt.Errorf("agent %q: register embed profile: %w", profileName, err)
		}
	}
	r := model.NewRouter(reg, log)
	for kind, f := range factories {
		r.RegisterBackend(kind, f)
	}
	switch sharedEmbedProfile.Backend {
	case "vllm":
		r.RegisterBackend("vllm", vllm.New)
	case "echo":
		r.RegisterBackend("echo", echo.New)
	}
	for _, p := range gen {
		if err := r.PinRole(p.Role, p.ID); err != nil {
			return nil, fmt.Errorf("agent %q: pin %s: %w", profileName, p.Role, err)
		}
	}
	return r, nil
}

func profileSystemPrompt(id, role, orchID, profileSoul string) string {
	base := memberPrompt(id, role, orchID)
	if strings.TrimSpace(profileSoul) == "" {
		return base
	}
	return base + "\n\n--- Your identity ---\n" + strings.TrimSpace(profileSoul)
}

func renderAgentsForOrchestrator(agents map[string]*agentProfile) string {
	if len(agents) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n\n--- Available specialized sub-agents ---\n")
	b.WriteString("You have these named team members available via spawn_agent(role=<name>, task=<...>).\n")
	b.WriteString("Each carries a specialized identity:\n")
	for _, name := range sortedAgentNames(agents) {
		ap := agents[name]
		if ap.Provider == "" {
			fmt.Fprintf(&b, "  • %s — your model (inherited)", name)
		} else {
			fmt.Fprintf(&b, "  • %s — model: %s", name, ap.Provider)
			if ap.Model != "" {
				fmt.Fprintf(&b, "/%s", ap.Model)
			}
		}
		if d := strings.TrimSpace(ap.Description); d != "" {
			fmt.Fprintf(&b, " — %s", d)
		}
		b.WriteString("\n")
	}
	b.WriteString("Spawn one of THESE by name to get specialized work. Spawning any other role\n")
	b.WriteString("name falls back to a generic team member on your own model.\n")
	b.WriteString("\nWhen a team member's description marks them the coding/implementation specialist, " +
		"route SUBSTANTIAL coding to them by default — a new file or script, a new function, a multi-line " +
		"change, debugging, or a refactor: spawn that specialist with spawn_agent instead of writing it " +
		"yourself (that's exactly where a specialist genuinely helps — disciplined diffs, root-cause fixes, " +
		"a clean build). Handle only TRIVIAL edits yourself — a typo, a rename, a one-line tweak — where a " +
		"hand-off would just add latency. After spawning you don't have to block: keep doing your own " +
		"independent work (or spawn more independent workers), and call team_await only when you need their " +
		"results, and always before any final answer that depends on a worker.")
	return b.String()
}

var servedModelHTTPClient = &http.Client{}

func reconcileServedModel(endpoint, apiKey, mdl, profileName string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	url := strings.TrimRight(strings.TrimSpace(endpoint), "/") + "/v1/models"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return mdl
	}
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	resp, err := servedModelHTTPClient.Do(req)
	if err != nil {
		return mdl
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return mdl
	}
	var out struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil || len(out.Data) == 0 {
		return mdl
	}
	served := make([]string, 0, len(out.Data))
	for _, m := range out.Data {
		served = append(served, m.ID)
		if m.ID == mdl {
			return mdl
		}
	}
	for _, id := range served {
		if strings.EqualFold(id, mdl) {
			sysProfileModelCased.Log(ctx, "profile", profileName, "configured", mdl, "served", id)
			return id
		}
	}
	sysProfileModelMissing.Log(ctx, "profile", profileName, "configured", mdl, "served", strings.Join(served, ", "))
	return mdl
}
