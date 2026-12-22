package dashboard

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"tenant/internal/agent"
	"tenant/internal/logs"
	"tenant/internal/orchestra"
	"tenant/internal/procprotect"
	"tenant/internal/version"
)

type restToolView struct {
	Name        string `json:"name"`
	Plugin      string `json:"plugin"`
	Enabled     bool   `json:"enabled"`
	Destructive bool   `json:"destructive"`
	Note        string `json:"note,omitempty"`
}

type restStatus struct {
	Plugins      []string           `json:"plugins"`
	ToolsEnabled int                `json:"tools_enabled"`
	ToolsTotal   int                `json:"tools_total"`
	Status       string             `json:"status"`
	Version      string             `json:"version"`
	Protection   procprotect.Report `json:"process_protection"`

	TurnActive       bool                    `json:"turn_active"`
	TurnAgeSecs      int                     `json:"turn_age_secs,omitempty"`
	TurnQueueDepth   int                     `json:"turn_queue_depth"`
	TurnQueueAgeSecs int                     `json:"turn_queue_age_secs"`
	TurnQueue        []restTurnQueueEntry    `json:"turn_queue,omitempty"`
	PendingApprovals int                     `json:"pending_approvals"`
	TeamBudget       *orchestra.BudgetStatus `json:"team_budget,omitempty"`
}

type restTurnQueueEntry struct {
	Position int    `json:"position"`
	Source   string `json:"source"`
	AgeSecs  int    `json:"age_secs"`
	ETASecs  int    `json:"eta_secs"`
}

type liveness interface {
	ActiveTurn() (active bool, age time.Duration)
}

type queueLiveness interface {
	TurnQueueStatus() agent.TurnQueueStatus
}

type restToggleRequest struct {
	Enabled bool `json:"enabled"`
}

type restToggleResponse struct {
	Changed int    `json:"changed"`
	Scope   string `json:"scope"`
}

type restPostureRequest struct {
	AllowSend bool `json:"allow_send"`
}

type restPostureResponse struct {
	AllowSend bool `json:"allow_send"`
	Changed   int  `json:"changed,omitempty"`
	Skipped   int  `json:"skipped,omitempty"`
}

func (s *Server) mountREST(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/status", s.handleStatus)
	mux.HandleFunc("GET /api/tools", s.handleTools)
	mux.HandleFunc("POST /api/tools/{name}", s.handleSetTool)
	mux.HandleFunc("POST /api/plugins/{label}", s.handleSetPlugin)
	mux.HandleFunc("GET /api/posture", s.handleGetPosture)
	mux.HandleFunc("POST /api/posture", s.handleSetPosture)
	mux.HandleFunc("GET /api/approvals", s.handleApprovals)
	mux.HandleFunc("POST /api/approvals/{id}", s.handleApprovalDecide)
	mux.HandleFunc("GET /api/activity", s.handleActivityStore)
	mux.HandleFunc("POST /api/addon/event", s.handleAddonEvent)
	mux.HandleFunc("GET /api/logs", s.handleLogSources)
	mux.HandleFunc("GET /api/logs/{source}", s.handleLogFiles)
	mux.HandleFunc("POST /api/logs/{source}", s.handleLogWrite)
	mux.HandleFunc("GET /api/logs/{source}/{name}", s.handleLogFile)
}

func (s *Server) handleStatus(w http.ResponseWriter, _ *http.Request) {
	tools := s.toolList()
	enabled := 0
	for _, t := range tools {
		if t.Enabled {
			enabled++
		}
	}
	st := restStatus{
		ToolsEnabled: enabled,
		ToolsTotal:   len(tools),
		Status:       "ok",
		Version:      version.Version,
		Protection:   procprotect.Now(),
	}
	if s.tools != nil {
		st.Plugins = s.tools.Plugins()
	}
	if lr, ok := s.agent.(liveness); ok && lr != nil {
		if active, age := lr.ActiveTurn(); active {
			st.TurnActive = true
			st.TurnAgeSecs = int(age.Seconds())
		}
	}
	if qr, ok := s.agent.(queueLiveness); ok && qr != nil {
		queue := qr.TurnQueueStatus()
		st.TurnQueueDepth = queue.Depth
		st.TurnQueueAgeSecs = int(queue.OldestAge.Seconds())
		for _, entry := range queue.Entries {
			st.TurnQueue = append(st.TurnQueue, restTurnQueueEntry{
				Position: entry.Position,
				Source:   string(entry.Source),
				AgeSecs:  int(entry.Age.Seconds()),
				ETASecs:  int(entry.ETA.Seconds()),
			})
		}
	}
	if s.approvals != nil {
		st.PendingApprovals = len(s.approvals.Pending())
	}
	if s.logs != nil {
		entries, _ := s.logs.Snapshot()
		for i := len(entries) - 1; i >= 0; i-- {
			if tb := teamBudgetOf(entries[i]); tb != nil {
				st.TeamBudget = tb
				break
			}
		}
	}
	writeJSON(w, http.StatusOK, st)
}

type restActivityEvent struct {
	Seq        uint64                  `json:"seq"`
	At         string                  `json:"at"`
	Kind       string                  `json:"kind"`
	Agent      string                  `json:"agent,omitempty"`
	Iter       int                     `json:"iter,omitempty"`
	Tool       string                  `json:"tool,omitempty"`
	IsErr      bool                    `json:"is_err,omitempty"`
	Text       string                  `json:"text,omitempty"`
	Source     string                  `json:"source"`
	Level      string                  `json:"level"`
	Msg        string                  `json:"msg"`
	Fields     map[string]string       `json:"fields,omitempty"`
	TeamBudget *orchestra.BudgetStatus `json:"team_budget,omitempty"`
}

type restActivityResponse struct {
	Events []restActivityEvent `json:"events"`
	Cursor uint64              `json:"cursor"`
	Epoch  string              `json:"epoch,omitempty"`
}

func restEntry(e logs.Entry) restActivityEvent {
	out := restActivityEvent{
		Seq: e.Seq, At: e.At.UTC().Format(time.RFC3339), Kind: e.Kind(),
		Agent: e.Field("agent"), Tool: e.Field("tool"), IsErr: e.IsErr(),
		Source: e.Source, Level: logs.LevelName(e.Level), Msg: e.Msg,
	}
	if out.Kind == "" {
		out.Kind = "log"
	}
	if it := e.Field("iter"); it != "" {
		out.Iter, _ = strconv.Atoi(it)
	}
	switch out.Kind {
	case "tool_call":
		out.Text = e.Field("args")
	case "tool_result":
		out.Text = e.Field("result")
	case "log":
		out.Text = e.Msg
	default:
		out.Text = e.Field("text")
		if out.Text == "" {
			out.Text = e.Msg
		}
	}
	out.TeamBudget = teamBudgetOf(e)
	if len(e.Fields) > 0 {
		out.Fields = make(map[string]string, len(e.Fields))
		for _, f := range e.Fields {
			if f.Key == "ev" || f.Key == "team_budget" {
				continue
			}
			out.Fields[f.Key] = f.Value
		}
	}
	return out
}

func (s *Server) handleActivity(w http.ResponseWriter, r *http.Request) {
	resp := restActivityResponse{Events: []restActivityEvent{}}
	if s.logs == nil {
		writeJSON(w, http.StatusOK, resp)
		return
	}
	q := r.URL.Query()
	var since uint64
	if v := q.Get("since"); v != "" {
		if n, err := strconv.ParseUint(v, 10, 64); err == nil {
			since = n
		}
	}
	if e := q.Get("epoch"); e != "" && e != s.logs.Epoch() {
		since = 0
	}
	limit, _ := strconv.Atoi(q.Get("limit"))
	f := activityFilterFrom(r)
	entries, cursor := s.logs.Since(since)
	resp.Cursor, resp.Epoch = cursor, s.logs.Epoch()
	for _, e := range entries {
		if !f.match(e) {
			continue
		}
		resp.Events = append(resp.Events, restEntry(e))
		if len(resp.Events) == limit {
			resp.Cursor = e.Seq
			break
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleTools(w http.ResponseWriter, _ *http.Request) {
	tools := s.toolList()
	views := make([]restToolView, 0, len(tools))
	for _, t := range tools {
		views = append(views, restToolView{
			Name:        t.Name,
			Plugin:      t.Plugin,
			Enabled:     t.Enabled,
			Destructive: t.Gated,
			Note:        t.Note,
		})
	}
	writeJSON(w, http.StatusOK, views)
}

func (s *Server) handleSetTool(w http.ResponseWriter, r *http.Request) {
	if s.tools == nil {
		writeError(w, http.StatusServiceUnavailable, "tools not configured")
		return
	}
	name := r.PathValue("name")
	req, ok := decodeToggle(w, r)
	if !ok {
		return
	}
	changed, scope, err := s.tools.SetEnabled(name, req.Enabled)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, restToggleResponse{Changed: changed, Scope: scope})
}

func (s *Server) handleSetPlugin(w http.ResponseWriter, r *http.Request) {
	if s.tools == nil {
		writeError(w, http.StatusServiceUnavailable, "tools not configured")
		return
	}
	label := r.PathValue("label")
	req, ok := decodeToggle(w, r)
	if !ok {
		return
	}
	changed, scope, err := s.tools.SetPluginEnabled(label, req.Enabled)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, restToggleResponse{Changed: changed, Scope: scope})
}

func (s *Server) handleGetPosture(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, restPostureResponse{AllowSend: posture(s.toolList())})
}

func posture(tools []ToolInfo) bool {
	gated := 0
	for _, t := range tools {
		if !t.Gated {
			continue
		}
		gated++
		if !t.Enabled {
			return false
		}
	}
	return gated > 0
}

func actTools(tools []ToolInfo) (n int) {
	for _, t := range tools {
		if t.Gated && t.Enabled {
			n++
		}
	}
	return n
}

func (s *Server) handleSetPosture(w http.ResponseWriter, r *http.Request) {
	var req restPostureRequest
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}

	changed, skipped := 0, 0
	for _, t := range s.toolList() {
		if !t.Gated {
			continue
		}
		if _, _, err := s.tools.SetEnabled(t.Name, req.AllowSend); err != nil {
			skipped++
			ActionFailed.Log(r.Context(), "action", "posture", "target", t.Name, "err", err, "allow_send", req.AllowSend)
			continue
		}
		changed++
	}

	s.log.Info("dashboard: posture changed",
		"allow_send", req.AllowSend, "changed", changed, "skipped", skipped)
	writeJSON(w, http.StatusOK, restPostureResponse{
		AllowSend: req.AllowSend,
		Changed:   changed,
		Skipped:   skipped,
	})
}

func decodeToggle(w http.ResponseWriter, r *http.Request) (restToggleRequest, bool) {
	var req restToggleRequest
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return restToggleRequest{}, false
	}
	return req, true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

type restAddonEvent struct {
	Source string `json:"source"`
	Text   string `json:"text"`
	Level  string `json:"level,omitempty"`
}

func addonSourceOK(s string) bool {
	if len(s) == 0 || len(s) > 40 {
		return false
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9',
			r == '-', r == '_', r == '.', r == ' ':
		default:
			return false
		}
	}
	return true
}

func (s *Server) handleAddonEvent(w http.ResponseWriter, r *http.Request) {
	var req restAddonEvent
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	req.Source = strings.TrimSpace(req.Source)
	req.Text = strings.TrimSpace(req.Text)
	if !addonSourceOK(req.Source) {
		writeError(w, http.StatusBadRequest, "source: 1-40 chars of [A-Za-z0-9._ -] required")
		return
	}
	if logs.Builtin(logs.NormalizeSource(req.Source)) {
		writeError(w, http.StatusForbidden, builtinSourceErr(req.Source))
		return
	}
	if req.Text == "" {
		writeError(w, http.StatusBadRequest, "text required")
		return
	}
	if len(req.Text) > 2000 {
		req.Text = req.Text[:2000]
	}
	if s.logs == nil && s.broker == nil {
		writeError(w, http.StatusServiceUnavailable, "activity feed not configured")
		return
	}
	ev := agent.Event{Kind: agent.EventAddon, Agent: req.Source, Text: req.Text, IsErr: req.Level == "error"}
	if s.broker != nil {
		s.broker.Publish(ev)
	}
	if s.logs != nil {
		if e, ok := agent.EntryFor(ev); ok {
			s.logs.LogExternal(e)
		}
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"status": "ok", "source": logs.NormalizeSource(req.Source)})
}

func teamBudgetOf(e logs.Entry) *orchestra.BudgetStatus {
	raw := e.Field("team_budget")
	if raw == "" || e.Kind() != string(agent.EventTeamBudget) {
		return nil
	}
	var st orchestra.BudgetStatus
	if json.Unmarshal([]byte(raw), &st) != nil {
		return nil
	}
	return &st
}
