package dashboard

import (
	"cmp"
	"net/http"
	"slices"
)

const (
	CronKeyImprove = "improve"
	CronKeyData    = "data"
)

type cronPick struct {
	Mode, Label string
	On, Off     bool
}

type cronPicks struct {
	Path, Key, Title, Choose, Job string
	Choices                       []cronPick
}

var (
	cronImprovePicks = cronPicks{Path: "/cron/improve", Key: CronKeyImprove, Title: "Improvement", Choose: "Choose Off, Ask or Allow. Nothing changed.",
		Choices: []cronPick{{Mode: "off", Label: "Off"}, {Mode: "ask", Label: "Ask"}, {Mode: "allow", Label: "Allow"}}}
	cronDataPicks = cronPicks{Path: "/cron/data", Key: CronKeyData, Title: "Data", Choose: "Choose Internal or External. Nothing changed.",
		Choices: []cronPick{{Mode: "internal", Label: "Internal"}, {Mode: "external", Label: "External"}}}
)

func (d cronPageData) improveRefused(j CronJobView) string {
	switch {
	case j.Kind == "shell":
		return "A job that runs a command has no improvement. Nothing changed."
	case d.Perms.ImproveOff:
		return "Improvement is switched off."
	}
	return ""
}

func (d cronPageData) pickSeg(w cronPicks, j CronJobView, now string) cronPicks {
	w.Job, w.Choices = j.ID, slices.Clone(w.Choices)
	for i := range w.Choices {
		c := &w.Choices[i]
		c.On = c.Mode == now && j.Kind != "shell"
		c.Off = c.On || d.improveRefused(j) != ""
	}
	return w
}

func (d cronPageData) ImproveSeg(j CronJobView) cronPicks {
	return d.pickSeg(cronImprovePicks, j, cmp.Or(j.Improve, "off"))
}

func (d cronPageData) DataSeg(j CronJobView) cronPicks {
	return d.pickSeg(cronDataPicks, j, cmp.Or(j.Data, "internal"))
}

func (s *Server) handleCronPick(set cronPicks) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		pc, d, job, ok := s.cronChange(w, r)
		if !ok {
			return
		}
		i := slices.IndexFunc(set.Choices, func(c cronPick) bool { return c.Mode == r.FormValue("mode") })
		problem := ""
		switch {
		case job == nil:
			problem = cronGone
		case d.improveRefused(*job) != "":
			problem = d.improveRefused(*job)
		case i < 0:
			problem = set.Choose
		}
		if problem == "" {
			if err := pc.SetPermission(job.ID, set.Key, set.Choices[i].Mode); err != nil {
				problem = s.flashFor(r.Context(), "cron "+set.Key, err, cronPermFailed)
			}
		}
		if problem != "" {
			s.cronDone(w, r, "", problem, false)
			return
		}
		s.cronDone(w, r, set.Title+": "+set.Choices[i].Label+" for "+job.Label()+".", "", false)
	}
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
