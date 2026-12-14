package main

import (
	"cmp"
	"context"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"tenant/internal/agent"
	usagestore "tenant/internal/memory/usage"
	"tenant/internal/memory/working"
	"tenant/internal/model"
)

// The plan-loop ceiling defaults to 16, is overridable via config, and an
// explicit flag wins over config.
func TestPlanLoopCeiling_Configurable(t *testing.T) {
	dir := t.TempDir()
	build := func(args []string) model.Profile {
		fs := flag.NewFlagSet("t", flag.ContinueOnError)
		c := bindCommon(fs)
		if err := fs.Parse(append([]string{"--config", dir, "--data", filepath.Join(dir, "data")}, args...)); err != nil {
			t.Fatal(err)
		}
		if err := c.resolve(); err != nil {
			t.Fatal(err)
		}
		r, err := buildRouter(c, slog.New(slog.NewTextHandler(io.Discard, nil)))
		if err != nil {
			t.Fatalf("buildRouter: %v", err)
		}
		p, err := r.ForRole(model.RolePlanner)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}

	// Config with a vLLM provider + explicit model (no autodetect/network).
	cfg := &launchConfig{
		Provider:  "v",
		Providers: map[string]*providerConfig{"v": {Kind: "vllm", Endpoint: "http://127.0.0.1:1", Model: "m", ToolFmt: "qwen"}},
		Embed:     &providerConfig{Kind: "ollama", Endpoint: "http://127.0.0.1:1", Model: "e"},
	}
	if err := cfg.Save(dir); err != nil {
		t.Fatal(err)
	}

	// Default → 16.
	if p := build(nil); p.PlanLoopCeiling != defaultPlanCeiling {
		t.Errorf("default ceiling = %d, want %d", p.PlanLoopCeiling, defaultPlanCeiling)
	}
	// Config override → 40.
	cfg.PlanLoopCeiling = 40
	if err := cfg.Save(dir); err != nil {
		t.Fatal(err)
	}
	if p := build(nil); p.PlanLoopCeiling != 40 {
		t.Errorf("config ceiling = %d, want 40", p.PlanLoopCeiling)
	}
	// Explicit flag wins over config.
	if p := build([]string{"--plan-loop-ceiling", "25"}); p.PlanLoopCeiling != 25 {
		t.Errorf("flag ceiling = %d, want 25 (flag overrides config)", p.PlanLoopCeiling)
	}
}

func newEchoAgent(t *testing.T, log *slog.Logger) *agent.Agent {
	t.Helper()
	r, err := buildRouter(&commonFlags{backend: "echo"}, log)
	if err != nil {
		t.Fatalf("buildRouter(echo): %v", err)
	}
	ag, err := agent.New(agent.Config{
		AgentID: "main", Router: r, Working: working.New(),
		Tools:      agent.NewStaticRegistry(),
		Dispatcher: agent.DispatcherFunc(func(context.Context, model.ToolCall) (string, bool, error) { return "", false, nil }),
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	return ag
}

// modelControl lists backends, hot-swaps the primary into the live agent, and
// adds a new backend — all persisted to config.json.
func TestModelControl_ListUseAdd(t *testing.T) {
	dir := t.TempDir()
	lc := &launchConfig{
		Provider: "a",
		Providers: map[string]*providerConfig{
			"a": {Kind: "echo"},
			"b": {Kind: "echo"},
		},
	}
	if err := lc.Save(dir); err != nil {
		t.Fatal(err)
	}

	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	ag := newEchoAgent(t, log)
	r0 := ag.Router()
	mc := &modelControl{cfgDir: dir, dataDir: filepath.Join(dir, "data"), agentID: "main", ag: ag, log: log}

	// List: two backends, "a" active.
	list := mc.ModelList()
	if len(list) != 2 {
		t.Fatalf("ModelList = %d, want 2", len(list))
	}
	active := ""
	for _, mi := range list {
		if mi.Active {
			active = mi.Name
		}
	}
	if active != "a" {
		t.Fatalf("active = %q, want a", active)
	}

	// Use "b": persists primary + swaps the live router.
	if _, _, err := mc.UseModel("b", ""); err != nil {
		t.Fatalf("UseModel(b): %v", err)
	}
	got, _ := loadLaunchConfig(dir)
	if got.Provider != "b" {
		t.Fatalf("primary not persisted: %q", got.Provider)
	}
	// In-place swap: SAME router pointer (so sub-agents + jobs follow), mutated.
	if ag.Router() != r0 {
		t.Fatal("router pointer should be stable (mutated in place), not replaced")
	}
	if _, _, err := ag.Router().LLMForRole(context.Background(), model.RolePlanner); err != nil {
		t.Fatalf("router should still resolve a planner after swap: %v", err)
	}

	// Unknown name errors.
	if _, _, err := mc.UseModel("ghost", ""); err == nil {
		t.Fatal("UseModel(ghost) should error")
	}

	// Add a new vLLM backend → persisted, switchable.
	addStatus, err := mc.AddModel("gpu", "http://localhost:8000/", "qwen")
	if err != nil {
		t.Fatalf("AddModel: %v", err)
	}
	if !strings.Contains(addStatus, "route.big_role") || !strings.Contains(addStatus, `"gpu"`) {
		t.Errorf("AddModel status missing planner-big bind hint: %q", addStatus)
	}
	got, _ = loadLaunchConfig(dir)
	p := got.Providers["gpu"]
	if p == nil || p.Kind != "vllm" || p.ToolFmt != "qwen" || p.Endpoint != "http://localhost:8000" {
		t.Fatalf("added backend wrong: %+v", p)
	}

	// Remove a non-active backend (and its stored credential).
	creds, _ := loadCredentials(dir)
	creds.Set("gpu", "sk-x")
	_ = creds.Save(dir)
	if _, err := mc.RemoveModel("gpu"); err != nil {
		t.Fatalf("RemoveModel(gpu): %v", err)
	}
	got, _ = loadLaunchConfig(dir)
	if got.Providers["gpu"] != nil {
		t.Fatal("gpu not removed")
	}
	creds, _ = loadCredentials(dir)
	if _, ok := creds.Secrets["gpu"]; ok {
		t.Fatal("gpu credential not cleaned up")
	}

	// Removing the active model is refused.
	if _, err := mc.RemoveModel("b"); err == nil { // "b" is active from the UseModel above
		t.Fatal("removing the active model should be refused")
	}
}

// AddCloudModel registers a keyed cloud provider (zai/openai/grok/anthropic)
// using catalog defaults + stores the key in credentials.json (0600). This
// is the TUI-facing "set me up without dropping to the CLI wizard" path.
func TestModelControl_AddCloudModel(t *testing.T) {
	dir := t.TempDir()
	lc := &launchConfig{Provider: "a", Providers: map[string]*providerConfig{"a": {Kind: "echo"}}}
	if err := lc.Save(dir); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	ag := newEchoAgent(t, log)
	mc := &modelControl{cfgDir: dir, dataDir: filepath.Join(dir, "data"), agentID: "main", ag: ag, log: log}

	// Z.ai: catalog has endpoint + model + tool format, expects an API key.
	status, err := mc.AddCloudModel("zai", "sk-zai-test-key")
	if err != nil {
		t.Fatalf("AddCloudModel(zai): %v", err)
	}
	if !strings.Contains(status, "Z.ai") {
		t.Errorf("status missing provider label: %q", status)
	}
	if !strings.Contains(status, "/model use zai") {
		t.Errorf("status missing switch hint: %q", status)
	}
	if !strings.Contains(status, "route.big_role") || !strings.Contains(status, `"zai"`) {
		t.Errorf("status missing planner-big bind hint: %q", status)
	}

	got, _ := loadLaunchConfig(dir)
	p := got.Providers["zai"]
	if p == nil {
		t.Fatal("zai provider not registered")
	}
	if p.Kind != "zai" {
		t.Errorf("Kind = %q, want zai", p.Kind)
	}
	// As of 2026-05-26 the `zai` catalog default is the coding-plan
	// endpoint (operators on the coding plan are the common case).
	// Metered API access lives under the explicit `zai-metered` kind.
	if p.Endpoint != "https://api.z.ai/api/coding/paas/v4" {
		t.Errorf("Endpoint not pulled from catalog (expected coding-plan default): %q", p.Endpoint)
	}
	if p.Model != "glm-4.6" {
		t.Errorf("Model not pulled from catalog: %q", p.Model)
	}
	if p.ToolFmt != "openai" {
		t.Errorf("ToolFmt not pulled from catalog: %q", p.ToolFmt)
	}
	if p.Auth.Mode != "apikey" || !p.Auth.Stored {
		t.Errorf("Auth wrong: %+v", p.Auth)
	}
	// Key stored in credentials.json, NOT in providers (separation of concerns).
	creds, _ := loadCredentials(dir)
	if got := creds.Get("zai"); got != "sk-zai-test-key" {
		t.Errorf("key not stored: %q", got)
	}

	// Embed provider auto-populated so a later /model use zai builds a full router.
	if got.Embed == nil || got.Embed.Kind != "ollama" {
		t.Errorf("embed provider not auto-populated: %+v", got.Embed)
	}

	// Re-running with a new key for the same provider OVERWRITES the secret
	// but preserves any custom model override.
	got.Providers["zai"].Model = "glm-4.5-air"
	_ = got.Save(dir)
	if _, err := mc.AddCloudModel("zai", "sk-zai-newkey"); err != nil {
		t.Fatalf("AddCloudModel re-run: %v", err)
	}
	got2, _ := loadLaunchConfig(dir)
	if got2.Providers["zai"].Model != "glm-4.5-air" {
		t.Errorf("custom Model override clobbered on re-add: %q", got2.Providers["zai"].Model)
	}
	creds2, _ := loadCredentials(dir)
	if creds2.Get("zai") != "sk-zai-newkey" {
		t.Errorf("key not updated on re-add: %q", creds2.Get("zai"))
	}
}

// AddCloudModel rejects bad inputs with useful errors so the TUI can surface
// them to the user instead of silently no-op'ing.
func TestModelControl_AddCloudModel_Rejects(t *testing.T) {
	dir := t.TempDir()
	(&launchConfig{}).Save(dir)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	ag := newEchoAgent(t, log)
	mc := &modelControl{cfgDir: dir, dataDir: filepath.Join(dir, "data"), agentID: "main", ag: ag, log: log}

	cases := []struct {
		name, kind, key, wantSubstr string
	}{
		{"unknown kind", "made-up", "sk-x", "unknown provider kind"},
		{"empty key", "zai", "  ", "API key is required"},
		{"vllm not keyed", "vllm", "sk-x", "does not use an API key"},
		{"echo not keyed", "echo", "sk-x", "does not use an API key"},
	}
	for _, c := range cases {
		_, err := mc.AddCloudModel(c.kind, c.key)
		if err == nil {
			t.Errorf("[%s] AddCloudModel(%q, %q) should error", c.name, c.kind, c.key)
			continue
		}
		if !strings.Contains(err.Error(), c.wantSubstr) {
			t.Errorf("[%s] error %q should contain %q", c.name, err.Error(), c.wantSubstr)
		}
	}
}

// All four wired keyed providers (zai, openai, grok, anthropic) must have a
// non-empty DefaultEndpoint in the catalog — otherwise AddCloudModel can't
// pre-populate them. Guards against catalog drift.
// TestProviderKinds_ZaiCodingPlanEndpointShape — drift guard for the
// load-bearing distinction discovered 2026-05-26: the metered Z.ai
// route `/api/paas/v4` and the coding-plan route `/api/coding/paas/v4`
// are SEPARATE billing surfaces. An operator on the coding plan
// pointing at the metered route gets HTTP 429 "Insufficient balance"
// (which now maps to ErrInsufficientBalance — see vllm/classify_test.go).
// If a refactor accidentally collapses the kinds back to one URL,
// this test breaks BEFORE the user hits the billing wall again.
func TestProviderKinds_ZaiCodingPlanEndpointShape(t *testing.T) {
	cases := []struct {
		id          string
		mustContain string
		mustNotHave string
	}{
		// As of 2026-05-26, kind=zai DEFAULTS to the coding plan (most
		// common operator case). The metered route lives behind the
		// explicit `zai-metered` kind.
		{"zai", "/api/coding/paas/v4", ""},
		{"zai-coding", "/api/coding/paas/v4", ""},
		{"zai-coding-cn", "open.bigmodel.cn/api/coding/paas/v4", ""},
		// Metered: must NOT contain /coding/ — that distinction is the
		// whole point of the separate kind.
		{"zai-metered", "/api/paas/v4", "/coding/"},
	}
	for _, c := range cases {
		pk, ok := providerKinds[c.id]
		if !ok {
			t.Errorf("%s missing from providerKinds", c.id)
			continue
		}
		if !strings.Contains(pk.DefaultEndpoint, c.mustContain) {
			t.Errorf("%s endpoint %q must contain %q (route is the only thing distinguishing metered vs coding-plan)",
				c.id, pk.DefaultEndpoint, c.mustContain)
		}
		if c.mustNotHave != "" && strings.Contains(pk.DefaultEndpoint, c.mustNotHave) {
			t.Errorf("%s endpoint must NOT contain %q (got %q)", c.id, c.mustNotHave, pk.DefaultEndpoint)
		}
	}
	// providerOrder must include all variants so the setup wizard surfaces them.
	for _, id := range []string{"zai", "zai-coding", "zai-coding-cn", "zai-metered"} {
		found := false
		for _, o := range providerOrder {
			if o == id {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("%s missing from providerOrder — won't appear in the setup wizard menu", id)
		}
	}
}

// TestSetReasoningEffort verifies the live reasoning-effort control: it persists
// per-provider, normalizes the "max" alias to "xhigh" and "off" to empty, rejects
// unknown levels, and refuses providers whose kind doesn't support reasoning.
func TestSetReasoningEffort(t *testing.T) {
	dir := t.TempDir()
	lc := &launchConfig{
		Provider: "sakana",
		Providers: map[string]*providerConfig{
			"sakana": {Kind: "sakana", Endpoint: "https://api.sakana.ai", Model: "fugu-ultra", ToolFmt: "openai"},
			"openai": {Kind: "openai", Endpoint: "https://api.openai.com", Model: "gpt-4o", ToolFmt: "openai"},
		},
	}
	if err := lc.Save(dir); err != nil {
		t.Fatal(err)
	}
	mc := &modelControl{cfgDir: dir, dataDir: filepath.Join(dir, "data"), agentID: "main", ag: newEchoAg(t),
		log: slog.New(slog.NewTextHandler(io.Discard, nil))}

	// Set a valid level — persists on the active provider.
	if _, err := mc.SetReasoningEffort("high"); err != nil {
		t.Fatalf("SetReasoningEffort(high): %v", err)
	}
	if got, _ := loadLaunchConfig(dir); got.Providers["sakana"].Reasoning != "high" {
		t.Errorf("reasoning not persisted: %q", got.Providers["sakana"].Reasoning)
	}
	// "max" is Fugu's alias for "xhigh".
	if _, err := mc.SetReasoningEffort("max"); err != nil {
		t.Fatalf("SetReasoningEffort(max): %v", err)
	}
	if got, _ := loadLaunchConfig(dir); got.Providers["sakana"].Reasoning != "xhigh" {
		t.Errorf("max should normalize to xhigh; got %q", got.Providers["sakana"].Reasoning)
	}
	// "off" clears it.
	if _, err := mc.SetReasoningEffort("off"); err != nil {
		t.Fatalf("SetReasoningEffort(off): %v", err)
	}
	if got, _ := loadLaunchConfig(dir); got.Providers["sakana"].Reasoning != "" {
		t.Errorf("off should clear; got %q", got.Providers["sakana"].Reasoning)
	}
	// Unknown level rejected.
	if _, err := mc.SetReasoningEffort("ludicrous"); err == nil {
		t.Error("expected error for unknown reasoning level")
	}

	// A provider whose kind doesn't support reasoning is refused (would 400).
	lc.Provider = "openai"
	if err := lc.Save(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := mc.SetReasoningEffort("high"); err == nil {
		t.Error("expected error setting reasoning on a non-reasoning provider")
	}
	if mc.ReasoningSupported() {
		t.Error("ReasoningSupported should be false when openai is the active provider")
	}
}

// TestProviderKinds_SakanaShape — drift guard for the Sakana AI (Fugu)
// integration. The Fugu API is OpenAI-compatible, so it rides the vllm
// backend with the "openai" tool format (native tool_calls). The
// load-bearing detail: the documented base is https://api.sakana.ai/v1,
// but we register it WITHOUT the trailing /v1 and leave ChatPath empty so
// the default ChatPath (/v1/chat/completions) resolves to exactly one /v1
// (not /v1/v1/...) and the standard /v1/models listing works on the first
// try — mirroring the "openai" kind. If a refactor appends /v1 to the
// endpoint or sets a ChatPath, the chat URL doubles up and this breaks.
func TestProviderKinds_SakanaShape(t *testing.T) {
	pk, ok := providerKinds["sakana"]
	if !ok {
		t.Fatal("sakana missing from providerKinds")
	}
	if pk.Backend != "vllm" {
		t.Errorf("sakana Backend=%q want vllm (Fugu is OpenAI-compatible)", pk.Backend)
	}
	if pk.DefaultEndpoint != "https://api.sakana.ai" {
		t.Errorf("sakana DefaultEndpoint=%q want https://api.sakana.ai (no /v1 — default ChatPath adds it)", pk.DefaultEndpoint)
	}
	if strings.HasSuffix(pk.DefaultEndpoint, "/v1") {
		t.Errorf("sakana DefaultEndpoint must NOT carry /v1 (got %q) — would double to /v1/v1/chat/completions", pk.DefaultEndpoint)
	}
	if pk.ChatPath != "" {
		t.Errorf("sakana ChatPath=%q want empty (endpoint has no version segment, so the default /v1/chat/completions applies)", pk.ChatPath)
	}
	if pk.DefaultToolFmt != "openai" {
		t.Errorf("sakana DefaultToolFmt=%q want openai (native OpenAI tool_calls)", pk.DefaultToolFmt)
	}
	if pk.DefaultModel != "fugu-ultra" {
		t.Errorf("sakana DefaultModel=%q want fugu-ultra", pk.DefaultModel)
	}
	if pk.KeyEnv != "SAKANA_API_KEY" {
		t.Errorf("sakana KeyEnv=%q want SAKANA_API_KEY", pk.KeyEnv)
	}
	found := false
	for _, o := range providerOrder {
		if o == "sakana" {
			found = true
			break
		}
	}
	if !found {
		t.Error("sakana missing from providerOrder — won't appear in the setup wizard menu")
	}
	// The settings page / `/configure` can only store a key for a CredID in
	// the catalog, keyed by the same id the runtime reads (== the kind id).
	if s, ok := lookupKeySpec("sakana"); !ok || s.Kind != keyProvider {
		t.Errorf("sakana missing from keyCatalog as keyProvider (got %+v ok=%v)", s, ok)
	}
}

func TestProviderKinds_KeyedHaveDefaults(t *testing.T) {
	for _, id := range []string{"zai", "zai-coding", "zai-coding-cn", "openai", "grok", "sakana", "openrouter", "gemini", "anthropic"} {
		pk, ok := providerKinds[id]
		if !ok {
			t.Errorf("%s missing from providerKinds", id)
			continue
		}
		if !pk.NeedsKey {
			t.Errorf("%s should have NeedsKey=true", id)
		}
		if !pk.Wired {
			t.Errorf("%s should have Wired=true (catalog entry exists, backend must too)", id)
		}
		if pk.DefaultEndpoint == "" {
			t.Errorf("%s missing DefaultEndpoint — /model add-cloud can't pre-populate", id)
		}
		if pk.DefaultModel == "" {
			t.Errorf("%s missing DefaultModel — /model add-cloud has nothing to call", id)
		}
		if pk.KeyEnv == "" {
			t.Errorf("%s missing KeyEnv — operators rely on env-var refs", id)
		}
	}
}

// recordUsage files a main-agent call under the launch's model (the backend
// for echo) with its trace, and does nothing without a ledger (TEN-389).
func TestRecordUsage(t *testing.T) {
	s, err := usagestore.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	recordUsage(ctx, s, &commonFlags{agent: "main", backend: "vllm", vllmModel: "qwen"}, 3, 4, "t1")
	recordUsage(ctx, s, &commonFlags{agent: "main", backend: "echo", vllmModel: "qwen"}, 1, 1, "")
	recordUsage(ctx, nil, &commonFlags{agent: "main", backend: "vllm"}, 1, 1, "")
	rows, err := s.DB().Query(`SELECT agent_id, model, tokens_in, tokens_out, coalesce(trace_id, '') FROM token_usage ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var agentID, mdl, trace string
		var in, out int
		if err := rows.Scan(&agentID, &mdl, &in, &out, &trace); err != nil {
			t.Fatal(err)
		}
		got = append(got, fmt.Sprintf("%s %s %d %d %s", agentID, mdl, in, out, trace))
	}
	if want := "main qwen 3 4 t1|main echo 1 1 "; strings.Join(got, "|") != want {
		t.Fatalf("rows = %q, want %q", strings.Join(got, "|"), want)
	}
}

// TestProviderKinds_HostedPresets holds the OpenRouter and Gemini presets
// (TEN-588) to the URLs their providers document: the base plus the chat path
// the vllm backend appends (its default /v1/chat/completions unless the kind
// sets one) must be the documented chat-completions address, once. Both speak
// OpenAI tool calls, need a key read from their own variable, are offered in
// setup, and can have the key stored from the settings page.
func TestProviderKinds_HostedPresets(t *testing.T) {
	for id, want := range map[string]struct{ chat, env, model string }{
		"openrouter": {"https://openrouter.ai/api/v1/chat/completions", "OPENROUTER_API_KEY", "openrouter/auto"},
		"gemini":     {"https://generativelanguage.googleapis.com/v1beta/openai/chat/completions", "GEMINI_API_KEY", "gemini-flash-latest"},
	} {
		pk, ok := providerKinds[id]
		if !ok {
			t.Errorf("%s missing from providerKinds", id)
			continue
		}
		chatPath := cmp.Or(pk.ChatPath, "/v1/chat/completions") // vllm.Backend.chatPath
		if got := strings.TrimRight(pk.DefaultEndpoint, "/") + chatPath; got != want.chat {
			t.Errorf("%s chat URL = %s, want %s", id, got, want.chat)
		}
		if pk.Backend != "vllm" || pk.DefaultToolFmt != "openai" || !pk.NeedsKey || !pk.Wired || pk.Local || !pk.EstimateTokens {
			t.Errorf("%s = %+v: want the vllm backend, openai tool calls, a key, wired, hosted, estimated tokens", id, pk)
		}
		if pk.KeyEnv != want.env || pk.DefaultModel != want.model {
			t.Errorf("%s KeyEnv=%q DefaultModel=%q, want %q %q", id, pk.KeyEnv, pk.DefaultModel, want.env, want.model)
		}
		if !slices.Contains(providerOrder, id) {
			t.Errorf("%s missing from providerOrder: setup would not offer it", id)
		}
		if s, ok := lookupKeySpec(id); !ok || s.Kind != keyProvider || !slices.Contains(s.EnvVars, want.env) {
			t.Errorf("%s key spec = %+v (ok %v): want a provider key read from %s", id, s, ok, want.env)
		}
	}
}
