package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"sync"
	"time"

	"tenant/internal/agent"
	"tenant/internal/dashboard"
	"tenant/internal/lifecycle"
	"tenant/internal/logs"
	"tenant/internal/logs/logapi"
	"tenant/internal/memory/working"
	"tenant/internal/runtrace"
)

type dashboardManager struct {
	base         context.Context
	cfg          dashboard.Config
	runner       dashboard.AgentRunner
	transcript   func() []working.Message
	chat         dashboard.ChatControl
	chats        dashboard.ChatSessionControl
	tools        dashboard.ToolControl
	mem          dashboard.MemoryControl
	cron         dashboard.CronControl
	desktop      dashboard.DesktopControl
	githubRepos  dashboard.GitHubReposControl
	secrets      dashboard.SecretsControl
	eval         dashboard.EvalControl
	skills       dashboard.SkillControl
	models       dashboard.ModelControl
	mcp          dashboard.MCPControl
	integrations dashboard.IntegrationsControl
	access       dashboard.AccessControl
	approvals    dashboard.ApprovalControl
	rules        dashboard.RuleControl
	safety       dashboard.SafetyControl
	safetyFacts  func() dashboard.SafetyFacts
	agents       dashboard.AgentControl
	research     dashboard.ResearchControl
	fleet        dashboard.FleetControl
	update       dashboard.UpdateControl
	broker       *agent.Broker
	logs         *logs.Hub
	runs         *runtrace.Store
	rates        func() (in, out float64)
	security     logapi.SecurityLog
	alerts       logapi.AlertConfig
	log          *slog.Logger
	notify       func(string)
	persist      func(enabled bool) error

	mu          sync.Mutex
	running     bool
	cancel      context.CancelFunc
	done        chan struct{}
	addr        string
	srv         *dashboard.Server
	tailnetHost string
	lan         *dashLAN
}

var dashBootWait = 10 * time.Second

const listenRetryEvery = 200 * time.Millisecond

func listenWait(ctx context.Context, addr string, wait time.Duration) (net.Listener, error) {
	deadline := time.Now().Add(wait)
	for {
		ln, err := net.Listen("tcp", addr)
		if err == nil || !addrInUse(err) || !time.Now().Before(deadline) {
			return ln, err
		}
		select {
		case <-ctx.Done():
			return nil, err
		case <-time.After(listenRetryEvery):
		}
	}
}

func listenTrouble(addr string, err error) error {
	_, port, _ := net.SplitHostPort(addr)
	switch {
	case addrInUse(err) && tenantAt(addr):
		return fmt.Errorf("%w. A Tenant is already serving there, most likely the background service (`tenant service status`). "+
			"Stop that one first, or leave it running and use `tenant dashboard serve lan`, which changes a running Tenant", err)
	case addrInUse(err):
		return fmt.Errorf("%w. Another program is using port %s: stop it, or give Tenant another port", err, port)
	case addrRefused(err):
		return fmt.Errorf("%w. This system does not let Tenant listen on port %s (a port under 1024, or on Windows one in a reserved range: "+
			"`netsh interface ipv4 show excludedportrange protocol=tcp`): give Tenant another port", err, port)
	}
	return err
}

func hereAddr(addr string) string {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return addr
	}
	if ip, perr := netip.ParseAddr(host); host == "" || perr == nil && ip.IsUnspecified() {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, port)
}

func tenantAt(addr string) bool {
	client := &http.Client{Timeout: time.Second, Transport: &http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
	}}
	defer client.CloseIdleConnections()
	for _, scheme := range []string{"http", "https"} {
		resp, err := client.Get(scheme + "://" + hereAddr(addr) + "/healthz")
		if err != nil {
			continue
		}
		var body struct{ Status string }
		ok := resp.StatusCode == http.StatusOK && json.NewDecoder(io.LimitReader(resp.Body, 256)).Decode(&body) == nil && body.Status == "ok"
		_ = resp.Body.Close()
		if ok {
			return true
		}
	}
	return false
}

func (m *dashboardManager) Enable() (string, error) { return m.enable(0) }

func (m *dashboardManager) EnableAtBoot() (string, error) { return m.enable(dashBootWait) }

func (m *dashboardManager) enable(wait time.Duration) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.running {
		return m.addr, nil
	}
	ln, err := listenWait(m.base, m.cfg.Addr, wait)
	if err != nil {
		err = listenTrouble(m.cfg.Addr, err)
		m.track(lifecycle.Failed, err)
		return m.cfg.Addr, err
	}
	srv := dashboard.New(m.cfg, m.runner, m.tools, m.mem, m.broker, m.log)
	m.wireChat(srv)
	if m.cron != nil {
		srv.SetCron(m.cron)
	}
	if m.desktop != nil {
		srv.SetDesktop(m.desktop)
	}
	if m.secrets != nil {
		srv.SetSecrets(m.secrets)
	}
	if m.eval != nil {
		srv.SetEval(m.eval)
	}
	if m.skills != nil {
		srv.SetSkills(m.skills)
	}
	if m.models != nil {
		srv.SetModels(m.models)
	}
	if m.mcp != nil {
		srv.SetMCP(m.mcp)
	}
	if m.integrations != nil {
		srv.SetIntegrations(m.integrations)
	}
	if m.githubRepos != nil {
		srv.SetGitHubRepos(m.githubRepos)
	}
	if m.access != nil {
		srv.SetAccess(m.access)
	}
	if m.approvals != nil {
		srv.SetApprovals(m.approvals)
	}
	if m.rules != nil {
		srv.SetRules(m.rules)
	}
	if m.safety != nil {
		srv.SetSafety(m.safety, m.safetyFacts)
	}
	if m.agents != nil {
		srv.SetAgents(m.agents)
	}
	if m.research != nil {
		srv.SetResearch(m.research)
	}
	if m.fleet != nil {
		srv.SetFleet(m.fleet)
	}
	if m.update != nil {
		srv.SetUpdate(m.update)
	}
	if m.logs != nil {
		srv.SetLogs(m.logs)
	}
	if m.runs != nil {
		srv.SetRunRecords(m.runs.Get)
		srv.SetUsage(usageRuns(m.runs), m.rates)
	}
	srv.SetSecurityLog(m.security)
	srv.SetAlertRules(m.alerts)
	srv.SetTrustedHosts(m.trustedHostsLocked())
	dctx, cancel := context.WithCancel(m.base)
	done := make(chan struct{})
	go func() {
		err := srv.Serve(dctx, ln)
		close(done)
		if err != nil {
			m.mu.Lock()
			current := m.done == done
			if current {
				m.stopLANLocked()
				m.running = false
				m.cancel = nil
				m.done = nil
				m.srv = nil
			}
			m.mu.Unlock()
			if current {
				m.track(lifecycle.Failed, err)
			}
			if current && m.notify != nil {
				m.notify("dashboard: stopped: " + err.Error())
			}
		}
	}()
	m.running = true
	m.cancel = cancel
	m.done = done
	m.srv = srv
	m.addr = ln.Addr().String()
	m.track(lifecycle.Running, nil)
	if m.lan != nil && m.lan.want {
		said := ""
		if err := m.startLANLocked(); err != nil {
			said = "dashboard: not served to the local network: " + err.Error()
		} else {
			lanRecord("on", m.lan.bound, surfaceCLI)
			said = m.lanSaidLocked()
		}
		if m.notify != nil {
			go m.notify(said)
		}
	}
	if m.persist != nil {
		if err := m.persist(true); err != nil {
			return m.addr, err
		}
	}
	return m.addr, nil
}

func (m *dashboardManager) wireChat(srv *dashboard.Server) {
	srv.SetTranscript(m.transcript)
	srv.SetChat(m.chat)
	if m.chats != nil {
		srv.SetChatSessions(m.chats)
	}
}

func (m *dashboardManager) Disable() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.stopLocked()
	if m.persist != nil {
		return m.persist(false)
	}
	return nil
}

func (m *dashboardManager) Shutdown() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.stopLocked()
	return nil
}

func (m *dashboardManager) stopLocked() {
	if m.running {
		m.stopLANLocked()
		m.cancel()
		<-m.done
		m.running = false
		m.cancel = nil
		m.done = nil
		m.srv = nil
		m.track(lifecycle.Stopped, nil)
	}
}

func (m *dashboardManager) track(st lifecycle.State, err error) {
	lifecycle.Track(m.base, "dashboard", lifecycle.Server, "dashboard", st, err)
}

func (m *dashboardManager) SetTailnetHost(host string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.tailnetHost = host
	if m.srv != nil {
		m.srv.SetTrustedHosts(m.trustedHostsLocked())
	}
}

func (m *dashboardManager) trustedHostsLocked() []string {
	if m.tailnetHost == "" {
		return nil
	}
	return []string{m.tailnetHost}
}

func (m *dashboardManager) Status() (bool, string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	addr := m.addr
	if addr == "" {
		addr = m.cfg.Addr
	}
	return m.running, addr
}

func (m *dashboardManager) AuthToken() string { return m.cfg.Auth }

func usageRuns(st *runtrace.Store) func(ctx context.Context, since time.Time) ([]dashboard.UsageRun, error) {
	return func(ctx context.Context, since time.Time) ([]dashboard.UsageRun, error) {
		runs, err := st.Since(ctx, since)
		if err != nil {
			return nil, err
		}
		out := make([]dashboard.UsageRun, len(runs))
		for i, r := range runs {
			out[i] = dashboard.UsageRun{TraceID: r.TraceID, ParentTraceID: r.ParentTraceID, AgentID: r.AgentID, Source: r.Source,
				StartedAt: r.StartedAt, LatencyMS: r.LatencyMS, PromptTokens: r.PromptTokens, CompletionTokens: r.CompletionTokens,
				ToolCalls: r.ToolCalls, Outcome: r.Outcome, ErrorClass: r.ErrorClass}
		}
		return out, nil
	}
}

func tokenRates(cfgDir string) func() (in, out float64) {
	return func() (float64, float64) {
		lc, err := loadLaunchConfig(cfgDir)
		if err != nil {
			return 0, 0
		}
		b := configuredBudgets(lc)
		return b.InputCostPerMillionUSD, b.OutputCostPerMillionUSD
	}
}
