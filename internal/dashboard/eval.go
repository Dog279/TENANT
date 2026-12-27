package dashboard

import (
	"fmt"
	"html/template"
	"net/http"
	"slices"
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

type SkillEffectControl interface {
	SkillEffects() map[string]SkillEffectView
	MeasureSkill(name string) (string, error)
}

type SkillEffectView struct {
	Measured     bool
	Running      bool
	Failed       string
	Delta        float64
	Gain         float64
	GainHeldBack float64
	Compared     int
	HeldBack     int
	Runs         int
	Better       []string
	Worse        []string
	When         string
}

func (v SkillEffectView) Points() string { return fmt.Sprintf("%+.1f", v.Delta) }

func (v SkillEffectView) Gains() string {
	if v.HeldBack == 0 {
		return ""
	}
	return fmt.Sprintf("%+.1f shown · %+.1f held back", v.Gain, v.GainHeldBack)
}

func (v SkillEffectView) Direction() string {
	switch {
	case len(v.Better) > len(v.Worse):
		return "up"
	case len(v.Worse) > len(v.Better):
		return "down"
	}
	return "steady"
}

type OwnCheckControl interface {
	OwnChecks() *OwnChecksView
	AcceptCheck(id string) error
	DismissCheck(id string) error
	DraftChecks() (string, error)
	IntakeChecks() (string, error)
}

type OwnChecksView struct {
	Checks   []OwnCheckView
	Drafting bool
	TakingIn bool
	Done     string
	Failed   string
}

func (v OwnChecksView) Busy() bool { return v.Drafting || v.TakingIn }

func (v OwnChecksView) Waiting() int {
	n := 0
	for _, c := range v.Checks {
		if !c.Live && c.Broken == "" {
			n++
		}
	}
	return n
}

type OwnCheckView struct {
	ID      string
	Title   string
	Request string
	Points  []string
	Work    bool
	Live    bool
	Broken  string
}

func (c OwnCheckView) State() string {
	if c.Live {
		return "Live"
	}
	return "Waiting for your OK"
}

type evalSkillRow struct {
	SkillView
	Effect SkillEffectView
}

func (r evalSkillRow) Proposed() bool { return r.Status == "proposed" }

func (r evalSkillRow) Waiting() bool { return r.Proposed() || r.Untrusted }

func (r evalSkillRow) State() string {
	switch {
	case r.Proposed():
		return "waiting for your OK"
	case r.Untrusted:
		return "waiting for your review"
	case !r.Enabled:
		return "off"
	}
	return "in use"
}

const evalSignIn = "Nothing changed: what goes live by improvement is decided on the Quality page in a signed-in browser."

func evalRefused(w http.ResponseWriter, r *http.Request) {
	refused(r, "quality or improvement change without a signed-in browser", r.Pattern)
	http.Error(w, evalSignIn, http.StatusForbidden)
}

func (s *Server) evalInPerson(h http.HandlerFunc) http.HandlerFunc {
	return s.inPerson(evalRefused, nil, h)
}

func (s *Server) SetEval(c EvalControl) { s.eval = c }

func (s *Server) mountEvalSSR(mux *http.ServeMux) {
	mux.HandleFunc("GET /eval", s.handleEvalPage)
	mux.HandleFunc("POST /eval/switch", s.evalInPerson(s.handleEvalSwitchForm))
	mux.HandleFunc("POST /eval/limits", s.evalInPerson(s.handleEvalLimitsForm))
	mux.HandleFunc("POST /eval/schedule", s.whenOn(QualityGroup, s.handleEvalScheduleForm))
	mux.HandleFunc("POST /eval/run", s.whenOn(QualityGroup, s.handleEvalRunForm))
	mux.HandleFunc("POST /eval/skill/measure", s.whenOn(ImprovementGroup, s.handleEvalSkillMeasureForm))
	mux.HandleFunc("POST /eval/check/accept", s.evalInPerson(s.handleEvalCheckAcceptForm))
	mux.HandleFunc("POST /eval/check/dismiss", needConfirm(nil, s.handleEvalCheckDismissForm))
	mux.HandleFunc("POST /eval/check/draft", s.whenOn(QualityGroup, s.handleEvalCheckDraftForm))
	mux.HandleFunc("POST /eval/check/intake", s.whenOn(QualityGroup, s.handleEvalCheckIntakeForm))
	mux.HandleFunc("POST /eval/loop/run", s.whenOn(ImprovementGroup, s.handleEvalLoopRunForm))
	mux.HandleFunc("POST /eval/loop/apply", s.evalInPerson(s.handleEvalLoopDecide("loop apply", "Change applied.", "Couldn't apply that change.", LoopControl.ApplyLoop)))
	mux.HandleFunc("POST /eval/loop/revert", s.evalInPerson(s.handleEvalLoopDecide("loop revert", "Change reverted.", "Couldn't revert that change.", LoopControl.RevertLoop)))
	mux.HandleFunc("POST /eval/loop/keep", s.evalInPerson(s.handleEvalLoopDecide("loop keep", "Change kept.", "Couldn't keep that change.", LoopControl.KeepLoop)))
	mux.HandleFunc("POST /eval/loop/widen", s.evalInPerson(s.handleEvalLoopDecide("loop widen", "Change applied to your agent.", "Couldn't apply that change to your agent.", LoopControl.WidenLoop)))
	mux.HandleFunc("POST /eval/loop/dismiss", needConfirm(nil, s.handleEvalLoopDismissForm))
	mux.HandleFunc("POST /eval/quality-model", s.handleEvalQualityModelForm)
	mux.HandleFunc("POST /eval/quality-model/clear", s.handleEvalQualityModelClearForm)
}

type evalPageData struct {
	layoutData
	Configured    bool
	Settings      *ImproveSettingsView
	Sched         EvalScheduleView
	Points        []EvalTrendPoint
	Chart         template.HTML
	Diff          string
	QualityModel  string
	SkillsOn      bool
	Skills        []evalSkillRow
	SkillsWaiting int
	CanMeasure    bool
	Measuring     bool
	Checks        *OwnChecksView
	Loops         *LoopsView
	Err           string
	Msg           string
}

func (d evalPageData) Off(group string) bool {
	return d.Settings != nil && !d.Settings.Switch(group).On
}

func (s *Server) evalSkillRows() (rows []evalSkillRow, waiting int, canMeasure, measuring bool) {
	if s.skills == nil {
		return nil, 0, false, false
	}
	effects := map[string]SkillEffectView{}
	if c, ok := s.eval.(SkillEffectControl); ok {
		if e := c.SkillEffects(); e != nil {
			effects, canMeasure = e, true
		}
	}
	for _, sk := range s.skills.Skills() {
		row := evalSkillRow{SkillView: sk, Effect: effects[sk.Name]}
		show := row.Effect.Measured || row.Effect.Running || row.Effect.Failed != ""
		if row.Waiting() && sk.Origin != "import" {
			waiting++
			show = true
		}
		if sk.Status == "tombstoned" || !show {
			continue
		}
		measuring = measuring || row.Effect.Running
		rows = append(rows, row)
	}
	slices.SortStableFunc(rows, func(a, b evalSkillRow) int {
		switch {
		case a.Waiting() && !b.Waiting():
			return -1
		case b.Waiting() && !a.Waiting():
			return 1
		}
		return 0
	})
	return rows, waiting, canMeasure, measuring
}

func (s *Server) evalData() evalPageData {
	d := evalPageData{layoutData: layoutData{Title: "Quality", Page: "eval"}}
	if s.eval == nil {
		return d
	}
	d.Configured = true
	if c, ok := s.eval.(ImproveSettingsControl); ok {
		v := c.ImproveSettings()
		d.Settings = &v
	}
	d.QualityModel = s.eval.QualityModel()
	d.Sched = s.eval.Schedule()
	d.Points = s.eval.Trend()
	d.Chart = template.HTML(renderTrendSVG(d.Points))
	if diff, err := s.eval.Diff(); err == nil {
		d.Diff = diff
	}
	d.SkillsOn = s.skills != nil
	d.Skills, d.SkillsWaiting, d.CanMeasure, d.Measuring = s.evalSkillRows()
	if c, ok := s.eval.(OwnCheckControl); ok {
		d.Checks = c.OwnChecks()
	}
	if c, ok := s.eval.(LoopControl); ok {
		d.Loops = c.Loops()
	}
	return d
}

func (s *Server) handleEvalSkillMeasureForm(w http.ResponseWriter, r *http.Request) {
	c, ok := s.eval.(SkillEffectControl)
	if !ok {
		s.evalDone(w, r, "", "")
		return
	}
	msg, err := c.MeasureSkill(strings.TrimSpace(r.FormValue("name")))
	if err != nil {
		s.evalDone(w, r, "", s.flashFor(r.Context(), "skill measure", err, "Couldn't start measuring that skill."))
		return
	}
	s.evalDone(w, r, msg, "")
}

func (s *Server) handleEvalCheckAcceptForm(w http.ResponseWriter, r *http.Request) {
	c, ok := s.eval.(OwnCheckControl)
	if !ok {
		s.evalDone(w, r, "", "")
		return
	}
	if err := c.AcceptCheck(strings.TrimSpace(r.FormValue("id"))); err != nil {
		s.evalDone(w, r, "", s.flashFor(r.Context(), "check accept", err, "Couldn't accept that check."))
		return
	}
	s.evalDone(w, r, "Check accepted.", "")
}

func (s *Server) handleEvalCheckDismissForm(w http.ResponseWriter, r *http.Request) {
	c, ok := s.eval.(OwnCheckControl)
	if !ok {
		s.evalDone(w, r, "", "")
		return
	}
	if err := c.DismissCheck(strings.TrimSpace(r.FormValue("id"))); err != nil {
		s.evalDone(w, r, "", s.flashFor(r.Context(), "check dismiss", err, "Couldn't dismiss that check."))
		return
	}
	s.evalDone(w, r, "Check dismissed.", "")
}

func (s *Server) handleEvalCheckDraftForm(w http.ResponseWriter, r *http.Request) {
	s.startEvalChecks(w, r, "check draft", "Couldn't start drafting.", OwnCheckControl.DraftChecks)
}

func (s *Server) handleEvalCheckIntakeForm(w http.ResponseWriter, r *http.Request) {
	s.startEvalChecks(w, r, "check intake", "Couldn't start taking in work.", OwnCheckControl.IntakeChecks)
}

func (s *Server) startEvalChecks(w http.ResponseWriter, r *http.Request, op, fallback string, start func(OwnCheckControl) (string, error)) {
	c, ok := s.eval.(OwnCheckControl)
	if !ok {
		s.evalDone(w, r, "", "")
		return
	}
	msg, err := start(c)
	if err != nil {
		s.evalDone(w, r, "", s.flashFor(r.Context(), op, err, fallback))
		return
	}
	s.evalDone(w, r, msg, "")
}

func (s *Server) handleEvalPage(w http.ResponseWriter, r *http.Request) {
	d := s.evalData()
	d.Msg, d.Err = issuedFlash(r.URL.Query())
	s.render(w, s.tmpl.eval, d)
}

func (s *Server) evalDone(w http.ResponseWriter, r *http.Request, msg, errMsg string) {
	s.formDone(w, r, "/eval", msg, errMsg, s.evalBody)
}

func (s *Server) evalBody() (string, error) { return part(s.tmpl.eval, "eval-body", s.evalData()) }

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
