package dashboard

import (
	"cmp"
	"net/http"
)

const CronKeyImprove = "improve"

type cronImproveChoice struct {
	Mode, Label string
	On, Off     bool
}

func (d cronPageData) improveRefused(j CronJobView) string {
	switch {
	case j.Kind == "shell":
		return "A job that runs a command has no improvement. Nothing changed."
	case d.Perms.ImproveOff:
		return "Improvement is switched off."
	}
	return ""
}

func (d cronPageData) ImproveChoices(j CronJobView) []cronImproveChoice {
	refused, now := d.improveRefused(j) != "", cmp.Or(j.Improve, "off")
	if j.Kind == "shell" {
		now = ""
	}
	out := []cronImproveChoice{{Mode: "off", Label: "Off"}, {Mode: "ask", Label: "Ask"}, {Mode: "allow", Label: "Allow"}}
	for i := range out {
		out[i].On = out[i].Mode == now
		out[i].Off = refused || out[i].On
	}
	return out
}

func (s *Server) handleCronImprove(w http.ResponseWriter, r *http.Request) {
	pc, d, job, ok := s.cronChange(w, r)
	if !ok {
		return
	}
	label := map[string]string{"off": "Off", "ask": "Ask", "allow": "Allow"}[r.FormValue("mode")]
	problem := ""
	switch {
	case job == nil:
		problem = cronGone
	case d.improveRefused(*job) != "":
		problem = d.improveRefused(*job)
	case label == "":
		problem = "Choose Off, Ask or Allow. Nothing changed."
	}
	if problem == "" {
		if err := pc.SetPermission(job.ID, CronKeyImprove, r.FormValue("mode")); err != nil {
			problem = s.flashFor(r.Context(), "cron improve", err, cronPermFailed)
		}
	}
	if problem != "" {
		s.cronDone(w, r, "", problem, false)
		return
	}
	s.cronDone(w, r, "Improvement: "+label+" for "+job.Label()+".", "", false)
}

func (s *Server) handleCronSetupReset(w http.ResponseWriter, r *http.Request) {
	pc, _, job, ok := s.cronChange(w, r)
	if !ok {
		return
	}
	if job == nil {
		s.cronDone(w, r, "", cronGone, false)
		return
	}
	if err := pc.ResetSetup(job.ID); err != nil {
		s.cronDone(w, r, "", s.flashFor(r.Context(), "cron setup reset", err, "Couldn't reset that job's setup."), false)
		return
	}
	s.cronDone(w, r, job.Label()+" follows your agent again.", "", false)
}
