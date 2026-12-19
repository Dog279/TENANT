package dashboard

import (
	"context"
	"time"

	"tenant/internal/logs/logapi"
	"tenant/internal/logs/query"
	"tenant/internal/logs/store"
)

func (s *Server) SetAlertRules(ac logapi.AlertConfig) { s.logbook.Alerts = ac }

func (s *Server) recentAlerts(ctx context.Context) (int, string) {
	_, st := s.logbookStore()
	if st == nil {
		return 0, ""
	}
	f, _ := query.Parse("provider:alerts id:1001 since:24h")
	evs, _, _, err := st.Query(ctx, f, store.Cursor{}, 1, true)
	if err != nil || len(evs) == 0 {
		return 0, ""
	}
	n, err := st.Count(ctx, f)
	if err != nil {
		n = 1
	}
	return int(n), evs[0].Msg
}

func (s *Server) modelTrouble(ctx context.Context) time.Time {
	_, st := s.logbookStore()
	if st == nil {
		return time.Time{}
	}
	f, _ := query.Parse("provider:model id:3001 since:1h")
	evs, _, _, err := st.Query(ctx, f, store.Cursor{}, 1, true)
	if err != nil || len(evs) == 0 {
		return time.Time{}
	}
	return evs[0].Time
}
