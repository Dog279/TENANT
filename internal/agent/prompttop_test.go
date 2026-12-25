package agent_test

import (
	"context"
	"encoding/json"
	"testing"

	"tenant/internal/agent"
	"tenant/internal/memory/soul"
	"tenant/internal/memory/userprofile"
	"tenant/internal/model"
)

func systemOf(req model.GenerateRequest) string {
	for _, m := range req.Messages {
		if m.Role == "system" {
			return m.Content
		}
	}
	return ""
}

func TestTurn_PromptTopHeldForTheTurn(t *testing.T) {
	cases := map[string]func(p *userprofile.Profile, l *soul.Live, notes *string){
		"profile refresh": func(p *userprofile.Profile, _ *soul.Live, _ *string) { p.Update("## Identity\nrefreshed") },
		"memory note":     func(p *userprofile.Profile, _ *soul.Live, _ *string) { p.AppendRemembered("likes tea") },
		"soul edit": func(_ *userprofile.Profile, l *soul.Live, _ *string) {
			l.Edit(func(s *soul.Soul) { s.Agent.Voice = "new" })
		},
		"project notes": func(_ *userprofile.Profile, _ *soul.Live, n *string) { *n = "# Project\nnew notes" },
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			prof := &userprofile.Profile{AgentID: "test-agent"}
			prof.Update("## Identity\nfirst")
			live := soul.NewLive(soul.NewDefault("test-agent"))
			notes := "# Project\nold notes"
			tools := []model.ToolSpec{{Name: "echo", Parameters: json.RawMessage(`{}`)}}
			disp := agent.DispatcherFunc(func(context.Context, model.ToolCall) (string, bool, error) { return "ok", false, nil })
			a, fake, _, _ := buildAgentFull(t, model.Profile{}, tools, disp, nil, nil, func(c *agent.Config) {
				c.UserProfile, c.SoulLive = prof, live
				c.RenderProjectSME = func() string { return notes }
			})
			var tops []string
			fake.GenerateFn = func(_ context.Context, req model.GenerateRequest) (*model.GenerateResponse, error) {
				tops = append(tops, systemOf(req))
				if len(tops) == 1 {
					change(prof, live, &notes)
					return &model.GenerateResponse{ToolCalls: []model.ToolCall{{ID: "c1", Name: "echo", Arguments: json.RawMessage(`{}`)}}}, nil
				}
				return &model.GenerateResponse{Text: "done"}, nil
			}
			if _, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "q"}); err != nil {
				t.Fatal(err)
			}
			if len(tops) != 2 {
				t.Fatalf("%d model calls, want 2", len(tops))
			}
			if tops[0] != tops[1] {
				t.Errorf("the system block changed between two steps of one turn")
			}
			if _, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "next"}); err != nil {
				t.Fatal(err)
			}
			if tops[2] == tops[0] {
				t.Errorf("the next turn still has the old text")
			}
		})
	}
}
