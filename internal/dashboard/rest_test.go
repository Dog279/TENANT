package dashboard

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"tenant/internal/agent"
	"tenant/internal/logs"
	"tenant/internal/orchestra"
)

type restSetCall struct {
	target string
	on     bool
}

type restFakeTools struct {
	tools   []ToolInfo
	plugins []string

	setRet      int
	setScope    string
	setErr      error
	pluginRet   int
	pluginScope string
	pluginErr   error

	setErrFor map[string]error

	setCalls    []restSetCall
	pluginCalls []restSetCall
}

func (f *restFakeTools) ToolList() []ToolInfo { return f.tools }
func (f *restFakeTools) Plugins() []string    { return f.plugins }

func (f *restFakeTools) SetEnabled(target string, on bool) (int, string, error) {
	f.setCalls = append(f.setCalls, restSetCall{target, on})
	if err, ok := f.setErrFor[target]; ok {
		return 0, "", err
	}
	return f.setRet, f.setScope, f.setErr
}

func (f *restFakeTools) SetPluginEnabled(label string, on bool) (int, string, error) {
	f.pluginCalls = append(f.pluginCalls, restSetCall{label, on})
	return f.pluginRet, f.pluginScope, f.pluginErr
}

func newRESTServer(f *restFakeTools) *Server {
	return New(Config{}, nil, f, nil, agent.NewBroker(0), nil)
}

func TestRESTTools(t *testing.T) {
	f := &restFakeTools{
		tools: []ToolInfo{
			{Name: "web.search", Plugin: "web", Enabled: true, Gated: true},
			{Name: "gmail.send", Plugin: "gmail", Enabled: true},
			{Name: "calendar.read", Plugin: "cal", Enabled: true, Note: "needs a key"},
		},
		plugins: []string{"web", "gmail", "cal"},
	}
	s := newRESTServer(f)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/tools", nil)
	s.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Fatalf("content-type = %q", ct)
	}

	var got []restToolView
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("len = %d, want 3: %+v", len(got), got)
	}

	want := map[string]bool{
		"web.search":    true,
		"gmail.send":    false,
		"calendar.read": false,
	}
	for _, v := range got {
		if exp, ok := want[v.Name]; !ok {
			t.Fatalf("unexpected tool %q", v.Name)
		} else if v.Destructive != exp {
			t.Errorf("%s destructive = %v, want %v", v.Name, v.Destructive, exp)
		}
	}
	if got[2].Note != "needs a key" || strings.Count(rec.Body.String(), `"note"`) != 1 {
		t.Errorf("the one note is not in the reply: %s", rec.Body.String())
	}
	if got[0].Plugin != "web" || !got[0].Enabled {
		t.Errorf("tool[0] = %+v, want plugin=web enabled=true", got[0])
	}
}

func TestRESTSetTool(t *testing.T) {
	f := &restFakeTools{setRet: 3, setScope: "plugin:gmail"}
	s := newRESTServer(f)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/tools/gmail.send",
		strings.NewReader(`{"enabled":true}`))
	s.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %q)", rec.Code, rec.Body.String())
	}
	if len(f.setCalls) != 1 {
		t.Fatalf("SetEnabled called %d times, want 1", len(f.setCalls))
	}
	if c := f.setCalls[0]; c.target != "gmail.send" || c.on != true {
		t.Fatalf("SetEnabled called with %+v, want {gmail.send true}", c)
	}

	var resp restToggleResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Changed != 3 || resp.Scope != "plugin:gmail" {
		t.Fatalf("resp = %+v, want {3 plugin:gmail}", resp)
	}
}

func TestRESTSetToolDisable(t *testing.T) {
	f := &restFakeTools{setRet: 1, setScope: "tool"}
	s := newRESTServer(f)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/tools/fs.delete_file",
		strings.NewReader(`{"enabled":false}`))
	s.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if len(f.setCalls) != 1 || f.setCalls[0].on != false || f.setCalls[0].target != "fs.delete_file" {
		t.Fatalf("calls = %+v, want one {fs.delete_file false}", f.setCalls)
	}
}

func TestRESTSetToolBadJSON(t *testing.T) {
	f := &restFakeTools{}
	s := newRESTServer(f)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/tools/gmail.send",
		strings.NewReader(`{"enabled":`))
	s.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	if len(f.setCalls) != 0 {
		t.Fatalf("SetEnabled was called %d times on bad body, want 0", len(f.setCalls))
	}
}

func TestRESTSetToolError(t *testing.T) {
	f := &restFakeTools{setErr: errRestUnknownTool}
	s := newRESTServer(f)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/tools/nope",
		strings.NewReader(`{"enabled":true}`))
	s.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	var env map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if env["error"] == "" {
		t.Fatalf("expected error envelope, got %v", env)
	}
}

func TestRESTSetPlugin(t *testing.T) {
	f := &restFakeTools{pluginRet: 5, pluginScope: "plugin"}
	s := newRESTServer(f)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/plugins/gmail",
		strings.NewReader(`{"enabled":false}`))
	s.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %q)", rec.Code, rec.Body.String())
	}
	if len(f.pluginCalls) != 1 {
		t.Fatalf("SetPluginEnabled called %d times, want 1", len(f.pluginCalls))
	}
	if c := f.pluginCalls[0]; c.target != "gmail" || c.on != false {
		t.Fatalf("SetPluginEnabled called with %+v, want {gmail false}", c)
	}

	var resp restToggleResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Changed != 5 || resp.Scope != "plugin" {
		t.Fatalf("resp = %+v, want {5 plugin}", resp)
	}
}

func TestRESTStatus(t *testing.T) {
	f := &restFakeTools{
		tools: []ToolInfo{
			{Name: "a", Enabled: true},
			{Name: "b", Enabled: false},
			{Name: "c", Enabled: true},
		},
		plugins: []string{"gmail", "fs"},
	}
	s := newRESTServer(f)
	l := logs.NewMemory(10)
	s.SetLogs(l)
	budget := orchestra.BudgetStatus{RunID: 3, Active: true, AgentsStarted: 2}
	logEvent(l, agent.Event{Kind: agent.EventTeamBudget, Text: budget.String(), TeamBudget: &budget})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/status", nil)
	s.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var st restStatus
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if st.Status != "ok" {
		t.Errorf("status = %q, want ok", st.Status)
	}
	if st.ToolsTotal != 3 || st.ToolsEnabled != 2 {
		t.Errorf("counts = enabled %d / total %d, want 2 / 3", st.ToolsEnabled, st.ToolsTotal)
	}
	if strings.Join(st.Plugins, ",") != "gmail,fs" {
		t.Errorf("plugins = %v, want [gmail fs]", st.Plugins)
	}
	if st.TeamBudget == nil || st.TeamBudget.RunID != 3 || st.TeamBudget.AgentsStarted != 2 {
		t.Errorf("team budget missing from status: %+v", st.TeamBudget)
	}
}

func TestRESTGetPosture(t *testing.T) {
	cases := []struct {
		name  string
		tools []ToolInfo
		want  bool
	}{
		{
			name: "all gated enabled -> allow_send",
			tools: []ToolInfo{
				{Name: "gmail.send", Plugin: "gmail", Enabled: true, Gated: true},
				{Name: "fs.delete", Plugin: "fs", Enabled: true, Gated: true},
				{Name: "web.search", Plugin: "web", Enabled: false},
			},
			want: true,
		},
		{
			name: "one gated disabled -> read-only",
			tools: []ToolInfo{
				{Name: "gmail.send", Plugin: "gmail", Enabled: true, Gated: true},
				{Name: "fs.delete", Plugin: "fs", Enabled: false, Gated: true},
				{Name: "web.search", Plugin: "web", Enabled: true},
			},
			want: false,
		},
		{
			name: "no gated tools -> read-only",
			tools: []ToolInfo{
				{Name: "web.search", Plugin: "web", Enabled: true},
			},
			want: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newRESTServer(&restFakeTools{tools: tc.tools})

			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/api/posture", nil)
			s.Handler().ServeHTTP(rec, req)

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200 (body %q)", rec.Code, rec.Body.String())
			}
			var resp restPostureResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatalf("decode: %v", err)
			}
			if resp.AllowSend != tc.want {
				t.Errorf("allow_send = %v, want %v", resp.AllowSend, tc.want)
			}
		})
	}
}

func TestRESTSetPosture(t *testing.T) {
	f := &restFakeTools{
		tools: []ToolInfo{
			{Name: "gmail.send", Plugin: "gmail", Enabled: true, Gated: true},
			{Name: "fs.delete", Plugin: "fs", Enabled: true, Gated: true},
			{Name: "web.search", Plugin: "web", Enabled: true},
			{Name: "calendar.read", Plugin: "cal", Enabled: true},
		},
	}
	s := newRESTServer(f)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/posture",
		strings.NewReader(`{"allow_send":false}`))
	s.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %q)", rec.Code, rec.Body.String())
	}

	if len(f.setCalls) != 2 {
		t.Fatalf("SetEnabled called %d times, want 2 (gated only): %+v", len(f.setCalls), f.setCalls)
	}
	gotTargets := map[string]bool{}
	for _, c := range f.setCalls {
		gotTargets[c.target] = true
		if c.on != false {
			t.Errorf("SetEnabled(%q) on = %v, want false", c.target, c.on)
		}
	}
	if !gotTargets["gmail.send"] || !gotTargets["fs.delete"] {
		t.Errorf("toggled targets = %v, want gmail.send + fs.delete", gotTargets)
	}
	if gotTargets["web.search"] || gotTargets["calendar.read"] {
		t.Errorf("non-gated tool was toggled: %v", gotTargets)
	}

	var resp restPostureResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.AllowSend != false || resp.Changed != 2 || resp.Skipped != 0 {
		t.Errorf("resp = %+v, want {allow_send:false changed:2 skipped:0}", resp)
	}
}

func TestRESTSetPostureBestEffort(t *testing.T) {
	f := &restFakeTools{
		tools: []ToolInfo{
			{Name: "gmail.send", Plugin: "gmail", Enabled: false, Gated: true},
			{Name: "slack.post", Plugin: "slack", Enabled: false, Gated: true},
			{Name: "fs.delete", Plugin: "fs", Enabled: false, Gated: true},
			{Name: "web.search", Plugin: "web", Enabled: true},
		},
		setErrFor: map[string]error{"slack.post": errRestUnknownTool},
	}
	s := newRESTServer(f)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/posture",
		strings.NewReader(`{"allow_send":true}`))
	s.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %q)", rec.Code, rec.Body.String())
	}
	if len(f.setCalls) != 3 {
		t.Fatalf("SetEnabled called %d times, want 3 (gated only): %+v", len(f.setCalls), f.setCalls)
	}

	var resp restPostureResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.AllowSend != true || resp.Changed != 2 || resp.Skipped != 1 {
		t.Errorf("resp = %+v, want {allow_send:true changed:2 skipped:1}", resp)
	}
}

func TestRESTSetPostureBadJSON(t *testing.T) {
	f := &restFakeTools{
		tools: []ToolInfo{{Name: "gmail.send", Plugin: "gmail", Enabled: true, Gated: true}},
	}
	s := newRESTServer(f)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/posture",
		strings.NewReader(`{"allow_send":`))
	s.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	if len(f.setCalls) != 0 {
		t.Fatalf("SetEnabled called %d times on bad body, want 0", len(f.setCalls))
	}
}

var errRestUnknownTool = restErr("unknown tool")

type restErr string

func (e restErr) Error() string { return string(e) }
