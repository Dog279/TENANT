package main

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"tenant/internal/model"
	"tenant/internal/tui"
)

func userAgentRows(rows []tui.AgentInfo) []tui.AgentInfo {
	var out []tui.AgentInfo
	for _, r := range rows {
		if !r.Builtin {
			out = append(out, r)
		}
	}
	return out
}

func TestAgentControl_AddListShowRemove(t *testing.T) {
	dir := t.TempDir()
	lc := &launchConfig{
		Provider: "gpu",
		Providers: map[string]*providerConfig{
			"gpu": {Kind: "vllm", Endpoint: "http://localhost:8000", Model: "aeon-ultimate"},
			"zai": {Kind: "zai", Endpoint: "https://api.z.ai/api/paas/v4", Model: "glm-4.6"},
		},
	}
	if err := lc.Save(dir); err != nil {
		t.Fatal(err)
	}
	ac := &agentControl{cfgDir: dir}

	status, err := ac.Add("researcher", "zai", "glm-4.6", "web researcher specialist", "")
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	if !strings.Contains(status, "zai/glm-4.6") {
		t.Errorf("status missing model: %q", status)
	}
	if _, err := ac.Add("synthesizer", "gpu", "", "report writer", ""); err != nil {
		t.Fatalf("Add synth: %v", err)
	}

	rows, err := ac.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	user := userAgentRows(rows)
	if len(user) != 2 {
		t.Fatalf("want 2 user rows, got %d", len(user))
	}
	if user[0].Name != "researcher" || user[1].Name != "synthesizer" {
		t.Errorf("sort wrong: %v", user)
	}
	if !user[0].Valid || !user[1].Valid {
		t.Errorf("rows not valid: %+v", user)
	}
	if user[1].Model != "aeon-ultimate" {
		t.Errorf("synth model not resolved from provider: %q", user[1].Model)
	}

	d, err := ac.Show("researcher")
	if err != nil {
		t.Fatalf("Show: %v", err)
	}
	if d.Provider != "zai" || d.Model != "glm-4.6" {
		t.Errorf("show wrong: %+v", d)
	}

	if _, err := ac.Remove("researcher"); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	rows, _ = ac.List()
	user = userAgentRows(rows)
	if len(user) != 1 || user[0].Name != "synthesizer" {
		t.Errorf("remove wrong: %+v", user)
	}
	if _, err := ac.Remove("ghost"); err == nil {
		t.Error("Remove(ghost) should error")
	}
}

func TestAgentControl_Add_Rejects(t *testing.T) {
	dir := t.TempDir()
	lc := &launchConfig{Providers: map[string]*providerConfig{
		"gpu": {Kind: "vllm", Endpoint: "http://x", Model: "m"},
	}}
	if err := lc.Save(dir); err != nil {
		t.Fatal(err)
	}
	ac := &agentControl{cfgDir: dir}

	cases := []struct{ name, prov, want string }{
		{"", "gpu", "name and provider"},
		{"researcher", "", "name and provider"},
		{"researcher", "nope", "not configured"},
		{"bad name!", "gpu", "unsafe characters"},
		{"with space", "gpu", "unsafe characters"},
		{"../slash", "gpu", "unsafe characters"},
	}
	for _, c := range cases {
		_, err := ac.Add(c.name, c.prov, "", "", "")
		if err == nil {
			t.Errorf("Add(%q,%q) should error", c.name, c.prov)
			continue
		}
		if !strings.Contains(err.Error(), c.want) {
			t.Errorf("Add(%q,%q) error %q should contain %q", c.name, c.prov, err, c.want)
		}
	}
}

func TestAgentControl_SetSoul(t *testing.T) {
	dir := t.TempDir()
	lc := &launchConfig{Providers: map[string]*providerConfig{
		"gpu": {Kind: "vllm", Endpoint: "http://x", Model: "m"},
	}}
	_ = lc.Save(dir)
	ac := &agentControl{cfgDir: dir}
	_, _ = ac.Add("researcher", "gpu", "", "", "")

	body := "You are a thorough web researcher. Cite every claim."
	if _, err := ac.SetSoul("researcher", body); err != nil {
		t.Fatalf("SetSoul: %v", err)
	}
	d, _ := ac.Show("researcher")
	if d.Soul != body {
		t.Errorf("soul not persisted: %q", d.Soul)
	}
	rows, _ := ac.List()
	if !rows[0].HasSoul {
		t.Error("HasSoul=false after set")
	}

	if _, err := ac.SetSoul("researcher", ""); err != nil {
		t.Fatalf("SetSoul clear: %v", err)
	}
	d, _ = ac.Show("researcher")
	if d.Soul != "" {
		t.Errorf("soul not cleared: %q", d.Soul)
	}
	if _, err := ac.SetSoul("ghost", "x"); err == nil {
		t.Error("SetSoul(ghost) should error")
	}
}

func TestAgentControl_Add_PreservesPriorSoulOnPartialUpdate(t *testing.T) {
	dir := t.TempDir()
	lc := &launchConfig{Providers: map[string]*providerConfig{
		"gpu": {Kind: "vllm", Endpoint: "http://x", Model: "m1"},
		"zai": {Kind: "zai", Endpoint: "https://api.z.ai", Model: "glm-4.6"},
	}}
	_ = lc.Save(dir)
	ac := &agentControl{cfgDir: dir}

	_, _ = ac.Add("researcher", "gpu", "", "old desc", "")
	_, _ = ac.SetSoul("researcher", "thorough researcher")

	_, _ = ac.Add("researcher", "zai", "glm-4.6", "", "")

	d, _ := ac.Show("researcher")
	if d.Provider != "zai" {
		t.Errorf("provider not updated: %q", d.Provider)
	}
	if d.Description != "old desc" {
		t.Errorf("description clobbered: %q", d.Description)
	}
	if d.Soul != "thorough researcher" {
		t.Errorf("soul clobbered: %q", d.Soul)
	}
}

func TestAgentControl_Rename(t *testing.T) {
	dir := t.TempDir()
	lc := &launchConfig{Providers: map[string]*providerConfig{
		"gpu": {Kind: "vllm", Endpoint: "http://x", Model: "m"},
	}}
	_ = lc.Save(dir)
	ac := &agentControl{cfgDir: dir}
	_, _ = ac.Add("researcher", "gpu", "", "deep web", "")
	_, _ = ac.SetSoul("researcher", "be thorough")

	status, err := ac.Rename("researcher", "deep-researcher")
	if err != nil {
		t.Fatalf("Rename: %v", err)
	}
	if !strings.Contains(status, "renamed") {
		t.Errorf("status missing 'renamed': %q", status)
	}

	rows, _ := ac.List()
	user := userAgentRows(rows)
	if len(user) != 1 || user[0].Name != "deep-researcher" {
		t.Fatalf("want [deep-researcher] user row after rename, got %v", user)
	}
	d, _ := ac.Show("deep-researcher")
	if d.Description != "deep web" || d.Soul != "be thorough" {
		t.Errorf("rename clobbered fields: %+v", d)
	}
	if _, err := ac.Show("researcher"); err == nil {
		t.Error("old name should not resolve after rename")
	}
}

func TestAgentControl_Rename_Rejects(t *testing.T) {
	dir := t.TempDir()
	lc := &launchConfig{Providers: map[string]*providerConfig{
		"gpu": {Kind: "vllm", Endpoint: "http://x", Model: "m"},
	}}
	_ = lc.Save(dir)
	ac := &agentControl{cfgDir: dir}
	_, _ = ac.Add("a", "gpu", "", "", "")
	_, _ = ac.Add("b", "gpu", "", "", "")

	cases := []struct{ old_, new_, want string }{
		{"", "x", "both old and new"},
		{"a", "", "both old and new"},
		{"a", "a", "same"},
		{"ghost", "x", "no agent named"},
		{"a", "b", "already exists"},
		{"a", "bad name!", "unsafe characters"},
	}
	for _, c := range cases {
		_, err := ac.Rename(c.old_, c.new_)
		if err == nil {
			t.Errorf("Rename(%q,%q) should error", c.old_, c.new_)
			continue
		}
		if !strings.Contains(err.Error(), c.want) {
			t.Errorf("Rename(%q,%q) error %q should contain %q", c.old_, c.new_, err, c.want)
		}
	}
}

func TestAgentControl_SetModel(t *testing.T) {
	dir := t.TempDir()
	lc := &launchConfig{Providers: map[string]*providerConfig{
		"gpu": {Kind: "vllm", Endpoint: "http://x", Model: "old-model"},
		"zai": {Kind: "zai", Endpoint: "https://api.z.ai", Model: "glm-4.6"},
	}}
	_ = lc.Save(dir)
	ac := &agentControl{cfgDir: dir}
	_, _ = ac.Add("researcher", "gpu", "", "the role", "")
	_, _ = ac.SetSoul("researcher", "stay focused")

	status, err := ac.SetModel("researcher", "zai", "")
	if err != nil {
		t.Fatalf("SetModel: %v", err)
	}
	if !strings.Contains(status, "zai/glm-4.6") {
		t.Errorf("status missing zai/glm-4.6: %q", status)
	}
	d, _ := ac.Show("researcher")
	if d.Provider != "zai" {
		t.Errorf("provider not updated: %q", d.Provider)
	}
	if d.Description != "the role" || d.Soul != "stay focused" {
		t.Errorf("SetModel clobbered preserved fields: %+v", d)
	}

	if _, err := ac.SetModel("researcher", "gpu", "aeon-ultimate"); err != nil {
		t.Fatalf("SetModel override: %v", err)
	}
	d, _ = ac.Show("researcher")
	if d.Provider != "gpu" || d.Model != "aeon-ultimate" {
		t.Errorf("override not applied: %+v", d)
	}
	if d.Soul != "stay focused" {
		t.Errorf("soul lost on second swap: %q", d.Soul)
	}
}

func TestAgentControl_SetModel_MaterializesBuiltin(t *testing.T) {
	dir := t.TempDir()
	lc := &launchConfig{Providers: map[string]*providerConfig{
		"gpu": {Kind: "vllm", Endpoint: "http://x", Model: "qwen-coder"},
	}}
	_ = lc.Save(dir)
	ac := &agentControl{cfgDir: dir}

	status, err := ac.SetModel("programmer", "gpu", "")
	if err != nil {
		t.Fatalf("SetModel on built-in should succeed, got: %v", err)
	}
	if !strings.Contains(status, "gpu/qwen-coder") {
		t.Errorf("status missing gpu/qwen-coder: %q", status)
	}

	d, err := ac.Show("Programmer")
	if err != nil {
		t.Fatalf("Show(Programmer): %v", err)
	}
	if d.Provider != "gpu" {
		t.Errorf("provider not pinned: %q", d.Provider)
	}
	if strings.TrimSpace(d.Soul) == "" {
		t.Error("built-in soul was lost on materialize")
	}
	if !strings.Contains(d.Description, "implements features") {
		t.Errorf("built-in description not preserved: %q", d.Description)
	}

	reloaded, _ := loadLaunchConfig(dir)
	if reloaded.Agents["Programmer"] == nil {
		t.Error("override not persisted under canonical name")
	}
	if reloaded.Agents["Programmer"] != nil && reloaded.Agents["Programmer"].Builtin {
		t.Error("materialized override must not be marked Builtin")
	}
}

func TestAgentControl_SetSoul_MaterializesBuiltin(t *testing.T) {
	dir := t.TempDir()
	_ = (&launchConfig{}).Save(dir)
	ac := &agentControl{cfgDir: dir}
	if _, err := ac.SetSoul("QA", "be ruthless"); err != nil {
		t.Fatalf("SetSoul on built-in should succeed: %v", err)
	}
	d, _ := ac.Show("QA")
	if d.Soul != "be ruthless" {
		t.Errorf("soul not applied: %q", d.Soul)
	}
}

func TestAgentControl_SetModel_Rejects(t *testing.T) {
	dir := t.TempDir()
	lc := &launchConfig{Providers: map[string]*providerConfig{
		"gpu":         {Kind: "vllm", Endpoint: "http://x", Model: "m"},
		"vllm-no-mdl": {Kind: "vllm", Endpoint: "http://x"},
	}}
	_ = lc.Save(dir)
	ac := &agentControl{cfgDir: dir}
	_, _ = ac.Add("researcher", "gpu", "", "", "")

	cases := []struct{ name, prov, mdl, want string }{
		{"", "gpu", "", "name and provider"},
		{"researcher", "", "", "name and provider"},
		{"ghost", "gpu", "", "no agent named"},
		{"researcher", "nope", "", "is not configured"},
		{"researcher", "vllm-no-mdl", "", "has no Model"},
	}
	for _, c := range cases {
		_, err := ac.SetModel(c.name, c.prov, c.mdl)
		if err == nil {
			t.Errorf("SetModel(%q,%q,%q) should error", c.name, c.prov, c.mdl)
			continue
		}
		if !strings.Contains(err.Error(), c.want) {
			t.Errorf("SetModel(%q,%q,%q) error %q should contain %q", c.name, c.prov, c.mdl, err, c.want)
		}
	}
}

func TestSafeAgentName(t *testing.T) {
	good := []string{"researcher", "data_analyst", "synth-2", "a", "X"}
	bad := []string{"", "bad name", "../etc", "rm-rf/", "a:b", "name."}
	for _, n := range good {
		if !safeAgentName(n) {
			t.Errorf("safeAgentName(%q) = false, want true", n)
		}
	}
	for _, n := range bad {
		if safeAgentName(n) {
			t.Errorf("safeAgentName(%q) = true, want false", n)
		}
	}
}

func TestRenderAgentsForOrchestrator(t *testing.T) {
	if got := renderAgentsForOrchestrator(nil); got != "" {
		t.Errorf("nil registry should produce empty, got %q", got)
	}
	if got := renderAgentsForOrchestrator(map[string]*agentProfile{}); got != "" {
		t.Errorf("empty registry should produce empty, got %q", got)
	}
	got := renderAgentsForOrchestrator(map[string]*agentProfile{
		"researcher": {Provider: "zai", Model: "glm-4.6", Description: "web research"},
		"writer":     {Provider: "gpu", Description: "synthesis"},
	})
	for _, want := range []string{
		"researcher", "zai/glm-4.6", "web research",
		"writer", "gpu", "synthesis",
		"spawn_agent(role=<name>",
		"coding/implementation specialist", "route SUBSTANTIAL coding", "TRIVIAL edits yourself",
		"keep doing your own independent work", "team_await only when you need their results",
		"always before any final answer that depends on",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("rendered prompt missing %q:\n%s", want, got)
		}
	}
}

func TestRenderAgentsForOrchestrator_NoSteeringWithoutAgents(t *testing.T) {
	for _, agents := range []map[string]*agentProfile{nil, {}} {
		got := renderAgentsForOrchestrator(agents)
		if got != "" {
			t.Errorf("no agents must yield empty prompt, got %q", got)
		}
	}
}

func TestProfileSystemPrompt(t *testing.T) {
	base := profileSystemPrompt("main-r-1", "researcher", "main", "")
	if !strings.Contains(base, "You are") {
		t.Errorf("base prompt missing: %q", base)
	}
	if strings.Contains(base, "--- Your identity ---") {
		t.Error("empty soul should not add identity block")
	}

	withSoul := profileSystemPrompt("main-r-1", "researcher", "main",
		"You are a thorough web researcher. Cite every claim.")
	if !strings.Contains(withSoul, "--- Your identity ---") {
		t.Error("non-empty soul should add identity block")
	}
	if !strings.Contains(withSoul, "thorough web researcher") {
		t.Error("soul body missing")
	}
	if !strings.Contains(withSoul, "You are") {
		t.Error("base member prompt missing when soul added")
	}
}

func TestBuildProfileRouter_RejectsMisconfig(t *testing.T) {
	dir := t.TempDir()
	lc := &launchConfig{Providers: map[string]*providerConfig{
		"gpu-good":    {Kind: "vllm", Endpoint: "http://x", Model: "m"},
		"zai-no-key":  {Kind: "zai", Endpoint: "https://api.z.ai", Model: "glm-4.6", Auth: authCfg{Mode: "apikey", Stored: true}},
		"vllm-no-mdl": {Kind: "vllm", Endpoint: "http://x"},
	}}
	_ = lc.Save(dir)

	cases := []struct {
		name, profile, want string
		ap                  *agentProfile
	}{
		{"nil profile", "x", "nil", nil},
		{"missing provider", "x", "unknown provider", &agentProfile{Provider: "ghost"}},
		{"keyed no secret", "x", "needs an API key", &agentProfile{Provider: "zai-no-key"}},
		{"no model resolvable", "x", "no Model configured", &agentProfile{Provider: "vllm-no-mdl"}},
	}
	for _, c := range cases {
		_, err := buildProfileRouter(c.profile, c.ap, lc, dir, model.Profile{}, nil)
		if err == nil {
			t.Errorf("[%s] should error", c.name)
			continue
		}
		if !strings.Contains(err.Error(), c.want) {
			t.Errorf("[%s] error %q should contain %q", c.name, err.Error(), c.want)
		}
	}

	r, err := buildProfileRouter("ok", &agentProfile{Provider: "gpu-good"}, lc, dir, model.Profile{}, nil)
	if err != nil {
		t.Fatalf("happy path: %v", err)
	}
	if r == nil {
		t.Fatal("router nil on happy path")
	}
}

func TestLaunchConfig_AgentsRoundTrip(t *testing.T) {
	dir := t.TempDir()
	in := &launchConfig{
		Agents: map[string]*agentProfile{
			"researcher": {Provider: "zai", Model: "glm-4.6", Description: "web", Soul: "be thorough"},
			"writer":     {Provider: "gpu"},
		},
	}
	if err := in.Save(dir); err != nil {
		t.Fatal(err)
	}
	out, err := loadLaunchConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Agents) != 2 {
		t.Fatalf("want 2 agents, got %d", len(out.Agents))
	}
	r := out.Agents["researcher"]
	if r == nil || r.Provider != "zai" || r.Model != "glm-4.6" || r.Soul != "be thorough" {
		t.Errorf("round-trip lost data: %+v", r)
	}
	if _, err := loadLaunchConfig(dir); err != nil {
		t.Errorf("re-read failed: %v", err)
	}
	_ = filepath.Join
}

func TestAgentControl_List_CustomizedBuiltinStaysValid(t *testing.T) {
	ac := &agentControl{cfgDir: t.TempDir()}
	if _, err := ac.SetSoul("QA", "Try harder to break it."); err != nil {
		t.Fatal(err)
	}
	rows, err := ac.List()
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if r.Name != "QA" {
			continue
		}
		if r.Builtin || r.Provider != "" || !r.Valid || r.Model != "(your model)" || !r.HasSoul {
			t.Errorf("customized QA = %+v; want not Builtin, no provider, valid, (your model), with instructions", r)
		}
		return
	}
	t.Fatal("QA missing from the list")
}

func TestBuildProfileRouter_EmbedsOnAnotherBackend(t *testing.T) {
	dir := t.TempDir()
	lc := &launchConfig{Providers: map[string]*providerConfig{
		"cc": {Kind: "claudecode", Endpoint: "claudecode://auto", Model: "claude-opus-5-5"},
	}}
	_ = lc.Save(dir)
	for _, backend := range []string{"vllm", "echo"} {
		embed := model.Profile{ID: "embed-" + backend, Role: model.RoleEmbedder, Backend: backend, ProviderKind: backend, Endpoint: "http://127.0.0.1:1", Model: "nomic-embed-text",
			EstimateTokensOnly: true, ContextLength: 8192, OperationalContextBudget: 8192, ToolFormat: "openai", EmbedDim: 768}
		r, err := buildProfileRouter("qa", &agentProfile{Provider: "cc"}, lc, dir, embed, nil)
		if err != nil {
			t.Fatalf("[%s] build: %v", backend, err)
		}
		if _, _, err := r.EmbedderForRole(context.Background(), model.RoleEmbedder); err != nil {
			t.Errorf("[%s] a claudecode helper's router can't build the shared embedder: %v", backend, err)
		}
	}
}
