package agent_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"tenant/internal/agent"
	"tenant/internal/model"
)

// fakeSkills hands the same skills to every turn.
type fakeSkills []agent.SkillCard

func (s fakeSkills) RetrieveSkills(context.Context, []float32, int) ([]agent.SkillCard, error) {
	return s, nil
}

// A short skill stays inline; a long one is listed by name with the
// skill_read call that returns it, and skill_read joins the model's tools even
// when the ranker left it out, with on-demand loading off or on. skills_inline,
// no skill_read tool, or one the profile may not use keep both inline. The
// section's size is in the turn result, 0 without skills (TEN-688).
func TestAgent_Turn_SkillsIndexLongBodies(t *testing.T) {
	short := agent.SkillCard{Name: "short-one", Description: "A short skill.", Recipe: "Do the short thing."}
	long := agent.SkillCard{Name: "long-one", Description: "A long skill.", Recipe: "LONG-BODY " + strings.Repeat("step. ", 100)}
	read := model.ToolSpec{Name: "skill_read", Description: "Read a skill.", Parameters: json.RawMessage(`{"type":"object","properties":{"name":{"type":"string"}}}`)}
	for _, c := range []struct {
		name               string
		skills             fakeSkills
		readTool           *model.ToolSpec
		inline, lazy, gate bool
		wantIndexed        bool
	}{
		{name: "indexed", skills: fakeSkills{short, long}, readTool: &read, wantIndexed: true},
		{name: "indexed, on demand", skills: fakeSkills{short, long}, readTool: &read, lazy: true, wantIndexed: true},
		{name: "skills_inline", skills: fakeSkills{short, long}, readTool: &read, inline: true},
		{name: "no skill_read", skills: fakeSkills{short, long}},
		{name: "skill_read not allowed", skills: fakeSkills{short, long}, readTool: &read, gate: true},
		{name: "no skills", readTool: &read},
	} {
		t.Run(c.name, func(t *testing.T) {
			var tools []model.ToolSpec
			for i := range 7 { // the shipped planner surfaces the first 5, so not skill_read
				tools = append(tools, model.ToolSpec{Name: fmt.Sprintf("filler_%d", i), Description: "Does a filler thing.", Parameters: json.RawMessage(`{}`)})
			}
			if c.readTool != nil {
				rt := *c.readTool
				if c.gate {
					rt.Gate = "no_such_capability"
				}
				tools = append(tools, rt)
			}
			a, fake, _, _ := buildAgentFull(t, model.Profile{}, tools, dispatchOK("ok"), nil, nil, func(cfg *agent.Config) {
				lazy := c.lazy
				cfg.LazyTools = &lazy
				if c.skills != nil {
					cfg.Skills = c.skills
				}
				p, err := cfg.Router.ForRole(model.RolePlanner)
				if err != nil {
					t.Fatal(err)
				}
				p.SkillsInline = c.inline
				if err := cfg.Router.SetProfiles([]model.Profile{p}); err != nil {
					t.Fatal(err)
				}
			})
			fake.GenerateFn = func(context.Context, model.GenerateRequest) (*model.GenerateResponse, error) {
				return &model.GenerateResponse{Text: "done", FinishReason: "stop"}, nil
			}
			res, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "do the thing"})
			if err != nil {
				t.Fatal(err)
			}
			var system string
			for _, m := range fake.Generated[0].Messages {
				if m.Role == "system" {
					system = m.Content
				}
			}
			offered := false
			for _, s := range fake.Generated[0].Tools {
				offered = offered || s.Name == "skill_read"
			}
			if c.skills == nil {
				if res.SkillsTokens != 0 || strings.Contains(system, "## Skills") {
					t.Fatalf("no skills, yet SkillsTokens = %d", res.SkillsTokens)
				}
				return
			}
			if !strings.Contains(system, "- short-one: A short skill.\n  Do the short thing.\n") {
				t.Errorf("the short skill is not inline:\n%s", system)
			}
			readLine := "- long-one: A long skill.\n  Read its steps with skill_read(name=\"long-one\") before you follow it.\n"
			if got := strings.Contains(system, readLine); got != c.wantIndexed || strings.Contains(system, "LONG-BODY") == c.wantIndexed {
				t.Errorf("long skill indexed = %v, want %v:\n%s", got, c.wantIndexed, system)
			}
			if offered != c.wantIndexed {
				t.Errorf("skill_read offered = %v, want %v", offered, c.wantIndexed)
			}
			if res.SkillsTokens <= 0 || res.SkillsTokens > len(system)/4 {
				t.Errorf("SkillsTokens = %d", res.SkillsTokens)
			}
			// skill_read stays in the sticky set where it joined: the next
			// turn's tools array is the same (TEN-505).
			if _, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "do the thing"}); err != nil {
				t.Fatal(err)
			}
			if first, next := toolNames(fake.Generated[0].Tools), toolNames(fake.Generated[1].Tools); first != next {
				t.Errorf("the tools changed between turns:\n%s\n%s", first, next)
			}
		})
	}
}

func toolNames(specs []model.ToolSpec) string {
	names := make([]string, len(specs))
	for i, s := range specs {
		names[i] = s.Name
	}
	return strings.Join(names, ",")
}

// turnSkills hands a different skill to each turn.
type turnSkills struct{ n int }

func (s *turnSkills) RetrieveSkills(context.Context, []float32, int) ([]agent.SkillCard, error) {
	s.n++
	return []agent.SkillCard{{Name: fmt.Sprintf("skill-%d", s.n), Description: "A skill.", Recipe: "Do it."}}, nil
}

// The tool catalog comes before the skills and the helper roster, which vary
// from turn to turn, so the system prompt up to and including the catalog is
// the same on two turns that pick different skills (TEN-687).
func TestAgent_Turn_CatalogBeforeSkills(t *testing.T) {
	var tools []model.ToolSpec
	for i := range 7 {
		tools = append(tools, model.ToolSpec{Name: fmt.Sprintf("filler_%d", i), Description: "Does a filler thing.", Parameters: json.RawMessage(`{}`)})
	}
	roster := 0
	a, fake, _, _ := buildAgentFull(t, model.Profile{}, tools, dispatchOK("ok"), nil, nil, func(cfg *agent.Config) {
		on := true
		cfg.LazyTools = &on
		cfg.Skills = &turnSkills{}
		cfg.RenderAgents = func() string { roster++; return fmt.Sprintf("\n\nroster %d", roster) }
	})
	fake.GenerateFn = func(context.Context, model.GenerateRequest) (*model.GenerateResponse, error) {
		return &model.GenerateResponse{Text: "done", FinishReason: "stop"}, nil
	}
	var prefixes []string
	for turn := range 2 {
		if _, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "do the thing"}); err != nil {
			t.Fatal(err)
		}
		var system string
		for _, m := range fake.Generated[turn].Messages {
			if m.Role == "system" {
				system = m.Content
			}
		}
		cat, skills := strings.Index(system, "## Tool catalog"), strings.Index(system, "## Skills")
		end := strings.Index(system, "\n\nroster ")
		if cat < 0 || skills < 0 || end < cat || skills < end || !strings.Contains(system[cat:end], "- filler_6: ") {
			t.Fatalf("turn %d: want the catalog, then the roster, then the skills:\n%s", turn, system)
		}
		prefixes = append(prefixes, system[:end])
	}
	if prefixes[0] != prefixes[1] {
		t.Errorf("the prompt through the catalog changed between turns:\n%s\n---\n%s", prefixes[0], prefixes[1])
	}
}
