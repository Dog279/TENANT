package dashboard

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

type CronJobEdit struct {
	Name, Spec, Prompt, TZ *string
}

const (
	cronAddNeeds   = "A job needs a schedule and something to do."
	cronWhenFailed = "Check the schedule (for example 0 9 * * 1-5, or @every 30m) and the time zone."
	cronEditFailed = "Couldn't save that job. " + cronWhenFailed + " Nothing changed."
	cronMoved      = "That job changed after you opened it. It is shown here as it is now. Nothing changed."
	cronEditStale  = "That job changed after you opened it. Close this and open it again to see it as it is now. Nothing changed."
	cronSaveSaid   = "From its next run this job does what is written here, with nobody watching."
)

const ErrCronMoved = PlainError(cronMoved)

var (
	anyLineEnd = strings.NewReplacer("\r\n", "\n", "\r", "\n")
	noLineEnds = strings.NewReplacer("\r", "", "\n", "")
)

var cronZones = []string{
	"UTC",
	"America/New_York",
	"America/Chicago",
	"America/Denver",
	"America/Phoenix",
	"America/Los_Angeles",
	"America/Anchorage",
	"Pacific/Honolulu",
	"America/Toronto",
	"America/Vancouver",
	"America/Mexico_City",
	"America/Bogota",
	"America/Lima",
	"America/Sao_Paulo",
	"America/Argentina/Buenos_Aires",
	"America/Santiago",
	"Europe/London",
	"Europe/Dublin",
	"Europe/Lisbon",
	"Europe/Madrid",
	"Europe/Paris",
	"Europe/Berlin",
	"Europe/Amsterdam",
	"Europe/Rome",
	"Europe/Stockholm",
	"Europe/Warsaw",
	"Europe/Athens",
	"Europe/Helsinki",
	"Europe/Kyiv",
	"Europe/Istanbul",
	"Europe/Moscow",
	"Africa/Cairo",
	"Africa/Lagos",
	"Africa/Nairobi",
	"Africa/Johannesburg",
	"Asia/Dubai",
	"Asia/Tehran",
	"Asia/Karachi",
	"Asia/Kolkata",
	"Asia/Dhaka",
	"Asia/Bangkok",
	"Asia/Jakarta",
	"Asia/Singapore",
	"Asia/Hong_Kong",
	"Asia/Shanghai",
	"Asia/Manila",
	"Asia/Seoul",
	"Asia/Tokyo",
	"Australia/Perth",
	"Australia/Adelaide",
	"Australia/Brisbane",
	"Australia/Sydney",
	"Pacific/Auckland",
}

func cronText(s string) string { return strings.TrimSpace(anyLineEnd.Replace(s)) }

func cronPromptOf(f url.Values) string {
	if strings.TrimSpace(f.Get("kind")) == "shell" && f.Has("command") {
		return cronText(f.Get("command"))
	}
	return cronText(f.Get("prompt"))
}

func cronSpecOf(f url.Values) (spec, problem string) {
	spec = cmp.Or(strings.TrimSpace(f.Get("spec")), strings.TrimSpace(f.Get("preset")))
	if spec == "custom" {
		return customSpec(f)
	}
	return spec, ""
}

type cronPick struct {
	Value, Said string
	On          bool
}

type cronWhen struct {
	Spec, TZ, Name string
	Machines       []CronTarget
}

func (cronWhen) Days() []string { return weekDays }

func (c cronWhen) Presets() []cronPick {
	return pickOne([]cronPick{
		{Value: "@every 30m", Said: "every 30 minutes"},
		{Value: "@every 1h", Said: "every hour"},
		{Value: "0 9 * * *", Said: "daily at 9:00"},
		{Value: "0 9 * * 1-5", Said: "weekdays at 9:00"},
		{Value: "0 18 * * 5", Said: "Fridays at 18:00"},
	}, c.Spec)
}

func (c cronWhen) Zones() []cronPick {
	out := make([]cronPick, len(cronZones))
	for i, z := range cronZones {
		out[i] = cronPick{Value: z, Said: z}
	}
	return pickOne(out, c.TZ)
}

func pickOne(picks []cronPick, now string) []cronPick {
	i := slices.IndexFunc(picks, func(p cronPick) bool { return p.Value == now })
	switch {
	case now == "":
	case i >= 0:
		picks[i].On = true
	default:
		picks = slices.Insert(picks, 0, cronPick{Value: now, Said: visibleText(now), On: true})
	}
	return picks
}

func (d cronPageData) When() cronWhen { return cronWhen{Machines: d.Machines()} }

func (e cronEdit) When() cronWhen { return cronWhen{Spec: e.Job.Spec, TZ: e.Job.TZ, Name: e.Job.Name} }

func (j CronJobView) OneLine() bool {
	return j.Kind == "shell" && !strings.ContainsAny(j.Prompt, "\r\n")
}

func (j CronJobView) TextKey() string {
	sum := sha256.Sum256([]byte(strings.Join([]string{j.Prompt, j.Spec, j.TZ, j.Name}, "\x00")))
	return hex.EncodeToString(sum[:8])
}

func (cronEdit) SaveSaid() string { return cronSaveSaid }

func (s *Server) cronAsksFirst(r *http.Request) bool {
	if s.cron == nil {
		return false
	}
	text, job := cronText(r.FormValue("prompt")), cronPageData{Jobs: s.cron.Jobs()}.job(r.FormValue("job"))
	return job != nil && job.NeedsSwitch() && r.Form.Has("prompt") && text != cronText(job.Prompt)
}

func (s *Server) handleCronEdit(w http.ResponseWriter, r *http.Request) {
	_, _, job, ok := s.cronChange(w, r)
	switch {
	case !ok:
		return
	case job == nil:
		s.cronDone(w, r, "", cronGone, false)
		return
	}
	e, problem := cronEditOf(r.Form, *job)
	switch {
	case problem != "":
	case e == CronJobEdit{}:
		s.cronEdited(w, r, job.ID, "Nothing changed: "+job.Label()+" already says that.", "")
		return
	default:
		switch err := s.cron.Edit(job.ID, r.FormValue("seen"), e); {
		case errors.Is(err, ErrCronMoved):
			problem = cronEditStale
		case err != nil:
			problem = s.flashFor(r.Context(), "cron edit", err, cronEditFailed)
		}
	}
	if problem != "" {
		s.cronEdited(w, r, job.ID, "", problem)
		return
	}
	if e.Name != nil {
		job.Name = *e.Name
	}
	s.cronEdited(w, r, job.ID, "Saved "+job.Label()+".", "")
}

func cronEditOf(f url.Values, job CronJobView) (e CronJobEdit, problem string) {
	if f.Get("seen") != job.Seen {
		return e, cronEditStale
	}
	if f.Has("prompt") {
		if text := cronText(f.Get("prompt")); text == "" {
			return e, cronAddNeeds
		} else if text != cronText(job.Prompt) {
			e.Prompt = &text
		}
	}
	if f.Has("preset") || f.Has("spec") {
		spec, problem := cronSpecOf(f)
		if spec == "" {
			return CronJobEdit{}, cmp.Or(problem, cronAddNeeds)
		}
		if spec != job.Spec {
			e.Spec = &spec
		}
	}
	if tz := strings.TrimSpace(f.Get("tz")); f.Has("tz") && tz != strings.TrimSpace(job.TZ) {
		e.TZ = &tz
	}
	if name := strings.TrimSpace(f.Get("name")); f.Has("name") && name != strings.TrimSpace(noLineEnds.Replace(job.Name)) {
		e.Name = &name
	}
	return e, ""
}
