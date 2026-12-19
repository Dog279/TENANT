package dashboard

import (
	"net/http"

	"tenant/internal/control"
)

type ApprovalControl interface {
	Pending() []PendingApproval
	Decide(id, decision string) error
}

type PendingApproval = control.PendingApproval

func (s *Server) SetApprovals(a ApprovalControl) { s.approvals = a }

func (s *Server) handleApprovals(w http.ResponseWriter, _ *http.Request) {
	if s.approvals == nil {
		writeJSON(w, http.StatusOK, []PendingApproval{})
		return
	}
	pending := s.approvals.Pending()
	if pending == nil {
		pending = []PendingApproval{}
	}
	writeJSON(w, http.StatusOK, pending)
}

type approvalDecisionRequest struct {
	Decision string `json:"decision"`
}

func (s *Server) handleApprovalDecide(w http.ResponseWriter, r *http.Request) {
	if s.approvals == nil {
		writeError(w, http.StatusServiceUnavailable, "approvals not configured")
		return
	}
	id := r.PathValue("id")
	var req approvalDecisionRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if err := s.approvals.Decide(id, req.Decision); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}
