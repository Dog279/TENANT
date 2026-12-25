package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"tenant/internal/agent"
	"tenant/internal/dashboard"
)

type fakeDashTools struct{}

func (fakeDashTools) ToolList() []dashboard.ToolInfo                     { return nil }
func (fakeDashTools) SetEnabled(string, bool) (int, string, error)       { return 0, "", nil }
func (fakeDashTools) SetPluginEnabled(string, bool) (int, string, error) { return 0, "", nil }
func (fakeDashTools) Plugins() []string                                  { return nil }

type recordingPersist struct {
	mu    sync.Mutex
	calls []bool
}

func (r *recordingPersist) persist(enabled bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, enabled)
	return nil
}

func (r *recordingPersist) snapshot() []bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]bool(nil), r.calls...)
}

func healthzUp(addr string, within time.Duration) bool {
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		resp, err := http.Get("http://" + addr + "/healthz")
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return true
			}
		}
		time.Sleep(15 * time.Millisecond)
	}
	return false
}

func TestDashboardManager_TailscaleServeHostReachesDashboard(t *testing.T) {
	mgr := &dashboardManager{
		base:   context.Background(),
		cfg:    dashboard.Config{Addr: "127.0.0.1:0", Auth: "test-token"},
		tools:  fakeDashTools{},
		broker: agent.NewBroker(0),
		notify: func(string) {},
	}
	t.Cleanup(func() { _ = mgr.Shutdown() })
	addr, err := mgr.Enable()
	if err != nil {
		t.Fatal(err)
	}
	if !healthzUp(addr, 2*time.Second) {
		t.Fatal("dashboard did not come up")
	}

	f := &fakeTSCLI{resp: map[string]string{
		"status --json":              tsRunningJSON,
		"serve status":               "No serve config",
		"serve --bg " + portOf(addr): "",
		"serve reset":                "",
	}}
	ts := newTailscaleManager(context.Background(), mgr)
	ts.bin, ts.run = "tailscale", f.run

	const tailnet = "host.tailnet-name.ts.net"
	if code := settingsViaHost(t, addr, tailnet); code != http.StatusForbidden {
		t.Fatalf("before serve: /settings via %s = %d, want 403", tailnet, code)
	}
	if _, err := ts.Serve(); err != nil {
		t.Fatal(err)
	}
	if code := settingsViaHost(t, addr, tailnet); code != http.StatusOK {
		t.Fatalf("after serve: /settings via %s = %d, want 200", tailnet, code)
	}

	if err := mgr.Disable(); err != nil {
		t.Fatal(err)
	}
	if addr, err = mgr.Enable(); err != nil {
		t.Fatal(err)
	}
	if !healthzUp(addr, 2*time.Second) {
		t.Fatal("dashboard did not come back up")
	}
	if code := settingsViaHost(t, addr, tailnet); code != http.StatusOK {
		t.Fatalf("after restart: /settings via %s = %d, want 200", tailnet, code)
	}

	if err := ts.Unserve(); err != nil {
		t.Fatal(err)
	}
	if code := settingsViaHost(t, addr, tailnet); code != http.StatusForbidden {
		t.Fatalf("after unserve: /settings via %s = %d, want 403", tailnet, code)
	}
}

func settingsViaHost(t *testing.T, addr, host string) int {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, "http://"+addr+"/settings", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = host
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	return resp.StatusCode
}

func TestDashboardManager_ShutdownDoesNotPersist(t *testing.T) {
	rp := &recordingPersist{}
	mgr := &dashboardManager{base: context.Background(), persist: rp.persist}

	if err := mgr.Disable(); err != nil {
		t.Fatalf("Disable: %v", err)
	}
	if got := rp.snapshot(); len(got) != 1 || got[0] {
		t.Fatalf("Disable should persist one false, got %v", got)
	}

	if err := mgr.Shutdown(); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	if got := rp.snapshot(); len(got) != 1 {
		t.Errorf("Shutdown must not persist; calls now %v", got)
	}
}

func TestDashboardManager_Lifecycle(t *testing.T) {
	rp := &recordingPersist{}
	mgr := &dashboardManager{
		base:    context.Background(),
		cfg:     dashboard.Config{Addr: "127.0.0.1:0", Auth: "test-token"},
		runner:  nil,
		tools:   fakeDashTools{},
		broker:  agent.NewBroker(0),
		notify:  func(string) {},
		persist: rp.persist,
	}
	t.Cleanup(func() { _ = mgr.Shutdown() })

	if running, _ := mgr.Status(); running {
		t.Fatal("manager should start stopped")
	}

	gotAddr, err := mgr.Enable()
	if err != nil {
		t.Fatalf("Enable: %v", err)
	}
	if _, port, err := net.SplitHostPort(gotAddr); err != nil || port == "0" {
		t.Fatalf("Enable addr = %q, want a bound ephemeral port (err=%v)", gotAddr, err)
	}
	addr := gotAddr
	if !healthzUp(addr, 2*time.Second) {
		t.Fatal("dashboard did not come up after Enable")
	}
	if running, ra := mgr.Status(); !running || ra != addr {
		t.Errorf("Status after Enable = (%v, %q), want (true, %q)", running, ra, addr)
	}

	if _, err := mgr.Enable(); err != nil {
		t.Fatalf("second Enable: %v", err)
	}

	if err := mgr.Disable(); err != nil {
		t.Fatalf("Disable: %v", err)
	}
	if resp, err := http.Get("http://" + addr + "/healthz"); err == nil {
		_ = resp.Body.Close()
		t.Fatal("dashboard still serving after synchronous Disable")
	}
	if running, _ := mgr.Status(); running {
		t.Error("Status after Disable should be not-running")
	}

	restartedAddr, err := mgr.Enable()
	if err != nil {
		t.Fatalf("re-Enable: %v", err)
	}
	if !healthzUp(restartedAddr, 2*time.Second) {
		t.Fatal("dashboard did not come back up after re-Enable")
	}

	if err := mgr.Disable(); err != nil {
		t.Fatalf("final Disable: %v", err)
	}

	calls := rp.snapshot()
	want := []bool{true, false, true, false}
	if len(calls) != len(want) {
		t.Fatalf("persist calls = %v, want %v", calls, want)
	}
	for i := range want {
		if calls[i] != want[i] {
			t.Fatalf("persist calls = %v, want %v", calls, want)
		}
	}
}

func TestDashboardManager_EnableAtBootWaitsOutAnAddressInUse(t *testing.T) {
	prev := dashBootWait
	dashBootWait = time.Minute
	t.Cleanup(func() { dashBootWait = prev })
	old, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	rp := &recordingPersist{}
	mgr := &dashboardManager{
		base:    context.Background(),
		cfg:     dashboard.Config{Addr: old.Addr().String(), Auth: "test-token"},
		tools:   fakeDashTools{},
		broker:  agent.NewBroker(0),
		notify:  func(string) {},
		persist: rp.persist,
	}
	t.Cleanup(func() { _ = mgr.Shutdown() })

	if _, err := mgr.Enable(); err == nil || !addrInUse(err) {
		t.Fatalf("Enable on a taken address: err = %v, want address in use", err)
	}
	go func() {
		time.Sleep(300 * time.Millisecond)
		_ = old.Close()
	}()
	addr, err := mgr.EnableAtBoot()
	if err != nil {
		t.Fatalf("EnableAtBoot: %v", err)
	}
	if !healthzUp(addr, 2*time.Second) {
		t.Fatal("the dashboard did not come up once the address was free")
	}
}

func TestListenWaitGivesUp(t *testing.T) {
	start := time.Now()
	if ln, err := listenWait(context.Background(), "127.0.0.1:not-a-port", time.Minute); err == nil || addrInUse(err) {
		t.Errorf("a bad address: listener %v, err = %v", ln, err)
	}
	old, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	if _, err := listenWait(context.Background(), old.Addr().String(), 0); err == nil || !addrInUse(err) {
		t.Errorf("no wait: err = %v, want address in use", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := listenWait(ctx, old.Addr().String(), time.Minute); err == nil || !addrInUse(err) {
		t.Errorf("a cancelled context: err = %v, want address in use", err)
	}
	if took := time.Since(start); took > 30*time.Second {
		t.Errorf("took %v: something waited that should not have", took)
	}
}

func TestDashboardManager_WiresChat(t *testing.T) {
	mgr := &dashboardManager{
		base:   context.Background(),
		cfg:    dashboard.Config{Addr: "127.0.0.1:0", Auth: "test-token"},
		tools:  fakeDashTools{},
		chat:   dashboard.ChatControl{Context: func() agent.ContextReport { return agent.ContextReport{} }},
		broker: agent.NewBroker(0),
		notify: func(string) {},
	}
	t.Cleanup(func() { _ = mgr.Shutdown() })
	addr, err := mgr.Enable()
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodGet, "http://"+addr+"/chat", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer test-token")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	page, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(page), `id="ctx-meter"`) {
		t.Errorf("/chat (%d) has no context meter", resp.StatusCode)
	}
}

func TestDashboardManagerWiresChatSessions(t *testing.T) {
	d, ag := newDashChatSessions(t, "sess_b")
	const opener = `href="/chat?sessions=1"`
	for _, tc := range []struct {
		name  string
		chats dashboard.ChatSessionControl
	}{{"under serve", d}, {"without a control", nil}} {
		t.Run(tc.name, func(t *testing.T) {
			mgr := &dashboardManager{
				base:       context.Background(),
				cfg:        dashboard.Config{Addr: "127.0.0.1:0", Auth: safetyDashToken},
				runner:     newTurnGate(ag),
				transcript: ag.Conversation,
				chats:      tc.chats,
				tools:      fakeDashTools{},
				broker:     agent.NewBroker(0),
				notify:     func(string) {},
			}
			t.Cleanup(func() { _ = mgr.Shutdown() })
			addr, err := mgr.Enable()
			if err != nil {
				t.Fatal(err)
			}
			web := &safetyDash{t: t, base: "http://" + addr}
			web.cookie = web.signIn()
			page := func() string {
				resp := web.do(http.MethodGet, "/chat", nil)
				b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
				if err != nil || resp.StatusCode != http.StatusOK {
					t.Fatalf("GET /chat = %d, %v", resp.StatusCode, err)
				}
				return string(b)
			}
			if got := strings.Contains(page(), opener); got != (tc.chats != nil) {
				t.Errorf("the Conversations button is on the page: %v, want %v", got, tc.chats != nil)
			}
			msg, errMsg := web.post("/chat/sessions/open", url.Values{"session": {"sess_a"}})
			if tc.chats == nil {
				if msg != "" || errMsg == "" {
					t.Errorf("open without a control answered %q, %q; want a refusal", msg, errMsg)
				}
				return
			}
			if errMsg != "" || ag.SessionID() != "sess_a" || !strings.Contains(page(), "answer in sess_a") {
				t.Errorf("open answered %q, %q; the agent is in %s; want sess_a and its messages on the page", msg, errMsg, ag.SessionID())
			}
		})
	}
}
