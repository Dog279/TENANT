package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	gh "github.com/google/go-github/v74/github"
)

type Config struct {
	Repos []string

	Token string

	APIBase string

	HTTPClient *http.Client

	MergeConfigPath string
}

type RepoRef struct {
	Owner, Name string
	Write       bool
}

func (r RepoRef) Slug() string { return r.Owner + "/" + r.Name }

type Service struct {
	client  *gh.Client
	primary RepoRef
	allowed []RepoRef

	mergeConfigPath string
	enterprise      bool
}

func (s *Service) Primary() RepoRef { return s.primary }

func (s *Service) Watched() []RepoRef { return append([]RepoRef(nil), s.allowed...) }

func (s *Service) Slug() string { return s.primary.Slug() }

func SplitRepo(full string) (owner, repo string, err error) {
	parts := strings.Split(strings.TrimSpace(strings.Trim(full, "/")), "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", fmt.Errorf("github: repo must be \"owner/name\", got %q", full)
	}
	return parts[0], parts[1], nil
}

func ParseRepoEntry(entry string) (RepoRef, error) {
	entry = strings.TrimSpace(entry)
	write := false
	if i := strings.LastIndex(entry, ":"); i > 0 {
		switch strings.ToLower(strings.TrimSpace(entry[i+1:])) {
		case "write", "rw", "w":
			write = true
			entry = entry[:i]
		case "read", "ro", "r":
			entry = entry[:i]
		}
	}
	owner, name, err := SplitRepo(entry)
	if err != nil {
		return RepoRef{}, err
	}
	return RepoRef{Owner: owner, Name: name, Write: write}, nil
}

func ParseRepos(list string) ([]string, error) {
	fields := strings.FieldsFunc(list, func(r rune) bool {
		return r == ',' || r == '\n' || r == ' ' || r == '\t' || r == ';'
	})
	seen := map[string]bool{}
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		ref, err := ParseRepoEntry(f)
		if err != nil {
			return nil, err
		}
		if seen[strings.ToLower(ref.Slug())] {
			continue
		}
		seen[strings.ToLower(ref.Slug())] = true
		entry := ref.Slug()
		if ref.Write {
			entry += ":write"
		}
		out = append(out, entry)
	}
	if len(out) == 0 {
		return nil, errors.New("github: no repositories configured")
	}
	return out, nil
}

func (s *Service) Resolve(arg string) (RepoRef, error) {
	arg = strings.TrimSpace(arg)
	if arg == "" {
		return s.primary, nil
	}
	owner, name, err := SplitRepo(arg)
	if err != nil {
		return RepoRef{}, err
	}
	want := strings.ToLower(owner + "/" + name)
	for _, r := range s.allowed {
		if strings.ToLower(r.Slug()) == want {
			return r, nil
		}
	}
	slugs := make([]string, 0, len(s.allowed))
	for _, r := range s.allowed {
		slugs = append(slugs, r.Slug())
	}
	sort.Strings(slugs)
	return RepoRef{}, fmt.Errorf("refused: %q is not a configured repository. This agent is scoped to: %s",
		owner+"/"+name, strings.Join(slugs, ", "))
}

func Open(cfg Config) (*Service, error) {
	if len(cfg.Repos) == 0 {
		return nil, errors.New("github: no repositories configured - set at least one \"owner/name\"")
	}
	allowed := make([]RepoRef, 0, len(cfg.Repos))
	for _, r := range cfg.Repos {
		ref, err := ParseRepoEntry(r)
		if err != nil {
			return nil, err
		}
		allowed = append(allowed, ref)
	}
	tok := strings.TrimSpace(cfg.Token)
	if tok == "" {
		return nil, errors.New("github: no token configured - set it via `/configure github`, the dashboard keys page, or $GITHUB_TOKEN")
	}

	hc := http.Client{Timeout: 30 * time.Second}
	if cfg.HTTPClient != nil {
		hc = *cfg.HTTPClient
	}
	hc.Transport = Events.Observe(hc.Transport)
	client := gh.NewClient(&hc).WithAuthToken(tok)
	if base := strings.TrimSpace(cfg.APIBase); base != "" {
		if !strings.HasSuffix(base, "/") {
			base += "/"
		}
		var err error
		client, err = client.WithEnterpriseURLs(base, base)
		if err != nil {
			return nil, fmt.Errorf("github: enterprise base %q: %w", base, err)
		}
	}
	return &Service{client: client, primary: allowed[0], allowed: allowed,
		mergeConfigPath: cfg.MergeConfigPath, enterprise: strings.TrimSpace(cfg.APIBase) != ""}, nil
}

func (s *Service) Validate(ctx context.Context) (string, error) {
	u, _, err := s.client.Users.Get(ctx, "")
	if err != nil {
		return "", errors.New("github: token check failed: " + Redact(err.Error()))
	}
	if u == nil || u.GetLogin() == "" {
		return "", errors.New("github: token check returned no user")
	}
	return u.GetLogin(), nil
}

func (s *Service) DefaultBranch(ctx context.Context, r RepoRef) (string, error) {
	repo, _, err := s.client.Repositories.Get(ctx, r.Owner, r.Name)
	if err != nil {
		return "", errors.New("github: read repo: " + Redact(err.Error()))
	}
	if repo.GetDefaultBranch() == "" {
		return "", errors.New("github: repo reported no default branch")
	}
	return repo.GetDefaultBranch(), nil
}
