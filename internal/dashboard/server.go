package dashboard

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"log"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"tenant/internal/agent"
	"tenant/internal/cmdreg"
	"tenant/internal/httplimits"
	"tenant/internal/logs"
	"tenant/internal/logs/event"
	"tenant/internal/logs/logapi"
	"tenant/internal/memory/working"
)

const maxDashboardRequestBodyBytes = 1 << 20

type AgentRunner interface {
	Turn(ctx context.Context, req agent.TurnRequest) (*agent.TurnResult, error)
}

type ToolControl interface {
	ToolList() []ToolInfo
	SetEnabled(target string, on bool) (int, string, error)
	SetPluginEnabled(label string, on bool) (int, string, error)
	Plugins() []string
}

type ToolInfo struct {
	Name    string
	Plugin  string
	Enabled bool
	Gated   bool
	Note    string
}

type Config struct {
	Addr         string
	TLSCert      string
	TLSKey       string
	Auth         string
	AllowedHosts []string
}

type Server struct {
	cfg          Config
	agent        AgentRunner
	transcript   func() []working.Message
	chat         ChatControl
	cmds         *cmdreg.Registry[cmdreg.Chat]
	job          chatJob
	chats        ChatSessionControl
	tools        ToolControl
	mem          MemoryControl
	cron         CronControl
	githubRepos  GitHubReposControl
	secrets      SecretsControl
	eval         EvalControl
	skills       SkillControl
	models       ModelControl
	mcp          MCPControl
	integrations IntegrationsControl
	access       AccessControl
	approvals    ApprovalControl
	logs         *logs.Hub
	logbook      *logapi.API
	rules        RuleControl
	safety       SafetyControl
	desktop      DesktopControl
	safetyFacts  func() SafetyFacts
	agents       AgentControl
	research     ResearchControl
	fleet        FleetControl
	update       UpdateControl
	usageRuns    func(ctx context.Context, since time.Time) ([]UsageRun, error)
	usageRates   func() (in, out float64)
	usageNow     func() time.Time
	broker       *agent.Broker
	mux          *http.ServeMux
	log          *slog.Logger
	coord        *wsCoordinator
	tmpl         *ssrTemplates

	trustedMu sync.RWMutex
	trusted   []string

	sessMu   sync.Mutex
	sessions map[string]time.Time

	failMu sync.Mutex
	fails  map[string]loginFails

	confirmMu sync.Mutex

	cronFleetMu sync.Mutex
}

type loginFails struct {
	n     int
	until time.Time
}

func New(cfg Config, runner AgentRunner, tools ToolControl, mem MemoryControl, broker *agent.Broker, log *slog.Logger) *Server {
	if log == nil {
		log = slog.Default()
	}
	if broker == nil {
		broker = agent.NewBroker(0)
	}
	s := &Server{
		cfg:    cfg,
		agent:  runner,
		tools:  tools,
		mem:    mem,
		broker: broker,
		mux:    http.NewServeMux(),
		log:    log,
	}
	s.coord = newWSCoordinator(runner, broker)
	s.coord.live = s.anySession
	s.cmds = cmdreg.ChatRegistry()
	s.tmpl = parseSSR()
	s.routes()
	return s
}

func (s *Server) Handler() http.Handler {
	return s.handlerWithWriteTimeout(httplimits.ResponseWriteTimeout)
}

func (s *Server) handlerWithWriteTimeout(writeTimeout time.Duration) http.Handler {
	return httplimits.Protect(s.mux, maxDashboardRequestBodyBytes, writeTimeout, isDashboardStream)
}

func isDashboardStream(r *http.Request) bool {
	if r.Method != http.MethodGet {
		return false
	}
	switch r.URL.Path {
	case "/events", "/logs/tail", "/ws", "/research/live":
		return true
	default:
		return logapi.Streaming(r)
	}
}

func isLiveStream(r *http.Request) bool {
	return isDashboardStream(r) && r.URL.Path != "/api/events/export" && r.URL.Path != "/api/logbook/audit"
}

func cutStreams(stop context.Context, h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isLiveStream(r) {
			h.ServeHTTP(w, r)
			return
		}
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		defer context.AfterFunc(stop, cancel)()
		h.ServeHTTP(w, r.WithContext(ctx))
		if stop.Err() != nil {
			panic(http.ErrAbortHandler)
		}
	})
}

func newDashboardHTTPServer(addr string, handler http.Handler, tlsCfg *tls.Config) *http.Server {
	srv := &http.Server{Addr: addr, Handler: handler, TLSConfig: tlsCfg}
	httplimits.Configure(srv)
	return srv
}

type serverErrors struct{ ctx context.Context }

func (w serverErrors) Write(p []byte) (int, error) {
	msg, stack, _ := strings.Cut(strings.TrimSpace(string(p)), "\n")
	ServerError.Log(w.ctx, "err", msg, "stack", stack)
	return len(p), nil
}

func (s *Server) observe(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ui/status" || r.URL.Path == "/update/live" {
			h.ServeHTTP(w, r)
			return
		}
		ctx, act := event.Start(r.Context(), Request, "method", r.Method, "route", s.route(r))
		sw := &statusWriter{ResponseWriter: w}
		returned := false
		defer func() {
			var err error
			switch {
			case !returned:
				sw.status, err = http.StatusInternalServerError, errors.New("the handler panicked")
			case sw.status == 0:
				sw.status = http.StatusOK
			case sw.status >= 500:
				err = errors.New(http.StatusText(sw.status))
			}
			act.End(&err, "status", sw.status)
		}()
		h.ServeHTTP(sw, r.WithContext(ctx))
		returned = true
	})
}

func (s *Server) route(r *http.Request) string {
	_, p := s.mux.Handler(r)
	if _, path, ok := strings.Cut(p, " "); ok {
		p = strings.TrimSpace(path)
	}
	if p == "" {
		return "(no route)"
	}
	return p
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}

func (w *statusWriter) Flush() { _ = http.NewResponseController(w.ResponseWriter).Flush() }

func (w *statusWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	w.status = http.StatusSwitchingProtocols
	return http.NewResponseController(w.ResponseWriter).Hijack()
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (s *Server) routes() {
	s.mux.HandleFunc("GET /healthz", s.handleHealthz)

	s.mountREST(s.mux)
	s.mountWS(s.mux)
	s.mountLogbook(s.mux)
	s.mountLogsSSR(s.mux)

	if s.mem != nil {
		s.mountMemoryREST(s.mux)
		s.mountFactInspectorREST(s.mux)
	}

	s.mux.HandleFunc("GET /settings", s.handleSettingsPage)
	s.mux.HandleFunc("POST /auth/login", s.handleLogin)
	s.mux.HandleFunc("POST /auth/logout", s.handleLogout)

	s.mountSSR(s.mux)

	s.mountCronSSR(s.mux)

	s.mountSecretsSSR(s.mux)

	s.mountEvalSSR(s.mux)
	s.mountSkillsSSR(s.mux)
	s.mountModelsSSR(s.mux)
	s.mountMCPSSR(s.mux)
	s.mountIntegrationsSSR(s.mux)
	s.mountAccessSSR(s.mux)

	s.mountSafetySSR(s.mux)
	s.mountAgentsSSR(s.mux)
	s.mountResearchSSR(s.mux)

	s.mountFleetSSR(s.mux)
	s.mountUpdateSSR(s.mux)
}

func (s *Server) handleHealthz(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
}

func (s *Server) Serve(ctx context.Context, ln net.Listener) (err error) {
	defer ln.Close()
	defer s.endSessions()
	ctx, act := event.Start(ctx, Serving, "addr", ln.Addr().String(), "tls", s.cfg.TLSCert != "" && s.cfg.TLSKey != "")
	defer act.End(&err)
	if err := s.checkBindPolicy(); err != nil {
		return err
	}
	tlsCfg, err := s.tlsConfig()
	if err != nil {
		return err
	}
	srv := newDashboardHTTPServer(s.cfg.Addr, s.served(), tlsCfg)
	srv.ErrorLog = log.New(serverErrors{ctx}, "", 0)
	return serveUntil(ctx, srv, ln, tlsCfg != nil, stopGrace)
}

const stopGrace = 2 * time.Second

func serveUntil(ctx context.Context, srv *http.Server, ln net.Listener, overTLS bool, grace time.Duration) (err error) {
	srv.Handler = cutStreams(ctx, srv.Handler)
	shutdownDone := make(chan struct{})
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), grace)
		defer cancel()
		if srv.Shutdown(sctx) != nil {
			_ = srv.Close()
		}
		close(shutdownDone)
	}()

	if overTLS {
		err = srv.ServeTLS(ln, "", "")
	} else {
		err = srv.Serve(ln)
	}
	if errors.Is(err, http.ErrServerClosed) {
		<-shutdownDone
		return nil
	}
	return err
}
