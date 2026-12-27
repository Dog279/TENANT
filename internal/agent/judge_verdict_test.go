package agent_test

import (
	"context"
	"testing"

	"tenant/internal/agent"
	"tenant/internal/model"
	"tenant/internal/runtrace"
)

func TestJudge_TheVerdictIsKeptWithTheRunRecord(t *testing.T) {
	for _, tc := range []struct {
		name     string
		verdicts []agent.Verdict
		done     bool
		summary  string
	}{
		{"confirmed after a send-back", []agent.Verdict{notDone, done}, true, "done 0.90"},
		{"never confirmed", []agent.Verdict{notDone}, false, "every_part 0.09"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			runs, err := runtrace.Open(":memory:", runtrace.Config{})
			if err != nil {
				t.Fatal(err)
			}
			defer runs.Close()
			j := &fakeJudge{task: true, verdicts: tc.verdicts, max: 1}
			a, fake, _, _ := buildAgentFull(t, model.Profile{}, nil, agent.DispatcherFunc(func(context.Context, model.ToolCall) (string, bool, error) { return "", false, nil }), nil, nil,
				func(c *agent.Config) {
					c.Judge = j
					c.Runs = runs
				})
			fake.GenerateFn = func(context.Context, model.GenerateRequest) (*model.GenerateResponse, error) {
				return &model.GenerateResponse{Text: "an answer"}, nil
			}
			res, err := a.Turn(ctx, agent.TurnRequest{UserQuery: "do both things"})
			if err != nil {
				t.Fatal(err)
			}
			run, err := runs.Get(ctx, res.TraceID)
			if err != nil {
				t.Fatal(err)
			}
			if v := run.Verdict; v == nil || !v.Task || v.Done != tc.done || v.Summary != tc.summary || v.By != "judge" || v.At.IsZero() {
				t.Fatalf("the run's verdict = %+v", run.Verdict)
			}
		})
	}
}

func TestJudge_AChatTurnGetsNoVerdict(t *testing.T) {
	ctx := context.Background()
	runs, err := runtrace.Open(":memory:", runtrace.Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer runs.Close()
	a, fake, _, _ := buildAgentFull(t, model.Profile{}, nil, agent.DispatcherFunc(func(context.Context, model.ToolCall) (string, bool, error) { return "", false, nil }), nil, nil,
		func(c *agent.Config) {
			c.Judge = &fakeJudge{task: false, verdicts: []agent.Verdict{notDone}, max: 1}
			c.Runs = runs
		})
	fake.GenerateFn = func(context.Context, model.GenerateRequest) (*model.GenerateResponse, error) {
		return &model.GenerateResponse{Text: "hi there"}, nil
	}
	res, err := a.Turn(ctx, agent.TurnRequest{UserQuery: "hey"})
	if err != nil {
		t.Fatal(err)
	}
	if run, err := runs.Get(ctx, res.TraceID); err != nil || run.Verdict != nil {
		t.Fatalf("a chat turn's run = %+v, %v", run.Verdict, err)
	}
}
