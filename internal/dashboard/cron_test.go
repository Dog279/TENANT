package dashboard

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
)

type fakeCronCtl struct {
	mu          sync.Mutex
	jobs        []CronJobView
	addCalls    int
	addName     string
	addSpec     string
	addPrompt   string
	addKind     string
	addExec     bool
	addTZ       string
	added       []CronAddSpec
	addErr      error
	edits       []CronJobEdit
	editErr     error
	removeCalls []string
	enableCalls []string
	runCalls    []string
	trigCalls   []string
	trigErr     error
	execOn      bool
	execCalls   []bool
	execErr     error
}

func (f *fakeCronCtl) Jobs() []CronJobView {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.jobs)
}
func (f *fakeCronCtl) Add(s CronAddSpec) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.addCalls++
	f.addName, f.addSpec, f.addPrompt, f.addKind, f.addExec, f.addTZ = s.Name, s.Spec, s.Prompt, s.Kind, s.Set[CronKeyChanges] == "allow", s.TZ
	f.added = append(f.added, s)
	if f.addErr == nil {
		f.jobs = append(f.jobs, CronJobView{ID: fmt.Sprintf("new%d", f.addCalls), Name: s.Name, Spec: s.Spec, Prompt: s.Prompt, Enabled: true})
	}
	return f.addErr
}
func (f *fakeCronCtl) Edit(id, _ string, e CronJobEdit) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.editErr != nil {
		return f.editErr
	}
	f.edits = append(f.edits, e)
	i := slices.IndexFunc(f.jobs, func(j CronJobView) bool { return j.ID == id })
	if i < 0 {
		return errors.New("no such job")
	}
	for dst, v := range map[*string]*string{&f.jobs[i].Name: e.Name, &f.jobs[i].Spec: e.Spec, &f.jobs[i].Prompt: e.Prompt, &f.jobs[i].TZ: e.TZ} {
		if v != nil {
			*dst = *v
		}
	}
	return nil
}
func (f *fakeCronCtl) Remove(id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removeCalls = append(f.removeCalls, id)
	f.jobs = slices.DeleteFunc(f.jobs, func(j CronJobView) bool { return j.ID == id })
	return nil
}
func (f *fakeCronCtl) SetEnabled(id string, on, inPerson bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if on && !inPerson && f.held(id) {
		return ErrCronInPerson
	}
	f.enableCalls = append(f.enableCalls, fmt.Sprintf("%s:%t", id, on))
	for i := range f.jobs {
		if f.jobs[i].ID == id {
			f.jobs[i].Enabled = on
		}
	}
	return nil
}
func (f *fakeCronCtl) RunNow(id string, inPerson bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !inPerson && f.held(id) {
		return ErrCronInPerson
	}
	f.runCalls = append(f.runCalls, id)
	return nil
}
func (f *fakeCronCtl) Trigger(id, payload string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.held(id) {
		return ErrCronInPerson
	}
	f.trigCalls = append(f.trigCalls, id+"|"+payload)
	return f.trigErr
}
func (f *fakeCronCtl) ExecEnabled() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.execOn
}
func (f *fakeCronCtl) SetExec(on bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.execErr != nil {
		return f.execErr
	}
	f.execCalls = append(f.execCalls, on)
	f.execOn = on
	return nil
}

func (f *fakeCronCtl) held(id string) bool {
	return slices.ContainsFunc(f.jobs, func(j CronJobView) bool { return j.ID == id && len(j.Powers()) > 0 })
}

func (f *fakeCronCtl) set(change func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change()
}

func cronServer(fc CronControl) *Server {
	s := New(Config{}, nil, nil, nil, nil, nil)
	if fc != nil {
		s.SetCron(fc)
	}
	return s
}

func cronPostForm(t *testing.T, s *Server, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("POST", path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	return rec
}

func TestCron_PageNotConfigured(t *testing.T) {
	s := cronServer(nil)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/cron", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("want 200, got %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "Scheduled jobs aren&#39;t available on this Tenant.") {
		t.Errorf("nil cron should render a not-configured notice; got:\n%s", rec.Body.String())
	}
}

func TestCron_PageListsJobs(t *testing.T) {
	fc := &fakeCronCtl{jobs: []CronJobView{
		{ID: "abc", Name: "nightly", Spec: "0 9 * * *", Prompt: "run the tests", Enabled: true, NextRun: "2026-06-08 09:00", LastStatus: "ok"},
		{ID: "def", Name: "broken", Spec: "0 9 * * *", Prompt: "x", Enabled: true, LastStatus: "failed", LastError: "model unreachable"},
	}}
	s := cronServer(fc)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/cron", nil))
	body := rec.Body.String()
	for _, want := range []string{"nightly", "0 9 * * *", "run the tests", "abc", "Turn off", "Run now",
		"last run failed: model unreachable", `name="preset"`, "0 9 * * 1-5"} {
		if !strings.Contains(body, want) {
			t.Errorf("cron page missing %q in body", want)
		}
	}
}

func TestCron_PageEscapesJobFields(t *testing.T) {
	fc := &fakeCronCtl{jobs: []CronJobView{
		{ID: "x", Name: `<img src=x onerror=alert(1)>`, Spec: "@daily", Prompt: `</script><b>pwn</b>`, Enabled: true},
	}}
	s := cronServer(fc)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/cron", nil))
	body := rec.Body.String()
	if strings.Contains(body, "<img src=x onerror=") {
		t.Error("job name rendered as raw markup — XSS hole")
	}
	if strings.Contains(body, "<b>pwn</b>") {
		t.Error("job prompt rendered as raw markup — XSS hole")
	}
	if !strings.Contains(body, "&lt;img") {
		t.Errorf("expected escaped job name in body:\n%s", body)
	}
}

func TestCron_AddForm(t *testing.T) {
	fc := &fakeCronCtl{}
	s := cronServer(fc)
	rec := cronPostForm(t, s, "/cron/add", "name=nightly&spec=0+9+*+*+*&prompt=run+tests")
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("want 303, got %d", rec.Code)
	}
	if fc.addCalls != 1 || fc.addSpec != "0 9 * * *" || fc.addPrompt != "run tests" || fc.addName != "nightly" {
		t.Errorf("add not wired: calls=%d name=%q spec=%q prompt=%q", fc.addCalls, fc.addName, fc.addSpec, fc.addPrompt)
	}
}

func TestCron_AddFormPreset(t *testing.T) {
	fc := &fakeCronCtl{}
	s := cronServer(fc)
	cronPostForm(t, s, "/cron/add", "preset=@every+1h&spec=&prompt=check+mail")
	cronPostForm(t, s, "/cron/add", "preset=@every+1h&spec=@daily&prompt=check+mail")
	if fc.addCalls != 2 || fc.addSpec != "@daily" {
		t.Errorf("preset not wired: calls=%d last spec=%q", fc.addCalls, fc.addSpec)
	}
}

func TestCron_AddFormThreadsKindExecTZ(t *testing.T) {
	fc := &fakeCronCtl{}
	s := cronServer(fc)
	rec := cronPostForm(t, s, "/cron/add", "spec=@daily&prompt=go+test&kind=shell&exec=true&tz=UTC")
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("want 303, got %d", rec.Code)
	}
	if fc.addKind != "shell" || !fc.addExec || fc.addTZ != "UTC" {
		t.Errorf("kind/exec/tz not threaded: kind=%q exec=%v tz=%q", fc.addKind, fc.addExec, fc.addTZ)
	}
}

func TestCron_AddFormRequiresFields(t *testing.T) {
	fc := &fakeCronCtl{}
	s := cronServer(fc)
	rec := cronPostForm(t, s, "/cron/add", "spec=&prompt=")
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("want 303 redirect, got %d", rec.Code)
	}
	if fc.addCalls != 0 {
		t.Error("empty spec/prompt must not reach the control")
	}
	if !strings.Contains(rec.Header().Get("Location"), "err=") {
		t.Errorf("expected an error flash redirect, got Location=%q", rec.Header().Get("Location"))
	}
}

func TestCron_EnableDeleteRunForms(t *testing.T) {
	fc := &fakeCronCtl{jobs: []CronJobView{{ID: "abc"}}}
	s := cronServer(fc)

	if rec := cronPostForm(t, s, "/cron/enable", "job=abc&enabled=false"); rec.Code != http.StatusSeeOther {
		t.Fatalf("enable: want 303, got %d", rec.Code)
	}
	if len(fc.enableCalls) != 1 || fc.enableCalls[0] != "abc:false" {
		t.Errorf("enable calls = %v", fc.enableCalls)
	}
	if rec := cronPostForm(t, s, "/cron/run", "job=abc"); rec.Code != http.StatusSeeOther {
		t.Fatalf("run: want 303, got %d", rec.Code)
	}
	if len(fc.runCalls) != 1 || fc.runCalls[0] != "abc" {
		t.Errorf("run calls = %v", fc.runCalls)
	}
	if rec := cronPostForm(t, s, "/cron/delete", "job=abc"); rec.Code != http.StatusPreconditionRequired || len(fc.removeCalls) != 0 {
		t.Fatalf("delete without its confirm step: %d, removed %v; want 428 and nothing removed", rec.Code, fc.removeCalls)
	}
	if rec := cronPostForm(t, s, "/cron/delete", "job=abc&confirm=yes"); rec.Code != http.StatusSeeOther {
		t.Fatalf("delete: want 303, got %d", rec.Code)
	}
	if len(fc.removeCalls) != 1 || fc.removeCalls[0] != "abc" {
		t.Errorf("remove calls = %v", fc.removeCalls)
	}
}

func TestCron_FormsNilSafe(t *testing.T) {
	s := cronServer(nil)
	if rec := cronPostForm(t, s, "/cron/add", "spec=@daily&prompt=x"); rec.Code != http.StatusSeeOther {
		t.Errorf("nil cron add: want 303, got %d", rec.Code)
	}
}

func TestCron_ExecToggleFromDashboard(t *testing.T) {
	f := &fakeCronCtl{}
	s := cronPermsServer(f)

	if rec := sendForm(s.Handler(), http.MethodPost, "/cron/exec", url.Values{"enabled": {"true"}, "confirm": {"yes"}}, here); rec.Code != http.StatusSeeOther {
		t.Fatalf("enable: status = %d, want 303", rec.Code)
	}
	if !f.execOn || len(f.execCalls) != 1 || f.execCalls[0] != true {
		t.Fatalf("enable did not reach the control: on=%v calls=%v", f.execOn, f.execCalls)
	}

	if rec := cronPostForm(t, s, "/cron/exec", "enabled=false"); rec.Code != http.StatusSeeOther {
		t.Fatalf("disable: status = %d, want 303", rec.Code)
	}
	if f.execOn {
		t.Fatalf("disable did not reach the control: on=%v calls=%v", f.execOn, f.execCalls)
	}

	f.execOn = true
	req := httptest.NewRequest("GET", "/cron", nil)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if !strings.Contains(rec.Body.String(), `<strong>Scheduled jobs may make changes:</strong> <span class="on-tag">on</span>`) {
		t.Fatal("cron page does not render the cron-exec state")
	}
}

func TestCron_InlineAnswersEveryForm(t *testing.T) {
	forms := map[string]url.Values{
		"/cron/add":    {"spec": {"@daily"}, "prompt": {"report"}},
		"/cron/enable": {"job": {"j1"}, "enabled": {"false"}},
		"/cron/delete": {"job": {"j1"}},
		"/cron/run":    {"job": {"j1"}},
		"/cron/exec":   {"enabled": {"true"}},
	}
	for path, f := range forms {
		for _, on := range []bool{true, false} {
			var fc CronControl
			if on {
				fc = &fakeCronCtl{jobs: []CronJobView{{ID: "j1", Spec: "@daily", Enabled: true}}}
			}
			rec := sendForm(cronPermsServer(fc).Handler(), http.MethodPost, path, withField(f, "confirm", "yes"), inPlace)
			body := rec.Body.String()
			if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "text/event-stream" || rec.Header().Get("Location") != "" {
				t.Errorf("%s (control %v): %d %q to %q, want 200 text/event-stream", path, on, rec.Code, rec.Header().Get("Content-Type"), rec.Header().Get("Location"))
			}
			for _, want := range []string{"data: mode replace\ndata: elements <div id=\"toast\"", `data: elements <div id="ui-status"`, `data: elements <div id="jobs-flash"></div><div id="jobs-body">`} {
				if !strings.Contains(body, want) {
					t.Errorf("%s (control %v) is missing %q:\n%s", path, on, want, body)
				}
			}
			if added := on && path == "/cron/add"; strings.Contains(body, `id="jobs-add"`) != added {
				t.Errorf("%s (control %v): #jobs-add sent = %v, want %v:\n%s", path, on, !added, added, body)
			}
			if !on && !strings.Contains(body, "Scheduled jobs aren&#39;t available on this Tenant.") {
				t.Errorf("%s with no control: the page doesn't say so:\n%s", path, body)
			}
		}
	}
}

func TestCron_Inline(t *testing.T) {
	c := installCapture(t)
	fc := &fakeCronCtl{jobs: []CronJobView{{ID: "j1", Name: "nightly", Spec: "@daily", Enabled: true}, {ID: "j2", Spec: "@hourly", Enabled: true}}}
	s := cronServer(fc)
	post := func(path string, f url.Values, set func(*http.Request)) string {
		return sendForm(s.Handler(), http.MethodPost, path, f, set).Body.String()
	}

	body := post("/cron/enable", url.Values{"job": {"j1"}, "enabled": {"false"}}, datastar)
	_, card, _ := strings.Cut(body, `id="cron-j1"`)
	card, _, _ = strings.Cut(card, `id="cron-j2"`)
	if !strings.Contains(body, `<div id="toast" class="toast ok"><span class="toast-text">nightly is off. It won&#39;t run until you turn it on again.</span>`) ||
		!strings.Contains(card, `<span class="dim">off</span>`) || !strings.Contains(card, `<input type="hidden" name="enabled" value="true">`) || !strings.Contains(card, ">Turn on</button>") {
		t.Errorf("Turn off in place: want the toast and the card showing off:\n%s", body)
	}

	formID := regexp.MustCompile(`id="jobs-add-form-[A-Z2-7]+"`)
	var ids []string
	for _, name := range []string{"weekly", "monthly"} {
		body = post("/cron/add", url.Values{"name": {name}, "spec": {"@weekly"}, "prompt": {"report"}}, datastar)
		if !strings.Contains(body, `<span class="toast-text">Job scheduled.</span>`) || !strings.Contains(body, `<span class="nm">`+name+`</span>`) {
			t.Errorf("Add in place: want the toast and %s listed:\n%s", name, body)
		}
		ids = append(ids, formID.FindString(body))
	}
	if ids[0] == "" || ids[0] == ids[1] {
		t.Errorf("each job added gets a new add form id, so the morph replaces the form: %q", ids)
	}

	fc.set(func() { fc.execErr = errors.New("config file is locked") })
	body = post("/cron/exec", url.Values{"enabled": {"false"}}, datastar)
	if !strings.Contains(body, `<div id="toast" class="toast err" role="alert"><span class="toast-text">Couldn&#39;t change whether scheduled jobs may make changes.</span>`) || strings.Contains(body, "locked") {
		t.Errorf("a failed change: want the plain alert and not the control's own words:\n%s", body)
	}
	if !c.has("2201 ", "action=cron exec") {
		t.Errorf("the failure isn't logged as ActionFailed: %q", c.lines())
	}
	body += post("/cron/add", url.Values{"spec": {""}, "prompt": {"report"}}, datastar)
	if !strings.Contains(body, `<span class="toast-text">A job needs a schedule and something to do.</span>`) || strings.Contains(body, `id="jobs-body"`) || strings.Contains(body, `id="jobs-add"`) {
		t.Errorf("an error re-rendered the page, which would empty what was typed:\n%s", body)
	}

	rec := sendForm(s.Handler(), http.MethodPost, "/cron/run", url.Values{"job": {"j2"}}, nil)
	if loc := rec.Header().Get("Location"); rec.Code != http.StatusSeeOther || !strings.HasPrefix(loc, "/cron?msg=j2+is+running+now.") {
		t.Errorf("a plain post: %d to %q, want 303 to /cron with its flash", rec.Code, loc)
	}

	for _, path := range []string{"/cron/enable", "/cron/run", "/cron/delete"} {
		body = post(path, url.Values{"job": {"gone"}, "enabled": {"false"}, "confirm": {"yes"}}, datastar)
		if !strings.Contains(body, `<div id="toast" class="toast err" role="alert"><span class="toast-text">That job isn&#39;t there any more.`) || strings.Contains(body, `id="jobs-body"`) {
			t.Errorf("%s for a job that has gone: want the alert and nothing re-rendered:\n%s", path, body)
		}
	}
	fc.set(func() {
		if slices.Contains(fc.enableCalls, "gone:false") || slices.Contains(fc.runCalls, "gone") || slices.Contains(fc.removeCalls, "gone") {
			t.Errorf("a job that has gone reached the control: %v %v %v", fc.enableCalls, fc.runCalls, fc.removeCalls)
		}
	})

	rec = sendForm(s.Handler(), http.MethodPost, "/cron/delete", url.Values{"job": {"j1"}}, datastar)
	if rec.Code != http.StatusPreconditionRequired || len(fc.Jobs()) != 4 {
		t.Errorf("Delete without its confirm step over Datastar: %d with %d jobs left, want 428 and all 4", rec.Code, len(fc.Jobs()))
	}
}

func TestCron_PageShowsWhereAJobRuns(t *testing.T) {
	f := newCronPerms(
		CronJobView{ID: "bare1", Name: "df", Spec: "@daily", Prompt: "df -h", Enabled: true, Kind: "shell", Machine: "build-box", State: "unknown", Note: "build-box is offline since <3", NextRun: "2026-06-08 09:00"},
		CronJobView{ID: "bare2", Name: "up", Spec: "@daily", Prompt: "uptime", Enabled: true, Kind: "shell", Machine: "mac-studio", State: "running"},
		CronJobView{ID: "j3", Name: "report", Spec: "@daily", Prompt: "report", Enabled: true},
		CronJobView{ID: "bare 4 or log:x", Name: "typed", Spec: "@daily", Prompt: "report", Enabled: true},
	)
	body := get(t, cronPermsServer(f), "/cron").Body.String()
	for id, want := range map[string][]string{
		"bare1": {`<span class="risk">unknown</span>`, `runs on build-box</div>`, `<div class="dim">build-box is offline since &lt;3</div>`, `next 2026-06-08 09:00`, `<a class="btn sm" href="/logs?q=log%3Acron&#43;data.id%3Abare1">Runs</a>`},
		"bare2": {`<span class="on-tag">running</span>`, `runs on mac-studio</div>`},
		"j3":    {`runs on the computer running Tenant · reaches`, `href="/logs?q=log%3Acron&#43;data.id%3Aj3">Runs</a>`},
	} {
		c := cronCard(body, id)
		for _, w := range want {
			if !strings.Contains(c, w) {
				t.Errorf("%s is missing %q:\n%s", id, w, c)
			}
		}
	}
	if c := cronCard(body, "bare 4 or log:x"); !strings.Contains(c, "Run now") || strings.Contains(c, ">Runs<") {
		t.Errorf("an id that is not one word gets no link to its runs:\n%s", c)
	}
}

func TestCron_AMissedRunReadsAsMissed(t *testing.T) {
	const missed = "missed 1 run, due 2026-06-08 09:00: the machine was paused"
	body := get(t, cronServer(&fakeCronCtl{jobs: []CronJobView{
		{ID: "a", Spec: "@daily", LastStatus: "missed", LastError: missed}, {ID: "b", Spec: "@daily", LastStatus: "error", LastError: "exit status 1"},
	}}), "/cron").Body.String()
	if !strings.Contains(body, `<div class="risk">`+missed+`</div>`) || !strings.Contains(body, `<div class="risk">last run failed: exit status 1</div>`) {
		t.Errorf("a missed run is its own record, a failed one says it failed:\n%s", body)
	}
}

func TestCron_AddFormOffersWhereOnlyWithMachines(t *testing.T) {
	f := twoJobs()
	const where = `<select name="machine">`
	_, form, _ := strings.Cut(get(t, cronPermsServer(f), "/cron").Body.String(), where)
	form, _, _ = strings.Cut(form, "</select>")
	if !strings.Contains(form, `<option value="">This computer</option>`) || !strings.Contains(form, `<option value="m00000000000000a1">mac-studio</option>`) ||
		!strings.Contains(form, "build-box") || strings.Contains(form, "web-servers") || strings.Contains(form, "old-box") {
		t.Errorf("Where offers this computer and the fleet's machines, no group and none that left:\n%s", form)
	}
	f.view.Choices = f.view.Choices[2:]
	for name, c := range map[string]CronControl{"a fleet without machines": f, "a control without settings": &fakeCronCtl{}} {
		if body := get(t, cronPermsServer(c), "/cron").Body.String(); strings.Contains(body, where) || !strings.Contains(body, "Run a command (risky)") || !strings.Contains(body, `<option value="">the default</option>`) {
			t.Errorf("%s: the form offers Where, or lost its words:\n%s", name, body)
		}
	}
}

func TestCron_AddFormSendsTheMachine(t *testing.T) {
	f := twoJobs()
	s := cronPermsServer(f)
	for _, machine := range []string{"m00000000000000b2", ""} {
		sendForm(s.Handler(), http.MethodPost, "/cron/add", url.Values{"spec": {"@daily"}, "prompt": {"uptime"}, "kind": {"shell"}, "machine": {machine}}, inPlace)
		if n := len(f.added); n == 0 || f.added[n-1].Machine != machine || f.added[n-1].Kind != "shell" {
			t.Fatalf("the form with machine %q reached the control as %+v", machine, f.added)
		}
	}
}

func TestCron_PlaceErrorReachesThePage(t *testing.T) {
	c := installCapture(t)
	f := twoJobs()
	s := cronPermsServer(f)
	add := func(err error) string {
		f.set(func() { f.addErr = err })
		return sendForm(s.Handler(), http.MethodPost, "/cron/add", url.Values{"spec": {"@daily"}, "prompt": {"uptime"}, "machine": {"m00000000000000a1"}}, inPlace).Body.String()
	}
	if body := add(PlainError("The machine has no room.")); !strings.Contains(body, `role="alert"><span class="toast-text">The machine has no room.</span>`) || c.has("2201 ", "action=cron add") {
		t.Errorf("a refusal in plain words is shown as it is and not logged:\n%s", body)
	}
	if body := add(errors.New("disk full")); !strings.Contains(body, "Couldn&#39;t schedule that job.") || strings.Contains(body, "disk full") || !c.has("2201 ", "action=cron add") {
		t.Errorf("any other error is the page's own words and a log record:\n%s", body)
	}
}

func TestCustomSpec(t *testing.T) {
	for _, c := range []struct {
		form, spec, problem string
	}{
		{"repeat=weekly&minute=30&slot=0-9&slot=0-10&slot=0-11&slot=2-9&slot=2-10&slot=2-11", "30 9-11 * * 1,3", ""},
		{"slot=6-8&slot=5-8", "0 8 * * 0,6", ""},
		{"repeat=weekly&slot=0-9&slot=1-9&slot=2-9&slot=3-9&slot=4-9&slot=5-9&slot=6-9", "0 9 * * *", ""},
		{"repeat=daily&minute=15&slot=3-7&slot=5-19", "15 7,19 * * *", ""},
		{"repeat=monthly&date=2026-03-31&slot=0-6", "0 6 31 * *", ""},
		{"repeat=yearly&date=2026-12-25&slot=0-6&slot=0-7", "0 6,7 25 12 *", ""},
		{"repeat=weekly&slot=0-9&slot=1-10", "", "In one job every day runs at the same hours. Make the days match, or add a second job for the other hours."},
		{"repeat=weekly", "", "Tick at least one hour in the week."},
		{"repeat=monthly&slot=0-6", "", "Pick the date it runs on."},
		{"slot=7-1", "", "That schedule didn't come through. Reload the page and try again."},
		{"slot=0-24", "", "That schedule didn't come through. Reload the page and try again."},
		{"minute=60&slot=0-1", "", "Pick the minutes past the hour, from 0 to 59."},
	} {
		f, _ := url.ParseQuery(c.form)
		if spec, problem := customSpec(f); spec != c.spec || problem != c.problem {
			t.Errorf("customSpec(%s) = %q, %q; want %q, %q", c.form, spec, problem, c.spec, c.problem)
		}
	}
}

func TestCronAdd_CustomSchedule(t *testing.T) {
	fc := &fakeCronCtl{}
	s := cronServer(fc)
	rec := sendForm(s.Handler(), http.MethodPost, "/cron/add", url.Values{"preset": {"custom"}, "repeat": {"weekly"}, "minute": {"15"},
		"slot": {"0-9", "1-9", "2-9", "3-9", "4-9"}, "tz": {"Europe/Berlin"}, "prompt": {"report"}}, here)
	if fc.addSpec != "15 9 * * 1-5" || fc.addTZ != "Europe/Berlin" || fc.addPrompt != "report" {
		t.Errorf("custom add reached the control as spec %q, zone %q, prompt %q (%d %s)", fc.addSpec, fc.addTZ, fc.addPrompt, rec.Code, rec.Header().Get("Location"))
	}
	rec = sendForm(s.Handler(), http.MethodPost, "/cron/add", url.Values{"preset": {"custom"}, "prompt": {"report"}}, here)
	if loc := rec.Header().Get("Location"); fc.addCalls != 1 || !strings.Contains(loc, url.QueryEscape("Tick at least one hour in the week.")) {
		t.Errorf("an empty week: %d adds, sent to %q; want no add and the reason", fc.addCalls, loc)
	}
}

func TestCron_Webhook(t *testing.T) {
	fc := &fakeCronCtl{jobs: []CronJobView{{ID: "abc", Name: "alerts", Enabled: true}}}
	s := authedServer()
	s.SetCron(fc)
	post := func(path string, body []byte, key bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", path, bytes.NewReader(body))
		if key {
			req.Header.Set("Authorization", "Bearer s3cret")
		}
		rec := httptest.NewRecorder()
		s.served().ServeHTTP(rec, req)
		return rec
	}
	if rec := post("/api/cron/abc/run", []byte(" {\"alert\":\"disk full\"}\n"), true); rec.Code != http.StatusAccepted ||
		!strings.Contains(rec.Body.String(), `"queued":true`) || !strings.Contains(rec.Body.String(), `"name":"alerts"`) {
		t.Fatalf("webhook with the key: %d %s", rec.Code, rec.Body)
	}
	if rec := post("/api/cron/abc/run", nil, true); rec.Code != http.StatusAccepted {
		t.Fatalf("webhook with no body: %d %s", rec.Code, rec.Body)
	}
	if want := []string{`abc|{"alert":"disk full"}`, "abc|"}; !slices.Equal(fc.trigCalls, want) {
		t.Fatalf("Trigger calls = %q, want %q", fc.trigCalls, want)
	}
	for _, c := range []struct {
		name, path string
		body       []byte
		key        bool
		code       int
	}{
		{"no key", "/api/cron/abc/run", []byte("x"), false, http.StatusUnauthorized},
		{"unknown job", "/api/cron/nope/run", []byte("x"), true, http.StatusNotFound},
		{"not text", "/api/cron/abc/run", []byte{0xff, 0xfe}, true, http.StatusBadRequest},
		{"a NUL", "/api/cron/abc/run", []byte("a\x00b"), true, http.StatusBadRequest},
		{"too large", "/api/cron/abc/run", bytes.Repeat([]byte("a"), maxWebhookPayload+1), true, http.StatusRequestEntityTooLarge},
	} {
		if rec := post(c.path, c.body, c.key); rec.Code != c.code {
			t.Errorf("%s: %d, want %d (%s)", c.name, rec.Code, c.code, rec.Body)
		}
	}
	if len(fc.trigCalls) != 2 {
		t.Errorf("a refused request still reached the job: %q", fc.trigCalls)
	}
	fc.set(func() { fc.trigErr = errors.New("this job runs commands") })
	if rec := post("/api/cron/abc/run", []byte("x"), true); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "runs commands") {
		t.Errorf("a job that refuses the payload: %d %s", rec.Code, rec.Body)
	}
	fc.set(func() { fc.trigErr = ErrWebhookBusy })
	if rec := post("/api/cron/abc/run", nil, true); rec.Code != http.StatusTooManyRequests {
		t.Errorf("a call while the job's webhook run waits: %d %s", rec.Code, rec.Body)
	}
}
