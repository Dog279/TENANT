package main

import (
	"context"
	"strings"
	"testing"

	"tenant/internal/agent"
	"tenant/internal/model"
)

type rankedFake struct {
	byRank []model.ToolSpec
}

func (f *rankedFake) Get(name string) (model.ToolSpec, bool) {
	for _, sp := range f.byRank {
		if sp.Name == name {
			return sp, true
		}
	}
	return model.ToolSpec{}, false
}
func (f *rankedFake) All() []model.ToolSpec { return f.byRank }
func (f *rankedFake) Search(_ context.Context, _ []float32, k int) ([]model.ToolSpec, error) {
	if k > len(f.byRank) {
		k = len(f.byRank)
	}
	return f.byRank[:k], nil
}

var _ agent.ToolRegistry = (*rankedFake)(nil)

func spec(name string, gated bool) model.ToolSpec {
	return model.ToolSpec{Name: name, Description: name, Gated: gated}
}

func TestRestrictedView_SearchKeepsRankedAllowedTools(t *testing.T) {
	inner := &rankedFake{byRank: []model.ToolSpec{
		spec("team_await", false),
		spec("cron_add", false),
		spec("spawn_agent", false),
		spec("discord_send_message", true),
		spec("money_balances", false),
		spec("gmail_search", false),
		spec("os_exec", true),
		spec("web_search", false),
	}}

	execView, _ := restrictExec(inner, nil, "test (exec)", notCron)
	got, err := execView.Search(context.Background(), nil, 3)
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	names := make([]string, len(got))
	for i, sp := range got {
		names[i] = sp.Name
	}
	joined := strings.Join(names, ",")
	for _, want := range []string{"team_await", "spawn_agent", "discord_send_message"} {
		if !strings.Contains(joined, want) {
			t.Errorf("exec surface lost %q: %s", want, joined)
		}
	}
	if strings.Contains(joined, "cron_add") {
		t.Errorf("exec surface leaked cron_add: %s", joined)
	}
	if names[0] != "team_await" {
		t.Errorf("ranking not preserved, got %s first", names[0])
	}

	all, err := execView.Search(context.Background(), nil, len(inner.byRank))
	if err != nil {
		t.Fatalf("search all: %v", err)
	}
	if len(all) != 7 {
		t.Errorf("full-window search returned %d tools, want the 7 allowed", len(all))
	}

	safeView, _ := restrictReadComms(inner, nil, "test (safe)", notCron)
	got, err = safeView.Search(context.Background(), nil, len(inner.byRank))
	if err != nil {
		t.Fatalf("safe search: %v", err)
	}
	for _, sp := range got {
		if sp.Gated || fanOut(sp.Name) || sp.Name == "cron_add" {
			t.Errorf("safe surface leaked %q", sp.Name)
		}
	}
	if len(got) != 3 {
		t.Errorf("safe surface returned %d tools, want the 3 plain ones", len(got))
	}
}

func TestRestrictedDispatcher_ChecksLive(t *testing.T) {
	inner := &rankedFake{byRank: []model.ToolSpec{
		spec("gmail_search", false),
		spec("os_exec", true),
	}}
	sink := &recordingDispatcher{}
	_, disp := restrictReadComms(inner, sink, "scheduled cron jobs", nil)

	out, handled, err := disp.Dispatch(context.Background(), model.ToolCall{Name: "os_exec"})
	if err != nil || !handled {
		t.Fatalf("refusal should be handled in-band: %v", err)
	}
	if !strings.Contains(out, "not available") || !strings.Contains(out, "scheduled cron jobs") {
		t.Errorf("refusal should name the surface: %s", out)
	}
	if sink.called != "" {
		t.Fatalf("gated tool must never reach the inner dispatcher, but %q did", sink.called)
	}

	if _, _, err := disp.Dispatch(context.Background(), model.ToolCall{Name: "gmail_search"}); err != nil {
		t.Fatalf("allowed dispatch: %v", err)
	}
	if sink.called != "gmail_search" {
		t.Fatalf("allowed tool should reach the inner dispatcher, got %q", sink.called)
	}

	inner.byRank = inner.byRank[1:]
	sink.called = ""
	out, _, _ = disp.Dispatch(context.Background(), model.ToolCall{Name: "gmail_search"})
	if sink.called != "" || !strings.Contains(out, "not available") {
		t.Errorf("dispatcher used a stale allowlist: called=%q out=%s", sink.called, out)
	}
}

type recordingDispatcher struct{ called string }

func (r *recordingDispatcher) Dispatch(_ context.Context, call model.ToolCall) (string, bool, error) {
	r.called = call.Name
	return "ok", true, nil
}
