package dashboard

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

type ModelControl interface {
	Models() []ModelView
	Use(name string) (string, error)
	AddCloud(kind, apiKey string) (string, error)
	AddServer(ctx context.Context, req ServerRequest) (ServerAdded, error)
	Remove(name string) (string, error)
	LoopCeiling() int
	SetLoopCeiling(n int) (string, error)
	RepeatGuard() int
	SetRepeatGuard(n int) (string, error)
	Vision() string
	Judge() JudgeView
	SetJudge(on bool, kind, endpoint, key, model string, rounds int) (string, error)
	ReloadKeys() (string, error)
}

type ModelView struct {
	Name      string
	Kind      string
	Model     string
	Active    bool
	Degraded  bool
	Address   string
	AutoModel bool
}

type ServerRequest struct {
	Address string
	Model   string
	Name    string
	APIKey  string
}

type ServerAdded struct {
	Name   string
	Server string
	Model  string
	Auto   bool
	Tools  string
	Format string
}

func (a ServerAdded) answer() (msg string, warn bool) {
	var b strings.Builder
	fmt.Fprintf(&b, "Added %s: %s running %s", a.Name, a.Server, a.Model)
	if a.Auto {
		b.WriteString(", found automatically")
	}
	b.WriteString(". ")
	switch a.Tools {
	case "native":
		b.WriteString("It returns tool calls the standard way. ")
	case "text":
		fmt.Fprintf(&b, "It writes tool calls as text, in the %s format, which your agent reads. ", a.Format)
	case "none":
		b.WriteString("But it answered a test message without using the tool it was offered, so it may not be able to use your agent's tools. Check that tool calling is on in the server's settings. ")
		warn = true
	default:
		fmt.Fprintf(&b, "Its test message didn't finish in time, so its tool calls weren't checked. Your agent will read them in the %s format. ", a.Format)
		warn = true
	}
	b.WriteString("Choose Use this model to switch your agent to it.")
	return b.String(), warn
}

func (s *Server) SetModels(c ModelControl) { s.models = c }

func (s *Server) mountModelsSSR(mux *http.ServeMux) {
	mux.HandleFunc("GET /models", s.handleModelsPage)
	mux.HandleFunc("POST /models/use", needConfirm(nil, s.handleModelUseForm))
	mux.HandleFunc("POST /models/add", s.handleModelAddForm)
	mux.HandleFunc("POST /models/add-server", s.handleModelServerForm)
	mux.HandleFunc("POST /models/remove", needConfirm(nil, s.handleModelRemoveForm))
	mux.HandleFunc("POST /models/ceiling", s.handleModelCeilingForm)
	mux.HandleFunc("POST /models/repeat", s.handleModelRepeatForm)
	mux.HandleFunc("POST /models/judge", s.handleModelJudgeForm)
	mux.HandleFunc("POST /models/reload", s.handleModelReloadForm)
}

type modelsPageData struct {
	layoutData
	Configured bool
	Models     []ModelView
	Ceiling    int
	Repeat     int
	Vision     string
	Judge      JudgeView
	Err        string
	Msg        string
}

func (s *Server) modelsData() modelsPageData {
	d := modelsPageData{layoutData: layoutData{Title: "Model", Page: "models"}}
	if s.models != nil {
		d.Configured = true
		d.Models = s.models.Models()
		d.Ceiling = s.models.LoopCeiling()
		d.Repeat = max(s.models.RepeatGuard(), 0)
		d.Vision = s.models.Vision()
		d.Judge = s.models.Judge()
	}
	return d
}

func (s *Server) handleModelsPage(w http.ResponseWriter, r *http.Request) {
	d := s.modelsData()
	d.Msg, d.Err = issuedFlash(r.URL.Query())
	s.render(w, s.tmpl.models, d)
}

func (s *Server) modelsBody() (string, error) {
	return part(s.tmpl.models, "models-body", s.modelsData())
}

func (s *Server) modelsDone(w http.ResponseWriter, r *http.Request, msg, errMsg string) {
	s.formDone(w, r, "/models", msg, errMsg, s.modelsBody)
}

func (s *Server) handleModelUseForm(w http.ResponseWriter, r *http.Request) {
	if s.models == nil {
		s.modelsDone(w, r, "", "")
		return
	}
	name := strings.TrimSpace(r.FormValue("name"))
	status, err := s.models.Use(name)
	if err != nil {
		s.modelsDone(w, r, "", s.flashFor(r.Context(), "model use", err, "Couldn't switch to that model."))
		return
	}
	if strings.HasPrefix(status, "⚠") {
		s.formWarn(w, r, "/models", "Switched to "+name+", but it isn't ready to answer. The Logs page has the reason.", s.modelsBody)
		return
	}
	s.modelsDone(w, r, "Every answer now comes from "+name+".", "")
}

func (s *Server) handleModelAddForm(w http.ResponseWriter, r *http.Request) {
	if s.models == nil {
		s.modelsDone(w, r, "", "")
		return
	}
	kind := strings.TrimSpace(r.FormValue("kind"))
	key, ok := bodyOnly(r, "key")
	if !ok {
		KeyInURL.Log(r.Context(), "cred", kind)
		s.modelsDone(w, r, "", secretInURL)
		return
	}
	key = strings.TrimSpace(key)
	if kind == "" || key == "" {
		s.modelsDone(w, r, "", "Pick a provider and paste its API key.")
		return
	}
	if _, err := s.models.AddCloud(kind, key); err != nil {
		KeyNotSaved.Log(r.Context(), "cred", kind, "op", "added", "err", err)
		s.modelsDone(w, r, "", "Couldn't add that model. The Logs page has the reason.")
		return
	}
	s.modelsDone(w, r, "Model added. Choose Use this model to switch your agent to it.", "")
}

const couldntAddServer = "Couldn't add that server. The Logs page has the reason."

func (s *Server) handleModelServerForm(w http.ResponseWriter, r *http.Request) {
	if s.models == nil {
		s.modelsDone(w, r, "", "")
		return
	}
	key, ok := bodyOnly(r, "key")
	if !ok {
		KeyInURL.Log(r.Context(), "cred", "model server")
		s.modelsDone(w, r, "", secretInURL)
		return
	}
	req := ServerRequest{
		Address: strings.TrimSpace(r.FormValue("address")),
		Model:   strings.TrimSpace(r.FormValue("model")),
		Name:    strings.TrimSpace(r.FormValue("name")),
		APIKey:  strings.TrimSpace(key),
	}
	if req.Address == "" {
		s.modelsDone(w, r, "", "Enter the server's address, like http://my-server:8080.")
		return
	}
	added, err := s.models.AddServer(context.WithoutCancel(r.Context()), req)
	if err != nil {
		var pe PlainError
		if req.APIKey != "" && !errors.As(err, &pe) {
			KeyNotSaved.Log(r.Context(), "cred", "model server", "op", "added", "err", err)
			s.modelsDone(w, r, "", couldntAddServer)
			return
		}
		s.modelsDone(w, r, "", s.flashFor(r.Context(), "model server add", err, couldntAddServer))
		return
	}
	msg, warn := added.answer()
	if warn {
		s.createWarn(w, r, "/models", msg, s.modelsBody)
		return
	}
	s.createDone(w, r, "/models", msg, s.modelsBody)
}

func (s *Server) handleModelRemoveForm(w http.ResponseWriter, r *http.Request) {
	if s.models == nil {
		s.modelsDone(w, r, "", "")
		return
	}
	name := strings.TrimSpace(r.FormValue("name"))
	if _, err := s.models.Remove(name); err != nil {
		s.modelsDone(w, r, "", s.flashFor(r.Context(), "model remove", err, "Couldn't remove that model."))
		return
	}
	s.modelsDone(w, r, "Removed "+name+".", "")
}

func (s *Server) handleModelCeilingForm(w http.ResponseWriter, r *http.Request) {
	if s.models == nil {
		s.modelsDone(w, r, "", "")
		return
	}
	n, err := strconv.Atoi(strings.TrimSpace(r.FormValue("ceiling")))
	if err != nil || n < 0 {
		s.modelsDone(w, r, "", "Enter a whole number, or 0 for no limit.")
		return
	}
	if _, serr := s.models.SetLoopCeiling(n); serr != nil {
		s.modelsDone(w, r, "", s.flashFor(r.Context(), "model step limit", serr, "Couldn't update the limit. Use a whole number, or 0 for no limit."))
		return
	}
	if n == 0 {
		s.modelsDone(w, r, "Saved: no step limit.", "")
		return
	}
	s.modelsDone(w, r, "Saved: your agent takes at most "+strconv.Itoa(n)+" steps per answer.", "")
}

func (s *Server) handleModelRepeatForm(w http.ResponseWriter, r *http.Request) {
	if s.models == nil {
		s.modelsDone(w, r, "", "")
		return
	}
	n, err := strconv.Atoi(strings.TrimSpace(r.FormValue("repeat")))
	if err != nil || n < 0 || n == 1 || n > 200 {
		s.modelsDone(w, r, "", "Enter 0 (off) or a whole number from 2 to 200.")
		return
	}
	msg := "Saved: the agent stops after " + strconv.Itoa(n) + " identical steps in a row."
	if n == 0 {
		n, msg = -1, "Saved: repeated steps never stop the agent; only the step limit does."
	}
	if _, serr := s.models.SetRepeatGuard(n); serr != nil {
		s.modelsDone(w, r, "", s.flashFor(r.Context(), "model repeat guard", serr, "Couldn't update the repeat guard."))
		return
	}
	s.modelsDone(w, r, msg, "")
}

type JudgeView struct {
	On       bool
	Kind     string
	Kinds    []string
	Endpoint string
	Model    string
	Rounds   int
	HasKey   bool
}

func (s *Server) handleModelJudgeForm(w http.ResponseWriter, r *http.Request) {
	if s.models == nil {
		s.modelsDone(w, r, "", "")
		return
	}
	on := r.FormValue("judge") == "on"
	rounds, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("rounds")))
	msg, err := s.models.SetJudge(on, strings.TrimSpace(r.FormValue("kind")), strings.TrimSpace(r.FormValue("endpoint")),
		r.FormValue("key"), strings.TrimSpace(r.FormValue("model")), rounds)
	if err != nil {
		s.modelsDone(w, r, "", s.flashFor(r.Context(), "model judge", err, "Couldn't change the judge: "+err.Error()))
		return
	}
	s.modelsDone(w, r, "Saved: "+msg, "")
}

func (s *Server) handleModelReloadForm(w http.ResponseWriter, r *http.Request) {
	if s.models == nil {
		s.modelsDone(w, r, "", "")
		return
	}
	if _, err := s.models.ReloadKeys(); err != nil {
		s.modelsDone(w, r, "", s.flashFor(r.Context(), "model reload keys", err, "Couldn't reload the keys."))
		return
	}
	s.modelsDone(w, r, "Keys reloaded.", "")
}
