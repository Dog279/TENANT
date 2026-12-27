package dashboard

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"tenant/internal/logs/catalog"
)

type CronControl interface {
	Jobs() []CronJobView
	Add(spec CronAddSpec) error
	Edit(id, seen string, e CronJobEdit) error
	Remove(id string) error
	SetEnabled(id string, on, inPerson bool) error
	RunNow(id string, inPerson bool) error
	Trigger(id, payload string) error
	ExecEnabled() bool
	SetExec(on bool) error
}

type CronAddSpec struct {
	Name     string
	Spec     string
	Prompt   string
	Kind     string
	TZ       string
	Machine  string
	Set      map[string]string
	OwnFleet bool
	Fleet    []string
}

type CronJobView struct {
	ID         string
	Name       string
	Spec       string
	Prompt     string
	Enabled    bool
	Kind       string
	Exec       bool
	TZ         string
	NextRun    string
	LastRun    string
	LastStatus string
	LastError  string
	Machine    string
	State      string
	Note       string
	Runs       string
	Settings   []CronSetting
	Fleet      *CronFleetView
	Improve    string
	AsksFirst  bool
	OwnSetup   bool
	Data       string
	Improving  string
	Skipped    string
	Seen       string
}

func (s *Server) SetCron(c CronControl) { s.cron = c }

func (s *Server) mountCronSSR(mux *http.ServeMux) {
	mux.HandleFunc("GET /cron", s.handleCronPage)
	mux.HandleFunc("POST /cron/add", s.handleCronAddForm)
	mux.HandleFunc("POST /cron/edit", s.cronInPerson(nil, needConfirm(s.cronAsksFirst, s.handleCronEdit)))
	mux.HandleFunc("POST /cron/enable", s.handleCronEnableForm)
	mux.HandleFunc("POST /cron/delete", needConfirm(nil, s.handleCronDeleteForm))
	mux.HandleFunc("POST /cron/run", s.handleCronRunForm)
	mux.HandleFunc("POST /cron/exec", s.cronInPerson(confirmUnless("enabled", "", "false"), needConfirm(confirmUnless("enabled", "", "false"), s.handleCronExecForm)))
	mux.HandleFunc("POST /cron/permission", s.cronInPerson(nil, needConfirm(confirmUnless("mode", "ask", "deny"), s.handleCronPermission)))
	mux.HandleFunc("POST /cron/fleet", s.cronInPerson(nil, needConfirm(confirmUnless("action", "remove"), s.handleCronFleet)))
	mux.HandleFunc("POST /cron/improve", s.cronInPerson(nil, s.handleCronPick(cronImprovePicks)))
	mux.HandleFunc("POST /cron/data", s.cronInPerson(nil, s.handleCronPick(cronDataPicks)))
	mux.HandleFunc("POST /cron/setup/reset", s.cronInPerson(nil, needConfirm(nil, s.handleCronSetupReset)))
	mux.HandleFunc("POST /api/cron/{id}/run", s.handleCronTrigger)
}

const maxWebhookPayload = 64 << 10

var (
	ErrWebhookBusy  = errors.New("a run this job's webhook started is still waiting or running: call again when it has ended")
	ErrCronInPerson = errors.New("not run: this job may leave the sandbox, use the computer or start outside the sandbox, so only the operator starts it, in the terminal app or in a signed-in browser")
)

func (s *Server) handleCronTrigger(w http.ResponseWriter, r *http.Request) {
	if s.cron == nil {
		writeError(w, http.StatusNotFound, "scheduled jobs are not running here")
		return
	}
	id := r.PathValue("id")
	name, ok := s.cronJob(id)
	if !ok {
		writeError(w, http.StatusNotFound, "no scheduled job has that id")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxWebhookPayload))
	var tooBig *http.MaxBytesError
	switch {
	case errors.As(err, &tooBig):
		writeError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("the payload is over %d KiB", maxWebhookPayload>>10))
		return
	case err != nil:
		writeError(w, http.StatusBadRequest, "the payload could not be read whole")
		return
	}
	if !utf8.Valid(body) || bytes.IndexByte(body, 0) >= 0 {
		writeError(w, http.StatusBadRequest, "the payload must be text (UTF-8)")
		return
	}
	payload := strings.TrimSpace(string(body))
	switch err := s.cron.Trigger(id, payload); {
	case errors.Is(err, ErrWebhookBusy):
		writeError(w, http.StatusTooManyRequests, err.Error())
		return
	case errors.Is(err, ErrCronInPerson):
		refused(r, "a webhook for a scheduled job with a power", r.Pattern)
		writeError(w, http.StatusForbidden, err.Error())
		return
	case err != nil:
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	catalog.ScheduledJobTriggered.Log(r.Context(), "job", name, "id", id, "bytes", len(payload), "remote", r.RemoteAddr)
	writeJSON(w, http.StatusAccepted, map[string]any{"job": id, "name": name, "queued": true})
}

type cronPageData struct {
	layoutData
	Configured bool
	ExecOn     bool
	Jobs       []CronJobView
	AddKey     string
	Err        string
	Msg        string
	Perms      *CronPermsView
	PermsErr   string
	FleetErr   string
	Edit       *cronEdit
}

func (s *Server) cronData(ctx context.Context) cronPageData {
	d := cronPageData{layoutData: layoutData{Title: "Scheduled jobs", Page: "cron"}}
	if s.cron == nil {
		return d
	}
	d.Configured, d.Jobs, d.ExecOn = true, s.cron.Jobs(), s.cron.ExecEnabled()
	for i := range d.Jobs {
		d.Jobs[i].Runs = cronRunsHref(d.Jobs[i].ID)
	}
	if pc, ok := s.cron.(CronPermControl); ok {
		v := pc.Permissions()
		d.Perms = &v
		if v.Err != nil {
			d.PermsErr = s.flashFor(ctx, "cron settings", v.Err, cronPermsBroken)
		} else if v.FleetErr != nil {
			d.FleetErr = s.flashFor(ctx, "cron fleet list", v.FleetErr, cronFleetBroken)
		}
	}
	return d
}

func cronRunsHref(id string) string {
	plain := func(c rune) bool {
		return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_'
	}
	if id == "" || strings.ContainsFunc(id, func(c rune) bool { return !plain(c) }) {
		return ""
	}
	return logsHref("log:cron data.id:" + id)
}

func (s *Server) handleCronPage(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	d := s.cronData(r.Context())
	problem := d.PermsErr
	if d.open(q.Get("job"), q.Get("defaults") != "") {
		problem = cronGone
	}
	if r.Header.Get("Datastar-Request") != "" {
		s.formReply(w, r, "/cron", "", problem, func() (string, error) { return part(s.tmpl.cron, "jobs-edit", d) })
		return
	}
	d.Msg, d.Err = issuedFlash(q)
	s.render(w, s.tmpl.cron, d)
}

func (s *Server) cronDone(w http.ResponseWriter, r *http.Request, msg, errMsg string, added bool) {
	var form string
	s.formDone(w, r, "/cron", msg, errMsg, func() (string, error) {
		d := s.cronData(r.Context())
		var ferr error
		if added && d.Configured {
			d.AddKey = "-" + rand.Text()
			form, ferr = part(s.tmpl.cron, "jobs-add", d)
		}
		body, err := cronParts(s.tmpl.cron, d, "jobs-flash", "jobs-body")
		return body, errors.Join(ferr, err)
	})
	if form != "" {
		_, _ = w.Write(patchElements("", "replace", form))
		flush(w)
	}
}

func (s *Server) handleCronAddForm(w http.ResponseWriter, r *http.Request) {
	if s.cron == nil {
		s.cronDone(w, r, "", "", false)
		return
	}
	name := strings.TrimSpace(r.FormValue("name"))
	spec, problem := cronSpecOf(r.Form)
	if problem != "" {
		s.cronDone(w, r, "", problem, false)
		return
	}
	prompt := cronPromptOf(r.Form)
	kind := strings.TrimSpace(r.FormValue("kind"))
	tz := strings.TrimSpace(r.FormValue("tz"))
	if spec == "" || prompt == "" {
		s.cronDone(w, r, "", cronAddNeeds, false)
		return
	}
	add, fresh, problem := cronOwn(r.Form, s.cronData(r.Context()))
	_, signedIn := s.signedInBrowser(r)
	switch {
	case fresh && !signedIn:
		cronRefused(w, r)
		return
	case problem != "":
		s.cronDone(w, r, "", problem, false)
		return
	case !signedIn:
		add = add.asBefore()
	}
	add.Name, add.Spec, add.Prompt, add.Kind, add.TZ = name, spec, prompt, kind, tz
	if err := s.cron.Add(add); err != nil {
		s.cronDone(w, r, "", s.flashFor(r.Context(), "cron add", err, "Couldn't schedule that job. "+cronWhenFailed), false)
		return
	}
	s.cronDone(w, r, "Job scheduled.", "", true)
}

func (s *Server) handleCronExecForm(w http.ResponseWriter, r *http.Request) {
	if s.cron == nil {
		s.cronDone(w, r, "", "", false)
		return
	}
	on := r.FormValue("enabled") == "true"
	if err := s.cron.SetExec(on); err != nil {
		s.cronDone(w, r, "", s.flashFor(r.Context(), "cron exec", err, "Couldn't change whether scheduled jobs may make changes."), false)
		return
	}
	if on {
		s.cronDone(w, r, "Scheduled jobs may make changes now: jobs that run a command, or that you let make changes, get the tools that change things.", "", false)
		return
	}
	s.cronDone(w, r, "Scheduled jobs can't make changes now. A job that runs a command or makes changes fails until this is on again.", "", false)
}

func (s *Server) cronJob(id string) (name string, ok bool) {
	for _, j := range s.cron.Jobs() {
		if j.ID == id {
			if j.Name != "" {
				return visibleText(j.Name), true
			}
			return j.ID, true
		}
	}
	return "", false
}

const cronGone = "That job isn't there any more. Reload the page to see your jobs as they are now."

func (s *Server) handleCronEnableForm(w http.ResponseWriter, r *http.Request) {
	if s.cron == nil {
		s.cronDone(w, r, "", "", false)
		return
	}
	id := r.FormValue("job")
	name, ok := s.cronJob(id)
	if !ok {
		s.cronDone(w, r, "", cronGone, false)
		return
	}
	on := r.FormValue("enabled") == "true"
	_, inPerson := s.signedInBrowser(r)
	switch err := s.cron.SetEnabled(id, on, inPerson); {
	case errors.Is(err, ErrCronInPerson):
		cronRefused(w, r)
		return
	case err != nil:
		s.cronDone(w, r, "", s.flashFor(r.Context(), "cron set-enabled", err, "Couldn't update that job."), false)
		return
	}
	if on {
		s.cronDone(w, r, name+" is on. It runs on its schedule.", "", false)
		return
	}
	s.cronDone(w, r, name+" is off. It won't run until you turn it on again.", "", false)
}

func (s *Server) handleCronDeleteForm(w http.ResponseWriter, r *http.Request) {
	if s.cron == nil {
		s.cronDone(w, r, "", "", false)
		return
	}
	id := r.FormValue("job")
	name, ok := s.cronJob(id)
	if !ok {
		s.cronDone(w, r, "", cronGone, false)
		return
	}
	if err := s.cron.Remove(id); err != nil {
		s.cronDone(w, r, "", s.flashFor(r.Context(), "cron remove", err, "Couldn't delete that job."), false)
		return
	}
	s.cronDone(w, r, name+" is deleted.", "", false)
}

func (s *Server) handleCronRunForm(w http.ResponseWriter, r *http.Request) {
	if s.cron == nil {
		s.cronDone(w, r, "", "", false)
		return
	}
	id := r.FormValue("job")
	name, ok := s.cronJob(id)
	if !ok {
		s.cronDone(w, r, "", cronGone, false)
		return
	}
	_, inPerson := s.signedInBrowser(r)
	switch err := s.cron.RunNow(id, inPerson); {
	case errors.Is(err, ErrCronInPerson):
		cronRefused(w, r)
		return
	case err != nil:
		s.cronDone(w, r, "", s.flashFor(r.Context(), "cron run", err, "Couldn't run that job."), false)
		return
	}
	s.cronDone(w, r, name+" is running now. The result appears on the Logs page.", "", false)
}

var weekDays = []string{"Mon", "Tue", "Wed", "Thu", "Fri", "Sat", "Sun"}

func customSpec(f url.Values) (spec, problem string) {
	minute, err := strconv.Atoi(cmp.Or(f.Get("minute"), "0"))
	if err != nil || minute < 0 || minute > 59 {
		return "", "Pick the minutes past the hour, from 0 to 59."
	}
	byDay := map[int][]int{}
	var hours []int
	for _, slot := range f["slot"] {
		d, h, _ := strings.Cut(slot, "-")
		day, e1 := strconv.Atoi(d)
		hour, e2 := strconv.Atoi(h)
		if e1 != nil || e2 != nil || day < 0 || day > 6 || hour < 0 || hour > 23 {
			return "", "That schedule didn't come through. Reload the page and try again."
		}
		byDay[day] = append(byDay[day], hour)
		hours = append(hours, hour)
	}
	if len(hours) == 0 {
		return "", "Tick at least one hour in the week."
	}
	slices.Sort(hours)
	hours = slices.Compact(hours)
	dom, mon, dow := "*", "*", "*"
	switch repeat := f.Get("repeat"); repeat {
	case "daily":
	case "monthly", "yearly":
		on, err := time.Parse(time.DateOnly, f.Get("date"))
		if err != nil {
			return "", "Pick the date it runs on."
		}
		dom = strconv.Itoa(on.Day())
		if repeat == "yearly" {
			mon = strconv.Itoa(int(on.Month()))
		}
	default:
		var days []int
		for day, hs := range byDay {
			slices.Sort(hs)
			if !slices.Equal(slices.Compact(hs), hours) {
				return "", "In one job every day runs at the same hours. Make the days match, or add a second job for the other hours."
			}
			days = append(days, (day+1)%7)
		}
		if len(days) < 7 {
			slices.Sort(days)
			dow = cronList(days)
		}
	}
	return fmt.Sprintf("%d %s %s %s %s", minute, cronList(hours), dom, mon, dow), ""
}

func cronList(n []int) string {
	var b strings.Builder
	for i := 0; i < len(n); {
		j := i
		for j+1 < len(n) && n[j+1] == n[j]+1 {
			j++
		}
		if j-i < 2 {
			j = i
		}
		if b.Len() > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.Itoa(n[i]))
		if j > i {
			fmt.Fprintf(&b, "-%d", n[j])
		}
		i = j + 1
	}
	return b.String()
}
