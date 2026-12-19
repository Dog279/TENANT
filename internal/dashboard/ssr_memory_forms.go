package dashboard

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

var soulDone = map[string]string{SoulActionAdd: "Added.", SoulActionEdit: "Saved.", SoulActionRemove: "Removed."}

func (s *Server) handleMemorySoulEditForm(w http.ResponseWriter, r *http.Request) {
	region := s.memRegion(r.Context(), memSoulURL)
	if s.mem == nil {
		s.formDone(w, r, memSoulURL, "", "", region)
		return
	}
	op := SoulEditOp{
		Section: r.FormValue("section"),
		Action:  r.FormValue("action"),
		ID:      r.FormValue("item"),
		Text:    strings.TrimSpace(r.FormValue("text")),
	}
	if err := s.mem.SoulEdit(op); err != nil {
		s.formDone(w, r, memSoulURL, "", s.flashFor(r.Context(), "personality "+op.Action, err, "Couldn't save that change."), region)
		return
	}
	s.log.Info("dashboard: ssr soul edited", "section", op.Section, "action", op.Action, "id", op.ID)
	s.formDone(w, r, memSoulURL, soulDone[op.Action], "", region)
}

func (s *Server) handleMemoryFactDeleteForm(w http.ResponseWriter, r *http.Request) {
	id, ok := memFormID(w, r)
	if !ok {
		return
	}
	back := memReturn(r, memFactsURL)
	region := s.memRegion(r.Context(), back)
	if s.mem == nil {
		s.formDone(w, r, back, "", "", region)
		return
	}
	if err := s.mem.DeleteFact(id); err != nil {
		s.formDone(w, r, back, "", s.flashFor(r.Context(), "fact delete", err, "Couldn't remove that fact."), region)
		return
	}
	s.log.Info("dashboard: ssr fact removed", "id", id)
	page := addParam(back, "removed", i64(id))
	s.formDone(w, r, page, "Fact removed.", "", s.memRegion(r.Context(), page))
}

func (s *Server) handleMemoryFactRestoreForm(w http.ResponseWriter, r *http.Request) {
	id, ok := memFormID(w, r)
	if !ok {
		return
	}
	back := memReturn(r, memFactsURL)
	region := s.memRegion(r.Context(), back)
	if s.mem == nil {
		s.formDone(w, r, back, "", "", region)
		return
	}
	if back == memRemovedURL {
		region = s.restoredRow(r.Context(), id)
	}
	if err := s.mem.RestoreFact(id); err != nil {
		s.formDone(w, r, back, "", s.flashFor(r.Context(), "fact restore", err, "Couldn't restore that fact."), region)
		return
	}
	s.log.Info("dashboard: ssr fact restored", "id", id)
	s.formDone(w, r, back, "Fact restored.", "", region)
}

func (s *Server) handleMemoryFactRemovalForm(w http.ResponseWriter, r *http.Request) {
	switch r.FormValue("removed") {
	case "true":
		s.handleMemoryFactDeleteForm(w, r)
	case "false":
		s.handleMemoryFactRestoreForm(w, r)
	default:
		writeError(w, http.StatusBadRequest, "removed must be true or false")
	}
}

func (s *Server) restoredRow(ctx context.Context, id int64) func() (string, error) {
	for _, row := range s.memRemovedView(ctx, nil).Rows {
		if row.ID == id {
			row.Restored = true
			return func() (string, error) { return part(s.tmpl.memRemoved, "mem-removed-row", row) }
		}
	}
	return s.memRegion(ctx, memRemovedURL)
}

func (s *Server) handleMemoryResolveForm(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.FormValue("q"))
	if s.mem == nil {
		http.Redirect(w, r, urlWith(memFactsURL, "q", q), http.StatusSeeOther)
		return
	}
	keep := atoi64(r.FormValue("keep_id"))
	discard := atoi64(r.FormValue("discard_id"))
	if err := s.mem.ResolveFacts(keep, discard); err != nil {
		http.Redirect(w, r, urlWith(memFactsURL, "q", q, "err",
			s.flashFor(r.Context(), "fact resolve", err, "Couldn't resolve that.")), http.StatusSeeOther)
		return
	}
	s.log.Info("dashboard: ssr facts resolved", "keep", keep, "discard", discard)
	http.Redirect(w, r, urlWith(memFactsURL, "q", q), http.StatusSeeOther)
}

func memFormID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	raw := r.PathValue("id")
	if raw == "" {
		raw = r.FormValue("fact")
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid fact id: "+raw)
		return 0, false
	}
	return id, true
}

func memReturn(r *http.Request, fallback string) string {
	back := r.FormValue("back")
	if strings.HasPrefix(back, memBase) {
		return back
	}
	return fallback
}

func (s *Server) memRegion(ctx context.Context, back string) func() (string, error) {
	return func() (string, error) {
		u, err := url.Parse(back)
		if err != nil {
			return "", err
		}
		q := u.Query()
		id, fact := strings.CutPrefix(u.Path, memFactsURL+"/")
		switch {
		case u.Path == memSoulURL:
			return part(s.tmpl.memSoul, "mem-soul-body", s.memSoulView(ctx, q))
		case u.Path == memRemovedURL:
			return part(s.tmpl.memRemoved, "mem-removed-body", s.memRemovedView(ctx, q))
		case fact:
			return part(s.tmpl.memFact, "mem-fact-body", s.memFactView(ctx, id, q))
		}
		return part(s.tmpl.memFacts, "mem-facts-body", s.memFactsView(ctx, q))
	}
}

func addParam(path, key, value string) string {
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	return path + sep + key + "=" + url.QueryEscape(value)
}

func i64(n int64) string { return strconv.FormatInt(n, 10) }
