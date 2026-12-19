package main

import (
	"context"
	"flag"
	"fmt"

	"tenant/internal/approval"
	"tenant/internal/model"
	githubp "tenant/internal/plugins/github"
)

func githubPlugin() *pluginDescriptor {
	return &pluginDescriptor{
		ID:            "github",
		Events:        githubp.Events,
		Connector:     true,
		Forget:        func(cfg, _ string) []string { return []string{githubp.TokenPath(cfg), githubp.MergeConfigPath(cfg)} },
		ConfigSecrets: func(cfg string) []string { return []string{githubp.TokenPath(cfg)} },
		ConfigFiles:   func(cfg string) []string { return []string{githubp.MergeConfigPath(cfg)} },
		Keys:          []keySpec{{CredID: "skill:github:token", Name: "GitHub fine-grained PAT", Category: "Integration", Kind: keyDirect}},
		Flags:         bindGitHubFlags,
		On:            func(pf *pluginFlags) bool { return githubFlagsOf(pf).on },
		ApplyConfig:   applyGitHubConfig,
		Launch:        launchGitHub,
		Title:         "GitHub",
		Version:       1,
		Tools:         func() []model.ToolSpec { return githubp.NewDispatcher(nil, githubp.Policy{}).Tools() },
		Configure:     githubSkillKind,
		SetupOrder:    8,
		Actions: map[string]string{
			"github_write":      catDestructive,
			githubp.ActionMerge: catDestructive,
		},
		StubHint: "run `/configure github` (fine-grained PAT), then `/enable github`",
		Activate: activateGitHub,
	}
}

func init() { approval.RequireExplicit(githubp.ActionMerge) }

func activateGitHub(_ context.Context, e *pluginEnv) (plugin, func(), error) {
	lc, err := loadLaunchConfig(e.c.cfgDir)
	if err != nil {
		return nil, nil, fmt.Errorf("github plugin: load config: %w", err)
	}
	sk, ok := lc.Skills["github"]
	if !ok || sk.Settings == nil || sk.Settings["repo"] == "" {
		return nil, nil, fmt.Errorf("github plugin: %w yet - run `/configure github`", errNotConfigured)
	}
	tok := githubToken(e.c.cfgDir)
	if tok == "" {
		return nil, nil, fmt.Errorf("github plugin: %w yet - no token; run `/configure github`", errNotConfigured)
	}
	repos, rerr := githubp.ParseRepos(sk.Settings["repo"])
	if rerr != nil {
		return nil, nil, fmt.Errorf("github plugin: %w", rerr)
	}
	svc, err := githubp.Open(githubp.Config{
		Repos:           repos,
		Token:           tok,
		APIBase:         sk.Settings["api_base"],
		MergeConfigPath: githubp.MergeConfigPath(e.c.cfgDir),
	})
	if err != nil {
		return nil, nil, fmt.Errorf("github plugin: %w", err)
	}
	allowWrite := githubFlagsOf(e.pf).allowWrite || sk.Settings["allow_write"] == "true"
	return githubp.NewDispatcher(svc, githubp.Policy{AllowWrite: e.gateAllow(allowWrite), Confirm: e.confirm}), func() {}, nil
}

func githubToken(cfgDir string) string {
	creds, _ := loadCredentials(cfgDir)
	return githubp.ResolveToken(creds.Get(skillSecretID("github", "token")), cfgDir)
}

type githubFlags struct {
	on         bool
	repo       string
	allowWrite bool
	apiBase    string
}

func githubFlagsOf(pf *pluginFlags) *githubFlags { return flagsOf[githubFlags](pf, "github") }

func bindGitHubFlags(fs *flag.FlagSet) any {
	f := &githubFlags{}
	fs.BoolVar(&f.on, "github", false, "enable GitHub tools (control plane: branches/PRs/issues/CI)")
	fs.StringVar(&f.repo, "github-repo", "", "GitHub repo this agent may touch, owner/name (single-repo by design)")
	fs.BoolVar(&f.allowWrite, "github-allow-write", false, "permit github_create_branch/issue/comment/pr (writes to the repo)")
	fs.StringVar(&f.apiBase, "github-api-base", "", "GitHub Enterprise API base, e.g. https://ghe.example.com/api/v3/")
	return f
}

func applyGitHubConfig(pf *pluginFlags, s savedConfig) {
	f := githubFlagsOf(pf)
	if !s.set["github"] {
		f.on = true
	}
	if !s.set["github-repo"] {
		f.repo = firstNonEmpty(f.repo, s.get("repo"))
	}
	if !s.set["github-api-base"] {
		f.apiBase = firstNonEmpty(f.apiBase, s.get("api_base"))
	}
	if !s.set["github-allow-write"] && s.get("allow_write") == "true" {
		f.allowWrite = true
	}
}

func launchGitHub(_ context.Context, e *pluginEnv) ([]plugin, func(), error) {
	f := githubFlagsOf(e.pf)
	if !f.on {
		return nil, nil, nil
	}
	repos, rerr := githubp.ParseRepos(f.repo)
	if rerr != nil {
		return nil, nil, fmt.Errorf("github plugin: %w", rerr)
	}
	svc, err := githubp.Open(githubp.Config{
		Repos:           repos,
		Token:           githubToken(e.c.cfgDir),
		APIBase:         f.apiBase,
		MergeConfigPath: githubp.MergeConfigPath(e.c.cfgDir),
	})
	if err != nil {
		return nil, nil, fmt.Errorf("github plugin: %w", err)
	}
	return []plugin{githubp.NewDispatcher(svc, githubp.Policy{AllowWrite: e.gateAllow(f.allowWrite), Confirm: e.confirm})}, nil, nil
}
