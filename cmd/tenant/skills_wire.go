package main

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"

	"tenant/internal/agent"
	"tenant/internal/memory/skills"
	"tenant/internal/model"
	"tenant/internal/tui"
)

type skillRetriever struct {
	st      *skills.Store
	agentID string
	base    string
	tools   toolLister
}

func (r skillRetriever) byName(ctx context.Context, name string) (*skills.Skill, error) {
	sk, err := r.st.GetByName(ctx, r.agentID, name)
	if err != nil || sk != nil || r.base == "" {
		return sk, err
	}
	return r.st.GetByName(ctx, r.base, name)
}

func (r skillRetriever) live(ctx context.Context) ([]*skills.Skill, error) {
	list, err := r.st.LiveOver(ctx, r.agentID, r.base)
	list = slices.DeleteFunc(list, func(sk *skills.Skill) bool {
		ok, _ := sk.Eligible(nil)
		return !ok
	})
	slices.SortFunc(list, func(a, b *skills.Skill) int { return strings.Compare(a.Name, b.Name) })
	return list, err
}

type toolLister interface{ ToolList() []tui.ToolInfo }

func (r skillRetriever) RetrieveSkills(ctx context.Context, emb []float32, k int) ([]agent.SkillCard, error) {
	q := skills.Query{AgentID: r.agentID, Base: r.base, Embedding: emb, K: k, Available: skillToolsAvailable(r.tools)}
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

type skillTool struct {
	st      *skills.Store
	emb     model.Embedder
	agentID string
	readAs  string
	tools   toolLister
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

func skillReadSpec() model.ToolSpec {
	return model.ToolSpec{
		Name:        agent.SkillReadTool,
		Description: "Read the full steps of a skill by its exact name. Use it when the Skills section lists a skill to read before you follow it.",
		Parameters:  json.RawMessage(`{"type":"object","properties":{"name":{"type":"string","description":"the skill's exact name"}},"required":["name"]}`),
	}
}

func skillReadName(call model.ToolCall) (string, error) {
	var a struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(call.Arguments, &a); err != nil {
		return "", err
	}
	return strings.TrimSpace(a.Name), nil
}

func skillReadText(name, description, recipe string) string {
	return fmt.Sprintf("Skill %q: %s\n\n%s", name, description, recipe)
}

func (t skillTool) readSkill(ctx context.Context, call model.ToolCall) (string, bool, error) {
	name, err := skillReadName(call)
	if err != nil {
		return "invalid arguments: " + err.Error(), true, nil
	}
	from := t.readFrom(ctx)
	sk, err := from.byName(ctx, name)
	switch {
	case err != nil:
		return "skill read failed: " + err.Error(), true, nil
	case sk == nil:
		return fmt.Sprintf("There is no skill named %q.", name), true, nil
	}
	ok, why := sk.Eligible(skillToolsAvailable(from.tools))
	if !ok {
		if strings.HasPrefix(why, "untrusted") {
			why = "it is not trusted yet; the operator reviews a skill before it is used"
		}
		return fmt.Sprintf("Skill %q cannot be read: %s.", name, why), true, nil
	}
	return skillReadText(sk.Name, sk.Description, sk.Recipe), false, nil
}

func (t skillTool) readFrom(ctx context.Context) skillRetriever {
	if r, ok := agent.SkillSource(ctx).(skillRetriever); ok {
		return r
	}
	return skillRetriever{st: t.st, agentID: cmp.Or(t.readAs, t.agentID), tools: t.tools}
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

type skillControl struct {
	st      *skills.Store
	emb     model.Embedder
	agentID string
	cfgDir  string
	dataDir string
}

func (c skillControl) setups() cronSetups {
	return cronSetups{cfgDir: c.cfgDir, dataDir: c.dataDir, agentID: c.agentID, st: c.st}
}

func (c skillControl) toJobs(name string) error {
	return c.setups().each(func(own string, replaces bool) error {
		if !replaces {
			return c.st.DropAgent(context.Background(), own, name)
		}
		return c.st.CopyAgent(context.Background(), c.agentID, own, name)
	})
}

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
		mode = ""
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

func (c skillControl) AddSkill(name, description, recipe string) error {
	return c.addSkill(name, description, recipe, skills.OriginOperator)
}

func (c skillControl) addSkill(name, description, recipe, origin string) error {
	ctx := context.Background()
	_, err := c.st.UpsertWithSource(ctx, &skills.Skill{
		AgentID: c.agentID, Name: name, Description: description, Recipe: recipe,
		Status: skills.StatusLive, Enabled: true, Embedding: embedSkill(ctx, c.emb, name, description),
		Trust: skills.TrustTrusted, Origin: origin,
	}, origin)
	if err != nil {
		return err
	}
	return c.toJobs(name)
}

func (c skillControl) ImportSkill(path string, trust bool) (string, error) {
	res, err := importSkillPackage(context.Background(), c.st, c.emb, c.dataDir, c.agentID, path, trust)
	if err != nil {
		return "", err
	}
	return res.Summary(), c.toJobs(res.Name)
}

func (c skillControl) ExportSkill(name, dir string) (string, error) {
	return exportSkillPackage(context.Background(), c.st, c.agentID, name, dir)
}

func (c skillControl) SetSkillTrust(name string, trusted bool) (bool, error) {
	trust, agentWrote := skills.TrustUntrusted, false
	if trusted {
		trust = skills.TrustTrusted
		sk, err := c.st.GetByName(context.Background(), c.agentID, name)
		if err != nil {
			return false, err
		}
		if err := scriptsAsImported(c.dataDir, c.agentID, sk); err != nil {
			return true, fmt.Errorf("not trusted: %w", err)
		}
		agentWrote = sk != nil && sk.Origin == skills.OriginAgent
	}
	ok, err := c.st.SetTrust(context.Background(), c.agentID, name, trust)
	if err != nil || !ok {
		return ok, err
	}
	if agentWrote {
		return true, c.toJobs(name)
	}
	return true, c.setups().each(func(own string, _ bool) error {
		_, err := c.st.SetTrust(context.Background(), own, name, trust)
		return err
	})
}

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
	ok, err := c.st.SetEnabledByName(context.Background(), c.agentID, name, on)
	if err != nil || !ok {
		return ok, err
	}
	return true, c.setups().each(func(own string, _ bool) error {
		_, err := c.st.SetEnabledByName(context.Background(), own, name, on)
		return err
	})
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
		if err := c.toJobs(name); err != nil {
			return true, err
		}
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
			if err := c.setups().beforeSkill(context.Background()); err != nil {
				return true, err
			}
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
	if c.emb != nil && reverted != nil {
		if vecs, err := c.emb.Embed(context.Background(), []string{reverted.Name + ": " + reverted.Description}); err == nil && len(vecs) == 1 {
			reverted.Embedding = vecs[0]
			_, _ = c.st.UpsertWithSource(context.Background(), reverted, "revert")
		}
	}
	return c.toJobs(name)
}
