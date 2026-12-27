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

type cronChoice struct {
	Mode, Label string
	On, Off     bool
}

type cronPicks struct {
	Path, Key, Title, Choose, Job, Seen string
	Choices                             []cronChoice
}

var (
	cronImprovePicks = cronPicks{Path: "/cron/improve", Key: CronKeyImprove, Title: "Improvement", Choose: "Choose Off, Ask or Allow. Nothing changed.",
		Choices: []cronChoice{{Mode: "off", Label: "Off"}, {Mode: "ask", Label: "Ask"}, {Mode: "allow", Label: "Allow"}}}
	cronDataPicks = cronPicks{Path: "/cron/data", Key: CronKeyData, Title: "Data", Choose: "Choose Internal or External. Nothing changed.",
		Choices: []cronChoice{{Mode: "internal", Label: "Internal"}, {Mode: "external", Label: "External"}}}
)

func (d cronPageData) improveRefused(key string, j CronJobView) string {
	switch {
	case j.Kind == "shell":
		return "A job that runs a command has no improvement. Nothing changed."
	case d.Perms.ImproveOff:
		return "Improvement is switched off."
	case d.Perms.JobsOff && key == CronKeyImprove:
		return "Suggestions for scheduled jobs are switched off."
	}
	return ""
}

func allowRefused(j CronJobView, mode string) bool { return j.AsksFirst && mode == "allow" }

func (d cronPageData) pickSeg(w cronPicks, j CronJobView, now string) cronPicks {
	w.Job, w.Seen, w.Choices = j.ID, j.Seen, slices.Clone(w.Choices)
	for i := range w.Choices {
		c := &w.Choices[i]
		c.On = c.Mode == now && j.Kind != "shell"
		c.Off = c.On || d.improveRefused(w.Key, j) != ""
	}
	return w
}

func (d cronPageData) ImproveSeg(j CronJobView) cronPicks {
	w := d.pickSeg(cronImprovePicks, j, cmp.Or(j.Improve, "off"))
	for i := range w.Choices {
		w.Choices[i].Off = w.Choices[i].Off || allowRefused(j, w.Choices[i].Mode)
	}
	return w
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
		i := slices.IndexFunc(set.Choices, func(c cronChoice) bool { return c.Mode == r.FormValue("mode") })
		problem := ""
		switch {
		case job == nil:
			problem = cronGone
		case d.improveRefused(set.Key, *job) != "":
			problem = d.improveRefused(set.Key, *job)
		case i < 0:
			problem = set.Choose
		case allowRefused(*job, set.Choices[i].Mode):
			problem = "A change to this job waits for your OK: it makes changes or has a power only you give. Choose Off or Ask."
		}
		if problem == "" {
			if err := pc.SetPermission(job.ID, set.Key, set.Choices[i].Mode, r.FormValue("seen")); err != nil {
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
