package agent_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"tenant/internal/agent"
	"tenant/internal/memory/archive"
	"tenant/internal/memory/compress"
	"tenant/internal/memory/episodic"
	"tenant/internal/memory/working"
	"tenant/internal/model"
)

type fakeJudge struct {
	mu       sync.Mutex
	task     bool
	verdicts []agent.Verdict
	checkErr error
	max      int
	triaged  int
	checked  []agent.Exchange
	during   func(answer string)
}

func (j *fakeJudge) Triage(context.Context, string) (bool, agent.JudgeUsage, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.triaged++
	return j.task, agent.JudgeUsage{Model: "judge", InputTokens: 50}, nil
}

func (j *fakeJudge) Check(_ context.Context, ex agent.Exchange) (agent.Verdict, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.checkErr != nil {
		return agent.Verdict{}, j.checkErr
	}
	j.checked = append(j.checked, ex)
	if j.during != nil {
		j.during(ex.Answer)
	}
	v := j.verdicts[min(len(j.checked), len(j.verdicts))-1]
	v.Use = agent.JudgeUsage{Model: "judge", InputTokens: 200}
	return v, nil
}

func (j *fakeJudge) MaxRounds() int { return j.max }

var notDone = agent.Verdict{Done: false, Summary: "every_part 0.09", Nudge: "finish the second part"}
var done = agent.Verdict{Done: true, Summary: "done 0.90"}

func judgedAgent(t *testing.T, j *fakeJudge, answers ...string) (*agent.Agent, *[]agent.Event, *int) {
	t.Helper()
	var mu sync.Mutex
	var events []agent.Event
	a, fake, _, _ := buildAgentFull(t, model.Profile{}, nil, agent.DispatcherFunc(func(context.Context, model.ToolCall) (string, bool, error) { return "", false, nil }), nil, nil,
		func(c *agent.Config) {
			c.Judge = j
			c.Observer = func(e agent.Event) { mu.Lock(); events = append(events, e); mu.Unlock() }
		})
	calls := 0
	fake.GenerateFn = func(_ context.Context, req model.GenerateRequest) (*model.GenerateResponse, error) {
		calls++
		return &model.GenerateResponse{Text: answers[min(calls, len(answers))-1]}, nil
	}
	return a, &events, &calls
}

func judgedAgentStore(t *testing.T, j *fakeJudge, answers ...string) (*agent.Agent, *episodic.Store, *int) {
	t.Helper()
	a, fake, _, store := buildAgentFull(t, model.Profile{}, nil, agent.DispatcherFunc(func(context.Context, model.ToolCall) (string, bool, error) { return "", false, nil }), nil, nil,
		func(c *agent.Config) { c.Judge = j })
	calls := 0
	fake.GenerateFn = func(_ context.Context, req model.GenerateRequest) (*model.GenerateResponse, error) {
		calls++
		return &model.GenerateResponse{Text: answers[min(calls, len(answers))-1]}, nil
	}
	return a, store, &calls
}

func judgeTexts(events []agent.Event) []string {
	var out []string
	for _, e := range events {
		if e.Kind == agent.EventJudge {
			out = append(out, e.Text)
		}
	}
	return out
}

func TestJudge_ChatIsNotChecked(t *testing.T) {
	j := &fakeJudge{task: false, verdicts: []agent.Verdict{notDone}, max: 3}
	a, _, calls := judgedAgent(t, j, "hi there")
	res, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "hey"})
	if err != nil || res.Response != "hi there" || len(j.checked) != 0 || *calls != 1 {
		t.Fatalf("response %q, checks %d, planner calls %d, err %v", res.Response, len(j.checked), *calls, err)
	}
}

func TestJudge_SendsBackThenPasses(t *testing.T) {
	j := &fakeJudge{task: true, verdicts: []agent.Verdict{notDone, done}, max: 3}
	a, events, calls := judgedAgent(t, j, "2+2 is 4.", "2+2 is 4. Paris is the capital of France.")
	res, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "what is 2+2, and the capital of France?"})
	if err != nil || *calls != 2 || !strings.Contains(res.Response, "Paris") || strings.Contains(res.Response, "not confirmed") {
		t.Fatalf("response %q, planner calls %d, err %v", res.Response, *calls, err)
	}
	if len(j.checked) != 2 || !strings.Contains(j.checked[0].Request, "capital of France") || j.checked[0].Answer != "2+2 is 4." {
		t.Fatalf("checks %+v", j.checked)
	}
	got := strings.Join(judgeTexts(*events), " | ")
	if !strings.Contains(got, "sent back (1/3): every_part 0.09 · ") || !strings.Contains(got, "done ✓ done 0.90 · ") || !strings.Contains(got, " tokens, ") {
		t.Fatalf("judge events: %s", got)
	}
}

func TestJudge_NotConfirmedAfterMaxRounds(t *testing.T) {
	j := &fakeJudge{task: true, verdicts: []agent.Verdict{notDone}, max: 3}
	a, _, calls := judgedAgent(t, j, "half done")
	res, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "do both things"})
	if err != nil || *calls != 4 || !strings.HasSuffix(res.Response, "— judge: not confirmed (every_part 0.09)") {
		t.Fatalf("response %q, planner calls %d, err %v", res.Response, *calls, err)
	}
}

func TestJudge_TheNoteStaysOffAnotherTurnsSameAnswer(t *testing.T) {
	for _, forced := range []bool{false, true} {
		look := model.ToolSpec{Name: "look", Description: "look", Parameters: []byte(`{"type":"object","properties":{}}`)}
		j := &fakeJudge{task: true, verdicts: []agent.Verdict{notDone}}
		a, fake, set, _ := buildAgentFull(t, model.Profile{}, []model.ToolSpec{look},
			agent.DispatcherFunc(func(context.Context, model.ToolCall) (string, bool, error) { return "saw", false, nil }), nil, nil,
			func(c *agent.Config) { c.Judge = j })
		j.during = func(answer string) {
			set.Append(working.Message{Role: "assistant", Content: answer, Timestamp: time.Now().UTC().Add(time.Millisecond)})
		}
		fake.GenerateFn = func(_ context.Context, req model.GenerateRequest) (*model.GenerateResponse, error) {
			if forced && len(req.Tools) > 0 && req.ToolChoice.Mode != "none" {
				return &model.GenerateResponse{ToolCalls: []model.ToolCall{{ID: "c1", Name: "look", Arguments: []byte(`{}`)}}}, nil
			}
			return &model.GenerateResponse{Text: "Done."}, nil
		}
		if _, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "send the mail", LoopCeiling: 1}); err != nil {
			t.Fatal(err)
		}
		var noted []bool
		for _, m := range set.Messages() {
			if m.Content == "Done." {
				noted = append(noted, m.JudgeNote() != "")
			}
		}
		if len(noted) != 2 || !noted[0] || noted[1] {
			t.Errorf("forced %v: the judged answer and the other turn's carry a note: %v, want [true false]", forced, noted)
		}
	}
}

func TestJudge_TheNoteIsKeptBesideTheAnswerAndTheModelNeverReadsIt(t *testing.T) {
	const note = "not confirmed"
	for _, forced := range []bool{false, true} {
		look := model.ToolSpec{Name: "look", Description: "look", Parameters: []byte(`{"type":"object","properties":{}}`)}
		arch := archive.NewWriter(t.TempDir())
		a, fake, set, _ := buildAgentFull(t, model.Profile{}, []model.ToolSpec{look},
			agent.DispatcherFunc(func(context.Context, model.ToolCall) (string, bool, error) { return "saw", false, nil }), nil, nil,
			func(c *agent.Config) {
				c.Judge = &fakeJudge{task: true, verdicts: []agent.Verdict{notDone}}
				c.Archive = arch
			})
		var asked strings.Builder
		fake.GenerateFn = func(_ context.Context, req model.GenerateRequest) (*model.GenerateResponse, error) {
			fmt.Fprintf(&asked, "%+v\n", req)
			if forced && len(req.Tools) > 0 {
				return &model.GenerateResponse{ToolCalls: []model.ToolCall{{ID: "c1", Name: "look", Arguments: []byte(`{}`)}}}, nil
			}
			return &model.GenerateResponse{Text: "sent the mail"}, nil
		}
		for range 2 {
			res, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "send the mail", LoopCeiling: 1})
			if err != nil || !strings.Contains(res.Response, note) {
				t.Fatalf("forced %v: %+v, %v", forced, res, err)
			}
		}
		noted := 0
		for _, m := range set.Messages() {
			if strings.Contains(m.Content, note) {
				t.Errorf("forced %v: the note is in the stored text: %q", forced, m.Content)
			}
			if m.Content == "sent the mail" && strings.Contains(m.JudgeNote(), note) {
				noted++
			}
		}
		if noted != 2 {
			t.Errorf("forced %v: %d answers carry their note, want 2", forced, noted)
		}
		summarizer := &compress.Compressor{Router: noteSource{fake}, TailTokens: 1, MinMessages: 1}
		if out, changed, err := summarizer.CompactWithArchive(context.Background(), set.Messages(), arch.Reader(), "", "test-sess"); err != nil || !changed {
			t.Errorf("forced %v: compaction did not run: %d messages, %v, %v", forced, len(out), changed, err)
		} else {
			for _, m := range out {
				if strings.Contains(m.Content, note) {
					t.Errorf("forced %v: compaction wrote the note into %q", forced, m.Content)
				}
			}
		}
		if got := asked.String(); strings.Count(got, "sent the mail") < 2 || strings.Contains(got, note) {
			t.Errorf("forced %v: a model was sent the note, or never the answer: %s", forced, got)
		}
		kept := 0
		for ev, err := range arch.Reader().Stream(archive.Filter{}) {
			kept++
			if err != nil || strings.Contains(fmt.Sprintf("%+v", ev), note) {
				t.Errorf("forced %v: the archive holds the note: %+v, %v", forced, ev, err)
			}
		}
		if kept == 0 {
			t.Errorf("forced %v: nothing was archived", forced)
		}
	}
}

type noteSource struct{ llm model.LLM }

func (s noteSource) LLMForRole(context.Context, model.Role) (model.LLM, model.Profile, error) {
	return s.llm, model.Profile{}, nil
}

func TestJudge_SendBackIsAFreeIteration(t *testing.T) {
	j := &fakeJudge{task: true, verdicts: []agent.Verdict{notDone}, max: 3}
	a, store, calls := judgedAgentStore(t, j, "half done")
	res, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "do both things", LoopCeiling: 1})
	if err != nil || *calls != 4 || res.Truncated || !strings.Contains(res.Response, "not confirmed") {
		t.Fatalf("response %q, calls %d, truncated %v, err %v", res.Response, *calls, res.Truncated, err)
	}
	eps, err := store.Recent(context.Background(), "test-agent", 5)
	if err != nil || len(eps) == 0 || strings.Contains(eps[0].Response, "judge:") {
		t.Fatalf("episode %+v (err %v): the note was saved as the model's words", eps, err)
	}
}

func TestJudge_ForcedAnswerGetsTheNote(t *testing.T) {
	j := &fakeJudge{task: true, verdicts: []agent.Verdict{notDone}, max: 3}
	look := model.ToolSpec{Name: "look", Description: "look", Parameters: []byte(`{"type":"object","properties":{}}`)}
	a, fake, _, _ := buildAgentFull(t, model.Profile{}, []model.ToolSpec{look},
		agent.DispatcherFunc(func(_ context.Context, c model.ToolCall) (string, bool, error) { return "saw " + c.ID, false, nil }), nil, nil,
		func(c *agent.Config) { c.Judge = j })
	n := 0
	fake.GenerateFn = func(_ context.Context, req model.GenerateRequest) (*model.GenerateResponse, error) {
		if req.ToolChoice.Mode == "none" {
			return &model.GenerateResponse{Text: "partial findings"}, nil
		}
		n++
		return &model.GenerateResponse{ToolCalls: []model.ToolCall{{ID: "c" + strings.Repeat("x", n), Name: "look", Arguments: []byte(`{}`)}}}, nil
	}
	res, _ := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "investigate", LoopCeiling: 2})
	if !res.Truncated || !strings.HasPrefix(res.Response, "partial findings") || !strings.Contains(res.Response, "judge: not confirmed") || len(j.checked) != 1 {
		t.Fatalf("response %q, truncated %v, checks %d", res.Response, res.Truncated, len(j.checked))
	}
}

func TestJudge_FailsOpenAndLogsOnce(t *testing.T) {
	t.Cleanup(agent.SetJudgeCooldownForTest(0))
	j := &fakeJudge{task: true, checkErr: errors.New("connection refused"), max: 3}
	a, events, _ := judgedAgent(t, j, "the answer")
	for i := 0; i < 2; i++ {
		res, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "do the thing"})
		if err != nil || res.Response != "the answer" {
			t.Fatalf("turn %d: response %q, err %v", i, res.Response, err)
		}
	}
	n := 0
	for _, e := range *events {
		if e.Kind == agent.EventJudge && e.IsErr {
			n++
		}
	}
	if n != 1 || j.triaged != 2 {
		t.Fatalf("unavailable reported %d times over %d judged turns, want once over 2", n, j.triaged)
	}
}

func TestJudge_NoJudgeAndUsage(t *testing.T) {
	j := &fakeJudge{task: true, verdicts: []agent.Verdict{done}, max: 3}
	a, events, _ := judgedAgent(t, j, "the answer")
	if _, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "goal step", NoJudge: true}); err != nil || j.triaged != 0 {
		t.Fatalf("NoJudge turn triaged %d times (err %v)", j.triaged, err)
	}
	if _, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "do the thing"}); err != nil {
		t.Fatal(err)
	}
	judgeTokens := 0
	for _, e := range *events {
		if e.Kind == agent.EventUsage && e.CompletionTokens == 0 {
			judgeTokens += e.PromptTokens
		}
	}
	if judgeTokens != 250 {
		t.Fatalf("judge usage counted %d tokens, want 250 (triage 50 + check 200)", judgeTokens)
	}
}

func TestJudge_NoSendBackAfterADenial(t *testing.T) {
	j := &fakeJudge{task: true, verdicts: []agent.Verdict{notDone}, max: 3}
	rm := model.ToolSpec{Name: "rm", Description: "rm", Parameters: []byte(`{"type":"object","properties":{}}`)}
	a, fake, _, _ := buildAgentFull(t, model.Profile{}, []model.ToolSpec{rm},
		agent.DispatcherFunc(func(context.Context, model.ToolCall) (string, bool, error) {
			return "blocked: this command wasn't approved (denied, timed out, or refused by a safety setting).", true, nil
		}), nil, nil, func(c *agent.Config) { c.Judge = j })
	calls := 0
	fake.GenerateFn = func(_ context.Context, req model.GenerateRequest) (*model.GenerateResponse, error) {
		calls++
		if calls == 1 {
			return &model.GenerateResponse{ToolCalls: []model.ToolCall{{ID: "c1", Name: "rm", Arguments: []byte(`{}`)}}}, nil
		}
		return &model.GenerateResponse{Text: "I couldn't delete it: the deletion wasn't approved."}, nil
	}
	res, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "delete report-1.txt"})
	if err != nil || calls != 2 || len(j.checked) != 1 || !strings.Contains(res.Response, "judge: not confirmed") {
		t.Fatalf("response %q, planner calls %d, checks %d, err %v", res.Response, calls, len(j.checked), err)
	}
}
