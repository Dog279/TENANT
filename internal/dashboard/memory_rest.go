package dashboard

import (
	"encoding/json"
	"net/http"
	"strconv"
)

type memFactsResponse struct {
	Facts      []FactView `json:"facts"`
	NextCursor string     `json:"next_cursor,omitempty"`
}

type memTemporalResponse struct {
	Facts []TemporalFactView `json:"facts"`
	Stats MemStats           `json:"stats"`
}

type memEpisodesResponse struct {
	Episodes []EpisodeView `json:"episodes"`
}

type memResolveRequest struct {
	KeepID    int64 `json:"keep_id"`
	DiscardID int64 `json:"discard_id"`
}

type memCountResponse struct {
	Count int `json:"count"`
}

type memUserProfileResponse struct {
	Markdown string `json:"markdown"`
}

func (s *Server) mountMemoryREST(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/memory/soul", s.handleMemSoul)
	mux.HandleFunc("POST /api/memory/soul", s.handleMemSoulEdit)

	mux.HandleFunc("GET /api/memory/facts", s.handleMemFacts)
	mux.HandleFunc("GET /api/memory/facts/removed", s.handleMemRemovedFacts)
	mux.HandleFunc("GET /api/memory/facts/temporal", s.handleMemTemporal)
	mux.HandleFunc("GET /api/memory/facts/{id}/provenance", s.handleMemProvenance)
	mux.HandleFunc("POST /api/memory/facts/resolve", s.handleMemResolve)
	mux.HandleFunc("POST /api/memory/facts/{id}/restore", s.handleMemRestore)
	mux.HandleFunc("DELETE /api/memory/facts/{id}", s.handleMemDelete)

	mux.HandleFunc("GET /api/memory/working/count", s.handleMemWorkingCount)

	mux.HandleFunc("GET /api/memory/userprofile", s.handleMemUserProfile)
	mux.HandleFunc("POST /api/memory/userprofile/resync", s.handleMemResyncUserProfile)
}

func (s *Server) handleMemSoul(w http.ResponseWriter, _ *http.Request) {
	soul, err := s.mem.Soul()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, soul)
}

func (s *Server) handleMemSoulEdit(w http.ResponseWriter, r *http.Request) {
	var op SoulEditOp
	if !decodeJSON(w, r, &op) {
		return
	}
	if err := s.mem.SoulEdit(op); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.log.Info("memory: soul edited", "section", op.Section, "action", op.Action, "id", op.ID)
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleMemFacts(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	facts, next, err := s.mem.Facts(q.Get("q"), limit, q.Get("cursor"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, memFactsResponse{Facts: facts, NextCursor: next})
}

func (s *Server) handleMemRemovedFacts(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	facts, err := s.mem.RemovedFacts(limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, memFactsResponse{Facts: facts})
}

func (s *Server) handleMemTemporal(w http.ResponseWriter, _ *http.Request) {
	facts, stats, err := s.mem.TemporalFacts()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, memTemporalResponse{Facts: facts, Stats: stats})
}

func (s *Server) handleMemProvenance(w http.ResponseWriter, r *http.Request) {
	id, ok := memPathID(w, r)
	if !ok {
		return
	}
	eps, err := s.mem.FactProvenance(id)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, memEpisodesResponse{Episodes: eps})
}

func (s *Server) handleMemResolve(w http.ResponseWriter, r *http.Request) {
	var req memResolveRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if err := s.mem.ResolveFacts(req.KeepID, req.DiscardID); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.log.Info("memory: resolved facts", "keep_id", req.KeepID, "discard_id", req.DiscardID)
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleMemRestore(w http.ResponseWriter, r *http.Request) {
	id, ok := memPathID(w, r)
	if !ok {
		return
	}
	if err := s.mem.RestoreFact(id); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.log.Info("memory: restored fact", "id", id)
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleMemDelete(w http.ResponseWriter, r *http.Request) {
	id, ok := memPathID(w, r)
	if !ok {
		return
	}
	if err := s.mem.DeleteFact(id); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.log.Info("memory: deleted fact", "id", id)
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleMemWorkingCount(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, memCountResponse{Count: s.mem.WorkingCount()})
}

func (s *Server) handleMemUserProfile(w http.ResponseWriter, _ *http.Request) {
	md, err := s.mem.UserProfile()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, memUserProfileResponse{Markdown: md})
}

func (s *Server) handleMemResyncUserProfile(w http.ResponseWriter, _ *http.Request) {
	if err := s.mem.ResyncUserProfile(); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.log.Info("memory: resynced user profile")
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func memPathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid fact id: "+r.PathValue("id"))
		return 0, false
	}
	return id, true
}

func decodeJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return false
	}
	return true
}
