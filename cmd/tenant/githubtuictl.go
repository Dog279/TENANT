package main

import (
	"fmt"
	"strings"

	githubp "tenant/internal/plugins/github"
	"tenant/internal/tui"
)

type githubTUIControl struct {
	cfgDir string
	lc     *launchConfig
}

func (g githubTUIControl) load() ([]githubp.RepoRef, error) {
	lc, err := loadLaunchConfig(g.cfgDir)
	if err != nil {
		return nil, fmt.Errorf("load config: %w", err)
	}
	sk, ok := lc.Skills["github"]
	if !ok || sk.Settings == nil || strings.TrimSpace(sk.Settings["repo"]) == "" {
		return nil, nil
	}
	entries, err := githubp.ParseRepos(sk.Settings["repo"])
	if err != nil {
		return nil, err
	}
	refs := make([]githubp.RepoRef, 0, len(entries))
	for _, e := range entries {
		ref, perr := githubp.ParseRepoEntry(e)
		if perr != nil {
			return nil, perr
		}
		refs = append(refs, ref)
	}
	return refs, nil
}

func (g githubTUIControl) save(refs []githubp.RepoRef) error {
	entries := make([]string, 0, len(refs))
	for _, r := range refs {
		e := r.Slug()
		if r.Write {
			e += ":write"
		}
		entries = append(entries, e)
	}
	return persistLaunchConfig(g.cfgDir, g.lc, func(lc *launchConfig) {
		if lc.Skills == nil {
			lc.Skills = map[string]*skillConfig{}
		}
		sk, ok := lc.Skills["github"]
		if !ok || sk == nil {
			sk = &skillConfig{}
			lc.Skills["github"] = sk
		}
		if sk.Settings == nil {
			sk.Settings = map[string]string{}
		}
		sk.Settings["repo"] = strings.Join(entries, ", ")
	})
}

func (g githubTUIControl) view(refs []githubp.RepoRef) []tui.GitHubRepoInfo {
	out := make([]tui.GitHubRepoInfo, 0, len(refs))
	for i, r := range refs {
		out = append(out, tui.GitHubRepoInfo{Slug: r.Slug(), Write: r.Write, Primary: i == 0})
	}
	return out
}

func (g githubTUIControl) Repos() ([]tui.GitHubRepoInfo, error) {
	refs, err := g.load()
	if err != nil {
		return nil, err
	}
	return g.view(refs), nil
}

func find(refs []githubp.RepoRef, slug string) int {
	want := strings.ToLower(strings.TrimSpace(slug))
	for i, r := range refs {
		if strings.ToLower(r.Slug()) == want {
			return i
		}
	}
	return -1
}

func (g githubTUIControl) SetWrite(repo string, write bool) (tui.GitHubRepoInfo, error) {
	ref, err := githubp.ParseRepoEntry(repo)
	if err != nil {
		return tui.GitHubRepoInfo{}, err
	}
	refs, err := g.load()
	if err != nil {
		return tui.GitHubRepoInfo{}, err
	}
	i := find(refs, ref.Slug())
	if i < 0 {
		return tui.GitHubRepoInfo{}, fmt.Errorf("%s is not watched - add it first with `/github add %s`", ref.Slug(), ref.Slug())
	}
	refs[i].Write = write
	if err := g.save(refs); err != nil {
		return tui.GitHubRepoInfo{}, err
	}
	return tui.GitHubRepoInfo{Slug: refs[i].Slug(), Write: write, Primary: i == 0}, nil
}

func (g githubTUIControl) Add(repo string, write bool) (tui.GitHubRepoInfo, error) {
	ref, err := githubp.ParseRepoEntry(repo)
	if err != nil {
		return tui.GitHubRepoInfo{}, err
	}
	if ref.Write {
		write = true
	}
	refs, err := g.load()
	if err != nil {
		return tui.GitHubRepoInfo{}, err
	}
	if i := find(refs, ref.Slug()); i >= 0 {
		return tui.GitHubRepoInfo{}, fmt.Errorf("%s is already watched (use `/github write|readonly` to change it)", ref.Slug())
	}
	ref.Write = write
	refs = append(refs, ref)
	if err := g.save(refs); err != nil {
		return tui.GitHubRepoInfo{}, err
	}
	return tui.GitHubRepoInfo{Slug: ref.Slug(), Write: ref.Write, Primary: len(refs) == 1}, nil
}

func (g githubTUIControl) Remove(repo string) (bool, error) {
	ref, err := githubp.ParseRepoEntry(repo)
	if err != nil {
		return false, err
	}
	refs, err := g.load()
	if err != nil {
		return false, err
	}
	i := find(refs, ref.Slug())
	if i < 0 {
		return false, nil
	}
	refs = append(refs[:i], refs[i+1:]...)
	if err := g.save(refs); err != nil {
		return false, err
	}
	return true, nil
}
