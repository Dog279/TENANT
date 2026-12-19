package dashboard

import (
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"tenant/internal/logs"
)

func (s *Server) SetLogs(h *logs.Hub) { s.logs = h }

type activityFilter struct {
	Source string
	Level  string
	Trace  string
}

func activityFilterFrom(r *http.Request) activityFilter {
	q := r.URL.Query()
	f := activityFilter{Source: strings.TrimSpace(q.Get("source")), Level: strings.ToLower(strings.TrimSpace(q.Get("level"))), Trace: strings.TrimSpace(q.Get("trace"))}
	if f.Source != "" && !logs.ValidSource(f.Source) {
		f.Source = logs.NormalizeSource(f.Source)
	}
	if f.Level != "" && f.Level != "error" && f.Level != "warn" {
		f.Level = ""
	}
	return f
}

func (f activityFilter) match(e logs.Entry) bool {
	if f.Source != "" && e.Source != f.Source {
		return false
	}
	if f.Source == "" && e.Field("event") == "dashboard/1001" {
		return false
	}
	if f.Trace != "" && e.Field("trace") != f.Trace {
		return false
	}
	switch f.Level {
	case "error":
		return e.Level >= slog.LevelError
	case "warn":
		return e.Level >= slog.LevelWarn
	}
	return true
}

func (f activityFilter) logsQuery() string {
	var terms []string
	if f.Source != "" {
		terms = append(terms, "log:"+f.Source)
	}
	switch f.Level {
	case "error":
		terms = append(terms, "level>=error")
	case "warn":
		terms = append(terms, "level>=warning")
	}
	if f.Trace != "" {
		terms = append(terms, filterTerm("trace", f.Trace))
	}
	return strings.Join(terms, " ")
}

func (s *Server) handleActivityMoved(w http.ResponseWriter, r *http.Request) {
	to := "/logs"
	if q := activityFilterFrom(r).logsQuery(); q != "" {
		to = logsHref(q)
	}
	http.Redirect(w, r, to, http.StatusSeeOther)
}

func relAge(t time.Time) string {
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds ago", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	}
}

func humanBytes(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/float64(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/float64(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}
