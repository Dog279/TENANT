package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"tenant/internal/agent"
	"tenant/internal/memory/skills"
	"tenant/internal/model"
	"tenant/internal/tui"
)

// skillRetriever adapts the skills.Store to agent.SkillRetriever so the
// agent can pull relevant T4 recipes into the prompt. Only eligible skills
// come back: trusted ones, and with tools set, ones whose required tools are
// enabled in the agent's registry (TEN-298).
type skillRetriever struct {
	st      *skills.Store
	agentID string
	tools   toolLister // the agent's tool registry; nil skips the tool check
}

// toolLister is a tool registry that lists its tools with their state.
type toolLister interface{ ToolList() []tui.ToolInfo }

func (r skillRetriever) RetrieveSkills(ctx context.Context, emb []float32, k int) ([]agent.SkillCard, error) {
	q := skills.Query{AgentID: r.agentID, Embedding: emb, K: k, Available: skillToolsAvailable(r.tools)}
	hits, err := r.st.Search(ctx, q)
	if err != nil {
		return nil, err
	}
	cards := make([]agent.SkillCard, 0, len(hits))
	for _, h := range hits {
		cards = append(cards, agent.SkillCard{Name: h.Skill.Name, Description: h.Skill.Description, Recipe: h.Skill.Recipe})
	}
	return cards, nil
}

// skillToolsAvailable is the check of a skill's required tools against the
// tools enabled in tools; nil when tools is nil, which skips the check.
func skillToolsAvailable(tools toolLister) func(string) bool {
	if tools == nil {
		return nil
	}
	enabled := map[string]bool{}
	for _, ti := range tools.ToolList() {
		if ti.Enabled {
			enabled[ti.Name] = true
		}
	}
	return func(tool string) bool { return skillToolAvailable(enabled, tool) }
}

// skillTool is the agent-facing way to author a T4 skill (it satisfies
// the `plugin` interface so it slots into the tool mux and shows in
// /tools). The agent calls skill_save when it works out a reusable
// procedure worth keeping, and skill_read for the steps of a skill the
// prompt lists by name only (TEN-688).
//
// What the agent saves is untrusted until the operator trusts it (TEN-298).
// A skill is injected into every later turn's operating rules, and the agent
// may be writing what a web page, an email or a relayed message told it to:
// so a saved skill, or an agent edit of a trusted one, is not offered to any
// agent until the operator reviews it.
type skillTool struct {
	st      *skills.Store
	emb     model.Embedder
	agentID string
	tools   toolLister // as the surface's skillRetriever has it; nil skips the tool check
}

func (skillTool) Tools() []model.ToolSpec {
	params := json.RawMessage(`{"type":"object","properties":{` +
		`"name":{"type":"string"},"description":{"type":"string","description":"one line: when to use this"},` +
		`"recipe":{"type":"string","description":"the steps to follow"}},"required":["name","description","recipe"]}`)
	return []model.ToolSpec{{
		Name:        "skill_save",
		Description: "Save a reusable procedure (a 'skill') so it can be recalled for similar future tasks. Use after you work out a multi-step approach worth keeping. The operator reviews a saved skill before it is used.",
		Parameters:  params,
	}, skillReadSpec()}
}

// skillReadSpec is skill_read, the read of a skill's full steps (TEN-688). It
// only reads, so it is not gated.
func skillReadSpec() model.ToolSpec {
	return model.ToolSpec{
		Name:        agent.SkillReadTool,
		Description: "Read the full steps of a skill by its exact name. Use it when the Skills section lists a skill to read before you follow it.",
		Parameters:  json.RawMessage(`{"type":"object","properties":{"name":{"type":"string","description":"the skill's exact name"}},"required":["name"]}`),
	}
}

// skillReadName is the name a skill_read call asks for.
func skillReadName(call model.ToolCall) (string, error) {
	var a struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(call.Arguments, &a); err != nil {
		return "", err
	}
	return strings.TrimSpace(a.Name), nil
}

// skillReadText is what skill_read returns for a skill the agent may follow.
func skillReadText(name, description, recipe string) string {
	return fmt.Sprintf("Skill %q: %s\n\n%s", name, description, recipe)
}

// readSkill returns a skill's steps only when it would be offered on this
// surface: the same Eligible check, with the same tool check, as retrieval.
// Otherwise it says why, and never gives the steps (TEN-688).
func (t skillTool) readSkill(ctx context.Context, call model.ToolCall) (string, bool, error) {
	name, err := skillReadName(call)
	if err != nil {
		return "invalid arguments: " + err.Error(), true, nil
	}
	sk, err := t.st.GetByName(ctx, t.agentID, name)
	switch {
	case err != nil:
		return "skill read failed: " + err.Error(), true, nil
	case sk == nil:
		return fmt.Sprintf("There is no skill named %q.", name), true, nil
	}
	ok, why := sk.Eligible(skillToolsAvailable(t.readTools(ctx)))
	if !ok {
		if strings.HasPrefix(why, "untrusted") { // Eligible's words are for the operator
			why = "it is not trusted yet; the operator reviews a skill before it is used"
		}
		return fmt.Sprintf("Skill %q cannot be read: %s.", name, why), true, nil
	}
	return skillReadText(sk.Name, sk.Description, sk.Recipe), false, nil
}

// readTools is the registry skill_read checks a skill's required tools
// against: the one the calling turn's retriever checked when it listed the
// skill, none when that retriever checks none (the relays and cron list
// without the check), and t.tools outside a turn (TEN-688).
func (t skillTool) readTools(ctx context.Context) toolLister {
	if r, ok := agent.SkillSource(ctx).(skillRetriever); ok {
		return r.tools
	}
	return t.tools
}

func (t skillTool) Dispatch(ctx context.Context, call model.ToolCall) (string, bool, error) {
	if call.Name == agent.SkillReadTool {
		return t.readSkill(ctx, call)
	}
	var a struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Recipe      string `json:"recipe"`
	}
	if err := json.Unmarshal(call.Arguments, &a); err != nil {
		return "invalid arguments: " + err.Error(), true, nil
	}
	if strings.TrimSpace(a.Name) == "" || strings.TrimSpace(a.Description) == "" {
		return "skill name and description are required", true, nil
	}
	id, err := t.st.UpsertWithSource(ctx, &skills.Skill{
		AgentID: t.agentID, Name: a.Name, Description: a.Description, Recipe: a.Recipe,
		Status: skills.StatusLive, Enabled: true, Embedding: embedSkill(ctx, t.emb, a.Name, a.Description),
		Trust: skills.TrustUntrusted, Origin: skills.OriginAgent,
	}, skills.OriginAgent)
	if err != nil {
		return "skill save failed: " + err.Error(), true, nil
	}
	return fmt.Sprintf("saved skill %q (#%d). It is used once the operator reviews and trusts it (/skills trust %s).", a.Name, id, a.Name), false, nil
}

// skillControl implements tui.SkillControl for the /skills command.
type skillControl struct {
	st      *skills.Store
	emb     model.Embedder
	agentID string
	cfgDir  string // for the auto-accept policy (TEN-152); "" disables the toggle
	dataDir string // where imported skills keep their scripts (TEN-590)
}

// AutoAcceptMode returns the induced-skill auto-accept policy (TEN-152).
func (c skillControl) AutoAcceptMode() string {
	if c.cfgDir == "" {
		return "off"
	}
	lc, err := loadLaunchConfig(c.cfgDir)
	if err != nil || lc.Improve.AutoAccept == "" {
		return "off"
	}
	return lc.Improve.AutoAccept
}

// SetAutoAccept persists a new auto-accept policy (off|on|trusted).
func (c skillControl) SetAutoAccept(mode string) error {
	if c.cfgDir == "" {
		return fmt.Errorf("auto-accept isn't configurable in this session")
	}
	mode = strings.ToLower(strings.TrimSpace(mode))
	if !validAutoAccept(mode) {
		return fmt.Errorf("mode must be off, on, or trusted")
	}
	lc, err := loadLaunchConfig(c.cfgDir)
	if err != nil {
		return err
	}
	if mode == "off" {
		mode = "" // store empty = default-off
	}
	lc.Improve.AutoAccept = mode
	return lc.Save(c.cfgDir)
}

func (c skillControl) SkillList() []tui.SkillInfo {
	list, err := c.st.List(context.Background(), skills.ListFilter{AgentID: c.agentID, IncludeDisabled: true})
	if err != nil {
		return nil
	}
	out := make([]tui.SkillInfo, 0, len(list))
	for _, sk := range list {
		out = append(out, tui.SkillInfo{Name: sk.Name, Description: sk.Description, Enabled: sk.Enabled, Status: sk.Status,
			Trusted: sk.Trust == skills.TrustTrusted, Origin: sk.Origin})
	}
	return out
}

// AddSkill saves a skill the operator wrote: trusted, since they wrote it.
func (c skillControl) AddSkill(name, description, recipe string) error {
	return c.addSkill(name, description, recipe, skills.OriginOperator)
}

// addSkill saves a trusted skill with the given origin (operator or seed),
// which is also its history's change source.
func (c skillControl) addSkill(name, description, recipe, origin string) error {
	ctx := context.Background()
	_, err := c.st.UpsertWithSource(ctx, &skills.Skill{
		AgentID: c.agentID, Name: name, Description: description, Recipe: recipe,
		Status: skills.StatusLive, Enabled: true, Embedding: embedSkill(ctx, c.emb, name, description),
		Trust: skills.TrustTrusted, Origin: origin,
	}, origin)
	return err
}

// ImportSkill imports an Agent Skills package (TEN-298): untrusted unless
// trust is set.
func (c skillControl) ImportSkill(path string, trust bool) (string, error) {
	res, err := importSkillPackage(context.Background(), c.st, c.emb, c.dataDir, c.agentID, path, trust)
	if err != nil {
		return "", err
	}
	return res.Summary(), nil
}

// ExportSkill writes a skill as dir/<name>/SKILL.md and returns the directory.
func (c skillControl) ExportSkill(name, dir string) (string, error) {
	return exportSkillPackage(context.Background(), c.st, c.agentID, name, dir)
}

// SetSkillTrust trusts or distrusts a skill; false when there is no such skill.
// A skill whose installed scripts are no longer what its import recorded is
// not trusted (TEN-590): the copy on disk is what would run.
func (c skillControl) SetSkillTrust(name string, trusted bool) (bool, error) {
	trust := skills.TrustUntrusted
	if trusted {
		trust = skills.TrustTrusted
		sk, err := c.st.GetByName(context.Background(), c.agentID, name)
		if err != nil {
			return false, err
		}
		if err := scriptsAsImported(c.dataDir, c.agentID, sk); err != nil {
			return true, fmt.Errorf("not trusted: %w", err)
		}
	}
	return c.st.SetTrust(context.Background(), c.agentID, name, trust)
}

// SkillDetail describes one skill for /skills show: its text, trust,
// provenance, required tools and whether it is offered to the agent, and why
// not. nil when there is no such skill.
func (c skillControl) SkillDetail(name string) (*tui.SkillDetail, error) {
	sk, err := c.st.GetByName(context.Background(), c.agentID, name)
	if err != nil || sk == nil {
		return nil, err
	}
	d := &tui.SkillDetail{
		Name: sk.Name, Description: sk.Description, Recipe: sk.Recipe, Status: sk.Status, Enabled: sk.Enabled,
		Trusted: sk.Trust == skills.TrustTrusted, Origin: sk.Origin, Version: sk.Version, RequiresTools: sk.RequiresTools,
	}
	if ok, why := sk.Eligible(nil); !ok {
		d.NotOffered = why
	}
	if p := sk.Package; p != nil {
		d.Source, d.Digest, d.License, d.Compatibility, d.Files = p.Source, p.Digest, p.License, p.Compatibility, p.NotInstalled()
		d.ImportedAt = p.ImportedAt
		for _, sc := range p.Scripts {
			d.Scripts = append(d.Scripts, sc.Path)
		}
		d.ScriptsDir, _ = skillScriptDir(c.dataDir, c.agentID, sk.Name)
	}
	return d, nil
}

func (c skillControl) SetSkillEnabled(name string, on bool) (bool, error) {
	return c.st.SetEnabledByName(context.Background(), c.agentID, name, on)
}

func (c skillControl) ForgetSkill(name string) (bool, error) {
	list, err := c.st.List(context.Background(), skills.ListFilter{AgentID: c.agentID, IncludeDisabled: true})
	if err != nil {
		return false, err
	}
	for _, sk := range list {
		if sk.Name != name {
			continue
		}
		if err := c.st.Tombstone(context.Background(), sk.ID); err != nil {
			return true, err
		}
		// Its installed scripts go with it (TEN-590); a revert brings the skill
		// back without them, and skill_script then asks for a new import.
		if sk.Package != nil && len(sk.Package.Scripts) > 0 {
			dir, err := skillScriptDir(c.dataDir, c.agentID, sk.Name)
			if err != nil {
				return true, err
			}
			return true, os.RemoveAll(dir)
		}
		return true, nil
	}
	return false, nil
}

func (c skillControl) AcceptSkill(name string) (bool, error) {
	list, err := c.st.List(context.Background(), skills.ListFilter{AgentID: c.agentID, Status: skills.StatusProposed, IncludeDisabled: true})
	if err != nil {
		return false, err
	}
	for _, sk := range list {
		if sk.Name == name {
			return true, c.st.Accept(context.Background(), sk.ID)
		}
	}
	return false, nil
}

func (c skillControl) SkillHistory(name string) ([]tui.SkillHistoryEntry, error) {
	hs, err := c.st.History(context.Background(), c.agentID, name)
	if err != nil {
		return nil, err
	}
	out := make([]tui.SkillHistoryEntry, 0, len(hs))
	for _, h := range hs {
		out = append(out, tui.SkillHistoryEntry{
			Version: h.Version, PriorDescription: h.PriorDescription,
			PriorRecipe: h.PriorRecipe, PriorStatus: h.PriorStatus,
			ChangeSource: h.ChangeSource, ChangedAt: h.ChangedAt,
		})
	}
	return out, nil
}

func (c skillControl) SkillCurrent(name string) (*tui.SkillSnapshot, error) {
	cur, err := c.st.GetByName(context.Background(), c.agentID, name)
	if err != nil || cur == nil {
		return nil, err
	}
	return &tui.SkillSnapshot{
		Name: cur.Name, Description: cur.Description,
		Recipe: cur.Recipe, Status: cur.Status,
	}, nil
}

func (c skillControl) SkillRevert(name string, version int) error {
	reverted, err := c.st.RevertTo(context.Background(), c.agentID, name, version)
	if err != nil {
		return err
	}
	// Re-embed against the restored description so retrieval picks the
	// restored content correctly. Best-effort: a degraded embedder is
	// not a reason to fail the revert.
	if c.emb != nil && reverted != nil {
		if vecs, err := c.emb.Embed(context.Background(), []string{reverted.Name + ": " + reverted.Description}); err == nil && len(vecs) == 1 {
			reverted.Embedding = vecs[0]
			_, _ = c.st.UpsertWithSource(context.Background(), reverted, "revert")
		}
	}
	return nil
}
