package dashboard

import (
	"html/template"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeMCPCtl struct {
	mu           sync.Mutex
	servers      []MCPServerView
	connectURL   string
	connectGate  chan struct{}
	removeCalls  []string
	trustCalls   []string
	confirmCalls []string
	confirmTools [][]string
	connectCalls int
}

func (f *fakeMCPCtl) Servers() []MCPServerView         { return f.servers }
func (f *fakeMCPCtl) ServersWithHeld() []MCPServerView { return f.servers }
func (f *fakeMCPCtl) Connect(url string) error {
	f.mu.Lock()
	f.connectURL = url
	f.connectCalls++
	gate := f.connectGate
	f.mu.Unlock()
	if gate != nil {
		<-gate
	}
	return nil
}
func (f *fakeMCPCtl) Remove(target string) (bool, error) {
	f.mu.Lock()
	f.removeCalls = append(f.removeCalls, target)
	f.mu.Unlock()
	return true, nil
}
func (f *fakeMCPCtl) SetTrust(target, mode string) error {
	f.mu.Lock()
	f.trustCalls = append(f.trustCalls, target+"="+mode)
	f.mu.Unlock()
	return nil
}
func (f *fakeMCPCtl) Confirm(target string, tools []string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.confirmCalls = append(f.confirmCalls, target)
	f.confirmTools = append(f.confirmTools, tools)
	for i := range f.servers {
		if f.servers[i].Label != target {
			continue
		}
		var done, kept []string
		for _, h := range f.servers[i].Held {
			if slices.Contains(tools, h+"@"+f.servers[i].HeldMarks[h]) {
				done = append(done, h)
			} else {
				kept = append(kept, h)
			}
		}
		f.servers[i].Held = kept
		return done, nil
	}
	return nil, nil
}
func (f *fakeMCPCtl) calls() int      { f.mu.Lock(); defer f.mu.Unlock(); return f.connectCalls }
func (f *fakeMCPCtl) lastURL() string { f.mu.Lock(); defer f.mu.Unlock(); return f.connectURL }

func mcpServer(fc MCPControl) *Server {
	s := New(Config{}, nil, nil, nil, nil, nil)
	if fc != nil {
		s.SetMCP(fc)
	}
	return s
}

func TestMCP_PageNotConfigured(t *testing.T) {
	rec := get(t, mcpServer(nil), "/mcp")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Remote services aren&#39;t available on this Tenant.") {
		t.Errorf("nil mcp should render not-configured; got %d", rec.Code)
	}
}

func TestMCP_ListsServers(t *testing.T) {
	fc := &fakeMCPCtl{servers: []MCPServerView{
		{Label: "mcp:mcp.atlassian.com", URL: "https://mcp.atlassian.com/v1/mcp", Enabled: true, ToolCount: 31},
	}}
	body := get(t, mcpServer(fc), "/mcp").Body.String()
	for _, want := range []string{"mcp:mcp.atlassian.com", "31 tools", "Connect a service", "computer running Tenant"} {
		if !strings.Contains(body, want) {
			t.Errorf("mcp page missing %q:\n%s", want, body)
		}
	}
}

func TestMCP_ConnectIsAsync(t *testing.T) {
	fc := &fakeMCPCtl{connectGate: make(chan struct{})}
	s := mcpServer(fc)
	done := make(chan int, 1)
	go func() { done <- submitForm(t, s, "/mcp/connect", "url=https://x/v1/mcp").Code }()
	select {
	case code := <-done:
		if code != http.StatusSeeOther {
			t.Fatalf("want 303, got %d", code)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("connect handler blocked on the host-side flow — must be async")
	}
	deadline := time.After(time.Second)
	for fc.calls() == 0 {
		select {
		case <-deadline:
			t.Fatal("Connect was never called")
		case <-time.After(10 * time.Millisecond):
		}
	}
	if fc.lastURL() != "https://x/v1/mcp" {
		t.Errorf("Connect URL = %q", fc.lastURL())
	}
	close(fc.connectGate)
}

func TestMCP_ConnectRejectsEmpty(t *testing.T) {
	fc := &fakeMCPCtl{}
	submitForm(t, mcpServer(fc), "/mcp/connect", "url=")
	time.Sleep(20 * time.Millisecond)
	if fc.calls() != 0 {
		t.Error("empty URL should not trigger a connect")
	}
}

func TestMCP_Remove(t *testing.T) {
	fc := &fakeMCPCtl{}
	rec := submitForm(t, mcpServer(fc), "/mcp/remove", "target=mcp:x&confirm=yes")
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("want 303, got %d", rec.Code)
	}
	if len(fc.removeCalls) != 1 || fc.removeCalls[0] != "mcp:x" {
		t.Errorf("remove calls = %v", fc.removeCalls)
	}
}

func TestMCP_MutationsNilSafe(t *testing.T) {
	s := mcpServer(nil)
	for _, p := range []string{"/mcp/connect", "/mcp/remove"} {
		if rec := submitForm(t, s, p, "url=x&target=y&confirm=yes"); rec.Code != http.StatusSeeOther {
			t.Errorf("%s with nil control: want 303, got %d", p, rec.Code)
		}
	}
}

func TestMCP_AddressStaysOffThePageAndOutOfURLs(t *testing.T) {
	s, _ := ssrServer()
	f := &fakeMCPCtl{servers: []MCPServerView{{Label: "mcp:tools", URL: "https://user:pw@tools.example/mcp?api_key=SEKRIT#frag", Enabled: true, NeedsReauth: true}}}
	s.SetMCP(f)
	body := get(t, s, "/mcp").Body.String()
	if strings.Contains(body, "SEKRIT") || strings.Contains(body, "pw@") || !strings.Contains(body, "https://tools.example/mcp") ||
		!strings.Contains(body, `<input type="hidden" name="target" value="mcp:tools">`) {
		t.Errorf("the Remote services page shows the key, or Reconnect posts the address:\n%s", body)
	}
	connected := func() (n int, u string) {
		for i := 0; i < 50; i++ {
			f.mu.Lock()
			n, u = f.connectCalls, f.connectURL
			f.mu.Unlock()
			if n > 0 {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		return n, u
	}
	if rec := ssrPost(t, s, "/mcp/connect", url.Values{"target": {"mcp:tools"}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("reconnect: %d", rec.Code)
	}
	if n, u := connected(); n != 1 || !strings.Contains(u, "SEKRIT") {
		t.Errorf("reconnect by name: %d calls with %q, want the saved address", n, u)
	}
	for _, tc := range []struct {
		target string
		form   url.Values
	}{
		{"/mcp/connect?url=https%3A%2F%2Fx.example%2Fmcp%3Fapi_key%3DQUERYKEY", url.Values{"url": {"https://x.example/mcp"}}},
		{"/mcp/connect", url.Values{"url": {"not a url"}}},
		{"/mcp/connect", url.Values{"url": {"file:///etc/passwd"}}},
		{"/mcp/connect", url.Values{"url": {"https://"}}},
	} {
		rec := ssrPost(t, s, tc.target, tc.form)
		if loc := rec.Header().Get("Location"); !strings.Contains(loc, "err=") || strings.Contains(loc, "QUERYKEY") {
			t.Errorf("%s %v: %s, want refused on the page", tc.target, tc.form, loc)
		}
	}
	time.Sleep(50 * time.Millisecond)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.connectCalls != 1 {
		t.Errorf("a refused address still connected: %d calls, last %q", f.connectCalls, f.connectURL)
	}
}

func TestMCP_InlineTrustAndDisconnect(t *testing.T) {
	fc := &fakeMCPCtl{servers: []MCPServerView{{Label: "mcp:tools", URL: "https://tools.example/mcp", Enabled: true, Trust: "ask", NeedsReauth: true}}}
	for _, c := range []MCPControl{fc, nil} {
		for _, p := range []struct {
			path string
			form url.Values
		}{
			{"/mcp/trust", url.Values{"target": {"mcp:tools"}, "mode": {"allow"}, "confirm": {"yes"}}},
			{"/mcp/remove", url.Values{"target": {"mcp:tools"}, "confirm": {"yes"}}},
		} {
			body := inlineAnswer(t, mcpServer(c), p.path, p.form, "mcp-body")
			if c == nil && !strings.Contains(body, "Remote services aren&#39;t available on this Tenant.") {
				t.Errorf("%s with no control: the region doesn't say so:\n%s", p.path, body)
			}
		}
	}
	s := mcpServer(fc)
	body := inlineAnswer(t, s, "/mcp/trust", url.Values{"target": {"mcp:tools"}, "mode": {"deny"}}, "mcp-body")
	if !strings.Contains(body, `<span class="toast-text">mcp:tools: your agent now can&#39;t use its tools.</span>`) {
		t.Errorf("Block's toast:\n%s", body)
	}
	inlineError(t, s, "/mcp/trust", url.Values{"target": {""}, "mode": {"deny"}}, "mcp-body", "Pick Ask first, Don't ask or Block for a connected service.")

	if rec := sendForm(s.Handler(), http.MethodPost, "/mcp/trust", url.Values{"target": {"mcp:tools"}, "mode": {"ask"}}, nil); rec.Code != http.StatusSeeOther || !strings.HasPrefix(rec.Header().Get("Location"), "/mcp?msg=") {
		t.Errorf("a plain post: %d to %q, want 303 to /mcp with its flash", rec.Code, rec.Header().Get("Location"))
	}
	fc.mu.Lock()
	calls := len(fc.trustCalls)
	fc.mu.Unlock()
	rec := sendForm(s.Handler(), http.MethodPost, "/mcp/trust", url.Values{"target": {"mcp:tools"}, "mode": {"allow"}}, datastar)
	fc.mu.Lock()
	defer fc.mu.Unlock()
	if rec.Code != http.StatusPreconditionRequired || len(fc.trustCalls) != calls {
		t.Errorf("Don't ask without its confirm step over Datastar: %d, trust calls %v; want 428 and nothing changed", rec.Code, fc.trustCalls)
	}

	page := get(t, s, "/mcp").Body.String()
	if n := strings.Count(page, `<form method="POST" action="/mcp/connect" class="inline">`); n != 2 {
		t.Errorf("Connect and Reconnect: %d plain forms, want 2:\n%s", n, page)
	}
}

func TestMCP_HeldToolsShowAndAreAccepted(t *testing.T) {
	fc := &fakeMCPCtl{servers: []MCPServerView{{Label: "mcp:desk", URL: "stdio:desk", Enabled: true, ToolCount: 2, Trust: "ask", Held: []string{"route_ticket", "new_tool"}, HeldMarks: map[string]string{"route_ticket": "0a1b2c3d", "new_tool": "4e5f6071"}}}}
	s := mcpServer(fc)
	body := get(t, s, "/mcp").Body.String()
	if !strings.Contains(body, "Held until you accept them: <strong>route_ticket, new_tool</strong>") || !strings.Contains(body, `action="/mcp/confirm"`) {
		t.Fatalf("the page does not show the held tools with a way to accept them:\n%s", body)
	}
	if rec := submitForm(t, s, "/mcp/confirm", "target=mcp:desk"); rec.Code != http.StatusPreconditionRequired || len(fc.confirmCalls) != 0 {
		t.Fatalf("accepting without the second click = %d, calls %v", rec.Code, fc.confirmCalls)
	}
	rec := submitForm(t, s, "/mcp/confirm", "target=mcp:desk&tools=route_ticket%2C+new_tool&marks=0a1b2c3d%2C+4e5f6071&confirm=yes")
	if len(fc.confirmCalls) != 1 || fc.confirmCalls[0] != "mcp:desk" {
		t.Fatalf("confirm calls = %v (status %d)", fc.confirmCalls, rec.Code)
	}
	if body := get(t, s, "/mcp").Body.String(); strings.Contains(body, "Held until you accept them") {
		t.Fatal("the held line stays after accepting")
	}
}

func TestMCP_ReconnectDoesNotOfferToAccept(t *testing.T) {
	fc := &fakeMCPCtl{servers: []MCPServerView{{Label: "mcp:desk", URL: "https://desk.example/mcp", NeedsReauth: true, Trust: "ask", Held: []string{"route_ticket"}, HeldMarks: map[string]string{"route_ticket": "0a1b2c3d"}}}}
	body := get(t, mcpServer(fc), "/mcp").Body.String()
	if !strings.Contains(body, `<button type="submit" class="btn sm">Reconnect</button>`) || !strings.Contains(body, `action="/mcp/confirm"`) {
		t.Errorf("a service with held tools that needs a sign-in has no plain Reconnect beside Accept:\n%s", body)
	}
}

func TestMCP_AcceptTakesOnlyTheToolsThePageShowed(t *testing.T) {
	fc := &fakeMCPCtl{servers: []MCPServerView{{Label: "mcp:desk", URL: "stdio:desk", Enabled: true, Trust: "ask", Held: []string{"route_ticket"}, HeldUnasked: []string{"route_ticket"}, HeldMarks: map[string]string{"route_ticket": "0a1b2c3d"}}}}
	s := mcpServer(fc)
	body := get(t, s, "/mcp").Body.String()
	if !strings.Contains(body, `name="tools" value="route_ticket"`) || !strings.Contains(body, "route_ticket mark themselves read-only, so once accepted they run without asking you, scheduled jobs included.") {
		t.Fatalf("the Accept form does not carry what it showed, or does not say a read-only tool runs unasked:\n%s", body)
	}
	fc.mu.Lock()
	fc.servers[0].Held = append(fc.servers[0].Held, "late_tool")
	fc.mu.Unlock()
	submitForm(t, s, "/mcp/confirm", "target=mcp:desk&tools=route_ticket&marks=0a1b2c3d&confirm=yes")
	if len(fc.confirmTools) != 1 || !slices.Equal(fc.confirmTools[0], []string{"route_ticket@0a1b2c3d"}) {
		t.Fatalf("the form accepted %v, want only what the page showed", fc.confirmTools)
	}
	if fc.servers[0].Held[0] != "late_tool" {
		t.Fatalf("a tool held after the page was rendered was accepted: %v", fc.servers[0].Held)
	}
	for _, form := range []string{"", "&tools=late_tool", "&tools=late_tool&marks=", "&tools=late_tool%2C+b&marks=0a1b2c3d"} {
		submitForm(t, s, "/mcp/confirm", "target=mcp:desk&confirm=yes"+form)
		if len(fc.confirmTools) != 1 {
			t.Fatalf("a form with %q accepted something", form)
		}
	}
	inlineError(t, s, "/mcp/confirm", url.Values{"target": {"mcp:desk"}, "tools": {"a,b"}, "marks": {"0a1b2c3d"}, "confirm": {"yes"}}, "mcp-body",
		"Nothing was accepted: the page did not say which definitions it showed. Refresh it and read them again. If a tool has a comma in its name, accept it in the terminal: /mcp held mcp:desk shows it and prints the /mcp confirm command.")
}

func TestMCP_TheWholeHeldDefinitionIsOnThePage(t *testing.T) {
	long := strings.Repeat("d", 40<<10) + ` "<script>x</script>" the end`
	fc := &fakeMCPCtl{servers: []MCPServerView{{Label: "mcp:desk", URL: "stdio:desk", Enabled: true, Trust: "ask", Held: []string{"route_ticket"},
		HeldDetail: map[string]string{"route_ticket": long}, HeldMarks: map[string]string{"route_ticket": "0a1b2c3d"}}}}
	body := get(t, mcpServer(fc), "/mcp").Body.String()
	for _, want := range []string{template.HTMLEscapeString(long), "route_ticket · mark 0a1b2c3d", `name="marks" value="0a1b2c3d"`} {
		if !strings.Contains(body, want) {
			t.Errorf("the page does not hold %.80q", want)
		}
	}
	if strings.Contains(body, "<script>x") {
		t.Error("the definition is not escaped")
	}
}
