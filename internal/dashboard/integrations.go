package dashboard

import (
	"cmp"
	"context"
	"net/http"
	"strings"
)

type IntegrationsControl interface {
	Integrations() []IntegrationView
	Fields(id string) ([]IntegrationField, error)
	Configure(id string, values map[string]string) (string, error)
	Probe(id string) (string, error)
	Disconnect(id string) (string, error)
}

type IntegrationView struct {
	ID         string
	Label      string
	Configured bool
	Enabled    bool
	SetupHint  string
}

type IntegrationField struct {
	Key          string
	Prompt       string
	Secret       bool
	Required     bool
	Default      string
	Options      []string
	OptionLabels []string
}

type GitHubRepoRow struct {
	Slug    string
	Write   bool
	Primary bool
}

type GitHubReposControl interface {
	Repos() ([]GitHubRepoRow, error)
	SetWrite(repo string, write bool) error
	Add(repo string, write bool) error
	Remove(repo string) error
}

func (s *Server) SetGitHubRepos(c GitHubReposControl) { s.githubRepos = c }

func (s *Server) SetIntegrations(c IntegrationsControl) { s.integrations = c }

func (s *Server) mountIntegrationsSSR(mux *http.ServeMux) {
	mux.HandleFunc("GET /integrations", s.handleIntegrationsPage)
	mux.HandleFunc("POST /integrations/save", s.handleIntegrationSaveForm)
	mux.HandleFunc("POST /integrations/test", s.handleIntegrationTestForm)
	mux.HandleFunc("POST /integrations/disconnect", needConfirm(nil, s.handleIntegrationDisconnectForm))
	mux.HandleFunc("POST /integrations/github/repos/add", needConfirm(confirmUnless("mode", "", "read"), s.handleGitHubRepoAddForm))
	mux.HandleFunc("POST /integrations/github/repos/mode", needConfirm(confirmUnless("mode", "read"), s.handleGitHubRepoModeForm))
	mux.HandleFunc("POST /integrations/github/repos/remove", s.handleGitHubRepoRemoveForm)
}

type integrationCard struct {
	IntegrationView
	Fields []IntegrationField
}

type integrationsPageData struct {
	layoutData
	Configured       bool
	Cards            []integrationCard
	GitHubConfigured bool
	GitHubRepos      []GitHubRepoRow
	Err              string
	Msg              string
}

func (s *Server) integrationsData(ctx context.Context) integrationsPageData {
	d := integrationsPageData{layoutData: layoutData{Title: "Integrations", Page: "integrations"}}
	if s.githubRepos != nil {
		d.GitHubConfigured = true
		if repos, err := s.githubRepos.Repos(); err == nil {
			d.GitHubRepos = repos
		} else {
			d.Err = s.flashFor(ctx, "github repos list", err, "Couldn't read the watched repositories. The Logs page has the reason.")
		}
	}
	if s.integrations != nil {
		d.Configured = true
		for _, iv := range s.integrations.Integrations() {
			card := integrationCard{IntegrationView: iv}
			if f, err := s.integrations.Fields(iv.ID); err == nil {
				card.Fields = f
			}
			d.Cards = append(d.Cards, card)
		}
	}
	return d
}

func (s *Server) handleIntegrationsPage(w http.ResponseWriter, r *http.Request) {
	d := s.integrationsData(r.Context())
	msg, errMsg := issuedFlash(r.URL.Query())
	d.Msg, d.Err = msg, cmp.Or(d.Err, errMsg)
	s.render(w, s.tmpl.integrations, d)
}

func (s *Server) integrationsDone(w http.ResponseWriter, r *http.Request, msg, errMsg string) {
	s.formDone(w, r, "/integrations", msg, errMsg, func() (string, error) {
		return part(s.tmpl.integrations, "integrations-body", s.integrationsData(r.Context()))
	})
}

func modeWrite(v string) bool { return strings.TrimSpace(strings.ToLower(v)) == "write" }

func (s *Server) handleGitHubRepoAddForm(w http.ResponseWriter, r *http.Request) {
	if s.githubRepos == nil {
		s.integrationsDone(w, r, "", "")
		return
	}
	repo := strings.TrimSpace(r.FormValue("repo"))
	if repo == "" {
		s.integrationsDone(w, r, "", "Enter a repository as owner/name.")
		return
	}
	if strings.Contains(repo, ":") {
		s.integrationsDone(w, r, "", "Enter the repository as owner/name. It starts watch-only; choose Allow changes on its row to let your agent change it.")
		return
	}
	write := modeWrite(r.FormValue("mode"))
	if err := s.githubRepos.Add(repo, write); err != nil {
		s.integrationsDone(w, r, "", s.flashFor(r.Context(), "github repo add", err, "Couldn't watch that repository. Check it's written as owner/name."))
		return
	}
	s.integrationsDone(w, r, "Watching "+repo+". "+restartToApply, "")
}

func (s *Server) handleGitHubRepoModeForm(w http.ResponseWriter, r *http.Request) {
	if s.githubRepos == nil {
		s.integrationsDone(w, r, "", "")
		return
	}
	repo := strings.TrimSpace(r.FormValue("repo"))
	write := modeWrite(r.FormValue("mode"))
	if err := s.githubRepos.SetWrite(repo, write); err != nil {
		s.integrationsDone(w, r, "", s.flashFor(r.Context(), "github repo mode", err, "Couldn't change access for "+repo+"."))
		return
	}
	if write {
		s.integrationsDone(w, r, "Your agent may now change "+repo+". It still asks you before each change.", "")
		return
	}
	s.integrationsDone(w, r, repo+" is watch-only now: still reported on, and changes to it are refused.", "")
}

func (s *Server) handleGitHubRepoRemoveForm(w http.ResponseWriter, r *http.Request) {
	if s.githubRepos == nil {
		s.integrationsDone(w, r, "", "")
		return
	}
	repo := strings.TrimSpace(r.FormValue("repo"))
	if err := s.githubRepos.Remove(repo); err != nil {
		s.integrationsDone(w, r, "", s.flashFor(r.Context(), "github repo remove", err, "Couldn't stop watching "+repo+". Is it on the list?"))
		return
	}
	s.integrationsDone(w, r, "Stopped watching "+repo+".", "")
}

const restartToApply = "The change applies when Tenant next starts."

func (s *Server) handleIntegrationSaveForm(w http.ResponseWriter, r *http.Request) {
	if s.integrations == nil {
		s.integrationsDone(w, r, "", "")
		return
	}
	id := strings.TrimSpace(r.FormValue("integration"))
	fields, err := s.integrations.Fields(id)
	if err != nil {
		s.integrationsDone(w, r, "", "Unknown integration.")
		return
	}
	values := map[string]string{}
	for _, f := range fields {
		v, ok := bodyOnly(r, f.Key)
		if !ok {
			KeyInURL.Log(r.Context(), "cred", id+"."+f.Key)
			s.integrationsDone(w, r, "", secretInURL)
			return
		}
		if v = strings.TrimSpace(v); v != "" {
			values[f.Key] = v
		}
	}
	if len(values) == 0 {
		s.integrationsDone(w, r, "", "Nothing to save: fill in at least one field.")
		return
	}
	if _, cerr := s.integrations.Configure(id, values); cerr != nil {
		KeyNotSaved.Log(r.Context(), "cred", id, "op", "saved", "err", cerr)
		s.integrationsDone(w, r, "", "Couldn't save that. The Logs page has the reason.")
		return
	}
	s.integrationsDone(w, r, "Saved. Use Test connection to check it works.", "")
}

func (s *Server) handleIntegrationTestForm(w http.ResponseWriter, r *http.Request) {
	if s.integrations == nil {
		s.integrationsDone(w, r, "", "")
		return
	}
	id := strings.TrimSpace(r.FormValue("integration"))
	ctx := context.WithoutCancel(r.Context())
	go func() {
		if _, err := s.integrations.Probe(id); err != nil {
			ProbeFailed.Log(ctx, "integration", id, "err", err)
		}
	}()
	s.integrationsDone(w, r, "Testing "+id+". If it needs a sign-in, a window opens on the computer running Tenant. Refresh to see the result.", "")
}

func (s *Server) handleIntegrationDisconnectForm(w http.ResponseWriter, r *http.Request) {
	if s.integrations == nil {
		s.integrationsDone(w, r, "", "")
		return
	}
	id := strings.TrimSpace(r.FormValue("integration"))
	if _, err := s.integrations.Disconnect(id); err != nil {
		s.integrationsDone(w, r, "", s.flashFor(r.Context(), "integration disconnect", err, "Couldn't disconnect "+id+"."))
		return
	}
	s.integrationsDone(w, r, "Disconnected "+id+". Its saved sign-in is gone.", "")
}
