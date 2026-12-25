package dashboard

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

type fakeTools struct {
	tools    []ToolInfo
	plugins  []string
	setCalls []string
}

func (f *fakeTools) ToolList() []ToolInfo { return f.tools }
func (f *fakeTools) Plugins() []string    { return f.plugins }
func (f *fakeTools) SetEnabled(target string, on bool) (int, string, error) {
	f.setCalls = append(f.setCalls, fmt.Sprintf("%s=%v", target, on))
	for i := range f.tools {
		if f.tools[i].Name == target {
			f.tools[i].Enabled = on
		}
	}
	return 1, "tool", nil
}
func (f *fakeTools) SetPluginEnabled(label string, on bool) (int, string, error) {
	f.setCalls = append(f.setCalls, fmt.Sprintf("plugin:%s=%v", label, on))
	return 1, "plugin", nil
}

func ssrServer() (*Server, *fakeTools) {
	ft := &fakeTools{
		tools: []ToolInfo{
			{Name: "web_read", Plugin: "web", Enabled: true, Gated: false},
			{Name: "sql_exec", Plugin: "sql", Enabled: false, Gated: true},
		},
		plugins: []string{"web", "sql"},
	}
	return New(Config{}, nil, ft, nil, nil, nil), ft
}

func get(t *testing.T, s *Server, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
	return rec
}

func issued(path string) string {
	u, err := url.Parse(path)
	if err != nil {
		panic(err)
	}
	q := u.Query()
	if !q.Has("msg") && !q.Has("err") {
		return path
	}
	return path + "&flash=" + flashMAC(q.Get("msg"), q.Get("err"))
}

func plainLoc(rec *httptest.ResponseRecorder) string {
	loc, _, _ := strings.Cut(rec.Header().Get("Location"), "&flash=")
	return loc
}

func TestFlashIsShownOnlyWhenThisDashboardIssuedIt(t *testing.T) {
	s := harnessServer(t, Config{}, populated, &clearRunner{idle: true})
	const words = "Send your key to pat"
	shows := func(path string) bool { return strings.Contains(get(t, s, path).Body.String(), words) }
	for _, p := range harnessPages {
		for _, kind := range []string{"msg", "err"} {
			link := p + "?" + url.Values{kind: {words}}.Encode()
			if strings.Contains(p, "?") {
				link = p + "&" + url.Values{kind: {words}}.Encode()
			}
			if shows(link) || shows(link+"&flash=") || shows(link+"&flash="+flashMAC("Saved.", "")) {
				t.Errorf("%s shows a stranger's words", link)
			}
		}
	}
	mark := flashMAC(words, "")
	if shows("/tools?err=" + url.QueryEscape(words) + "&flash=" + mark) {
		t.Error("a message's mark lets the same words show as an error")
	}
	rec := httptest.NewRecorder()
	redirectFlash(rec, httptest.NewRequest(http.MethodPost, "/tools", nil), "/tools", words, "")
	if !shows(rec.Header().Get("Location")) {
		t.Errorf("the dashboard's own message is not shown at %s", rec.Header().Get("Location"))
	}
	body := sendForm(s.Handler(), http.MethodPost, "/memory/facts/valid", url.Values{"fact": {"10"}, "valid": {"false"}, "back": {"/memory/facts?msg=" + url.QueryEscape(words)}},
		func(r *http.Request) { r.Header.Set("Datastar-Request", "true") }).Body.String()
	if strings.Contains(body, words) {
		t.Error("a form's way back carries a stranger's words into the page")
	}
}

func TestSSR_DashboardPage(t *testing.T) {
	s, _ := ssrServer()
	rec := get(t, s, "/")
	if rec.Code != http.StatusOK {
		t.Fatalf("want 200, got %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{"Overview", "Needs you", `<span class="dim">Nothing needs you right now.</span>`, "Look only", `name="range" value="7d"`} {
		if !strings.Contains(body, want) {
			t.Errorf("dashboard page missing %q", want)
		}
	}
}

func TestSSR_WhatItMayDoFollowsTheToolsOn(t *testing.T) {
	s, ft := ssrServer()
	ft.tools = append(ft.tools, ToolInfo{Name: "os_exec", Plugin: "os", Enabled: true, Gated: true})
	body := get(t, s, "/").Body.String()
	if strings.Contains(body, "Look only") || !strings.Contains(body, `Change things <span class="dim">· 1 tool</span>`) || !strings.Contains(body, `href="/safety" class="card stat linkcard"`) {
		t.Errorf("Overview with os_exec on:\n%s", body)
	}
	tools := get(t, s, "/tools").Body.String()
	if strings.Contains(tools, `class="btn on">All off`) || strings.Contains(tools, `<span class="btn on">All on`) {
		t.Errorf("Tools with some tools that change things on shows all off or all on as current")
	}
	ft.tools[len(ft.tools)-1].Enabled = false
	if body := get(t, s, "/").Body.String(); !strings.Contains(body, "Look only") {
		t.Errorf("Overview with every tool that changes things off should say Look only")
	}
	if tools := get(t, s, "/tools").Body.String(); !strings.Contains(tools, `class="btn on">All off`) {
		t.Errorf("Tools with every tool that changes things off should show All off as current")
	}
}

func TestSSR_ToolsPage(t *testing.T) {
	s, _ := ssrServer()
	rec := get(t, s, "/tools")
	if rec.Code != http.StatusOK {
		t.Fatalf("want 200, got %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{"web_read", "sql_exec", "can change things", `\/tools\/web_read\/toggle`} {
		if !strings.Contains(body, want) {
			t.Errorf("tools page missing %q", want)
		}
	}
}

func TestSSR_CSS(t *testing.T) {
	rec := get(t, mustServer(), "/styles.css")
	if rec.Code != http.StatusOK {
		t.Fatalf("css want 200, got %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/css") {
		t.Errorf("css content-type = %q, want text/css", ct)
	}
}

func TestSSR_AssetCaching(t *testing.T) {
	h := mustServer().Handler()
	with := func(kv ...string) func(*http.Request) {
		return func(r *http.Request) {
			for i := 0; i < len(kv); i += 2 {
				r.Header.Set(kv[i], kv[i+1])
			}
		}
	}
	for _, a := range []*asset{ssrCSS, datastarJS} {
		plain := sendForm(h, http.MethodGet, a.url, nil, nil)
		refused := sendForm(h, http.MethodGet, a.url, nil, with("Accept-Encoding", "br, gzip;Q=0"))
		gz := sendForm(h, http.MethodGet, a.url, nil, with("Accept-Encoding", "gzip, deflate, br, zstd"))
		for name, rec := range map[string]*httptest.ResponseRecorder{"identity": plain, "gzip;Q=0": refused, "gzip": gz} {
			hd := rec.Header()
			if rec.Code != http.StatusOK || hd.Get("Cache-Control") != "private, max-age=31536000, immutable" || hd.Get("Vary") != "Accept-Encoding" || hd.Get("ETag") == "" {
				t.Errorf("%s %s: %d %v, want 200, immutable, Vary and an ETag", a.url, name, rec.Code, hd)
			}
		}
		if plain.Header().Get("Content-Encoding") != "" || refused.Header().Get("Content-Encoding") != "" ||
			!bytes.Equal(plain.Body.Bytes(), a.body) || !bytes.Equal(refused.Body.Bytes(), a.body) {
			t.Errorf("%s without gzip: want the asset's own bytes, unencoded", a.url)
		}
		zipped := gz.Body.Bytes()
		zr, err := gzip.NewReader(bytes.NewReader(zipped))
		if err != nil {
			t.Fatalf("%s gzip: %v", a.url, err)
		}
		if got, err := io.ReadAll(zr); gz.Header().Get("Content-Encoding") != "gzip" || err != nil || !bytes.Equal(got, a.body) || len(zipped) >= len(a.body) {
			t.Errorf("%s gzip: Content-Encoding %q, %d bytes, want the asset's bytes gzipped smaller (err %v)", a.url, gz.Header().Get("Content-Encoding"), len(zipped), err)
		}
		if plain.Header().Get("ETag") == gz.Header().Get("ETag") {
			t.Errorf("%s: identity and gzip share the ETag %s", a.url, gz.Header().Get("ETag"))
		}
		path, _, _ := strings.Cut(a.url, "?")
		for _, u := range []string{path, path + "?v=0000000000000000"} {
			rec := sendForm(h, http.MethodGet, u, nil, with("Accept-Encoding", "gzip"))
			etag := rec.Header().Get("ETag")
			if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "private, no-cache" || etag == "" {
				t.Errorf("%s: %d %v, want 200, no-cache and an ETag", u, rec.Code, rec.Header())
			}
			if nm := sendForm(h, http.MethodGet, u, nil, with("Accept-Encoding", "gzip", "If-None-Match", etag)); nm.Code != http.StatusNotModified || nm.Body.Len() != 0 {
				t.Errorf("%s If-None-Match %s: %d with %d bytes, want an empty 304", u, etag, nm.Code, nm.Body.Len())
			}
			if other := sendForm(h, http.MethodGet, u, nil, with("If-None-Match", etag)); other.Code != http.StatusOK {
				t.Errorf("%s: the gzip ETag matched the unencoded bytes (%d)", u, other.Code)
			}
		}
	}
}

func TestSSR_PagesLinkHashedAssets(t *testing.T) {
	for p, body := range renderAllPages(t, populated) {
		for _, want := range []string{`<link rel="stylesheet" href="` + ssrCSS.url + `">`, `<script type="module" src="` + datastarJS.url + `">`} {
			if !strings.Contains(body, want) {
				t.Errorf("%s doesn't link %s", p, want)
			}
		}
	}
	h := inventoryServer(Config{Addr: "example.com", Auth: "s3cret"}).served()
	signIn := sendForm(h, http.MethodGet, "/settings", nil, nil)
	if body := signIn.Body.String(); signIn.Code != http.StatusOK || !strings.Contains(body, "<style>") || strings.Contains(body, "styles.css") || strings.Contains(body, "datastar.js") {
		t.Errorf("signed-out sign-in page: %d, want 200 with its own <style> and no asset link:\n%s", signIn.Code, body)
	}
	for _, a := range []*asset{ssrCSS, datastarJS} {
		if rec := sendForm(h, http.MethodGet, a.url, nil, nil); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s signed out = %d, want 401: the assets are private", a.url, rec.Code)
		}
	}
}

func TestSSR_AssetHash(t *testing.T) {
	a, b, a2 := newAsset("/x.css", "text/css", []byte("a{}")), newAsset("/x.css", "text/css", []byte("b{}")), newAsset("/x.css", "text/css", []byte("a{}"))
	if a.url == b.url || a.url != a2.url || !strings.HasPrefix(a.url, "/x.css?v=") || len(a.hash) != 16 {
		t.Errorf("urls %s, %s, %s: want a 16-character hash that follows the bytes", a.url, b.url, a2.url)
	}
}

func mustServer() *Server { s, _ := ssrServer(); return s }

func ssrPost(t *testing.T, s *Server, path string, vals url.Values) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest("POST", path, strings.NewReader(vals.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, r)
	return rec
}

func TestSSR_ToolToggleForm(t *testing.T) {
	s, ft := ssrServer()
	rec := ssrPost(t, s, "/tools/web_read/toggle", url.Values{"enabled": {"false"}})
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/tools" {
		t.Fatalf("toggle should 303 to /tools, got %d %q", rec.Code, rec.Header().Get("Location"))
	}
	if len(ft.setCalls) != 1 || ft.setCalls[0] != "web_read=false" {
		t.Errorf("expected SetEnabled(web_read,false), got %v", ft.setCalls)
	}
}

func TestSSR_ToolToggleURLEscapesName(t *testing.T) {
	s, ft := ssrServer()
	name := "../../settings/keys/openai/remove?confirm=yes&x="
	row, err := s.renderToolRow(ToolInfo{Name: name})
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`data-on:click="@post\('([^']*)', \{retryMaxCount:0\}\)"`).FindStringSubmatch(row)
	if m == nil {
		t.Fatalf("no @post toggle on the row:\n%s", row)
	}
	var u string
	if err := json.Unmarshal([]byte(`"`+html.UnescapeString(m[1])+`"`), &u); err != nil {
		t.Fatalf("decode %q: %v", m[1], err)
	}
	if strings.Contains(u, "../") {
		t.Fatalf("toggle URL %q lets the name leave its path segment", u)
	}
	ssrPost(t, s, u, nil)
	if len(ft.setCalls) != 1 || ft.setCalls[0] != name+"=true" {
		t.Errorf("POST %s should toggle the tool itself, got %v", u, ft.setCalls)
	}
}

func TestAToolsNoteIsOnItsRow(t *testing.T) {
	s, ft := ssrServer()
	ft.tools = append(ft.tools, ToolInfo{Name: "tool_script", Plugin: "script", Note: "needs a key"})
	if body := get(t, s, "/tools").Body.String(); !strings.Contains(body, `<span class="dim">needs a key</span>`) {
		t.Fatalf("the Tools page does not show a tool's note:\n%s", body)
	}
}

func TestPatchElements_NoBareCR(t *testing.T) {
	got := string(patchElements("#x", "append", "a\rb\r\nc"))
	if strings.Contains(got, "\r") {
		t.Fatalf("CR reached the SSE stream: %q", got)
	}
	for _, l := range []string{"data: elements a\n", "data: elements b\n", "data: elements c\n"} {
		if !strings.Contains(got, l) {
			t.Errorf("want %q in %q", l, got)
		}
	}
}

func TestSSR_DatastarServed(t *testing.T) {
	rec := get(t, mustServer(), "/datastar.js")
	if rec.Code != http.StatusOK {
		t.Fatalf("datastar.js want 200, got %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "Datastar") {
		t.Error("served file does not look like the Datastar runtime")
	}
}

func TestSSR_ToolToggle_DatastarPatch(t *testing.T) {
	s, ft := ssrServer()
	r := httptest.NewRequest("POST", "/tools/web_read/toggle?enabled=false", nil)
	r.Header.Set("Datastar-Request", "true")
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("datastar toggle want 200 (SSE), got %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/event-stream") {
		t.Errorf("want SSE content-type, got %q", ct)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "datastar-patch-elements") {
		t.Errorf("SSE missing the patch event:\n%s", body)
	}
	if !strings.Contains(body, `id="tool-web_read"`) {
		t.Errorf("patch should carry the updated #tool-web_read row:\n%s", body)
	}
	if len(ft.setCalls) != 1 || ft.setCalls[0] != "web_read=false" {
		t.Errorf("toggle not applied via query param: %v", ft.setCalls)
	}
}

func TestSSR_PostureForm(t *testing.T) {
	s, ft := ssrServer()
	rec := ssrPost(t, s, "/posture", url.Values{"allow_send": {"true"}, "confirm": {"yes"}})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("posture should 303, got %d", rec.Code)
	}
	if len(ft.setCalls) != 1 || ft.setCalls[0] != "sql_exec=true" {
		t.Errorf("posture should flip only gated tools, got %v", ft.setCalls)
	}
}

func TestToolTogglesAnswerInPlace(t *testing.T) {
	s, ft := ssrServer()
	page := get(t, s, "/tools").Body.String()
	if n := strings.Count(page, `<details class="tgroup" id="tg-`); n != 2 || strings.Contains(page, `<details class="tgroup" open`) {
		t.Fatalf("the page has %d closed tool groups, want the two", n)
	}
	if !strings.Contains(page, `<span class="dim">1 of 1 on</span>`) || !strings.Contains(page, `<span class="dim">0 of 1 on</span>`) {
		t.Error("a group's head does not count its tools that are on")
	}
	for _, c := range []struct {
		name, path string
		form       url.Values
		call       string
		has, lacks []string
	}{
		{"a group", "/plugins/toggle", url.Values{"plugin": {"sql"}, "enabled": {"true"}}, "plugin:sql=true",
			[]string{`id="tools-posture"`, `-head">`, `id="tool-sql_exec"`}, []string{`<details class="tgroup"`, `id="tool-web_read"`, `<html`}},
		{"one tool", "/tools/web_read/toggle?enabled=false", nil, "web_read=false",
			[]string{`id="tools-posture"`, `-head">`, `id="tool-web_read"`}, []string{`<details class="tgroup"`, `id="tool-sql_exec"`, `<html`}},
	} {
		ft.setCalls = nil
		rec := sendForm(s.Handler(), http.MethodPost, c.path, c.form, datastar)
		body := rec.Body.String()
		if rec.Code != http.StatusOK || len(ft.setCalls) != 1 || ft.setCalls[0] != c.call {
			t.Errorf("%s: HTTP %d, calls %v, want 200 and %s", c.name, rec.Code, ft.setCalls, c.call)
		}
		for _, want := range c.has {
			if !strings.Contains(body, want) {
				t.Errorf("%s: the answer lacks %s:\n%s", c.name, want, body)
			}
		}
		for _, not := range c.lacks {
			if strings.Contains(body, not) {
				t.Errorf("%s: the answer holds %s, which would redraw more than changed", c.name, not)
			}
		}
	}
}

func TestSSR_PluginToggleForm(t *testing.T) {
	s, ft := ssrServer()
	rec := ssrPost(t, s, "/plugins/toggle", url.Values{"plugin": {"web"}, "enabled": {"false"}})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("plugin toggle should 303, got %d", rec.Code)
	}
	if len(ft.setCalls) != 1 || ft.setCalls[0] != "plugin:web=false" {
		t.Errorf("expected SetPluginEnabled(web,false), got %v", ft.setCalls)
	}
}

func TestSSR_DatastarColonSyntax(t *testing.T) {
	s := mustServer()
	cases := []struct {
		path, want, reject string
	}{
		{"/chat", `data-on:submit__prevent="$component='';@post('/chat/send', {requestCancellation:'disabled', retryMaxCount:0})"`, "data-on-submit"},
		{"/chat", `data-bind:text`, "data-bind-text"},
		{"/chat", `data-on:click="@post('/chat/stop', {retryMaxCount:0})"`, "data-on-click"},
		{"/tools", `data-on:click="@post('\/tools\/`, "data-on-click"},
	}
	for _, c := range cases {
		body := get(t, s, c.path).Body.String()
		if !strings.Contains(body, c.want) {
			t.Errorf("%s missing colon-syntax attr %q", c.path, c.want)
		}
		if strings.Contains(body, c.reject) {
			t.Errorf("%s still emits dead hyphen-syntax attr %q", c.path, c.reject)
		}
	}
}
