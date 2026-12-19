package dashboard

import (
	"encoding/hex"
	"net/http"
	"strconv"
	"strings"

	"tenant/internal/logs"
	"tenant/internal/logs/logapi"
	"tenant/internal/logs/query"
	"tenant/internal/logs/store"
)

func (s *Server) mountLogbook(mux *http.ServeMux) {
	s.logbook = &logapi.API{Hub: func() *logs.Hub { return s.logs }}
	s.logbook.Mount(mux)
}

func (s *Server) SetRunRecords(fn logapi.RunLookup) { s.logbook.Runs = fn }

func (s *Server) SetSecurityLog(sl logapi.SecurityLog) { s.logbook.Security = sl }

const activityBacklog = 10000

func (s *Server) handleActivityStore(w http.ResponseWriter, r *http.Request) {
	_, st := s.logbookStore()
	if st == nil {
		s.handleActivity(w, r)
		return
	}
	ctx, q := r.Context(), r.URL.Query()
	head, err := st.Latest(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	epoch := hex.EncodeToString(head.StoreID[:])
	since, _ := strconv.ParseUint(q.Get("since"), 10, 64)
	if e := q.Get("epoch"); since == 0 || e != "" && e != epoch {
		since = head.Seq - min(head.Seq, activityBacklog)
	}
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit <= 0 || limit > activityBacklog {
		limit = activityBacklog
	}
	f, err := query.Parse(activityQuery(activityFilterFrom(r)))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	evs, next, _, err := st.Query(ctx, f, store.Cursor{StoreID: head.StoreID, Seq: since}, limit, false)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	resp := restActivityResponse{Events: []restActivityEvent{}, Cursor: next.Seq, Epoch: epoch}
	if len(evs) < limit {
		resp.Cursor = max(next.Seq, head.Seq)
	}
	for _, e := range evs {
		en := logs.EntryFromEvent(e)
		en.Seq = e.Seq
		resp.Events = append(resp.Events, restEntry(en))
	}
	writeJSON(w, http.StatusOK, resp)
}

func activityQuery(f activityFilter) string {
	return strings.TrimSpace("channel:operational " + f.logsQuery())
}
