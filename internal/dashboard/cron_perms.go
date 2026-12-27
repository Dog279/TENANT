package dashboard

import (
	"cmp"
	"crypto/rand"
	"html/template"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

type CronPermControl interface {
	Permissions() CronPermsView
	SetPermission(job, key, mode, seen string) error
	UseDefault(job, key, seen string) error
	SetFleet(job string, targets []string, seen string) error
	SetAgentRule(key, mode string) error
	ResetSetup(job string) error
}

const (
	CronKeyChanges      = "execute"
	CronKeyRun          = "category.exec"
	CronKeyIrreversible = "category.destructive"
	CronKeySandbox      = "category.sandbox"
	CronKeyComputer     = "category.computer"
	CronKeyStarts       = "starts"
	CronKeyFleet        = "fleet"
	CronKeyAll          = "all"

	maxCronTargets = 64
	maxCronSet     = 32

	cronSignIn       = "Nothing changed: what scheduled jobs and your agent may do is set on the Scheduled jobs page in a signed-in browser."
	cronPermsBroken  = "The settings for scheduled jobs can't be read right now. The Logs page has the reason."
	cronFleetBroken  = "The fleet's machines and groups can't be read right now. The Logs page has the reason."
	cronNoSetting    = "That setting doesn't exist. Nothing changed."
	cronFixed        = "That setting is fixed for scheduled jobs. Nothing changed."
	cronNotForJob    = "That setting doesn't apply to this job. Nothing changed."
	cronPermFailed   = "Couldn't change that setting. Nothing changed."
	cronResetSaid    = "Every setting of this job goes back to the default, its fleet machines too. What it has of its own is dropped."
	cronSetBad       = "Those settings didn't come through. Reload the page and try again."
	cronTargetBad    = "That isn't one of the fleet's machines or groups. Nothing changed."
	cronTargetsMany  = "A job reaches at most 64 fleet machines and groups. Nothing changed."
	cronTargetsNone  = "Pick at least one machine or group. Nothing changed."
	cronNoneAndSome  = "Pick fleet machines, or No fleet machine, not both."
	cronFleetFailed  = "Couldn't change the fleet machines. Nothing changed."
	cronAddJobSaid   = "This job can then work on what you add, with nobody watching. Each machine's own settings still apply."
	cronAddDefSaid   = "Every job that uses the default list can then work on what you add, with nobody watching. Each machine's own settings still apply."
	cronOffSaid      = "fails while changes are off"
	cronDeniedSaid   = "fails while Run commands is Deny"
	cronHere         = "the computer running Tenant"
	cronNoMachine    = "no fleet machine"
	cronChangesTitle = "Make changes"
	cronStartsIn     = "In the sandbox"
	cronStartsOut    = "Outside the sandbox"
)

type CronSetting struct {
	Key, Title, Can string
	Own, Mode       string
	Fixed, JobOnly  bool
}

type CronTarget struct {
	ID, Name    string
	Group, Gone bool
}

type CronFleetView struct {
	Own     bool
	Targets []CronTarget
}

type CronPermsView struct {
	Settings []CronSetting
	Fleet    CronFleetView
	Agent    map[string]string
	Choices  []CronTarget
	FleetErr error
	Err      error

	ImproveOff, JobsOff bool
}

type cronAgentRule struct{ Key, Title, What string }

var cronAgentRules = []cronAgentRule{
	{"agent.host", "A job on the computer running Tenant that makes no changes", "a job on the computer running Tenant that makes no changes"},
	{"agent.host_exec", "A job on the computer running Tenant that makes changes", "a job on the computer running Tenant that makes changes"},
	{"agent.fleet", "A job that uses a fleet machine and makes no changes", "a job that uses a fleet machine and makes no changes"},
	{"agent.fleet_exec", "A job that uses a fleet machine and makes changes", "a job that uses a fleet machine and makes changes"},
}

var cronWord = map[string]string{"ask": "Ask", "allow": "Allow", "deny": "Deny"}

func cronTitle(st CronSetting) string {
	if st.Key == CronKeyChanges {
		return cronChangesTitle
	}
	return cmp.Or(st.Title, st.Key)
}

func cronNames(ts []CronTarget) string {
	if len(ts) == 0 {
		return cronNoMachine
	}
	names := make([]string, 0, 3)
	for _, t := range ts[:min(len(ts), 3)] {
		names = append(names, visibleText(cmp.Or(t.Name, t.ID)))
	}
	out := strings.Join(names, ", ")
	if more := len(ts) - len(names); more > 0 {
		out += " and " + strconv.Itoa(more) + " more"
	}
	return out
}

func (j CronJobView) Label() string { return visibleText(cmp.Or(j.Name, j.ID)) }

func (j CronJobView) MakesChanges() bool {
	if i := slices.IndexFunc(j.Settings, func(st CronSetting) bool { return st.Key == CronKeyChanges }); i >= 0 {
		return j.Settings[i].Mode == "allow"
	}
	return j.Exec
}

func (j CronJobView) NeedsSwitch() bool { return j.Kind == "shell" || j.MakesChanges() }

func (d cronPageData) Stopped(j CronJobView) string {
	switch {
	case j.Machine != "":
		return ""
	case !d.ExecOn && j.NeedsSwitch():
		return cronOffSaid
	case j.Kind == "shell" && slices.ContainsFunc(j.Settings, func(st CronSetting) bool { return st.Key == CronKeyRun && st.Mode == "deny" }):
		return cronDeniedSaid
	}
	return ""
}

func (j CronJobView) HasOwn() bool {
	if j.Fleet != nil && j.Fleet.Own {
		return true
	}
	return slices.ContainsFunc(j.Settings, func(st CronSetting) bool { return st.Own != "" })
}

var cronPowerPills = map[string]string{CronKeySandbox: "may leave the sandbox", CronKeyComputer: "may use the computer", CronKeyStarts: "starts outside the sandbox"}

func (j CronJobView) Powers() []string {
	var out []string
	for _, st := range j.Settings {
		if said := cronPowerPills[st.Key]; said != "" && st.JobOnly && st.Mode == "allow" {
			out = append(out, said)
		}
	}
	return out
}

func (j CronJobView) Where() string { return cmp.Or(visibleText(j.Machine), cronHere) }

func (j CronJobView) Reach() string {
	if j.Fleet == nil {
		return cronNoMachine
	}
	return cronNames(j.Fleet.Targets)
}

func (d cronPageData) ChangesMode() string { return d.defaultMode(CronKeyChanges) }

func (d cronPageData) defaultMode(key string) string {
	if d.Perms == nil {
		return ""
	}
	for _, st := range d.Perms.Settings {
		if st.Key == key {
			return st.Mode
		}
	}
	return ""
}

func (d cronPageData) titles(mode string) string {
	var out []string
	for _, st := range d.Perms.Settings {
		if st.Key != CronKeyChanges && st.Mode == mode {
			out = append(out, cronTitle(st))
		}
	}
	return cmp.Or(strings.Join(out, ", "), "nothing")
}

func (d cronPageData) Allowed() string { return d.titles("allow") }

func (d cronPageData) Denied() string { return d.titles("deny") }

func (d cronPageData) DefaultReach() string { return cronNames(d.Perms.Fleet.Targets) }

type cronAddRow struct{ Key, Title, Word string }

func (d cronPageData) AddRows() []cronAddRow {
	if d.Perms == nil || d.PermsErr != "" {
		return nil
	}
	out := make([]cronAddRow, 0, len(d.Perms.Settings))
	for _, st := range d.Perms.Settings {
		if !st.Fixed {
			out = append(out, cronAddRow{st.Key, cronTitle(st), cronWord[st.Mode]})
		}
	}
	return out
}

func (d cronPageData) Choices() []CronTarget {
	if d.Perms == nil || d.PermsErr != "" {
		return nil
	}
	return slices.DeleteFunc(slices.Clone(d.Perms.Choices), func(t CronTarget) bool { return t.Gone })
}

func (d cronPageData) Machines() []CronTarget {
	return slices.DeleteFunc(d.Choices(), func(t CronTarget) bool { return t.Group })
}

type cronAgentRow struct{ Title, Mode string }

func (d cronPageData) AgentRows() []cronAgentRow {
	var out []cronAgentRow
	for _, rule := range cronAgentRules {
		if mode, ok := d.Perms.Agent[rule.Key]; ok {
			out = append(out, cronAgentRow{rule.Title, mode})
		}
	}
	return out
}

func (d cronPageData) job(id string) *CronJobView {
	if i := slices.IndexFunc(d.Jobs, func(j CronJobView) bool { return j.ID == id }); id != "" && i >= 0 {
		return &d.Jobs[i]
	}
	return nil
}

func (d *cronPageData) open(job string, defaults bool) (gone bool) {
	if d.Perms == nil || d.PermsErr != "" {
		return false
	}
	switch j := d.job(job); {
	case job != "" && j == nil:
		return true
	case j != nil:
		d.Edit = &cronEdit{Job: j, page: *d}
	case j == nil && defaults:
		d.Edit = &cronEdit{page: *d}
	}
	return false
}

type cronEdit struct {
	Job  *CronJobView
	page cronPageData
}

func (e cronEdit) JobID() string {
	if e.Job == nil {
		return ""
	}
	return e.Job.ID
}

func (e cronEdit) Seen() string {
	if e.Job == nil {
		return ""
	}
	return e.Job.Seen
}

func (e cronEdit) Head() string {
	if e.Job == nil {
		return "Defaults for jobs"
	}
	return "Edit " + e.Job.Label()
}

type cronSegRow struct {
	PermSeg
	Fixed string
}

func (e cronEdit) Segs() []cronSegRow {
	rows := e.page.Perms.Settings
	if e.Job != nil {
		rows = e.Job.Settings
	}
	out := make([]cronSegRow, 0, len(rows))
	for _, st := range rows {
		seg := PermSeg{Action: "/cron/permission", Category: st.Key, Title: cronTitle(st), Mode: st.Mode, NoAsk: true,
			Allow: cronAllowSaid(e.Job != nil, st), Hidden: []HiddenField{{"job", e.JobID()}, {"seen", e.Seen()}}}
		if st.Key == CronKeyStarts {
			seg.AllowLabel, seg.DenyLabel = cronStartsOut, cronStartsIn
		}
		if st.Fixed {
			out = append(out, cronSegRow{seg, cronModeWord(st.Key, st.Mode)})
			continue
		}
		if e.Job != nil && !st.JobOnly {
			word := cronWord[e.page.defaultMode(st.Key)]
			seg.Mode, seg.Unset, seg.UnsetLabel = st.Own, true, strings.TrimSuffix("Default: "+word, ": ")
			seg.UnsetSaid = "This job then follows the default, which is " + cmp.Or(word, "not set") + " now."
		}
		out = append(out, cronSegRow{PermSeg: seg})
	}
	return out
}

func cronModeWord(key, mode string) string {
	switch {
	case key == CronKeyStarts && mode == "allow":
		return cronStartsOut
	case key == CronKeyStarts:
		return cronStartsIn
	}
	return cronWord[mode]
}

func cronAllowSaid(job bool, st CronSetting) string {
	const tail = " without asking you, even while nobody is watching."
	switch {
	case st.Key == CronKeySandbox:
		return "When the sandbox stops a command of this job, the command runs again outside it" + tail + " Out there it can read and change whatever your account can, Tenant's own settings included."
	case st.Key == CronKeyStarts:
		return "Every command of this job then runs outside the sandbox, from the first one," + tail + " Out there it can read and change whatever your account can, Tenant's own settings included."
	case st.Key == CronKeyComputer:
		return "When it makes changes and computer use is on, this job can then see this computer's screen, and click and type in any program," + tail
	case st.Key == CronKeyChanges && job:
		return "This job can then change things" + tail
	case st.Key == CronKeyChanges:
		return "Every job that uses the default can then change things" + tail
	case job:
		return "When it makes changes, this job can then " + st.Can + tail
	}
	return "Jobs that use the default and make changes can then " + st.Can + tail
}

func (e cronEdit) AgentSegs() []PermSeg {
	if e.Job != nil {
		return nil
	}
	var out []PermSeg
	for _, rule := range cronAgentRules {
		if mode, ok := e.page.Perms.Agent[rule.Key]; ok {
			out = append(out, PermSeg{Action: "/cron/permission", Category: rule.Key, Title: rule.Title, Mode: mode,
				Allow: "In a conversation you start in the terminal app or in Chat, your agent can then schedule, change, run and remove " + rule.What + " without asking you."})
		}
	}
	return out
}

type cronFleetEdit struct {
	CronFleetView
	Key, JobID, Seen string
	Addable          []CronTarget
	AddSaid          string
	Default          string
	Err              string
}

func (e cronEdit) Fleet() *cronFleetEdit {
	f := &cronFleetEdit{CronFleetView: e.page.Perms.Fleet, Key: rand.Text(), JobID: e.JobID(), Seen: e.Seen(), AddSaid: cronAddDefSaid, Default: e.page.DefaultReach(), Err: e.page.FleetErr}
	if e.Job != nil {
		if e.Job.Fleet == nil {
			return nil
		}
		f.CronFleetView, f.AddSaid = *e.Job.Fleet, cronAddJobSaid
	}
	f.Addable = slices.DeleteFunc(e.page.Choices(), func(c CronTarget) bool { return hasTarget(f.Targets, c.ID) })
	return f
}

func hasTarget(ts []CronTarget, id string) bool {
	return slices.ContainsFunc(ts, func(t CronTarget) bool { return t.ID == id })
}

func (f cronFleetEdit) DefaultStep() (ConfirmView, error) {
	said := "This job then follows the default list, which is " + f.Default + " now."
	v, err := confirmGo("/cron/permission", "Default", said, "job", f.JobID, "seen", f.Seen, "category", CronKeyFleet, "mode", "unset")
	return inlineStep(v), err
}

func (e cronEdit) ResetStep() (ConfirmView, error) {
	v, err := confirmGo("/cron/permission", "Use the defaults", cronResetSaid, "job", e.JobID(), "seen", e.Seen(), "category", CronKeyAll, "mode", "unset")
	return inlineStep(v), err
}

func cronParts(t *template.Template, d cronPageData, parts ...string) (string, error) {
	var b strings.Builder
	for _, p := range parts {
		if err := t.ExecuteTemplate(&b, p, d); err != nil {
			return "", err
		}
	}
	return b.String(), nil
}

func (s *Server) cronEdited(w http.ResponseWriter, r *http.Request, job, msg, errMsg string) {
	page := "/cron?defaults=1"
	if job != "" {
		page = "/cron?" + url.Values{"job": {job}}.Encode()
	}
	parts := func() (string, error) {
		d := s.cronData(r.Context())
		d.open(job, job == "")
		return cronParts(s.tmpl.cron, d, "jobs-flash", "jobs-body", "jobs-own", "jobs-edit")
	}
	if errMsg == cronMoved {
		s.formWarn(w, r, page, errMsg, parts)
		return
	}
	s.formDone(w, r, page, msg, errMsg, parts)
}

func cronRefused(w http.ResponseWriter, r *http.Request) {
	refused(r, "scheduled job settings without a signed-in browser", r.Pattern)
	http.Error(w, cronSignIn, http.StatusForbidden)
}

func (s *Server) inPerson(refuse http.HandlerFunc, when func(*http.Request) bool, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if when == nil || when(r) {
			if _, ok := s.signedInBrowser(r); !ok {
				refuse(w, r)
				return
			}
		}
		h(w, r)
	}
}

func (s *Server) cronInPerson(when func(*http.Request) bool, h http.HandlerFunc) http.HandlerFunc {
	return s.inPerson(cronRefused, when, h)
}

func (s *Server) cronChange(w http.ResponseWriter, r *http.Request) (CronPermControl, cronPageData, *CronJobView, bool) {
	pc, ok := s.cron.(CronPermControl)
	if !ok {
		s.cronDone(w, r, "", "", false)
		return nil, cronPageData{}, nil, false
	}
	d, id := s.cronData(r.Context()), r.FormValue("job")
	job := d.job(id)
	switch {
	case d.PermsErr != "":
		s.cronDone(w, r, "", d.PermsErr, false)
	case id != "" && job == nil:
		s.cronDone(w, r, "", cronGone, false)
	default:
		return pc, d, job, true
	}
	return nil, d, nil, false
}

func (s *Server) handleCronPermission(w http.ResponseWriter, r *http.Request) {
	pc, d, job, ok := s.cronChange(w, r)
	if !ok {
		return
	}
	key, mode := r.FormValue("category"), strings.ToLower(strings.TrimSpace(r.FormValue("mode")))
	msg, problem, err := cronSet(pc, d, job, key, mode, r.FormValue("seen"))
	if err != nil {
		problem = s.flashFor(r.Context(), "cron permission", err, cronPermFailed)
	}
	if problem != "" {
		msg = ""
	}
	s.cronEdited(w, r, r.FormValue("job"), msg, problem)
}

func cronSet(pc CronPermControl, d cronPageData, job *CronJobView, key, mode, seen string) (msg, problem string, err error) {
	i := slices.IndexFunc(cronAgentRules, func(a cronAgentRule) bool { return a.Key == key })
	_, listed := d.Perms.Agent[key]
	switch {
	case job == nil && i >= 0 && listed:
		said := map[string]string{"ask": "your agent asks you first.", "allow": "your agent goes ahead without asking.", "deny": "your agent can't."}[mode]
		if said == "" {
			return "", "Choose Ask, Allow or Deny. Nothing changed.", nil
		}
		return cronAgentRules[i].Title + ": " + said, "", pc.SetAgentRule(key, mode)
	case job != nil && mode == "unset" && key == CronKeyAll:
		return job.Label() + " is back on the defaults.", "", pc.UseDefault(job.ID, "", seen)
	case job != nil && mode == "unset" && key == CronKeyFleet && job.Fleet != nil:
		return job.Label() + " follows the default list of fleet machines.", "", pc.UseDefault(job.ID, CronKeyFleet, seen)
	}
	return cronSetOne(pc, d, job, key, mode, seen)
}

func cronSetOne(pc CronPermControl, d cronPageData, job *CronJobView, key, mode, seen string) (msg, problem string, err error) {
	rows, id := d.Perms.Settings, ""
	if job != nil {
		rows, id = job.Settings, job.ID
	}
	i := slices.IndexFunc(rows, func(st CronSetting) bool { return st.Key == key })
	switch {
	case i < 0:
		return "", cronNoSetting, nil
	case rows[i].Fixed && rows[i].JobOnly:
		return "", cronNotForJob, nil
	case rows[i].Fixed:
		return "", cronFixed, nil
	}
	title := cronTitle(rows[i])
	switch {
	case (mode == "allow" || mode == "deny") && job == nil:
		return title + ": " + cronWord[mode] + " is the default now.", "", pc.SetPermission("", key, mode, "")
	case mode == "allow" || mode == "deny":
		return title + ": " + cronModeWord(key, mode) + " for " + job.Label() + ".", "", pc.SetPermission(id, key, mode, seen)
	case mode == "unset" && job != nil:
		return title + ": " + job.Label() + " follows the default, which is " + cmp.Or(cronWord[d.defaultMode(key)], "not set") + ".", "", pc.UseDefault(id, key, seen)
	case job != nil:
		return "", "Choose Allow, Deny or Default. Nothing changed.", nil
	}
	return "", "Choose Allow or Deny. Nothing changed.", nil
}

func (s *Server) handleCronFleet(w http.ResponseWriter, r *http.Request) {
	if msg, problem, ok := s.cronFleetSave(w, r); ok {
		s.cronEdited(w, r, r.FormValue("job"), msg, problem)
	}
}

func (s *Server) cronFleetSave(w http.ResponseWriter, r *http.Request) (msg, problem string, ok bool) {
	s.cronFleetMu.Lock()
	defer s.cronFleetMu.Unlock()
	pc, d, job, ok := s.cronChange(w, r)
	if !ok {
		return "", "", false
	}
	list, msg, problem := cronFleetChange(d, job, r.FormValue("action"), r.Form["target"])
	if problem != "" {
		return "", problem, true
	}
	if err := pc.SetFleet(r.FormValue("job"), list, r.FormValue("seen")); err != nil {
		return "", s.flashFor(r.Context(), "cron fleet", err, cronFleetFailed), true
	}
	return msg, "", true
}

func cronFleetChange(d cronPageData, job *CronJobView, action string, targets []string) (list []string, msg, problem string) {
	if d.FleetErr != "" {
		return nil, "", d.FleetErr
	}
	cur, whose := d.Perms.Fleet.Targets, "the default list"
	if job != nil {
		if job.Fleet == nil {
			return nil, "", cronNoSetting
		}
		cur, whose = job.Fleet.Targets, job.Label()+"'s list"
	}
	from, said := cur, "Taken out of "
	switch action {
	case "remove":
	case "add":
		from, said = d.Choices(), "Added to "
	default:
		return nil, "", cronSetBad
	}
	if len(targets) == 0 || len(targets) > maxCronTargets {
		return nil, "", cronTargetsNone
	}
	var moved []CronTarget
	for _, id := range targets {
		i := slices.IndexFunc(from, func(t CronTarget) bool { return t.ID == id })
		if i < 0 {
			return nil, "", cronTargetBad
		}
		if !hasTarget(moved, id) {
			moved = append(moved, from[i])
		}
	}
	for _, t := range cur {
		if !t.Gone && (action == "add" || !hasTarget(moved, t.ID)) {
			list = append(list, t.ID)
		}
	}
	for _, t := range moved {
		if action == "add" && !slices.Contains(list, t.ID) {
			list = append(list, t.ID)
		}
	}
	if action == "add" && len(list) > maxCronTargets {
		return nil, "", cronTargetsMany
	}
	return list, said + whose + ": " + cronNames(moved) + ".", ""
}

func cronOwn(f url.Values, d cronPageData) (spec CronAddSpec, fresh bool, problem string) {
	set, targets := slices.DeleteFunc(slices.Clone(f["set"]), func(pair string) bool { return pair == "" }), f["target"]
	spec.Machine = f.Get("machine")
	fresh = len(set) > 0 || len(targets) > 0 || spec.Machine != ""
	if spec.Machine != "" || strings.TrimSpace(f.Get("kind")) == "shell" {
		set, targets = nil, nil
	}
	switch {
	case len(set) > maxCronSet:
		return spec, fresh, cronSetBad
	case len(targets) > maxCronTargets:
		return spec, fresh, cronTargetsMany
	case len(targets) > 1 && slices.Contains(targets, "none"):
		return spec, fresh, cronNoneAndSome
	case spec.Machine != "" && !hasTarget(d.Machines(), spec.Machine):
		return spec, fresh, cmp.Or(d.FleetErr, cronTargetBad)
	}
	spec.Set = map[string]string{}
	if v := f.Get("exec"); v == "true" || v == "on" {
		spec.Set[CronKeyChanges] = "allow"
	}
	rows, choices := d.AddRows(), d.Choices()
	for _, pair := range set {
		key, mode, _ := strings.Cut(pair, "=")
		if (mode != "allow" && mode != "deny") || !slices.ContainsFunc(rows, func(row cronAddRow) bool { return row.Key == key }) {
			return spec, fresh, cronSetBad
		}
		spec.Set[key] = mode
	}
	spec.OwnFleet = len(targets) > 0
	for _, id := range targets {
		switch {
		case id == "none" || slices.Contains(spec.Fleet, id):
		case !hasTarget(choices, id):
			return spec, fresh, cmp.Or(d.FleetErr, cronTargetBad)
		default:
			spec.Fleet = append(spec.Fleet, id)
		}
	}
	return spec, fresh, ""
}

func (a CronAddSpec) asBefore() CronAddSpec {
	if a.Set[CronKeyChanges] == "" {
		a.Set[CronKeyChanges] = "deny"
	}
	a.Set[CronKeyIrreversible] = "deny"
	a.OwnFleet, a.Fleet = true, nil
	return a
}
