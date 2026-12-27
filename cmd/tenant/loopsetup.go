package main

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"tenant/internal/config"
	"tenant/internal/eval"
	"tenant/internal/memory/skills"
	"tenant/internal/version"
)

var (
	errSetupChanged = errors.New("the setup changed while it was measured")
	errModelUnnamed = errors.New("no model is named in the configuration, and the model server does not say which one it serves")
)

func setupDigest(with string, tasks []*eval.Task, list []*skills.Skill, instructions []string) (string, error) {
	var texts [][3]string
	for _, sk := range list {
		texts = append(texts, [3]string{sk.Name, sk.Description, sk.Recipe})
	}
	slices.SortFunc(texts, func(a, b [3]string) int { return strings.Compare(a[0], b[0]) })
	data, err := json.Marshal([]any{with, tasks, texts, append([]string{}, instructions...)})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:8]), nil
}

type measuredSetup struct {
	Version, Backend, Kind, Endpoint, Model, ToolFormat string
	EmbedEndpoint, EmbedModel                           string
	EmbedDim, Ceiling                                   int
	Grader                                              []string
	Config                                              config.Launch
}

func measuredWith(live *commonFlags, tasks []*eval.Task) (string, error) {
	own := *live
	c := &own
	if err := c.loadConfig(); err != nil {
		return "", err
	}
	if c.backend == "vllm" && c.vllmModel == "" {
		return "", errModelUnnamed
	}
	m := measuredSetup{
		Version: version.String(), Backend: c.backend, Kind: c.genKind, Endpoint: c.vllmEndpoint, Model: strings.ToLower(c.vllmModel), ToolFormat: c.vllmToolFmt,
		EmbedEndpoint: c.embedEndpoint, EmbedModel: c.embedModel, EmbedDim: c.embedDim, Ceiling: c.planCeiling, Config: measuredConfig(c.lc),
	}
	if g, _ := graderOf(c, tasks, qualityOpts{}, c.lc); g.model != "" {
		kind := cmp.Or(strings.TrimSpace(g.kind), "anthropic")
		m.Grader = []string{g.model, kind, cmp.Or(g.endpoint, providerKinds[kind].DefaultEndpoint)}
	}
	data, err := json.Marshal(m)
	return string(data), err
}

func measuredConfig(lc *launchConfig) config.Launch {
	return config.Launch{
		Provider: lc.Provider, Providers: lc.Providers, Embed: lc.Embed, Route: lc.Route, Container: lc.Container, Fallbacks: lc.Fallbacks, HealthGating: lc.HealthGating,
		MCPRemotes: lc.MCPRemotes, MCPTrust: lc.MCPTrust, MCPServers: lc.MCPServers, Skills: lc.Skills, Agents: lc.Agents, Budgets: lc.Budgets, Judge: lc.Judge,
		RepeatGuard: lc.RepeatGuard, LazyTools: lc.LazyTools, ScriptTools: lc.ScriptTools, PerTurnToolRanking: lc.PerTurnToolRanking, BrowserNoSandbox: lc.BrowserNoSandbox,
		Improve: config.Improve{WorkChecks: lc.Improve.WorkChecks},
	}
}

type effectSetup func(ctx context.Context, only map[string]bool, list []*skills.Skill) (string, error)

func skillEffectSetup(c *commonFlags) effectSetup {
	return func(_ context.Context, only map[string]bool, list []*skills.Skill) (string, error) {
		pool, err := skillCheckPool(c.dataDir)
		if err != nil {
			return "", err
		}
		tasks := onlyTasks(pool, only)
		sl, err := agentSoul(c.cfgDir, c.agent)
		if err != nil {
			return "", err
		}
		with, err := measuredWith(c, tasks)
		if err != nil {
			return "", err
		}
		return setupDigest(with, tasks, list, sl.Instructions.Items)
	}
}

func onlyTasks(tasks []*eval.Task, only map[string]bool) []*eval.Task {
	tasks = slices.DeleteFunc(tasks, func(t *eval.Task) bool { return !only[t.ID] })
	slices.SortFunc(tasks, func(a, b *eval.Task) int { return strings.Compare(a.ID, b.ID) })
	return tasks
}
