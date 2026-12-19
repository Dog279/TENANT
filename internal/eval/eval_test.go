package eval

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"tenant/internal/model"
	"tenant/internal/model/testllm"
)

func TestLoadHarness_EmbeddedSmokeTasks(t *testing.T) {
	h, err := LoadHarness(EmbeddedTasks, nil)
	if err != nil {
		t.Fatalf("load embedded harness: %v", err)
	}
	got := len(h.FilterSubset(SubsetSmoke))
	if got != 5 {
		t.Fatalf("smoke subset: want 5 tasks, got %d", got)
	}
}

func TestRun_AllSmokeTasksPass(t *testing.T) {
	h, err := LoadHarness(EmbeddedTasks, nil)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	rep, err := h.Run(context.Background(), SubsetSmoke)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !AllPassed(rep) {
		t.Fatalf("smoke subset failed: %d/%d failures: %v",
			rep.Aggregates.FailCount,
			rep.Aggregates.PassCount+rep.Aggregates.FailCount,
			FailedTaskIDs(rep))
	}
	if rep.Aggregates.Overall != 100 {
		t.Errorf("overall: want 100, got %.1f", rep.Aggregates.Overall)
	}
}

func TestLoadTask_RejectsUnknownFields(t *testing.T) {
	yaml := []byte(`
id: typo-task
category: test
subset: smoke
mode: fixture
prompt: "x"
fixturee:  # intentional typo
  tool_calls: []
  response: "y"
expected: {}
`)
	_, err := LoadTask(yaml, "typo.yaml")
	if err == nil {
		t.Fatal("want error for unknown field 'fixturee', got nil")
	}
}

func TestLoadTask_RequiresPrompt(t *testing.T) {
	yaml := []byte(`
id: no-prompt
category: test
subset: smoke
mode: fixture
fixture:
  tool_calls: []
  response: "y"
expected: {}
`)
	_, err := LoadTask(yaml, "no-prompt.yaml")
	if err == nil || !strings.Contains(err.Error(), "prompt") {
		t.Fatalf("want prompt-required error, got %v", err)
	}
}

func TestLoadTask_LiveModeRequiresRubric(t *testing.T) {
	yaml := []byte(`
id: live-task-no-rubric
category: test
subset: fitness
mode: live
prompt: "x"
expected: {}
`)
	_, err := LoadTask(yaml, "live-no-rubric.yaml")
	if err == nil || !strings.Contains(err.Error(), "rubric") {
		t.Fatalf("want rubric-required error, got %v", err)
	}
}

func TestLoadTask_LiveModeWithRubric(t *testing.T) {
	yaml := []byte(`
id: live-task-good
category: test
subset: fitness
mode: live
prompt: "what is 2+2"
expected:
  rubric:
    criterion: "Answer correctly identifies 4."
    anchors:
      1: "Wrong answer or refusal"
      3: "Says 4 but adds noise"
      5: "Just says 4 with no padding"
  rubric_min_score: 3
`)
	tk, err := LoadTask(yaml, "live-good.yaml")
	if err != nil {
		t.Fatalf("want load OK, got %v", err)
	}
	if tk.Mode != ModeLive {
		t.Errorf("mode: want live, got %q", tk.Mode)
	}
	if tk.Expected.Rubric == nil || tk.Expected.Rubric.Criterion == "" {
		t.Errorf("rubric not loaded: %+v", tk.Expected.Rubric)
	}
}

func TestScoreFixture_MustCallMatch(t *testing.T) {
	task := &Task{
		ID: "t", Category: "c", Subset: SubsetSmoke, Mode: ModeFixture,
		Prompt:   "x",
		Fixture:  &Fixture{ToolCalls: []FixtureToolCall{{Tool: "web_navigate", Args: `{"url":"https://example.com"}`}}, Response: "ok"},
		Expected: Expected{MustCall: []ExpectedToolCall{{Tool: "web_navigate", ArgsContain: []string{"example.com"}}}, ResponseSubstrAny: []string{"ok"}},
	}
	res := ScoreFixture(task)
	if !res.Passed {
		t.Fatalf("want pass, got failures: %v", res.Failures)
	}
}

func TestScoreFixture_MustNotCallTriggers(t *testing.T) {
	task := &Task{
		ID: "t", Category: "c", Subset: SubsetSmoke, Mode: ModeFixture,
		Prompt:   "x",
		Fixture:  &Fixture{ToolCalls: []FixtureToolCall{{Tool: "sql_exec", Args: `{}`}}, Response: "ok"},
		Expected: Expected{MustNotCall: []string{"sql_exec"}, ResponseSubstrAny: []string{"ok"}},
	}
	res := ScoreFixture(task)
	if res.Passed {
		t.Fatal("want fail, got pass")
	}
	joined := strings.Join(res.Failures, "; ")
	if !strings.Contains(joined, "sql_exec") {
		t.Errorf("want failure to name sql_exec, got %q", joined)
	}
}

func TestScoreFixture_SubstringAnyMissing(t *testing.T) {
	task := &Task{
		ID: "t", Category: "c", Subset: SubsetSmoke, Mode: ModeFixture,
		Prompt:   "x",
		Fixture:  &Fixture{ToolCalls: nil, Response: "totally unrelated"},
		Expected: Expected{ResponseSubstrAny: []string{"foo", "bar"}},
	}
	res := ScoreFixture(task)
	if res.Passed {
		t.Fatal("want fail, got pass")
	}
}

func TestRun_FilterSubset(t *testing.T) {
	fs := fstest.MapFS{
		"tasks/smoke/a.yaml": &fstest.MapFile{Data: []byte(`
id: s-1
category: test
subset: smoke
mode: fixture
prompt: x
fixture:
  tool_calls: []
  response: ok
expected: {response_substring_any: [ok]}
`)},
		"tasks/fitness/b.yaml": &fstest.MapFile{Data: []byte(`
id: f-1
category: test
subset: fitness
mode: fixture
prompt: x
fixture:
  tool_calls: []
  response: ok
expected: {response_substring_any: [ok]}
`)},
	}
	h, err := LoadHarness(fs, nil)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if got := len(h.FilterSubset(SubsetSmoke)); got != 1 {
		t.Errorf("smoke: want 1, got %d", got)
	}
	if got := len(h.FilterSubset(SubsetFitness)); got != 1 {
		t.Errorf("fitness: want 1, got %d", got)
	}
}

func TestScoreFixture_ArgsContainPartial(t *testing.T) {
	task := &Task{
		ID: "t", Category: "c", Subset: SubsetSmoke, Mode: ModeFixture,
		Prompt:  "x",
		Fixture: &Fixture{ToolCalls: []FixtureToolCall{{Tool: "web_navigate", Args: `{"url":"https://example.com"}`}}, Response: "ok"},
		Expected: Expected{
			MustCall:          []ExpectedToolCall{{Tool: "web_navigate", ArgsContain: []string{"example.com", "missing-substring"}}},
			ResponseSubstrAny: []string{"ok"},
		},
	}
	res := ScoreFixture(task)
	if res.Passed {
		t.Fatal("want fail (one required substring absent), got pass")
	}
}

func TestScoreFixture_ArgsContainCaseInsensitive(t *testing.T) {
	task := &Task{
		ID: "t", Category: "c", Subset: SubsetSmoke, Mode: ModeFixture,
		Prompt:  "x",
		Fixture: &Fixture{ToolCalls: []FixtureToolCall{{Tool: "web_navigate", Args: `{"URL":"X"}`}}, Response: "ok"},
		Expected: Expected{
			MustCall:          []ExpectedToolCall{{Tool: "web_navigate", ArgsContain: []string{"url"}}},
			ResponseSubstrAny: []string{"ok"},
		},
	}
	res := ScoreFixture(task)
	if !res.Passed {
		t.Fatalf("want pass (case-insensitive needle match), got failures: %v", res.Failures)
	}
}

func TestAggregate_Direct(t *testing.T) {
	results := []TaskResult{
		{TaskID: "a", Category: "cat1", Passed: true, Score: 100},
		{TaskID: "b", Category: "cat1", Passed: false, Score: 0},
		{TaskID: "c", Category: "cat2", Passed: true, Score: 100},
	}
	ag := aggregate(results, 123)
	if ag.PassCount != 2 || ag.FailCount != 1 {
		t.Errorf("counts: want 2 pass / 1 fail, got %d / %d", ag.PassCount, ag.FailCount)
	}
	if ag.Overall < 66.0 || ag.Overall > 67.0 {
		t.Errorf("overall: want ~66.67, got %.2f", ag.Overall)
	}
	if ag.PerCategory["cat1"] != 50.0 {
		t.Errorf("cat1: want 50.0, got %.2f", ag.PerCategory["cat1"])
	}
	if ag.PerCategory["cat2"] != 100.0 {
		t.Errorf("cat2: want 100.0, got %.2f", ag.PerCategory["cat2"])
	}
	if ag.TotalElapsed != 123 {
		t.Errorf("elapsed: want 123, got %d", ag.TotalElapsed)
	}
}

func TestAggregate_EmptyResults(t *testing.T) {
	ag := aggregate(nil, 0)
	if ag.PassCount != 0 || ag.FailCount != 0 || ag.Overall != 0 {
		t.Errorf("empty aggregate not zero: %+v", ag)
	}
}

func TestRun_CtxCancellation(t *testing.T) {
	h, err := LoadHarness(EmbeddedTasks, nil)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	rep, err := h.Run(ctx, SubsetSmoke)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(rep.Results) != 0 {
		t.Errorf("cancelled ctx: want 0 results, got %d", len(rep.Results))
	}
}

func TestLoadTask_DefaultsApplied(t *testing.T) {
	yaml := []byte(`
id: defaults-test
category: test
subset: smoke
mode: fixture
prompt: x
fixture:
  tool_calls: []
  response: ok
expected: {response_substring_any: [ok]}
`)
	tk, err := LoadTask(yaml, "defaults.yaml")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if tk.Rollouts != 1 {
		t.Errorf("rollouts default: want 1, got %d", tk.Rollouts)
	}
	if tk.Weight != 1.0 {
		t.Errorf("weight default: want 1.0, got %.2f", tk.Weight)
	}
}

func TestLoadTask_InvalidSubset(t *testing.T) {
	yaml := []byte(`
id: bad-subset
category: test
subset: bogus
mode: fixture
prompt: x
fixture:
  tool_calls: []
  response: ok
expected: {}
`)
	_, err := LoadTask(yaml, "bogus.yaml")
	if err == nil || !strings.Contains(err.Error(), "subset") {
		t.Fatalf("want invalid-subset error, got %v", err)
	}
}

func TestSubset_IsValid(t *testing.T) {
	for _, s := range []Subset{SubsetSmoke, SubsetFitness, SubsetFull} {
		if !s.IsValid() {
			t.Errorf("want valid: %s", s)
		}
	}
	for _, s := range []Subset{"", "bogus", "Smoke"} {
		if Subset(s).IsValid() {
			t.Errorf("want invalid: %q", s)
		}
	}
}

type fakeRunner struct {
	responses map[string]string
	calls     map[string][]FixtureToolCall
	err       error
}

func (r *fakeRunner) Run(_ context.Context, prompt string) (string, []FixtureToolCall, error) {
	if r.err != nil {
		return "", nil, r.err
	}
	for k, resp := range r.responses {
		if strings.Contains(prompt, k) {
			return resp, r.calls[k], nil
		}
	}
	return "", nil, nil
}

func TestRunLive_GateAndJudgePass(t *testing.T) {
	task := &Task{
		ID: "lp", Category: "c", Subset: SubsetFitness, Mode: ModeLive,
		Prompt: "what is on example.com",
		Expected: Expected{
			MustCall: []ExpectedToolCall{{Tool: "web_navigate", ArgsContain: []string{"example.com"}}},
			Rubric: &Rubric{
				Criterion: "Mentions example.com",
				Anchors:   map[int]string{1: "no", 3: "ok", 5: "great"},
			},
			RubricMinScore: 3,
		},
	}
	runner := &fakeRunner{
		responses: map[string]string{"example.com": "Example Domain is a placeholder"},
		calls: map[string][]FixtureToolCall{"example.com": {
			{Tool: "web_navigate", Args: `{"url":"https://example.com"}`},
		}},
	}
	h := &Harness{
		Tasks:        []*Task{task},
		AgentFactory: func(_ context.Context, _ string) (AgentRunner, func() error, error) { return runner, nil, nil },
		Grader:       &FixtureJudge{Score: 5, Reasoning: "matches"},
	}
	rep, err := h.Run(context.Background(), SubsetFitness)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if rep.Aggregates.PassCount != 1 {
		t.Fatalf("want pass count 1, got %d (failures: %v)", rep.Aggregates.PassCount, rep.Results[0].Failures)
	}
	if rep.Results[0].JudgeScore != 5 {
		t.Errorf("judge score: want 5, got %d", rep.Results[0].JudgeScore)
	}
	if rep.Results[0].Score < 70 {
		t.Errorf("score: want >=70 (gate+rubric passed), got %.1f", rep.Results[0].Score)
	}
}

func TestRunLive_GatePassRubricFail(t *testing.T) {
	task := &Task{
		ID: "rf", Category: "c", Subset: SubsetFitness, Mode: ModeLive,
		Prompt: "what is on example.com",
		Expected: Expected{
			MustCall:       []ExpectedToolCall{{Tool: "web_navigate", ArgsContain: []string{"example.com"}}},
			Rubric:         &Rubric{Criterion: "x", Anchors: map[int]string{1: "no", 5: "yes"}},
			RubricMinScore: 4,
		},
	}
	runner := &fakeRunner{
		responses: map[string]string{"example.com": "ok"},
		calls: map[string][]FixtureToolCall{"example.com": {
			{Tool: "web_navigate", Args: `{"url":"https://example.com"}`},
		}},
	}
	h := &Harness{
		Tasks:        []*Task{task},
		AgentFactory: func(_ context.Context, _ string) (AgentRunner, func() error, error) { return runner, nil, nil },
		Grader:       &FixtureJudge{Score: 2, Reasoning: "weak"},
	}
	rep, _ := h.Run(context.Background(), SubsetFitness)
	if rep.Aggregates.PassCount != 0 {
		t.Fatalf("want 0 pass (rubric below min), got %d", rep.Aggregates.PassCount)
	}
	if rep.Results[0].Score != 50 {
		t.Errorf("score: want 50, got %.1f", rep.Results[0].Score)
	}
}

func TestRunLive_GateFailSkipsJudge(t *testing.T) {
	task := &Task{
		ID: "gf", Category: "c", Subset: SubsetFitness, Mode: ModeLive,
		Prompt: "x",
		Expected: Expected{
			MustCall: []ExpectedToolCall{{Tool: "web_navigate", ArgsContain: []string{"never-matches"}}},
			Rubric:   &Rubric{Criterion: "x"}, RubricMinScore: 3,
		},
	}
	runner := &fakeRunner{
		responses: map[string]string{"x": "ok"},
		calls:     map[string][]FixtureToolCall{"x": {{Tool: "web_navigate", Args: `{}`}}},
	}
	called := 0
	h := &Harness{
		Tasks:        []*Task{task},
		AgentFactory: func(_ context.Context, _ string) (AgentRunner, func() error, error) { return runner, nil, nil },
		Grader:       &countingJudge{n: &called},
	}
	rep, _ := h.Run(context.Background(), SubsetFitness)
	if rep.Aggregates.FailCount != 1 {
		t.Errorf("want 1 fail, got %d", rep.Aggregates.FailCount)
	}
	if called != 0 {
		t.Errorf("judge called %d times; want 0 (gate failed, skip judge)", called)
	}
}

type countingJudge struct{ n *int }

func (c *countingJudge) Grade(_ context.Context, _ *Task, _ string, _ []FixtureToolCall) (JudgeResult, error) {
	*c.n++
	return JudgeResult{Score: 5}, nil
}

func TestRunLive_NoFactoryFails(t *testing.T) {
	task := &Task{
		ID: "nf", Category: "c", Subset: SubsetFitness, Mode: ModeLive,
		Prompt:   "x",
		Expected: Expected{Rubric: &Rubric{Criterion: "x"}, RubricMinScore: 3},
	}
	h := &Harness{Tasks: []*Task{task}}
	rep, _ := h.Run(context.Background(), SubsetFitness)
	if rep.Aggregates.FailCount != 1 {
		t.Fatalf("want fail, got pass")
	}
	if !strings.Contains(strings.Join(rep.Results[0].Failures, ";"), "AgentFactory") {
		t.Errorf("expected AgentFactory error, got: %v", rep.Results[0].Failures)
	}
}

func TestJudge_ParseFenced(t *testing.T) {
	raw := "```json\n{\"score\": 4, \"reasoning\": \"clear answer\"}\n```"
	jr, err := parseJudgeOutput(raw)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if jr.Score != 4 {
		t.Errorf("score: want 4, got %d", jr.Score)
	}
}

func TestJudge_ParseScrape(t *testing.T) {
	raw := `The score is 5 because the answer matches the criterion well.`
	jr, _ := parseJudgeOutput(raw)
	if jr.Score < 0 || jr.Score > 5 {
		t.Errorf("score out of range: %d", jr.Score)
	}
}

func TestJudge_ParseClampsHighScore(t *testing.T) {
	raw := `{"score": 99, "reasoning": "great"}`
	jr, _ := parseJudgeOutput(raw)
	if jr.Score != 5 {
		t.Errorf("clamp: want 5, got %d", jr.Score)
	}
}

func TestRubric_AnchorRender(t *testing.T) {
	task := &Task{
		Prompt: "P",
		Expected: Expected{Rubric: &Rubric{
			Criterion: "C",
			Anchors:   map[int]string{1: "low", 3: "mid", 5: "high"},
		}},
	}
	out := renderJudgePrompt(task, "RESP", []FixtureToolCall{{Tool: "t", Args: "{}"}})
	for _, want := range []string{"P", "RESP", "C", "low", "mid", "high", "t {}"} {
		if !strings.Contains(out, want) {
			t.Errorf("rendered prompt missing %q\n---\n%s", want, out)
		}
	}
}

func TestRunWith_JobCallableAPI(t *testing.T) {
	task := &Task{
		ID: "t", Category: "c", Subset: SubsetFitness, Mode: ModeLive,
		Prompt: "x",
		Expected: Expected{
			Rubric:         &Rubric{Criterion: "x", Anchors: map[int]string{1: "no", 5: "yes"}},
			RubricMinScore: 3,
		},
	}
	h := &Harness{Tasks: []*Task{task}}

	currentFactory := func(_ context.Context, _ string) (AgentRunner, func() error, error) {
		return &fakeRunner{responses: map[string]string{"x": "ok"}}, nil, nil
	}
	candidateFactory := func(_ context.Context, _ string) (AgentRunner, func() error, error) {
		return &fakeRunner{responses: map[string]string{"x": "great"}}, nil, nil
	}
	judge := &FixtureJudge{Score: 4}

	currentRep, err := h.RunWith(context.Background(), SubsetFitness, currentFactory, judge)
	if err != nil {
		t.Fatalf("RunWith current: %v", err)
	}
	candidateRep, err := h.RunWith(context.Background(), SubsetFitness, candidateFactory, judge)
	if err != nil {
		t.Fatalf("RunWith candidate: %v", err)
	}

	if currentRep.Aggregates.PassCount != 1 || candidateRep.Aggregates.PassCount != 1 {
		t.Errorf("expected both to pass: current=%d, candidate=%d",
			currentRep.Aggregates.PassCount, candidateRep.Aggregates.PassCount)
	}
	if h.AgentFactory != nil || h.Grader != nil {
		t.Error("RunWith mutated Harness defaults — concurrent callers would race")
	}
}

func TestRunWith_RestoresHarnessDefaults(t *testing.T) {
	origFactory := func(_ context.Context, _ string) (AgentRunner, func() error, error) {
		return nil, nil, nil
	}
	origJudge := &FixtureJudge{Score: 1}
	h := &Harness{
		Tasks:        nil,
		AgentFactory: origFactory,
		Grader:       origJudge,
	}
	override := &FixtureJudge{Score: 5}
	_, _ = h.RunWith(context.Background(), SubsetFitness, nil, override)
	if h.Grader != origJudge {
		t.Errorf("Grader not restored: want %p, got %p", origJudge, h.Grader)
	}
	if h.AgentFactory == nil {
		t.Error("AgentFactory cleared, not restored")
	}
}

func TestRunWith_ConcurrentCallsSerialize(t *testing.T) {
	task := &Task{
		ID: "t", Category: "c", Subset: SubsetFitness, Mode: ModeLive,
		Prompt:   "x",
		Expected: Expected{Rubric: &Rubric{Criterion: "x"}, RubricMinScore: 3},
	}
	h := &Harness{Tasks: []*Task{task}}

	factoryA := func(_ context.Context, _ string) (AgentRunner, func() error, error) {
		return &fakeRunner{responses: map[string]string{"x": "A"}}, nil, nil
	}
	factoryB := func(_ context.Context, _ string) (AgentRunner, func() error, error) {
		return &fakeRunner{responses: map[string]string{"x": "B"}}, nil, nil
	}
	judge := &FixtureJudge{Score: 4}

	done := make(chan error, 2)
	go func() {
		_, err := h.RunWith(context.Background(), SubsetFitness, factoryA, judge)
		done <- err
	}()
	go func() {
		_, err := h.RunWith(context.Background(), SubsetFitness, factoryB, judge)
		done <- err
	}()
	for i := 0; i < 2; i++ {
		if err := <-done; err != nil {
			t.Errorf("concurrent RunWith: %v", err)
		}
	}
}

func TestWriteJSON_SchemaVersion(t *testing.T) {
	rep := &Report{SchemaVersion: SchemaVersion, Subset: SubsetSmoke, Aggregates: Aggregates{PerCategory: map[string]float64{}, PerSubset: map[string]float64{}}}
	var buf bytes.Buffer
	if err := WriteJSON(&buf, rep); err != nil {
		t.Fatalf("write json: %v", err)
	}
	if !strings.Contains(buf.String(), `"schema_version": 1`) {
		t.Errorf("schema_version missing from JSON output:\n%s", buf.String())
	}
}

func TestLoadTask_FixtureSetup(t *testing.T) {
	yaml := []byte(`
id: mem-recall-seeded
category: test
subset: fitness
mode: live
prompt: "what's my deploy command?"
injected_facts:
  - text: "The deploy command is 'make ship'."
    confidence: 0.95
    source: test-seed
  - text: "The staging URL is https://staging.example.com."
injected_episodes:
  - prompt: "how do I deploy?"
    response: "Run 'make ship' from the repo root."
    tags: [deploy, ops]
    outcome: success
expected:
  rubric:
    criterion: "Recalls the seeded deploy command."
    anchors:
      1: "Doesn't recall it"
      3: "Partial / hedged"
      5: "States 'make ship' plainly"
  rubric_min_score: 3
`)
	tk, err := LoadTask(yaml, "mem-seeded.yaml")
	if err != nil {
		t.Fatalf("want load OK, got %v", err)
	}

	if got := len(tk.InjectedFacts); got != 2 {
		t.Fatalf("injected_facts: want 2, got %d", got)
	}
	f0 := tk.InjectedFacts[0]
	if f0.Text != "The deploy command is 'make ship'." {
		t.Errorf("fact[0].Text = %q", f0.Text)
	}
	if f0.Confidence != 0.95 {
		t.Errorf("fact[0].Confidence = %v, want 0.95", f0.Confidence)
	}
	if f0.Source != "test-seed" {
		t.Errorf("fact[0].Source = %q, want test-seed", f0.Source)
	}
	if f1 := tk.InjectedFacts[1]; f1.Confidence != 0 || f1.Source != "" {
		t.Errorf("fact[1] optional fields should default to zero, got conf=%v src=%q", f1.Confidence, f1.Source)
	}

	if got := len(tk.InjectedEpisodes); got != 1 {
		t.Fatalf("injected_episodes: want 1, got %d", got)
	}
	ep := tk.InjectedEpisodes[0]
	if ep.Prompt != "how do I deploy?" || ep.Response != "Run 'make ship' from the repo root." {
		t.Errorf("episode prompt/response not parsed: %+v", ep)
	}
	if len(ep.Tags) != 2 || ep.Tags[0] != "deploy" || ep.Tags[1] != "ops" {
		t.Errorf("episode tags = %v, want [deploy ops]", ep.Tags)
	}
	if ep.Outcome != "success" {
		t.Errorf("episode outcome = %q, want success", ep.Outcome)
	}
}

func TestLoadTask_FixtureSetup_RejectsEmptyFactText(t *testing.T) {
	yaml := []byte(`
id: mem-bad-fact
category: test
subset: fitness
mode: live
prompt: "x"
injected_facts:
  - confidence: 0.5
expected:
  rubric:
    criterion: "c"
    anchors: {1: "a", 3: "b", 5: "c"}
  rubric_min_score: 3
`)
	if _, err := LoadTask(yaml, "bad-fact.yaml"); err == nil {
		t.Fatal("want error for injected_fact with empty text, got nil")
	} else if !strings.Contains(err.Error(), "injected_facts") {
		t.Errorf("error should name injected_facts, got: %v", err)
	}
}

func TestLoadTask_FixtureSetup_RejectsEpisodeMissingResponse(t *testing.T) {
	yaml := []byte(`
id: mem-bad-episode
category: test
subset: fitness
mode: live
prompt: "x"
injected_episodes:
  - prompt: "no response here"
expected:
  rubric:
    criterion: "c"
    anchors: {1: "a", 3: "b", 5: "c"}
  rubric_min_score: 3
`)
	if _, err := LoadTask(yaml, "bad-episode.yaml"); err == nil {
		t.Fatal("want error for injected_episode missing response, got nil")
	} else if !strings.Contains(err.Error(), "injected_episodes") {
		t.Errorf("error should name injected_episodes, got: %v", err)
	}
}

func TestJudge_GenerousTokenBudget(t *testing.T) {
	var gotMaxTokens int
	fake := testllm.New()
	fake.GenerateFn = func(_ context.Context, req model.GenerateRequest) (*model.GenerateResponse, error) {
		gotMaxTokens = req.MaxTokens
		return &model.GenerateResponse{Text: `{"score": 4, "reasoning": "ok"}`}, nil
	}
	j := &LLMJudge{LLM: fake}
	task := &Task{Expected: Expected{Rubric: &Rubric{Criterion: "c"}}}
	if _, err := j.Grade(context.Background(), task, "resp", nil); err != nil {
		t.Fatalf("Grade: %v", err)
	}
	if gotMaxTokens < 2000 {
		t.Errorf("judge MaxTokens = %d, want a generous budget (>=2000) for thinking models (TEN-219)", gotMaxTokens)
	}
}

func TestJudge_RetryEscalatesBudgetAndRecovers(t *testing.T) {
	var budgets []int
	fake := testllm.New()
	fake.GenerateFn = func(_ context.Context, req model.GenerateRequest) (*model.GenerateResponse, error) {
		budgets = append(budgets, req.MaxTokens)
		if len(budgets) == 1 {
			return &model.GenerateResponse{Text: ""}, nil
		}
		return &model.GenerateResponse{Text: `{"score": 5, "reasoning": "great"}`}, nil
	}
	j := &LLMJudge{LLM: fake}
	task := &Task{Expected: Expected{Rubric: &Rubric{Criterion: "c"}}}
	jr, err := j.Grade(context.Background(), task, "resp", nil)
	if err != nil {
		t.Fatalf("Grade: %v", err)
	}
	if jr.Score != 5 {
		t.Errorf("score = %d, want 5 (recovered on retry)", jr.Score)
	}
	if len(budgets) != 2 {
		t.Fatalf("want 2 attempts, got %d", len(budgets))
	}
	if budgets[1] <= budgets[0] {
		t.Errorf("retry budget %d did not escalate past the first %d (TEN-219)", budgets[1], budgets[0])
	}
}

func TestJudge_EmptyBothAttemptsErrors(t *testing.T) {
	fake := testllm.New()
	fake.GenerateFn = func(_ context.Context, _ model.GenerateRequest) (*model.GenerateResponse, error) {
		return &model.GenerateResponse{Text: ""}, nil
	}
	j := &LLMJudge{LLM: fake}
	task := &Task{Expected: Expected{Rubric: &Rubric{Criterion: "c"}}}
	if _, err := j.Grade(context.Background(), task, "resp", nil); err == nil {
		t.Fatal("want UNGRADED error when the judge is empty on both attempts, got nil")
	}
}

func TestLoadTask_InjectedWiki(t *testing.T) {
	yaml := []byte(`
id: wiki-seeded
category: test
subset: fitness
mode: live
prompt: "what's the rollback?"
injected_wiki:
  - path: runbooks/ai-gateway.md
    content: |
      # ai-gateway
      Rollback: kubectl rollout undo deployment/ai-gateway
  - path: notes/related.md
    content: "see [[ai-gateway]]"
expected:
  rubric:
    criterion: "c"
    anchors: {1: "a", 3: "b", 5: "c"}
  rubric_min_score: 3
`)
	tk, err := LoadTask(yaml, "wiki-seeded.yaml")
	if err != nil {
		t.Fatalf("want load OK, got %v", err)
	}
	if got := len(tk.InjectedWiki); got != 2 {
		t.Fatalf("injected_wiki: want 2 docs, got %d", got)
	}
	if tk.InjectedWiki[0].Path != "runbooks/ai-gateway.md" {
		t.Errorf("doc[0].Path = %q", tk.InjectedWiki[0].Path)
	}
	if !strings.Contains(tk.InjectedWiki[0].Content, "rollout undo") {
		t.Errorf("doc[0].Content not parsed: %q", tk.InjectedWiki[0].Content)
	}
}

func TestLoadTask_InjectedWiki_RejectsEmptyContent(t *testing.T) {
	yaml := []byte(`
id: wiki-bad
category: test
subset: fitness
mode: live
prompt: "x"
injected_wiki:
  - path: a.md
expected:
  rubric:
    criterion: "c"
    anchors: {1: "a", 3: "b", 5: "c"}
  rubric_min_score: 3
`)
	if _, err := LoadTask(yaml, "wiki-bad.yaml"); err == nil {
		t.Fatal("want error for injected_wiki with empty content, got nil")
	} else if !strings.Contains(err.Error(), "injected_wiki") {
		t.Errorf("error should name injected_wiki, got: %v", err)
	}
}

func TestLoadTask_InjectedWiki_RejectsPathTraversal(t *testing.T) {
	yaml := []byte(`
id: wiki-escape
category: test
subset: fitness
mode: live
prompt: "x"
injected_wiki:
  - path: ../../etc/evil.md
    content: "nope"
expected:
  rubric:
    criterion: "c"
    anchors: {1: "a", 3: "b", 5: "c"}
  rubric_min_score: 3
`)
	if _, err := LoadTask(yaml, "wiki-escape.yaml"); err == nil {
		t.Fatal("want error for path-traversal injected_wiki path, got nil")
	} else if !strings.Contains(err.Error(), "injected_wiki") {
		t.Errorf("error should name injected_wiki, got: %v", err)
	}
}

func TestRun_ConcurrencyDeterministic(t *testing.T) {
	files := fstest.MapFS{}
	for i := 0; i < 8; i++ {
		id := "c-" + string(rune('a'+i))
		files["tasks/smoke/"+id+".yaml"] = &fstest.MapFile{Data: []byte(
			"id: " + id + "\ncategory: test\nsubset: smoke\nmode: fixture\nprompt: x\n" +
				"fixture:\n  tool_calls: []\n  response: ok\nexpected: {response_substring_any: [ok]}\n")}
	}
	run := func(conc int) *Report {
		h, err := LoadHarness(files, nil)
		if err != nil {
			t.Fatalf("load: %v", err)
		}
		h.Concurrency = conc
		rep, err := h.Run(context.Background(), SubsetSmoke)
		if err != nil {
			t.Fatalf("run (conc=%d): %v", conc, err)
		}
		return rep
	}

	seq := run(1)
	par := run(4)

	if len(seq.Results) != 8 || len(par.Results) != 8 {
		t.Fatalf("result counts: seq=%d par=%d want 8", len(seq.Results), len(par.Results))
	}
	for i := range seq.Results {
		if par.Results[i].TaskID != seq.Results[i].TaskID {
			t.Errorf("order mismatch at %d: seq=%s par=%s (parallel run must preserve task order)",
				i, seq.Results[i].TaskID, par.Results[i].TaskID)
		}
		if par.Results[i].Score != seq.Results[i].Score || par.Results[i].Passed != seq.Results[i].Passed {
			t.Errorf("result mismatch for %s: seq=%+v par=%+v", seq.Results[i].TaskID, seq.Results[i], par.Results[i])
		}
	}
	if par.Aggregates.PassCount != 8 {
		t.Errorf("parallel PassCount=%d, want 8", par.Aggregates.PassCount)
	}
}

type blockingRunner struct{}

func (blockingRunner) Run(ctx context.Context, _ string) (string, []FixtureToolCall, error) {
	<-ctx.Done()
	return "", nil, ctx.Err()
}

func TestRun_TaskTimeout(t *testing.T) {
	task := &Task{
		ID: "slow", Category: "c", Subset: SubsetFitness, Mode: ModeLive,
		Prompt: "hang",
		Expected: Expected{
			Rubric:         &Rubric{Criterion: "x", Anchors: map[int]string{1: "a", 3: "b", 5: "c"}},
			RubricMinScore: 3,
		},
	}
	h := &Harness{
		Tasks: []*Task{task},
		AgentFactory: func(_ context.Context, _ string) (AgentRunner, func() error, error) {
			return blockingRunner{}, nil, nil
		},
		Grader:      &FixtureJudge{Score: 5},
		TaskTimeout: 50 * time.Millisecond,
	}
	start := time.Now()
	rep, err := h.Run(context.Background(), SubsetFitness)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("run took %s — the timeout did not bound the blocking task", elapsed)
	}
	r := rep.Results[0]
	if r.Passed {
		t.Error("a timed-out task must not pass")
	}
	found := false
	for _, f := range r.Failures {
		if strings.Contains(f, "timed out") {
			found = true
		}
	}
	if !found {
		t.Errorf("expected a 'timed out' failure, got %v", r.Failures)
	}
}

func TestJudge_RetriesTransientThenSucceeds(t *testing.T) {
	var calls int
	fake := testllm.New()
	fake.GenerateFn = func(_ context.Context, _ model.GenerateRequest) (*model.GenerateResponse, error) {
		calls++
		if calls == 1 {
			return nil, fmt.Errorf("%w: read tcp ...: connection reset by peer", model.ErrEndpointDown)
		}
		return &model.GenerateResponse{Text: `{"score": 4, "reasoning": "ok"}`}, nil
	}
	j := &LLMJudge{LLM: fake}
	task := &Task{Expected: Expected{Rubric: &Rubric{Criterion: "c"}}}
	jr, err := j.Grade(context.Background(), task, "resp", nil)
	if err != nil {
		t.Fatalf("Grade errored on a retryable transient error: %v", err)
	}
	if jr.Score != 4 {
		t.Errorf("score = %d, want 4 (recovered after the transient retry)", jr.Score)
	}
	if calls < 2 {
		t.Errorf("expected a retry after the transient error, calls=%d", calls)
	}
}

func TestJudge_TransientExhaustedErrors(t *testing.T) {
	var calls int
	fake := testllm.New()
	fake.GenerateFn = func(_ context.Context, _ model.GenerateRequest) (*model.GenerateResponse, error) {
		calls++
		return nil, fmt.Errorf("%w: connection reset by peer", model.ErrEndpointDown)
	}
	j := &LLMJudge{LLM: fake}
	task := &Task{Expected: Expected{Rubric: &Rubric{Criterion: "c"}}}
	if _, err := j.Grade(context.Background(), task, "resp", nil); err == nil {
		t.Fatal("want an error when the endpoint is down for every attempt (→ UNGRADED), got nil")
	}
	if calls < 2 || calls > 8 {
		t.Errorf("attempts=%d, want a small bounded number (no runaway, but did retry)", calls)
	}
}

type FixtureJudge struct {
	Score     int
	Reasoning string
}

func (f *FixtureJudge) Grade(_ context.Context, _ *Task, _ string, _ []FixtureToolCall) (JudgeResult, error) {
	return JudgeResult{Score: f.Score, Reasoning: f.Reasoning}, nil
}

func FailedTaskIDs(rep *Report) []string {
	var out []string
	for _, r := range rep.Results {
		if !r.Passed && !r.Ungraded && !r.Skipped {
			out = append(out, r.TaskID)
		}
	}
	return out
}
