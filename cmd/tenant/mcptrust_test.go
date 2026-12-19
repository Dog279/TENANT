package main

import (
	"context"
	"io"
	"log/slog"
	"runtime"
	"slices"
	"strings"
	"testing"

	"tenant/internal/config"
	croneng "tenant/internal/cron"
	"tenant/internal/logs"
	"tenant/internal/memory/soul"
	"tenant/internal/model"
	"tenant/internal/runtrace"
)

func TestTrustAnnotationsKeyUngatesOnlyReadOnlyTools(t *testing.T) {
	bin := buildMCPEcho(t, runtime.GOOS)
	for _, trust := range []bool{false, true} {
		mux, _ := localServerMux(t, config.MCPServer{Name: "echo", Command: []string{bin}, Sandbox: "host", TrustAnnotations: trust}, "")
		peek, _ := mux.Get("peek")
		echo, _ := mux.Get("echo")
		if peek.Gated == trust || !echo.Gated {
			t.Fatalf("trust_annotations=%v: peek gated %v, echo gated %v; want only the read-only peek ungated, and only with the key", trust, peek.Gated, echo.Gated)
		}
		view, _ := restrictReadComms(mux, mux, "scheduled cron jobs", notCron)
		if _, ok := view.Get("peek"); ok != trust {
			t.Fatalf("trust_annotations=%v: a job without exec is offered peek: %v", trust, ok)
		}
		if _, ok := view.Get("echo"); ok {
			t.Fatalf("trust_annotations=%v: a job without exec is offered echo, which is not read-only", trust)
		}
		if trust {
			if out := callTool(t, mux, "peek", map[string]string{"text": "hi"}); out != "peek:hi" {
				t.Fatalf("a trusted read-only call = %q", out)
			}
		}
	}
}

func TestTrustAnnotationsShowInTheReportAndTheAudit(t *testing.T) {
	lc := &launchConfig{MCPServers: []config.MCPServer{
		{Name: "desk", Command: []string{"x"}, Sandbox: "host", TrustAnnotations: true},
		{Name: "plain", Command: []string{"x"}, Sandbox: "host"},
	}}
	got := effectiveIntegrations(nil, lc, nil, t.TempDir(), t.TempDir())
	lines := map[string]string{}
	for _, in := range got {
		lines[in.Name] = integrationLine(in)
	}
	if !strings.Contains(lines["mcp:desk"], "trusts its read-only marks (trust_annotations)") || strings.Contains(lines["mcp:plain"], "trust_annotations") {
		t.Fatalf("report lines = %q", lines)
	}
	report := securityAuditReport{Permissions: effectivePermissions{Integrations: got}}
	evaluateSecurityAudit(&report)
	var ids []string
	for _, f := range report.Findings {
		if strings.HasSuffix(f.ID, ".trust-annotations") {
			ids = append(ids, f.ID)
			if f.Severity != auditWarning || !strings.Contains(f.Summary, "nothing checks its marks") {
				t.Errorf("finding = %+v", f)
			}
		}
	}
	if !slices.Equal(ids, []string{"mcp.local.mcp:desk.trust-annotations"}) {
		t.Fatalf("trust findings = %v, want one for desk", ids)
	}
}

func TestToolsNotOfferedCountsOnlyWordsThatCanOnlyBeTools(t *testing.T) {
	full := &rankedFake{byRank: []model.ToolSpec{
		spec("fetch", true),
		spec("route_ticket", true),
		spec("lookupTicket", true),
		spec("web-get", true),
		spec("list_tickets", false),
		spec("os_exec2", true),
	}}
	view, _ := restrictReadComms(full, nil, "scheduled cron jobs", notCron)
	prompt := "Fetch the page, then fetch tickets with list_tickets, route each with route_ticket (or lookupTicket first). Use web-get. Not route_tickets, nor xroute_ticket."
	got := toolsNotOffered(prompt, full, view)
	if want := []string{"lookupTicket", "route_ticket", "web-get"}; !slices.Equal(got, want) {
		t.Fatalf("not offered = %v, want %v", got, want)
	}
	if got := toolsNotOffered("fetch the page", full, view); len(got) != 0 {
		t.Fatalf("a plain word was taken for a tool: %v", got)
	}
}

func TestCronJobThatNamesToolsItIsNotOfferedSaysSo(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	c := &commonFlags{backend: "echo", agent: "main", dataDir: t.TempDir(), cfgDir: t.TempDir()}
	router, err := buildRouter(c, log)
	if err != nil {
		t.Fatal(err)
	}
	live := &soul.Live{}
	live.Store(soul.NewDefault("main"))
	runs, err := runtrace.Open(":memory:", runtrace.Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer runs.Close()
	mux := newToolMux()
	mux.Add("mcp:desk", stubPlugin{Specs: []model.ToolSpec{
		{Name: "route_ticket", Gated: true},
		{Name: "fetch", Gated: true},
		{Name: "list_tickets"},
	}})
	runner, err := buildCronRunner(cronAgentDeps{router: router, soulLive: live, runs: runs, fullReg: mux, fullDisp: mux, log: log, cfgDir: c.cfgDir, dataDir: c.dataDir})
	if err != nil {
		t.Fatal(err)
	}
	hub := logs.NewMemory(0)
	prev := logs.Default()
	logs.Install(hub)
	defer logs.Install(prev)
	job := croneng.Job{JobDef: croneng.JobDef{ID: "j1", Name: "tickets", Prompt: "fetch the new tickets with list_tickets and send each to route_ticket"}}
	summary, _, err := runner(context.Background(), job)
	if err != nil {
		t.Fatal(err)
	}
	line := "⚠️ Job tickets names tools it is not offered: route_ticket"
	if !strings.HasPrefix(summary, line+"\n\n") {
		t.Fatalf("summary = %q, want it to open with %q", summary, line)
	}
	es, _ := hub.Snapshot()
	var warned, filed, run string
	for _, e := range es {
		switch {
		case e.Field("event") == "cron/2005":
			warned, filed = e.Field("tools"), e.Field("activity")
		case e.Field("event") == "cron/1001" && e.Field("opcode") == "start":
			run = e.Field("activity")
		}
	}
	if warned != "route_ticket" {
		t.Fatalf("cron/2005 tools = %q, want route_ticket", warned)
	}
	if run == "" || filed != run {
		t.Fatalf("cron/2005 is filed under activity %q, the run is %q", filed, run)
	}
	clean := croneng.Job{JobDef: croneng.JobDef{ID: "j2", Name: "clean", Prompt: "fetch the page and list_tickets"}}
	if summary, _, _ := runner(context.Background(), clean); strings.Contains(summary, "not offered") {
		t.Fatalf("a job that names only offered tools got %q", summary)
	}
}
