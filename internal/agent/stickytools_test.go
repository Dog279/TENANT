package agent_test

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"testing"

	"tenant/internal/agent"
	"tenant/internal/model"
)

type rotatingReg struct {
	specs []model.ToolSpec
	n     int
}

func (r *rotatingReg) Get(name string) (model.ToolSpec, bool) {
	for _, s := range r.specs {
		if s.Name == name {
			return s, true
		}
	}
	return model.ToolSpec{}, false
}
func (r *rotatingReg) All() []model.ToolSpec { return slices.Clone(r.specs) }
func (r *rotatingReg) Search(context.Context, []float32, int) ([]model.ToolSpec, error) {
	picks := []model.ToolSpec{r.specs[r.n%len(r.specs)], r.specs[(r.n+1)%len(r.specs)]}
	r.n++
	return picks, nil
}

func TestTurn_StickyToolSet(t *testing.T) {
	for _, perTurn := range []bool{false, true} {
		t.Run(fmt.Sprintf("per_turn=%v", perTurn), func(t *testing.T) {
			reg := &rotatingReg{}
			for _, n := range []string{"a", "b", "c", "d", "e"} {
				reg.specs = append(reg.specs, model.ToolSpec{Name: n, Parameters: json.RawMessage(`{"type":"object"}`)})
			}
			a, fake, _, _ := buildAgentFull(t, model.Profile{PlanLoopCeiling: 5}, nil, agent.DispatcherFunc(func(context.Context, model.ToolCall) (string, bool, error) {
				return "", false, nil
			}), nil, nil, func(c *agent.Config) {
				c.Tools = reg
				c.PerTurnToolRanking = perTurn
			})
			var sent [][]string
			fake.GenerateFn = func(_ context.Context, req model.GenerateRequest) (*model.GenerateResponse, error) {
				sent = append(sent, rankedNames(req.Tools))
				return &model.GenerateResponse{Text: "ok"}, nil
			}
			turn := func() {
				if _, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "next"}); err != nil {
					t.Fatal(err)
				}
			}
			for range 5 {
				turn()
			}
			want := [][]string{{"a", "b"}, {"a", "b", "c"}, {"a", "b", "c", "d"}, {"a", "b", "c", "d", "e"}, {"a", "b", "c", "d", "e"}}
			if perTurn {
				want = [][]string{{"a", "b"}, {"b", "c"}, {"c", "d"}, {"d", "e"}, {"e", "a"}}
			}
			for i := range want {
				if !slices.Equal(sent[i], want[i]) {
					t.Errorf("turn %d tools = %v, want %v", i+1, sent[i], want[i])
				}
			}
			a.ClearContext()
			turn()
			if got := sent[len(sent)-1]; !slices.Equal(got, []string{"a", "b"}) {
				t.Errorf("after /clear tools = %v, want [a b]", got)
			}
		})
	}
}

type scriptedReg struct {
	rotatingReg
	script [][]string
}

func (r *scriptedReg) Search(context.Context, []float32, int) ([]model.ToolSpec, error) {
	var out []model.ToolSpec
	for _, n := range r.script[r.n] {
		s, _ := r.Get(n)
		out = append(out, s)
	}
	r.n++
	return out, nil
}

func TestTurn_StickyToolSetIgnoresRankerFallback(t *testing.T) {
	reg := &scriptedReg{script: [][]string{{"a", "b"}, {"a", "b", "c", "d", "e"}, {"c", "d"}}}
	for _, n := range []string{"a", "b", "c", "d", "e"} {
		reg.specs = append(reg.specs, model.ToolSpec{Name: n, Parameters: json.RawMessage(`{"type":"object"}`)})
	}
	a, fake, _, _ := buildAgentFull(t, model.Profile{PlanLoopCeiling: 5}, nil, agent.DispatcherFunc(func(context.Context, model.ToolCall) (string, bool, error) {
		return "", false, nil
	}), nil, nil, func(c *agent.Config) { c.Tools = reg })
	var sent [][]string
	fake.GenerateFn = func(_ context.Context, req model.GenerateRequest) (*model.GenerateResponse, error) {
		sent = append(sent, rankedNames(req.Tools))
		return &model.GenerateResponse{Text: "ok"}, nil
	}
	for range 3 {
		if _, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "next"}); err != nil {
			t.Fatal(err)
		}
	}
	want := [][]string{{"a", "b"}, {"a", "b", "c", "d", "e"}, {"a", "b", "c", "d"}}
	for i := range want {
		if !slices.Equal(sent[i], want[i]) {
			t.Errorf("turn %d tools = %v, want %v", i+1, sent[i], want[i])
		}
	}
}

func rankedNames(tools []model.ToolSpec) []string {
	names := make([]string, 0, len(tools))
	for _, s := range tools {
		if s.Name != "load_tool" && s.Name != "tool_search" {
			names = append(names, s.Name)
		}
	}
	return names
}
