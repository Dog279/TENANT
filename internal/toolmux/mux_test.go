package toolmux

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"tenant/internal/model"
)

type fakePlugin struct {
	name    string
	lastHit *string
}

func (f fakePlugin) Tools() []model.ToolSpec {
	return []model.ToolSpec{{Name: f.name + "_do", Parameters: json.RawMessage(`{}`)}}
}
func (f fakePlugin) Dispatch(_ context.Context, c model.ToolCall) (string, bool, error) {
	*f.lastHit = f.name
	return "ok:" + f.name, false, nil
}

func TestToolMux_MergesAndRoutes(t *testing.T) {
	var hit string
	mux := New()
	mux.Add("a", fakePlugin{name: "a", lastHit: &hit})
	mux.Add("b", fakePlugin{name: "b", lastHit: &hit})

	if len(mux.All()) != 2 {
		t.Fatalf("All() = %d, want 2", len(mux.All()))
	}
	out, isErr, _ := mux.Dispatch(context.Background(), model.ToolCall{Name: "b_do"})
	if isErr || out != "ok:b" || hit != "b" {
		t.Fatalf("b_do routed wrong: out=%q isErr=%v hit=%q", out, isErr, hit)
	}
	out, isErr, _ = mux.Dispatch(context.Background(), model.ToolCall{Name: "a_do"})
	if isErr || out != "ok:a" || hit != "a" {
		t.Fatalf("a_do routed wrong: out=%q isErr=%v hit=%q", out, isErr, hit)
	}
	if out, isErr, _ := mux.Dispatch(context.Background(), model.ToolCall{Name: "nope"}); !isErr || out == "" {
		t.Fatalf("unknown tool should error: out=%q isErr=%v", out, isErr)
	}
}

func TestToolMux_DuplicateNameFirstWins(t *testing.T) {
	var h1, h2 string
	mux := New()
	mux.Add("a", fakePlugin{name: "a", lastHit: &h1})
	mux.Add("a", fakePlugin{name: "a", lastHit: &h2})

	if len(mux.All()) != 1 {
		t.Fatalf("duplicate tool name should not double-register: got %d specs", len(mux.All()))
	}
	mux.Dispatch(context.Background(), model.ToolCall{Name: "a_do"})
	if h1 != "a" || h2 != "" {
		t.Fatalf("first registrant should win: h1=%q h2=%q", h1, h2)
	}
}

func TestToolMux_RuntimeToggle(t *testing.T) {
	var hit string
	mux := New()
	mux.Add("wiki", fakePlugin{name: "wiki", lastHit: &hit})
	mux.Add("os", fakePlugin{name: "os", lastHit: &hit})
	ctx := context.Background()

	if n, scope, _ := mux.SetEnabled("os_do", false); n != 1 || scope != "tool" {
		t.Fatalf("SetEnabled(os_do,false) = %d,%q", n, scope)
	}
	specs, _ := mux.Search(ctx, nil, 0)
	if len(specs) != 1 || specs[0].Name != "wiki_do" {
		t.Fatalf("disabled tool still in Search: %+v", specs)
	}
	if _, ok := mux.Get("os_do"); ok {
		t.Fatal("disabled tool still gettable (would pass validation)")
	}
	if out, isErr, _ := mux.Dispatch(ctx, model.ToolCall{Name: "os_do"}); !isErr {
		t.Fatalf("disabled tool should refuse dispatch: %q", out)
	}

	if n, scope, _ := mux.SetEnabled("os", true); n != 1 || scope != "plugin" {
		t.Fatalf("SetEnabled(os,true) = %d,%q", n, scope)
	}
	if _, ok := mux.Get("os_do"); !ok {
		t.Fatal("re-enabled tool not gettable")
	}
	if n, _, _ := mux.SetEnabled("nope", false); n != 0 {
		t.Fatalf("unknown target matched %d", n)
	}
	for _, ti := range mux.ToolList() {
		if ti.Name == "os_do" && (!ti.Enabled || ti.Plugin != "os") {
			t.Fatalf("ToolList wrong for os_do: %+v", ti)
		}
	}
}

func TestToolMux_SetPluginEnabled_PluginScopeOnly(t *testing.T) {
	var hit string
	mux := New()
	mux.Add("wiki", fakePlugin{name: "wiki", lastHit: &hit})
	mux.Add("os", fakePlugin{name: "os", lastHit: &hit})

	if n, scope, err := mux.SetPluginEnabled("os", false); err != nil || n != 1 || scope != "plugin" {
		t.Fatalf("SetPluginEnabled(os,false) = (%d, %q, %v); want (1, plugin, nil)", n, scope, err)
	}
	if n, scope, _ := mux.SetPluginEnabled("os_do", false); n != 0 || scope != "" {
		t.Fatalf("SetPluginEnabled must reject tool names: got (%d, %q); want (0, \"\")", n, scope)
	}
	if n, _, _ := mux.SetPluginEnabled("os", true); n != 1 {
		t.Fatalf("SetPluginEnabled(os,true) = %d; want 1", n)
	}
}

func TestToolMux_Plugins_SortedAndDeduped(t *testing.T) {
	var hit string
	mux := New()
	mux.Add("wiki", fakePlugin{name: "wiki", lastHit: &hit})
	mux.Add("os", fakePlugin{name: "os", lastHit: &hit})
	mux.Add("sql", fakePlugin{name: "sql", lastHit: &hit})

	got := mux.Plugins()
	want := []string{"os", "sql", "wiki"}
	if len(got) != len(want) {
		t.Fatalf("Plugins() = %v; want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("Plugins()[%d] = %q; want %q (full: %v)", i, got[i], want[i], got)
		}
	}
}

func TestToolMux_SearchReturnsAllEnabledIgnoringCap(t *testing.T) {
	mux := New()
	for i := 0; i < 13; i++ {
		var hit string
		mux.Add("early", fakePlugin{name: "early" + strconv.Itoa(i), lastHit: &hit})
	}
	var hit string
	mux.Add("web", fakePlugin{name: "web", lastHit: &hit})

	got, _ := mux.Search(context.Background(), nil, 12)
	var sawWeb bool
	for _, s := range got {
		if s.Name == "web_do" {
			sawWeb = true
		}
	}
	if !sawWeb {
		t.Fatalf("web_do dropped by cap; Search returned %d tools without it", len(got))
	}
	if len(got) != 14 {
		t.Fatalf("Search should return all 14 enabled tools, got %d", len(got))
	}
}

func TestToolMux_LazyActivation(t *testing.T) {
	ctx := context.Background()
	mux := New()
	mux.Add("web", Stub{Specs: []model.ToolSpec{{Name: "web_do", Parameters: json.RawMessage(`{}`)}}, Hint: "stubbed"})
	mux.SetEnabled("web", false)

	var hit string
	var builds, cleanups int
	mux.RegisterActivator("web", func() (Plugin, func(), error) {
		builds++
		return fakePlugin{name: "web", lastHit: &hit}, func() { cleanups++ }, nil
	})

	if out, _, _ := mux.Dispatch(ctx, model.ToolCall{Name: "web_do"}); hit != "" || out == "ok:web" {
		t.Fatalf("stub should answer before activation: out=%q", out)
	}

	if n, scope, err := mux.SetEnabled("web", true); err != nil || n != 1 || scope != "plugin" {
		t.Fatalf("enable web: n=%d scope=%q err=%v", n, scope, err)
	}
	if out, isErr, _ := mux.Dispatch(ctx, model.ToolCall{Name: "web_do"}); isErr || out != "ok:web" || hit != "web" {
		t.Fatalf("after activation, real plugin should answer: out=%q isErr=%v hit=%q", out, isErr, hit)
	}

	mux.SetEnabled("web_do", false)
	mux.SetEnabled("web_do", true)
	if builds != 1 || cleanups != 0 {
		t.Fatalf("tool toggle should not rebuild: builds=%d cleanups=%d", builds, cleanups)
	}

	mux.SetEnabled("web", false)
	if cleanups != 1 {
		t.Fatalf("plugin disable should run its cleanup, ran %d", cleanups)
	}
	if _, _, err := mux.SetEnabled("web", true); err != nil {
		t.Fatalf("re-enable: %v", err)
	}
	if builds != 2 {
		t.Fatalf("re-enable should rebuild, activator ran %d times", builds)
	}

	mux.Close()
	if cleanups != 2 {
		t.Fatalf("Close should clean up the live build, cleanups=%d", cleanups)
	}
}

func TestToolMux_LazyActivationError(t *testing.T) {
	mux := New()
	mux.Add("web", Stub{Specs: []model.ToolSpec{{Name: "web_do", Parameters: json.RawMessage(`{}`)}}, Hint: "stubbed"})
	mux.SetEnabled("web", false)
	mux.RegisterActivator("web", func() (Plugin, func(), error) {
		return nil, nil, context.DeadlineExceeded
	})

	n, _, err := mux.SetEnabled("web", true)
	if err == nil {
		t.Fatal("activation failure should return an error")
	}
	if n != 0 {
		t.Fatalf("nothing should toggle on failure, got n=%d", n)
	}
	if _, ok := mux.Get("web_do"); ok {
		t.Fatal("tool should remain disabled after failed activation")
	}
}

func TestToolMux_RestoreDedupesPluginActivationFailure(t *testing.T) {
	m := New()
	m.Add("gsuite", Stub{Specs: []model.ToolSpec{
		{Name: "gmail_send", Parameters: json.RawMessage(`{}`)},
		{Name: "drive_read", Parameters: json.RawMessage(`{}`)},
		{Name: "calendar_create", Parameters: json.RawMessage(`{}`)},
	}, Hint: "stub"})
	m.SetEnabled("gsuite", false)
	var hit string
	m.Add("os", fakePlugin{name: "os", lastHit: &hit})

	builds := 0
	m.RegisterActivator("gsuite", func() (Plugin, func(), error) {
		builds++
		return nil, nil, fmt.Errorf("gsuite plugin: auth %q isn't supported in this build", "composio")
	})

	notes := m.Restore(map[string]bool{
		"gmail_send": true, "drive_read": true, "calendar_create": true,
		"os_do": true,
	})

	if builds != 1 {
		t.Fatalf("activator should run once for the whole plugin, ran %d times", builds)
	}
	failNotes := 0
	for _, n := range notes {
		if strings.Contains(n, "isn't supported") {
			failNotes++
		}
	}
	if failNotes != 1 {
		t.Fatalf("expected exactly ONE activation-failure note, got %d: %v", failNotes, notes)
	}
	for _, name := range []string{"gmail_send", "drive_read", "calendar_create"} {
		if _, ok := m.Get(name); ok {
			t.Fatalf("%s should stay disabled after failed activation", name)
		}
	}
	if _, ok := m.Get("os_do"); !ok {
		t.Fatal("working sibling os_do should restore enabled")
	}
}

func TestToolMux_RestoreSilentWhenNotConfigured(t *testing.T) {
	m := New()
	m.Add("gsuite", Stub{Specs: []model.ToolSpec{
		{Name: "gmail_send", Parameters: json.RawMessage(`{}`)},
		{Name: "drive_read", Parameters: json.RawMessage(`{}`)},
		{Name: "calendar_create", Parameters: json.RawMessage(`{}`)},
	}, Hint: "stub"})
	m.SetEnabled("gsuite", false)

	builds := 0
	m.RegisterActivator("gsuite", func() (Plugin, func(), error) {
		builds++
		return nil, nil, fmt.Errorf("gsuite plugin: %w yet — run `/configure gsuite`", ErrNotConfigured)
	})

	notes := m.Restore(map[string]bool{
		"gmail_send": true, "drive_read": true, "calendar_create": true,
	})

	if builds != 1 {
		t.Fatalf("activator should run once even when not configured, ran %d times", builds)
	}
	if len(notes) != 0 {
		t.Fatalf("an unconfigured plugin must restore silently, got notes: %v", notes)
	}
	for _, name := range []string{"gmail_send", "drive_read", "calendar_create"} {
		if _, ok := m.Get(name); ok {
			t.Fatalf("%s should stay disabled when the plugin isn't configured", name)
		}
	}
}

func TestToolMux_RankingStatus_Diagnostic(t *testing.T) {
	ctx := context.Background()

	small := New()
	for i := 0; i < 5; i++ {
		small.Add("p", fakePlugin{name: "tool" + strconv.Itoa(i)})
	}
	if _, err := small.Search(ctx, []float32{1, 0}, 12); err != nil {
		t.Fatalf("Search: %v", err)
	}
	ranked, _, catalog, reason, ok := small.RankingStatus()
	if !ok {
		t.Fatal("RankingStatus must be set after a Search")
	}
	if ranked {
		t.Error("a sub-threshold catalog must not rank")
	}
	if catalog != 5 {
		t.Errorf("catalog=%d, want 5", catalog)
	}
	if !strings.Contains(reason, "threshold") {
		t.Errorf("reason should cite the threshold, got %q", reason)
	}

	big := New()
	for i := 0; i < 25; i++ {
		big.Add("p", fakePlugin{name: "tool" + strconv.Itoa(i)})
	}
	if _, err := big.Search(ctx, []float32{1, 0}, 12); err != nil {
		t.Fatalf("Search: %v", err)
	}
	ranked, surfaced, catalog, reason, ok := big.RankingStatus()
	if !ok || ranked {
		t.Errorf("no embedder → ranking OFF; got ranked=%v ok=%v", ranked, ok)
	}
	if surfaced != 25 || catalog != 25 {
		t.Errorf("full catalog expected: surfaced=%d catalog=%d, want 25/25", surfaced, catalog)
	}
	if !strings.Contains(reason, "embedder") {
		t.Errorf("reason should cite the missing embedder, got %q", reason)
	}
}

func TestReconnectPeersSilently_LogsUnreadablePeers(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "peers.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	defer slog.SetDefault(prev)
	mux := New()
	mux.SetMCPDeps(MCPDeps{Ctx: context.Background()})
	mux.ReconnectPeersSilently(dir)
	if got := buf.String(); !strings.Contains(got, "peers.json unreadable") || !strings.Contains(got, "level=WARN") {
		t.Errorf("want a warning about peers.json, got %q", got)
	}
}

func TestSetOnToggleHearsTheOperatorsChanges(t *testing.T) {
	mux := New()
	mux.Add("gh", Stub{Specs: []model.ToolSpec{{Name: "gh_search"}, {Name: "gh_pr"}}})
	var got []string
	mux.SetOnToggle(func(label, target string, on bool, tools int) {
		got = append(got, fmt.Sprintf("%s %s %v %d", label, target, on, tools))
	})
	mux.SetEnabled("gh", false)
	mux.Restore(map[string]bool{"gh_pr": true})
	if len(got) != 0 {
		t.Fatalf("launch and restore were told: %q", got)
	}
	mux.SetOnChange(func(map[string]bool) {})
	mux.SetEnabled("gh", true)
	mux.SetEnabled("gh_pr", false)
	mux.SetPluginEnabled("gh", false)
	mux.SetEnabled("nope", true)
	want := []string{"gh gh true 2", "gh gh_pr false 1", "gh gh false 2"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("toggles = %q, want %q", got, want)
	}
}

func TestToolMux_LaunchBuiltRebuildsOnReenable(t *testing.T) {
	mux := New()
	var hit string
	mux.Add("github", fakePlugin{name: "github", lastHit: &hit})
	builds, cleanups := 0, 0
	mux.AdoptLaunched("github", func() (Plugin, func(), error) {
		builds++
		return fakePlugin{name: "github", lastHit: &hit}, func() { cleanups++ }, nil
	}, func() { cleanups++ })
	mux.SetEnabled("github", false)
	mux.SetEnabled("github", true)
	if builds != 1 || cleanups != 1 {
		t.Fatalf("disable→enable should tear down the launch build and rebuild: builds=%d cleanups=%d", builds, cleanups)
	}
}

type refusingPlugin struct {
	fakePlugin
	words string
}

func (p refusingPlugin) Refuses(context.Context, model.ToolCall) (string, bool) {
	return p.words, p.words != ""
}

func TestToolMux_AsksAToolsOwnPluginWhatItRefuses(t *testing.T) {
	var hit string
	mux := New()
	mux.Add("plain", fakePlugin{name: "plain", lastHit: &hit})
	mux.Add("strict", refusingPlugin{fakePlugin{name: "strict", lastHit: &hit}, "never into a terminal"})
	mux.Add("easy", refusingPlugin{fakePlugin{name: "easy", lastHit: &hit}, ""})
	ctx := context.Background()
	for _, c := range []struct {
		tool, words string
		refused     bool
	}{
		{"strict_do", "never into a terminal", true},
		{"easy_do", "", false},
		{"plain_do", "", false},
		{"nothere_do", "", false},
	} {
		if words, refused := mux.Refuses(ctx, model.ToolCall{Name: c.tool}); words != c.words || refused != c.refused {
			t.Errorf("Refuses(%s) = %q, %v; want %q, %v", c.tool, words, refused, c.words, c.refused)
		}
	}
	if hit != "" {
		t.Errorf("asking ran a tool of %q", hit)
	}
	if _, _, err := mux.SetEnabled("strict_do", false); err != nil {
		t.Fatal(err)
	}
	if words, refused := mux.Refuses(ctx, model.ToolCall{Name: "strict_do"}); refused {
		t.Errorf("a tool that is switched off was asked: %q", words)
	}
}
