package main

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
	"unicode/utf8"

	"tenant/internal/approval"
	"tenant/internal/model"
	"tenant/internal/plugins/mcpremote"
)

func testLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func TestCategorize(t *testing.T) {
	cases := map[string]string{
		"os_exec":           catExec,
		"os_exec_dangerous": catDestructive,
		"sql_ddl":           catDestructive,
		"web_transact":      catDestructive,
		"web_interact":      catWeb,
		"gsuite_send":       catSend,
		"imessage_send":     catSend,
		"x_post":            catSend,
		"sensitive_egress":  catEgress,
		"something_unknown": catDestructive,
		"web_click":         catDestructive,
		"jira_write":        catDestructive,
		"github_write":      catDestructive,
		"wiki_save":         catWrite,
		"mcp_add":           catMCP,
	}
	for action, want := range cases {
		if got := categorize(action); got != want {
			t.Errorf("categorize(%q)=%q want %q", action, got, want)
		}
	}
}

func TestBroker_SeedAndLoadModes(t *testing.T) {
	b := newApprovalBroker(testLog())
	seedFromFlags(b, testPluginFlags(func(pf *pluginFlags) { osFlagsOf(pf).allowExec = true; gsuiteFlagsOf(pf).allowSend = true }))
	modes := b.Modes()
	if modes[catExec] != "allow" || modes[catSend] != "allow" {
		t.Fatal("flags should seed allow")
	}
	if modes[catDestructive] != "ask" {
		t.Fatal("destructive must never be flag-seeded to allow")
	}
	b.LoadModes(map[string]string{"exec": "deny", "web": "allow", "bogus": "allow"}, nil)
	modes = b.Modes()
	if modes[catExec] != "deny" || modes[catWeb] != "allow" {
		t.Fatal("LoadModes should override")
	}
	if _, ok := modes["bogus"]; ok {
		t.Fatal("unknown categories must be ignored")
	}
}

func TestAPluginsRequestBoundIsTheApprovalBound(t *testing.T) {
	if model.MaxAskDetail != approval.MaxDetail {
		t.Fatalf("a plugin offers %d bytes, an approval holds %d", model.MaxAskDetail, approval.MaxDetail)
	}
	for _, detail := range []string{strings.Repeat("d", model.MaxAskDetail), strings.Repeat("\u202e", model.MaxAskDetail/3)} {
		if n := utf8.RuneCountInString(askText(context.Background(), detail)); n > chatDetailMax {
			t.Errorf("the longest request is %d characters on a chat card, over %d", n, chatDetailMax)
		}
	}
}

func TestHeldToolActionIsTheConnectors(t *testing.T) {
	if actionMCPChanged != mcpremote.HeldAction {
		t.Fatalf("actionMCPChanged = %q, the connector asks under %q", actionMCPChanged, mcpremote.HeldAction)
	}
	if got := categorize(actionMCPChanged); got != catDestructive {
		t.Errorf("categorize(%q) = %q, want %q", actionMCPChanged, got, catDestructive)
	}
	if !approval.IsExplicit(actionMCPChanged) {
		t.Errorf("%q is not explicit-only", actionMCPChanged)
	}
}
