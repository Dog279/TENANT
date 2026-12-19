package dashboard

import (
	"net/http"
	"strings"
)

type SecretsControl interface {
	List() []ServiceKeyView
	SetSecret(credID, value string) error
	RemoveSecret(credID string) error
}

type ServiceKeyView struct {
	CredID      string
	Name        string
	Category    string
	Set         bool
	EnvDetected bool
	EnvVar      string
	Required    bool
}

type ServiceKeyGroup struct {
	Category string
	Rows     []ServiceKeyView
}

func (s *Server) SetSecrets(c SecretsControl) { s.secrets = c }

func (s *Server) mountSecretsSSR(mux *http.ServeMux) {
	mux.HandleFunc("GET /settings/keys", s.handleKeysPage)
	mux.HandleFunc("POST /settings/keys/set", s.handleKeysSetForm)
	mux.HandleFunc("POST /settings/keys/remove", needConfirm(nil, s.handleKeysRemoveForm))
}

type keysPageData struct {
	layoutData
	Configured bool
	Groups     []ServiceKeyGroup
	Msg        string
	Err        string
}

func groupByCategory(views []ServiceKeyView) []ServiceKeyGroup {
	idx := map[string]int{}
	var groups []ServiceKeyGroup
	for _, v := range views {
		i, ok := idx[v.Category]
		if !ok {
			idx[v.Category] = len(groups)
			groups = append(groups, ServiceKeyGroup{Category: v.Category})
			i = len(groups) - 1
		}
		groups[i].Rows = append(groups[i].Rows, v)
	}
	return groups
}

func (s *Server) keysData() keysPageData {
	d := keysPageData{layoutData: layoutData{Title: "Provider keys", Page: "keys"}}
	if s.secrets != nil {
		d.Configured = true
		d.Groups = groupByCategory(s.secrets.List())
	}
	return d
}

func (s *Server) handleKeysPage(w http.ResponseWriter, r *http.Request) {
	d := s.keysData()
	d.Msg = r.URL.Query().Get("msg")
	d.Err = r.URL.Query().Get("err")
	s.render(w, s.tmpl.keys, d)
}

func (s *Server) keysDone(w http.ResponseWriter, r *http.Request, msg, errMsg string) {
	s.formDone(w, r, "/settings/keys", msg, errMsg, func() (string, error) {
		return part(s.tmpl.keys, "keys-body", s.keysData())
	})
}

func (s *Server) handleKeysSetForm(w http.ResponseWriter, r *http.Request) {
	if s.secrets == nil {
		s.keysDone(w, r, "", "")
		return
	}
	id := r.FormValue("service")
	value, ok := bodyOnly(r, "value")
	if !ok {
		KeyInURL.Log(r.Context(), "cred", id)
		s.keysDone(w, r, "", secretInURL)
		return
	}
	if strings.TrimSpace(value) == "" {
		s.keysDone(w, r, "", "Paste a key first.")
		return
	}
	if err := s.secrets.SetSecret(id, value); err != nil {
		KeyNotSaved.Log(r.Context(), "cred", id, "op", "stored", "err", err)
		s.keysDone(w, r, "", "Couldn't store that key.")
		return
	}
	s.keysDone(w, r, "Key stored. Restart the agent to apply it.", "")
}

func (s *Server) handleKeysRemoveForm(w http.ResponseWriter, r *http.Request) {
	if s.secrets == nil {
		s.keysDone(w, r, "", "")
		return
	}
	id := r.FormValue("service")
	if err := s.secrets.RemoveSecret(id); err != nil {
		KeyNotSaved.Log(r.Context(), "cred", id, "op", "removed", "err", err)
		s.keysDone(w, r, "", "Couldn't remove that key.")
		return
	}
	s.keysDone(w, r, "Key removed from disk. The running agent keeps the old key in memory until restart.", "")
}

const secretInURL = "Nothing was saved: submit it in the form, not the URL."

func bodyOnly(r *http.Request, key string) (v string, ok bool) {
	if r.URL.Query().Has(key) {
		return "", false
	}
	return r.PostFormValue(key), true
}
