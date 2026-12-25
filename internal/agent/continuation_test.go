package agent_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"tenant/internal/agent"
	"tenant/internal/memory/archive"
	"tenant/internal/memory/compress"
	"tenant/internal/memory/working"
	"tenant/internal/model"
)

func requestTokens(req model.GenerateRequest) int {
	n := 0
	for _, m := range req.Messages {
		n += len(m.Role) + len(m.Content)
		for _, c := range m.ToolCalls {
			n += len(c.Name) + len(c.Arguments)
		}
	}
	for _, s := range req.Tools {
		n += len(s.Name) + len(s.Description) + len(s.Parameters)
	}
	return n / 4
}

func shownTokens(t *testing.T, a *agent.Agent, dir, id string) int {
	t.Helper()
	ix := archive.NewSessionIndex(archive.NewWriter(dir), "test-agent")
	ix.SetResultCap(a.ResultBytes())
	info, err := ix.Session(id)
	if err != nil {
		t.Fatal(err)
	}
	return a.Continuation(context.Background())(info)
}

func near(t *testing.T, what string, got, want int) {
	t.Helper()
	t.Logf("%s: shown %d, sent %d", what, got, want)
	if got < want*9/10 || got > want*11/10 {
		t.Errorf("%s: the popup says %d tokens, the next request has %d", what, got, want)
	}
}

func pastWork(tasks int) []archive.Event {
	page := strings.Repeat("<li class=\"a\">if a < b && c > d {\n\treturn \"x\"\n}</li>\n", 2000)
	var out []archive.Event
	for i := range tasks {
		id := fmt.Sprintf("p%d", i)
		out = append(out, said("user", fmt.Sprintf("pear question %d", i)), asked(id), result(id, page[:min(len(page), 3000*(i+1))]),
			said("assistant", strings.Repeat("Pears ripen from the inside. ", 60)))
	}
	return out
}

func realistic(t *testing.T) func(*agent.Config) {
	recalled := withRecalled(t)
	return func(c *agent.Config) {
		recalled(c)
		c.Origin = archive.OriginOperator
		c.SystemPrompt = strings.Repeat("Answer briefly and name what you did. ", 120)
		c.Skills = fakeSkills{{Name: "prune", Description: "how to prune", Recipe: strings.Repeat("cut above a bud. ", 20)}}
		c.Compactor = &compress.Compressor{Router: c.Router, Role: model.RolePlanner}
	}
}

func TestContinuation_IsWhatTheNextRequestSends(t *testing.T) {
	tools := []model.ToolSpec{noteSpec, {Name: "lookup", Description: strings.Repeat("Looks a thing up. ", 40), Parameters: []byte(`{"type":"object","properties":{"q":{"type":"string"}}}`)}}
	summary := strings.Repeat("The user grows pears. ", 130)
	for _, tc := range []struct {
		name      string
		tasks     int
		warm      bool
		counts    bool
		compacted bool
	}{
		{"after a restart", 6, false, false, false},
		{"after a task in another conversation", 6, true, false, false},
		{"a short conversation", 1, true, false, false},
		{"summarized when it opens", 40, true, false, true},
		{"summarized when it opens, with a count on record", 40, true, true, true},
		{"with a count on record", 6, false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			past := pastWork(tc.tasks)
			b := rig(t, dir, "sess-b", tools, dispatchOK("unused"), realistic(t), budget(t, 100_000))
			b.fake.GenerateFn = func(_ context.Context, req model.GenerateRequest) (*model.GenerateResponse, error) {
				if strings.HasPrefix(req.Messages[0].Content, "You compress") {
					return &model.GenerateResponse{Text: summary}, nil
				}
				resp := &model.GenerateResponse{Text: "done", FinishReason: "stop"}
				if tc.counts {
					resp.Usage.PromptTokens = requestTokens(req)
				}
				return resp, nil
			}
			save(t, dir, "sess-a", past...)
			if tc.counts {
				b.load(t, "sess-a")
				ask(t, b.Agent, "one more question")
				b.ClearContext()
			}
			if tc.warm {
				ask(t, b.Agent, "about plums")
			}
			b.fake.Reset()
			shown := shownTokens(t, b.Agent, dir, "sess-a")
			if len(b.fake.Generated)+len(b.fake.Embedded) != 0 {
				t.Error("the popup asked a model")
			}
			if got := b.load(t, "sess-a"); got.Compacted != tc.compacted {
				t.Fatalf("loaded %+v, want compacted %v", got, tc.compacted)
			}
			b.fake.Reset()
			ask(t, b.Agent, "and now?")
			near(t, tc.name, shown, requestTokens(b.fake.Generated[0]))
			shown = shownTokens(t, b.Agent, dir, "sess-a")
			b.fake.Reset()
			ask(t, b.Agent, "go on")
			near(t, tc.name+", then as the open conversation", shown, requestTokens(b.fake.Generated[0]))
		})
	}
}

func TestContinuation_UsesTheCountOnRecord(t *testing.T) {
	dir := t.TempDir()
	usage := model.Usage{PromptTokens: 70000, CompletionTokens: 9999}
	a := rig(t, dir, "s", nil, dispatchOK("unused"))
	a.fake.GenerateFn = func(context.Context, model.GenerateRequest) (*model.GenerateResponse, error) {
		return &model.GenerateResponse{Text: strings.Repeat("x", 391), Usage: usage}, nil
	}
	ask(t, a.Agent, "about pears")
	if got := shownTokens(t, a.Agent, dir, "s"); got != 70000+100 {
		t.Errorf("shown %d, want the server's 70000 and the answer's 100", got)
	}
	usage.PromptTokens, usage.Summed = 5_000_000, true
	ask(t, a.Agent, "and plums")
	a.w.Replace([]working.Message{{Role: "user", Content: "short", Kind: compress.KindCompactionSummary}})
	usage.PromptTokens, usage.Summed = 60000, false
	ask(t, a.Agent, "and figs")
	var counts []int
	for _, ev := range archivedEvents(t, dir, "s") {
		if ev.Role == "assistant" {
			counts = append(counts, ev.PromptTokens)
		} else if ev.PromptTokens != 0 {
			t.Errorf("a %s line holds a count", ev.Role)
		}
	}
	if fmt.Sprint(counts) != "[70000 0 0]" {
		t.Errorf("counts on record: %v; a sum of requests and a request made from a summary have none", counts)
	}
}

func TestContinuation_MeasuresTheFixedPartOnce(t *testing.T) {
	reads := 0
	a := rig(t, t.TempDir(), "s", nil, dispatchOK("unused"), func(c *agent.Config) {
		c.RenderProjectSME = func() string { reads++; return "about pears" }
	})
	size := a.Continuation(context.Background())
	for i := range 30 {
		size(archive.SessionInfo{ID: fmt.Sprint(i)})
	}
	if reads != 1 {
		t.Errorf("the prompt was measured %d times for 30 rows", reads)
	}
}
