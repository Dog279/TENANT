package dashboard

import (
	"fmt"
	"html/template"
	"net/http"
	"strings"
)

type EvalControl interface {
	Schedule() EvalScheduleView
	Trend() []EvalTrendPoint
	Diff() (string, error)
	SetEvery(spec string) (string, error)
	SetAt(spec string) (string, error)
	Off() (string, error)
	RunNow() (string, error)
	QualityModel() string
	SetQualityModel(kind, model, endpoint string) (string, error)
	ClearQualityModel() error
}

type EvalScheduleView struct {
	Desc       string
	Live       bool
	HasRun     bool
	LastWhen   string
	LastScore  float64
	LastPass   int
	LastTotal  int
	Skipped    int
	Ungraded   int
	Unscored   bool
	Trend      string
	Running    bool
	RunDone    int
	RunTotal   int
	RunTask    string
	RunMins    int
	RunPercent int
}

func (v EvalScheduleView) Mode() string {
	switch {
	case strings.HasPrefix(v.Desc, "every "):
		return "every"
	case strings.HasPrefix(v.Desc, "daily at "):
		return "at"
	}
	return "off"
}

func (v EvalScheduleView) Spec() string {
	switch v.Mode() {
	case "every":
		d := strings.TrimPrefix(v.Desc, "every ")
		if strings.HasSuffix(d, "m0s") {
			d = strings.TrimSuffix(d, "0s")
		}
		if strings.HasSuffix(d, "h0m") {
			d = strings.TrimSuffix(d, "0m")
		}
		return d
	case "at":
		return strings.TrimPrefix(v.Desc, "daily at ")
	}
	return ""
}

type EvalTrendPoint struct {
	When      string
	Score     float64
	Regressed bool
	HasBase   bool
}

func (s *Server) SetEval(c EvalControl) { s.eval = c }

func (s *Server) mountEvalSSR(mux *http.ServeMux) {
	mux.HandleFunc("GET /eval", s.handleEvalPage)
	mux.HandleFunc("POST /eval/schedule", s.handleEvalScheduleForm)
	mux.HandleFunc("POST /eval/run", s.handleEvalRunForm)
	mux.HandleFunc("POST /eval/quality-model", s.handleEvalQualityModelForm)
	mux.HandleFunc("POST /eval/quality-model/clear", s.handleEvalQualityModelClearForm)
}

type evalPageData struct {
	layoutData
	Configured   bool
	Sched        EvalScheduleView
	Points       []EvalTrendPoint
	Chart        template.HTML
	Diff         string
	QualityModel string
	Err          string
	Msg          string
}

func (s *Server) evalData() evalPageData {
	d := evalPageData{layoutData: layoutData{Title: "Quality", Page: "eval"}}
	if s.eval == nil {
		return d
	}
	d.Configured = true
	d.QualityModel = s.eval.QualityModel()
	d.Sched = s.eval.Schedule()
	d.Points = s.eval.Trend()
	d.Chart = template.HTML(renderTrendSVG(d.Points))
	if diff, err := s.eval.Diff(); err == nil {
		d.Diff = diff
	}
	return d
}

func (s *Server) handleEvalPage(w http.ResponseWriter, r *http.Request) {
	d := s.evalData()
	d.Err = r.URL.Query().Get("err")
	d.Msg = r.URL.Query().Get("msg")
	s.render(w, s.tmpl.eval, d)
}

func (s *Server) evalDone(w http.ResponseWriter, r *http.Request, msg, errMsg string) {
	s.formDone(w, r, "/eval", msg, errMsg, func() (string, error) {
		return part(s.tmpl.eval, "eval-body", s.evalData())
	})
}

func (s *Server) handleEvalScheduleForm(w http.ResponseWriter, r *http.Request) {
	if s.eval == nil {
		s.evalDone(w, r, "", "")
		return
	}
	mode := strings.TrimSpace(r.FormValue("mode"))
	spec := strings.TrimSpace(r.FormValue("spec_" + mode))
	if spec == "" {
		spec = strings.TrimSpace(r.FormValue("spec"))
	}
	var err error
	switch mode {
	case "every":
		_, err = s.eval.SetEvery(spec)
	case "at":
		_, err = s.eval.SetAt(spec)
	case "off":
		_, err = s.eval.Off()
	default:
		s.evalDone(w, r, "", "Pick a schedule option.")
		return
	}
	if err != nil {
		s.evalDone(w, r, "", s.flashFor(r.Context(), "eval schedule", err,
			"Couldn't update the schedule. Use a length like 24h or 12h, or a time like 03:15."))
		return
	}
	s.evalDone(w, r, "Schedule saved.", "")
}

func (s *Server) handleEvalRunForm(w http.ResponseWriter, r *http.Request) {
	if s.eval == nil {
		s.evalDone(w, r, "", "")
		return
	}
	status, err := s.eval.RunNow()
	if err != nil {
		s.evalDone(w, r, "", s.flashFor(r.Context(), "eval run", err, "Couldn't start a quality check."))
		return
	}
	s.evalDone(w, r, status, "")
}

func (s *Server) handleEvalQualityModelForm(w http.ResponseWriter, r *http.Request) {
	if s.eval == nil {
		s.evalDone(w, r, "", "")
		return
	}
	kind := strings.TrimSpace(r.FormValue("kind"))
	mdl := strings.TrimSpace(r.FormValue("model"))
	endpoint := strings.TrimSpace(r.FormValue("endpoint"))
	if kind == "" || mdl == "" {
		s.evalDone(w, r, "", "Enter a provider and a model name for the grader.")
		return
	}
	if _, err := s.eval.SetQualityModel(kind, mdl, endpoint); err != nil {
		s.evalDone(w, r, "", s.flashFor(r.Context(), "set quality model", err, "Couldn't set the Quality model. Check the provider's name (anthropic, zai, openai…)."))
		return
	}
	s.evalDone(w, r, "Saved: "+mdl+" from "+kind+" grades the checks now.", "")
}

func (s *Server) handleEvalQualityModelClearForm(w http.ResponseWriter, r *http.Request) {
	if s.eval == nil {
		s.evalDone(w, r, "", "")
		return
	}
	if err := s.eval.ClearQualityModel(); err != nil {
		s.evalDone(w, r, "", s.flashFor(r.Context(), "clear quality model", err, "Couldn't change the Quality model."))
		return
	}
	s.evalDone(w, r, "Your main model grades the checks again.", "")
}

func renderTrendSVG(points []EvalTrendPoint) string {
	if len(points) < 2 {
		return ""
	}
	const (
		w, h    = 640, 160
		padL    = 34
		padR    = 12
		padT    = 12
		padB    = 22
		plotW   = w - padL - padR
		plotH   = h - padT - padB
		scaleHi = 100.0
	)
	x := func(i int) float64 {
		return float64(padL) + float64(i)*float64(plotW)/float64(len(points)-1)
	}
	y := func(score float64) float64 {
		if score < 0 {
			score = 0
		}
		if score > scaleHi {
			score = scaleHi
		}
		return float64(padT) + (1-score/scaleHi)*float64(plotH)
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<svg viewBox="0 0 %d %d" class="trend-svg" role="img" aria-label="Quality score over time">`, w, h)
	for _, gv := range []float64{0, 50, 100} {
		gy := y(gv)
		fmt.Fprintf(&b, `<line x1="%d" y1="%.1f" x2="%d" y2="%.1f" class="grid"/>`, padL, gy, w-padR, gy)
		fmt.Fprintf(&b, `<text x="%d" y="%.1f" class="axis">%d</text>`, 6, gy+3, int(gv))
	}
	var path strings.Builder
	for i, p := range points {
		cmd := "L"
		if i == 0 {
			cmd = "M"
		}
		fmt.Fprintf(&path, "%s%.1f %.1f ", cmd, x(i), y(p.Score))
	}
	fmt.Fprintf(&b, `<path d="%s" class="trend-line"/>`, strings.TrimSpace(path.String()))
	for i, p := range points {
		cls := "dot"
		if p.HasBase && p.Regressed {
			cls = "dot reg"
		}
		fmt.Fprintf(&b, `<circle cx="%.1f" cy="%.1f" r="3" class="%s"/>`, x(i), y(p.Score), cls)
	}
	b.WriteString(`</svg>`)
	return b.String()
}
