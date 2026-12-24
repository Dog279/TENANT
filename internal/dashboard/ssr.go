package dashboard

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"hash/fnv"
	"html/template"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"
)

//go:embed templates
var ssrFS embed.FS

func embedAsset(path string) []byte {
	b, err := ssrFS.ReadFile(path)
	if err != nil {
		panic("dashboard: embedded " + path + " missing: " + err.Error())
	}
	return b
}

var (
	ssrCSS     = newAsset("/styles.css", "text/css; charset=utf-8", embedAsset("templates/styles.css"))
	waCSS      = newAsset("/wa.css", "text/css; charset=utf-8", embedAsset("templates/wa.css"))
	themeJS    = newAsset("/theme.js", "text/javascript; charset=utf-8", embedAsset("templates/theme.js"))
	datastarJS = newAsset("/datastar.js", "text/javascript; charset=utf-8", embedAsset("templates/datastar.js"))
)

var assetFuncs = template.FuncMap{
	"stylesURL":   func() string { return ssrCSS.url },
	"waURL":       func() string { return waCSS.url },
	"themeURL":    func() string { return themeJS.url },
	"datastarURL": func() string { return datastarJS.url },
}

type asset struct {
	ctype, hash, url string
	body, gz         []byte
}

func newAsset(path, ctype string, body []byte) *asset {
	sum := sha256.Sum256(body)
	hash := hex.EncodeToString(sum[:8])
	var gz bytes.Buffer
	zw, _ := gzip.NewWriterLevel(&gz, gzip.BestCompression)
	_, _ = zw.Write(body)
	_ = zw.Close()
	return &asset{ctype: ctype, hash: hash, url: path + "?v=" + hash, body: body, gz: gz.Bytes()}
}

func (a *asset) serve(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Content-Type", a.ctype)
	h.Set("Vary", "Accept-Encoding")
	if r.URL.Query().Get("v") == a.hash {
		h.Set("Cache-Control", "private, max-age=31536000, immutable")
	} else {
		h.Set("Cache-Control", "private, no-cache")
	}
	body, etag := a.body, `"`+a.hash+`"`
	if acceptsGzip(r.Header.Get("Accept-Encoding")) {
		body, etag = a.gz, `"`+a.hash+`-gz"`
		h.Set("Content-Encoding", "gzip")
	}
	h.Set("ETag", etag)
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(body))
}

func acceptsGzip(ae string) bool {
	for part := range strings.SplitSeq(ae, ",") {
		name, params, _ := strings.Cut(part, ";")
		if !strings.EqualFold(strings.TrimSpace(name), "gzip") {
			continue
		}
		q, ok := strings.CutPrefix(strings.ToLower(strings.TrimSpace(params)), "q=")
		if !ok {
			return true
		}
		v, err := strconv.ParseFloat(q, 64)
		return err == nil && v > 0
	}
	return false
}

type ssrTemplates struct {
	dashboard     *template.Template
	tools         *template.Template
	chat          *template.Template
	toolRow       *template.Template
	memory        *template.Template
	memSoul       *template.Template
	memFacts      *template.Template
	memRemoved    *template.Template
	memTemporal   *template.Template
	memProvenance *template.Template
	memFact       *template.Template
	cron          *template.Template
	keys          *template.Template
	eval          *template.Template
	skills        *template.Template
	models        *template.Template
	mcp           *template.Template
	integrations  *template.Template
	access        *template.Template
	ui            *template.Template
	safety        *template.Template
	approvalQ     *template.Template
	agents        *template.Template
	research      *template.Template
	researchRun   *template.Template
	researchParts *template.Template
	fleet         *template.Template
	update        *template.Template
}

func parseSSR() *ssrTemplates {
	must := func(files ...string) *template.Template {
		return template.Must(template.New(path.Base(files[0])).Funcs(uiFuncs).Funcs(assetFuncs).ParseFS(ssrFS, append(files, "templates/ui.html")...))
	}
	return &ssrTemplates{
		dashboard:     must("templates/layout.html", "templates/dashboard.html"),
		tools:         must("templates/layout.html", "templates/tools.html", "templates/toolrow.html"),
		chat:          must("templates/layout.html", "templates/chat.html"),
		toolRow:       must("templates/toolrow.html"),
		memory:        must("templates/layout.html", "templates/memnav.html", "templates/memory.html"),
		memSoul:       must("templates/layout.html", "templates/memnav.html", "templates/memory_soul.html"),
		memFacts:      must("templates/layout.html", "templates/memnav.html", "templates/memory_facts.html"),
		memRemoved:    must("templates/layout.html", "templates/memnav.html", "templates/memory_removed.html"),
		memTemporal:   must("templates/layout.html", "templates/memnav.html", "templates/memory_temporal.html"),
		memProvenance: must("templates/layout.html", "templates/memnav.html", "templates/memory_provenance.html"),
		memFact:       must("templates/layout.html", "templates/memnav.html", "templates/memory_fact.html"),
		cron:          must("templates/layout.html", "templates/cron.html"),
		keys:          must("templates/layout.html", "templates/keys.html"),
		eval:          must("templates/layout.html", "templates/eval.html"),
		skills:        must("templates/layout.html", "templates/skills.html"),
		models:        must("templates/layout.html", "templates/models.html"),
		mcp:           must("templates/layout.html", "templates/mcp.html"),
		integrations:  must("templates/layout.html", "templates/integrations.html"),
		access:        must("templates/layout.html", "templates/access.html"),
		ui:            template.Must(template.New("ui.html").Funcs(uiFuncs).ParseFS(ssrFS, "templates/ui.html")),
		safety:        must("templates/layout.html", "templates/safety.html", "templates/approvalq.html"),
		approvalQ:     must("templates/approvalq.html"),
		agents:        must("templates/layout.html", "templates/agents.html"),
		research:      must("templates/layout.html", "templates/research.html", "templates/research_parts.html"),
		researchRun:   must("templates/layout.html", "templates/research_run.html", "templates/research_parts.html"),
		researchParts: must("templates/research_parts.html"),
		fleet:         must("templates/layout.html", "templates/fleet.html", "templates/fleet_step.html"),
		update:        must("templates/layout.html", "templates/update.html", "templates/fleet_step.html"),
	}
}

func (s *Server) mountSSR(mux *http.ServeMux) {
	mux.HandleFunc("GET /styles.css", ssrCSS.serve)
	mux.HandleFunc("GET /wa.css", waCSS.serve)
	mux.HandleFunc("GET /theme.js", themeJS.serve)
	mux.HandleFunc("GET /datastar.js", datastarJS.serve)
	mux.HandleFunc("GET /{$}", s.handleDashboardPage)
	mux.HandleFunc("GET /tools", s.handleToolsPage)
	mux.HandleFunc("GET /activity", s.handleActivityMoved)
	mux.HandleFunc("GET /chat", s.handleChatPage)
	mux.HandleFunc("GET /ui/status", s.handleUIStatus)

	mux.HandleFunc("GET /events", s.handleEventsSSE)

	mux.HandleFunc("GET /memory", s.handleMemoryPage)
	mux.HandleFunc("GET /memory/soul", s.handleMemorySoulPage)
	mux.HandleFunc("GET /memory/facts", s.handleMemoryFactsPage)
	mux.HandleFunc("GET /memory/facts/removed", s.handleMemoryRemovedPage)
	mux.HandleFunc("GET /memory/facts/temporal", s.handleMemoryTemporalPage)
	mux.HandleFunc("GET /memory/provenance", s.handleMemoryProvenancePage)
	mux.HandleFunc("GET /memory/facts/{id}", s.handleMemoryFactPage)

	mux.HandleFunc("POST /tools/{name}/toggle", s.handleToolToggleForm)
	mux.HandleFunc("POST /plugins/toggle", s.handlePluginToggleForm)
	mux.HandleFunc("POST /posture", needConfirm(confirmUnless("allow_send", "", "false"), s.handlePostureForm))
	mux.HandleFunc("POST /tools/rules/add", needConfirm(confirmUnless("mode", "ask", "deny"), s.handleRuleAddForm))
	mux.HandleFunc("POST /tools/rules/remove", needConfirm(func(r *http.Request) bool {
		return s.ruleMode(strings.TrimSpace(r.FormValue("pattern"))) != "allow"
	}, s.handleRuleRemoveForm))
	mux.HandleFunc("POST /chat/send", s.handleChatSend)
	mux.HandleFunc("POST /chat/interject", s.handleChatInterject)
	mux.HandleFunc("POST /chat/stop", s.handleChatStop)
	mux.HandleFunc("POST /chat/clear", needConfirm(nil, s.handleChatClear))
	mux.HandleFunc("POST /chat/compact", s.handleChatCompact)
	mux.HandleFunc("POST /chat/sessions/open", s.handleChatSessionOpen)
	mux.HandleFunc("POST /chat/sessions/rename", s.handleChatSessionRename)

	mux.HandleFunc("POST /memory/soul/edit", s.handleMemorySoulEditForm)
	mux.HandleFunc("POST /memory/facts/resolve", s.handleMemoryResolveForm)
	mux.HandleFunc("POST /memory/facts/delete", s.handleMemoryFactDeleteForm)
	mux.HandleFunc("POST /memory/facts/restore", s.handleMemoryFactRestoreForm)
	mux.HandleFunc("POST /memory/facts/removal", s.handleMemoryFactRemovalForm)
	mux.HandleFunc("POST /memory/facts/{id}/edit", s.handleMemoryFactEditForm)
	mux.HandleFunc("POST /memory/facts/valid", s.handleMemoryFactValidForm)
	mux.HandleFunc("POST /memory/facts/{id}/restore-version", s.handleMemoryFactRestoreVersionForm)
}

func (s *Server) renderToolRow(t ToolInfo) (string, error) {
	var buf bytes.Buffer
	if err := s.tmpl.toolRow.ExecuteTemplate(&buf, "toolrow", t); err != nil {
		return "", err
	}
	return buf.String(), nil
}

func (t ToolInfo) Label() string {
	if rest, ok := strings.CutPrefix(t.Name, "mcp:"); ok {
		if i := strings.LastIndexByte(rest, ':'); i >= 0 && i < len(rest)-1 {
			return rest[i+1:]
		}
	}
	return t.Name
}

func (t ToolInfo) ToggleURL() string {
	return "/tools/" + url.PathEscape(t.Name) + "/toggle?enabled=" + strconv.FormatBool(!t.Enabled)
}

func (s *Server) findTool(name string) ToolInfo {
	for _, t := range s.toolList() {
		if t.Name == name {
			return t
		}
	}
	return ToolInfo{Name: name}
}

func (s *Server) render(w http.ResponseWriter, t *template.Template, data any) {
	var buf bytes.Buffer
	if err := t.ExecuteTemplate(&buf, "layout.html", data); err != nil {
		RenderFailed.Log(context.Background(), "page", t.Name(), "err", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = buf.WriteTo(w)
}

type layoutData struct {
	Title string
	Page  string
	Sub   string
}

func (s *Server) toolList() []ToolInfo {
	if s.tools == nil {
		return nil
	}
	return s.tools.ToolList()
}

type toolGroup struct {
	Plugin string
	Label  string
	AllOn  bool
	Tools  []ToolInfo
}

func (g toolGroup) ID() string {
	h := fnv.New32a()
	_, _ = h.Write([]byte(g.Plugin))
	return fmt.Sprintf("tg-%08x", h.Sum32())
}

func (g toolGroup) On() int {
	n := 0
	for _, t := range g.Tools {
		if t.Enabled {
			n++
		}
	}
	return n
}

func groupLabel(plugin string) string {
	if plugin == "" {
		return "Other tools"
	}
	if svc, ok := strings.CutPrefix(plugin, "mcp:"); ok {
		return svc + " (remote service)"
	}
	return plugin
}

type toolsData struct {
	layoutData
	Groups    []toolGroup
	AllowSend bool
	ActTools  int
	RulesOn   bool
	Rules     []ToolRuleRow
	Msg, Err  string
}

func (s *Server) handleToolsPage(w http.ResponseWriter, r *http.Request) {
	d := s.toolsView()
	d.Msg, d.Err = issuedFlash(r.URL.Query())
	s.render(w, s.tmpl.tools, d)
}
