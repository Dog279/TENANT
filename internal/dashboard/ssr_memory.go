package dashboard

import (
	"context"
	"html/template"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	memBase     = "/memory"
	memSoulURL  = "/memory/soul"
	memFactsURL = "/memory/facts"

	memRemovedURL = memFactsURL + "/removed"
)

func urlWith(base string, kv ...string) string {
	v := url.Values{}
	for i := 0; i+1 < len(kv); i += 2 {
		if kv[i+1] != "" {
			v.Set(kv[i], kv[i+1])
		}
	}
	if len(v) == 0 {
		return base
	}
	return base + "?" + v.Encode()
}

func fmtConf(c float64) string {
	if math.IsNaN(c) {
		return "conf —"
	}
	return "conf " + strconv.FormatFloat(c, 'f', 2, 64)
}

func atoi64(s string) int64 {
	n, _ := strconv.ParseInt(s, 10, 64)
	return n
}

func findFact(facts []FactView, id int64) FactView {
	for _, f := range facts {
		if f.ID == id {
			return f
		}
	}
	return FactView{ID: id}
}

type memOverviewData struct {
	layoutData
	Configured   bool
	WorkingCount int
	Persona      string
	HasPersona   bool
	UserFacts    int
	Instructions int
	Stats        MemStats
	Err          string
}

func (s *Server) handleMemoryPage(w http.ResponseWriter, r *http.Request) {
	d := memOverviewData{layoutData: layoutData{Title: "Memory", Page: "memory", Sub: "overview"}}
	if s.mem == nil {
		s.render(w, s.tmpl.memory, d)
		return
	}
	d.Configured = true
	d.WorkingCount = s.mem.WorkingCount()
	if soul, err := s.mem.Soul(); err != nil {
		d.Err = s.flashFor(r.Context(), "memory personality read", err, memReadFailed)
	} else {
		d.Persona = strings.TrimSpace(soul.Persona)
		d.HasPersona = d.Persona != ""
		d.UserFacts = len(soul.UserFacts)
		d.Instructions = len(soul.Instructions)
	}
	if _, stats, err := s.mem.TemporalFacts(); err != nil {
		if d.Err == "" {
			d.Err = s.flashFor(r.Context(), "memory stats read", err, memReadFailed)
		}
	} else {
		d.Stats = stats
	}
	s.render(w, s.tmpl.memory, d)
}

const memReadFailed = "Couldn't read your agent's memory just now. Refresh to try again; the Logs page has the reason."

type soulSection struct {
	Section        string
	Title          string
	Items          []SoulItem
	EmptyMsg       string
	AddPlaceholder string
}

type soulData struct {
	layoutData
	Configured   bool
	Persona      string
	HasPersona   bool
	UserFacts    soulSection
	Instructions soulSection
	Msg, Err     string
}

func (s *Server) handleMemorySoulPage(w http.ResponseWriter, r *http.Request) {
	s.render(w, s.tmpl.memSoul, s.memSoulView(r.Context(), r.URL.Query()))
}

func (s *Server) memSoulView(ctx context.Context, q url.Values) soulData {
	d := soulData{
		layoutData: layoutData{Title: "Memory · Personality", Page: "memory", Sub: "soul"},
		Msg:        q.Get("msg"),
		Err:        q.Get("err"),
	}
	if s.mem == nil {
		return d
	}
	d.Configured = true
	soul, err := s.mem.Soul()
	if err != nil {
		d.Err = s.flashFor(ctx, "memory personality read", err, memReadFailed)
		return d
	}
	d.Persona = strings.TrimSpace(soul.Persona)
	d.HasPersona = d.Persona != ""
	d.UserFacts = soulSection{SoulSectionUserFact, "Things the agent knows about you", soul.UserFacts, "No facts about you yet.", "e.g. Prefers metric units."}
	d.Instructions = soulSection{SoulSectionInstruction, "Standing instructions", soul.Instructions, "No standing instructions yet.", "e.g. Always cite sources."}
	return d
}

type episodeRow struct {
	When     string
	Prompt   string
	Response string
	Missing  bool
	ID       int64
}

type factRow struct {
	ID   int64
	Text string
	Conf string

	Expanded   bool
	Episodes   []episodeRow
	ProvErr    string
	ProvHref   string
	DetailHref string

	Pinned     bool
	ShowSelect bool
	SelectHref string
}

type factsData struct {
	layoutData
	Configured bool
	Query      string
	ClearHref  string
	Facts      []factRow
	Empty      bool
	EmptyMsg   string
	MoreHref   string
	Msg, Err   string
	Self       string

	ShowUndo    bool
	UndoID      int64
	RemovedHref string

	Resolving         bool
	CancelResolveHref string
	ResolveHint       string
	ResolveCard       bool
	KeepA             factRow
	KeepB             factRow
	ResolveAction     string

	RemovedNavHref  string
	TemporalNavHref string
}

func (s *Server) handleMemoryFactsPage(w http.ResponseWriter, r *http.Request) {
	s.render(w, s.tmpl.memFacts, s.memFactsView(r.Context(), r.URL.Query()))
}

func (s *Server) memFactsView(ctx context.Context, q url.Values) factsData {
	d := factsData{
		layoutData:      layoutData{Title: "Memory · Facts", Page: "memory", Sub: "facts"},
		ResolveAction:   memFactsURL + "/resolve",
		RemovedNavHref:  memRemovedURL,
		TemporalNavHref: memFactsURL + "/temporal",
	}
	if s.mem == nil {
		return d
	}
	d.Configured = true

	query := strings.TrimSpace(q.Get("q"))
	cursor := q.Get("cursor")
	expand := atoi64(q.Get("expand"))
	removed := atoi64(q.Get("removed"))
	resolveA := atoi64(q.Get("resolve"))
	resolveB := atoi64(q.Get("with"))

	d.Query = query
	d.Self = urlWith(memFactsURL, "q", query, "cursor", cursor, "expand", q.Get("expand"))
	if query != "" {
		d.ClearHref = memFactsURL
	}
	if removed > 0 {
		d.ShowUndo = true
		d.UndoID = removed
		d.RemovedHref = memRemovedURL
	}

	facts, next, err := s.mem.Facts(query, 25, cursor)
	if err != nil {
		d.Err = s.flashFor(ctx, "memory facts read", err, memReadFailed)
		return d
	}
	d.Msg, d.Err = q.Get("msg"), q.Get("err")

	d.Resolving = resolveA > 0
	if d.Resolving {
		d.CancelResolveHref = urlWith(memFactsURL, "q", query)
		d.ResolveHint = "Resolving a conflict — pick the fact that contradicts the one above, then choose which to keep."
	}
	if resolveA > 0 && resolveB > 0 {
		a := findFact(facts, resolveA)
		b := findFact(facts, resolveB)
		d.ResolveCard = true
		d.KeepA = factRow{ID: a.ID, Text: a.Text, Conf: fmtConf(a.Confidence)}
		d.KeepB = factRow{ID: b.ID, Text: b.Text, Conf: fmtConf(b.Confidence)}
	}

	for _, f := range facts {
		row := factRow{ID: f.ID, Text: f.Text, Conf: fmtConf(f.Confidence)}

		if expand == f.ID {
			row.Expanded = true
			row.ProvHref = urlWith(memFactsURL, "q", query)
			if eps, perr := s.mem.FactProvenance(f.ID); perr != nil {
				row.ProvErr = s.flashFor(ctx, "memory fact sources read", perr, "Couldn't load where this came from. Refresh to try again.")
			} else {
				row.Episodes = episodeRows(eps)
			}
		} else {
			row.ProvHref = urlWith(memFactsURL, "q", query, "expand", strconv.FormatInt(f.ID, 10))
		}
		if _, ok := s.mem.(FactInspector); ok {
			row.DetailHref = memFactsURL + "/" + strconv.FormatInt(f.ID, 10)
		}

		if d.Resolving {
			if f.ID == resolveA {
				row.Pinned = true
			} else if !d.ResolveCard {
				row.ShowSelect = true
				row.SelectHref = urlWith(memFactsURL, "q", query,
					"resolve", strconv.FormatInt(resolveA, 10),
					"with", strconv.FormatInt(f.ID, 10))
			}
		} else {
			row.SelectHref = urlWith(memFactsURL, "q", query, "resolve", strconv.FormatInt(f.ID, 10))
		}
		d.Facts = append(d.Facts, row)
	}

	if len(facts) == 0 {
		d.Empty = true
		if query != "" {
			d.EmptyMsg = "No facts match \"" + query + "\"."
		} else {
			d.EmptyMsg = "No facts yet."
		}
	}
	if next != "" {
		d.MoreHref = urlWith(memFactsURL, "q", query, "cursor", next)
	}
	return d
}

func episodeRows(eps []EpisodeView) []episodeRow {
	out := make([]episodeRow, 0, len(eps))
	for _, e := range eps {
		row := episodeRow{ID: e.ID, Missing: e.Missing}
		if !e.Missing {
			if !e.Timestamp.IsZero() {
				row.When = e.Timestamp.Format("2006-01-02 15:04")
			}
			row.Prompt = snippetStr(e.Prompt, 240)
			row.Response = snippetStr(e.Response, 240)
		}
		out = append(out, row)
	}
	return out
}

type removedRow struct {
	ID       int64
	Text     string
	Conf     string
	Restored bool
}

type removedData struct {
	layoutData
	Configured bool
	Rows       []removedRow
	Empty      bool
	Msg, Err   string
	BackHref   string
}

func (s *Server) handleMemoryRemovedPage(w http.ResponseWriter, r *http.Request) {
	s.render(w, s.tmpl.memRemoved, s.memRemovedView(r.Context(), r.URL.Query()))
}

func (s *Server) memRemovedView(ctx context.Context, q url.Values) removedData {
	d := removedData{
		layoutData: layoutData{Title: "Memory · Recently removed", Page: "memory", Sub: "removed"},
		BackHref:   memFactsURL,
		Msg:        q.Get("msg"),
		Err:        q.Get("err"),
	}
	if s.mem == nil {
		return d
	}
	d.Configured = true
	facts, err := s.mem.RemovedFacts(50)
	if err != nil {
		d.Err = s.flashFor(ctx, "memory removed read", err, memReadFailed)
		return d
	}
	for _, f := range facts {
		d.Rows = append(d.Rows, removedRow{ID: f.ID, Text: f.Text, Conf: fmtConf(f.Confidence)})
	}
	d.Empty = len(d.Rows) == 0
	return d
}

type temporalRowVM struct {
	Text          string
	Status        string
	StatusClass   string
	Confidence    string
	Effective     string
	FirstSeen     string
	LastConfirmed string
}

type temporalData struct {
	layoutData
	Configured bool
	Stats      MemStats
	Rows       []temporalRowVM
	SVG        template.HTML
	Empty      bool
	Err        string
	BackHref   string
	All        bool
}

func (s *Server) handleMemoryTemporalPage(w http.ResponseWriter, r *http.Request) {
	d := temporalData{
		layoutData: layoutData{Title: "Memory · Knowledge time", Page: "memory", Sub: "temporal"},
		BackHref:   memFactsURL,
	}
	if s.mem == nil {
		s.render(w, s.tmpl.memTemporal, d)
		return
	}
	d.Configured = true
	facts, stats, err := s.mem.TemporalFacts()
	if err != nil {
		d.Err = s.flashFor(r.Context(), "memory timeline read", err, memReadFailed)
		s.render(w, s.tmpl.memTemporal, d)
		return
	}
	d.Stats = stats
	d.All = r.URL.Query().Get("all") == "1"
	if !d.All {
		live := facts[:0:0]
		for _, f := range facts {
			if f.Status == FactStatusLive {
				live = append(live, f)
			}
		}
		facts = live
	}
	d.Empty = len(facts) == 0
	for _, f := range facts {
		label, cls := temporalStatusLabel(f.Status)
		d.Rows = append(d.Rows, temporalRowVM{
			Text:          f.Text,
			Status:        label,
			StatusClass:   cls,
			Confidence:    strconv.FormatFloat(f.Confidence, 'f', 2, 64),
			Effective:     strconv.FormatFloat(f.EffectiveConfidence, 'f', 2, 64),
			FirstSeen:     fmtUnixDate(f.FirstSeen),
			LastConfirmed: fmtUnixDate(f.LastConfirmed),
		})
	}
	d.SVG = renderTemporalSVG(facts)
	s.render(w, s.tmpl.memTemporal, d)
}

type provenanceData struct {
	layoutData
	Configured bool
	HasSummary bool
	Err        string
	Summary    string
	Origin     string
	MsgCount   int
	Range      string
	Rows       []provenanceRowVM
}

type provenanceRowVM struct {
	When    string
	Role    string
	Content string
}

func (s *Server) handleMemoryProvenancePage(w http.ResponseWriter, r *http.Request) {
	d := provenanceData{layoutData: layoutData{Title: "Memory · Summaries", Page: "memory", Sub: "provenance"}}
	if s.mem == nil {
		s.render(w, s.tmpl.memProvenance, d)
		return
	}
	d.Configured = true
	prov, err := s.mem.CompactionProvenance()
	if err != nil {
		d.Err = s.flashFor(r.Context(), "memory summary read", err, memReadFailed)
		s.render(w, s.tmpl.memProvenance, d)
		return
	}
	if prov == nil || !prov.HasSummary {
		s.render(w, s.tmpl.memProvenance, d)
		return
	}
	d.HasSummary = true
	d.Summary = prov.Summary
	d.Origin = prov.Origin
	if d.Origin == "" {
		d.Origin = "working"
	}
	d.MsgCount = prov.MsgCount
	d.Range = provRange(prov.After, prov.Before)
	for _, ev := range prov.Events {
		d.Rows = append(d.Rows, provenanceRowVM{
			When:    ev.When.Format("2006-01-02 15:04"),
			Role:    ev.Role,
			Content: clipProv(ev.Content),
		})
	}
	s.render(w, s.tmpl.memProvenance, d)
}

func provRange(after, before time.Time) string {
	if after.IsZero() && before.IsZero() {
		return "full session"
	}
	return after.Format("2006-01-02 15:04") + " – " + before.Format("2006-01-02 15:04")
}

func clipProv(s string) string {
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > 500 {
		return string(r[:500]) + "…"
	}
	return s
}

func temporalStatusLabel(status string) (label, class string) {
	switch status {
	case FactStatusTombstoned:
		return "Removed", "tomb"
	case FactStatusSuperseded:
		return "Replaced", "sup"
	default:
		return "Live", "live"
	}
}
