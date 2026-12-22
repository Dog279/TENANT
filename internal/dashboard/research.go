package dashboard

import (
	"bytes"
	"context"
	"html"
	"html/template"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"tenant/internal/logs/event"
)

type ResearchControl interface {
	Watch() (ResearchLiveView, <-chan struct{})
	Start(question string, skipQuestions bool) error
	Clarify(answer string) error
	Replay(id string) error
	Stop() bool
	History(limit int) ([]ResearchRunRow, error)
	Report(id string) (ResearchReportView, error)
	Delete(id string) error
}

type ResearchLiveView struct {
	WebOff, HistoryOn         bool
	WebOffWhy                 string
	Phase                     string
	Running, Elsewhere        bool
	RunID, Question, ReplayOf string
	Round, Rounds             int
	Questions                 []string
	Progress, Elapsed         string
	Clarify                   []string
	Report                    *ResearchReportView
	Err                       string
	Lines                     []string
}

type ResearchRunRow struct {
	ID, Question, State, StateText, When, Took, Model, ReplayOf string
	Sources                                                     int
	Live                                                        bool
}

type ResearchReportView struct {
	ID, Question, StateText, When, Took, Model, ReplayOf, Err string
	Body                                                      string
	Refs                                                      []ResearchRef
	Findings                                                  []ResearchFinding
	Live                                                      bool
}

type ResearchRef struct {
	N   int
	URL string
	own bool
}

func (r ResearchRef) Web() bool {
	u, err := url.Parse(r.URL)
	return err == nil && (strings.EqualFold(u.Scheme, "http") || strings.EqualFold(u.Scheme, "https")) &&
		!r.own && publicHost(u.Hostname())
}

var tailnetRange = &net.IPNet{IP: net.IPv4(100, 64, 0, 0), Mask: net.CIDRMask(10, 32)}

func publicHost(h string) bool {
	if strings.IndexFunc(h, func(r rune) bool { return r > 0x7f }) >= 0 {
		return false
	}
	h = strings.TrimSuffix(strings.ToLower(h), ".")
	if ip := net.ParseIP(h); ip != nil {
		return !ip.IsLoopback() && !ip.IsPrivate() && !ip.IsLinkLocalUnicast() && !ip.IsUnspecified() && !tailnetRange.Contains(ip)
	}
	dot := strings.LastIndex(h, ".")
	if last := h[dot+1:]; dot < 0 || strings.TrimLeft(last, "0123456789") == "" || strings.HasPrefix(last, "0x") {
		return false
	}
	for _, local := range []string{".localhost", ".local", ".internal", ".lan", ".home.arpa", ".ts.net"} {
		if strings.HasSuffix(h, local) {
			return false
		}
	}
	return true
}

func (s *Server) ownHost(h string) bool {
	h = strings.TrimSuffix(strings.ToLower(h), ".")
	s.trustedMu.RLock()
	names := append(append([]string{s.cfg.Addr}, s.cfg.AllowedHosts...), s.trusted...)
	s.trustedMu.RUnlock()
	for _, a := range names {
		if ah, _, ok := splitAuthority(a); ok && ah == h {
			return true
		}
	}
	return false
}

type ResearchFinding struct{ Question, State, Body string }

func (s *Server) SetResearch(c ResearchControl) { s.research = c }

func (s *Server) mountResearchSSR(mux *http.ServeMux) {
	mux.HandleFunc("GET /research", s.handleResearchPage)
	mux.HandleFunc("GET /research/live", s.handleResearchLive)
	mux.HandleFunc("GET /research/{id}", s.handleResearchRunPage)
	mux.HandleFunc("POST /research/start", s.handleResearchStart)
	mux.HandleFunc("POST /research/clarify", s.handleResearchClarify)
	mux.HandleFunc("POST /research/stop", needConfirm(nil, s.handleResearchStop))
	mux.HandleFunc("POST /research/replay", s.handleResearchReplay)
	mux.HandleFunc("POST /research/delete", needConfirm(nil, s.handleResearchDelete))
}

type researchPageData struct {
	layoutData
	Configured bool
	Msg, Err   string
	Live       researchLiveData
	History    researchHistoryData
	Run        *researchReportData
}

type researchLiveData struct {
	ResearchLiveView
	Busy      *BusyView
	Waiting   int
	Done      *researchReportData
	CloseStop bool
}

type researchHistoryData struct {
	Rows []researchRow
	Err  string
}

type researchRow struct {
	ResearchRunRow
	Path string
}

type researchReportData struct {
	ResearchReportView
	BodyHTML template.HTML
	Path     string
}

const researchHistoryLimit = 50

const researchQuestionMax = 2000

func (s *Server) researchData(r *http.Request) researchPageData {
	msg, errMsg := issuedFlash(r.URL.Query())
	return researchPageData{
		layoutData: layoutData{Title: "Research", Page: "research"},
		Configured: s.research != nil,
		Msg:        msg,
		Err:        errMsg,
	}
}

func (s *Server) researchPage(r *http.Request) researchPageData {
	d := s.researchData(r)
	if s.research != nil {
		v, _ := s.research.Watch()
		d.Live, d.History = s.researchLive(v), s.researchHistory(r.Context())
	}
	return d
}

func (s *Server) handleResearchPage(w http.ResponseWriter, r *http.Request) {
	s.render(w, s.tmpl.research, s.researchPage(r))
}

func (s *Server) researchRegion(r *http.Request) func() (string, error) {
	return func() (string, error) {
		if s.research == nil {
			return "", nil
		}
		d := s.researchPage(r)
		d.Msg, d.Err, d.Live.CloseStop = "", "", true
		return part(s.tmpl.research, "research-region", d)
	}
}

func (s *Server) researchDone(w http.ResponseWriter, r *http.Request, msg, errMsg string) {
	s.formDone(w, r, "/research", msg, errMsg, s.researchRegion(r))
}

func (s *Server) handleResearchRunPage(w http.ResponseWriter, r *http.Request) {
	d := s.researchData(r)
	if s.research != nil {
		if v, err := s.research.Report(r.PathValue("id")); err != nil {
			d.Err = s.flashFor(r.Context(), "research show", err, "Couldn't open that research.")
		} else {
			d.Run = s.researchReport(&v)
		}
	}
	s.render(w, s.tmpl.researchRun, d)
}

func (s *Server) researchLive(v ResearchLiveView) researchLiveData {
	d := researchLiveData{ResearchLiveView: v, Done: s.researchReport(v.Report)}
	switch {
	case v.Running:
		d.Busy = &BusyView{Title: "Research is running", Since: v.Elapsed}
		if s.approvals != nil {
			d.Waiting = len(s.approvals.Pending())
		}
	case v.Elsewhere:
		d.Busy = &BusyView{Title: "Research is running from the terminal", Detail: "Start another when it finishes."}
	}
	return d
}

func (s *Server) researchHistory(ctx context.Context) researchHistoryData {
	rows, err := s.research.History(researchHistoryLimit)
	if err != nil {
		return researchHistoryData{Err: s.flashFor(ctx, "research history", err, "Couldn't read the list of past research.")}
	}
	var h researchHistoryData
	for _, row := range rows {
		h.Rows = append(h.Rows, researchRow{ResearchRunRow: row, Path: "/research/" + url.PathEscape(row.ID)})
	}
	return h
}

func (s *Server) researchReport(v *ResearchReportView) *researchReportData {
	if v == nil {
		return nil
	}
	d := &researchReportData{ResearchReportView: *v, BodyHTML: reportHTML(v.Body), Path: "/research/" + url.PathEscape(v.ID)}
	d.Refs = append([]ResearchRef(nil), v.Refs...)
	for i, ref := range d.Refs {
		if u, err := url.Parse(ref.URL); err == nil {
			d.Refs[i].own = s.ownHost(u.Hostname())
		}
	}
	return d
}

var (
	reportHead = regexp.MustCompile(`(?m)^#{1,6} +(.+)$\n?`)
	reportCite = regexp.MustCompile(`\[(\d{1,3})\]`)
)

func reportHTML(body string) template.HTML {
	h := html.EscapeString(visibleText(body))
	h = reportHead.ReplaceAllString(h, `<strong class="rh">$1</strong>`)
	h = reportCite.ReplaceAllString(h, `<a href="#ref-$1" class="cite">[$1]</a>`)
	return template.HTML(h)
}

func (s *Server) handleResearchLive(w http.ResponseWriter, r *http.Request) {
	if s.research == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	setSSEHeaders(w)
	flush(w)
	ctx, act := event.Start(r.Context(), Stream, "stream", "research", "remote", r.RemoteAddr)
	defer act.End(nil)
	tick := time.NewTicker(15 * time.Second)
	defer tick.Stop()
	lastHistory := ""
	for {
		v, changed := s.research.Watch()
		out, err := s.researchPart("research-live", s.researchLive(v))
		if key := v.RunID + "|" + strconv.FormatBool(v.Running) + "|" + strconv.FormatBool(v.Elsewhere); err == nil && key != lastHistory {
			lastHistory = key
			var hist string
			if hist, err = s.researchPart("research-history", s.researchHistory(ctx)); err == nil {
				out += "\n" + hist
			}
		}
		if err != nil {
			RenderFailed.Log(ctx, "page", "research live", "err", err)
			return
		}
		if _, err := w.Write(patchElements("", "", out)); err != nil {
			return
		}
		flush(w)
		var every <-chan time.Time
		if v.Running || v.Elsewhere {
			every = tick.C
		}
		select {
		case <-r.Context().Done():
			return
		case <-changed:
		case <-every:
		}
	}
}

func (s *Server) researchPart(name string, data any) (string, error) {
	var buf bytes.Buffer
	if err := s.tmpl.researchParts.ExecuteTemplate(&buf, name, data); err != nil {
		return "", err
	}
	return buf.String(), nil
}

func researchText(r *http.Request, field string) (string, string) {
	t := strings.TrimSpace(r.FormValue(field))
	if utf8.RuneCountInString(t) > researchQuestionMax {
		return "", "That's too long. Keep it to 2,000 characters or fewer."
	}
	return t, ""
}

func (s *Server) handleResearchStart(w http.ResponseWriter, r *http.Request) {
	if s.research == nil {
		s.researchDone(w, r, "", "")
		return
	}
	q, bad := researchText(r, "question")
	if bad == "" && q == "" {
		bad = "Type a question first."
	}
	if bad != "" {
		s.researchDone(w, r, "", bad)
		return
	}
	if err := s.research.Start(q, r.FormValue("skip_questions") != ""); err != nil {
		s.researchDone(w, r, "", s.flashFor(r.Context(), "research start", err, "Couldn't start the research."))
		return
	}
	s.createDone(w, r, "/research", "Research started. Its progress shows below.", s.researchRegion(r))
}

func (s *Server) handleResearchClarify(w http.ResponseWriter, r *http.Request) {
	if s.research == nil {
		s.researchDone(w, r, "", "")
		return
	}
	a, bad := researchText(r, "answer")
	if bad != "" {
		s.researchDone(w, r, "", bad)
		return
	}
	if err := s.research.Clarify(a); err != nil {
		s.researchDone(w, r, "", s.flashFor(r.Context(), "research clarify", err, "Couldn't carry on with the research."))
		return
	}
	s.researchDone(w, r, "Research started. Its progress shows below.", "")
}

func (s *Server) handleResearchStop(w http.ResponseWriter, r *http.Request) {
	switch {
	case s.research == nil:
		s.researchDone(w, r, "", "")
	case s.research.Stop():
		s.researchDone(w, r, "Stopping the research. What the sub-agents found so far stays in the list.", "")
	default:
		s.researchDone(w, r, "", "Nothing is running, so there's nothing to stop.")
	}
}

func (s *Server) handleResearchReplay(w http.ResponseWriter, r *http.Request) {
	if s.research == nil {
		s.researchDone(w, r, "", "")
		return
	}
	if err := s.research.Replay(r.FormValue("run")); err != nil {
		s.researchDone(w, r, "", s.flashFor(r.Context(), "research replay", err, "Couldn't run that again."))
		return
	}
	s.researchDone(w, r, "Running it again with the current model. Its progress shows below.", "")
}

func (s *Server) handleResearchDelete(w http.ResponseWriter, r *http.Request) {
	if s.research == nil {
		s.researchDone(w, r, "", "")
		return
	}
	if err := s.research.Delete(r.FormValue("run")); err != nil {
		s.researchDone(w, r, "", s.flashFor(r.Context(), "research delete", err, "Couldn't delete that research."))
		return
	}
	s.researchDone(w, r, "Deleted from the list.", "")
}
