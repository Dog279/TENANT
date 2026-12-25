package main

import (
	"context"
	"errors"
	"strings"
	"testing"

	"tenant/internal/agent"
)

func TestOrchestrate_DoesNotEndWhileHelpersAreStillWorking(t *testing.T) {
	var asked []string
	left := 2
	turn := func(_ context.Context, req agent.TurnRequest) (*agent.TurnResult, error) {
		asked = append(asked, req.UserQuery)
		if len(asked) == 1 {
			return &agent.TurnResult{Response: "I should call team_await. Call await."}, nil
		}
		left--
		return &agent.TurnResult{Response: "the finished answer"}, nil
	}
	running := func() []string {
		if left > 0 {
			return []string{"main-programmer-4 (Programmer)"}
		}
		return nil
	}
	res, err := turnUntilTeamIsDone(context.Background(), turn, running, "build the workbook", func(string, ...any) {})
	if err != nil {
		t.Fatal(err)
	}
	if len(asked) != 3 || asked[0] != "build the workbook" || !strings.Contains(asked[1], "main-programmer-4 (Programmer)") || !strings.Contains(asked[1], "team_await") {
		t.Fatalf("turns asked = %q, want the task, then a note naming the helper that is still working until none is", asked)
	}
	if res.Response != "the finished answer" {
		t.Errorf("response = %q, want the answer given after the helpers finished", res.Response)
	}
}

func TestOrchestrate_GivesUpAskingAfterAFewTimesAndPassesErrorsOn(t *testing.T) {
	calls := 0
	turn := func(context.Context, agent.TurnRequest) (*agent.TurnResult, error) {
		calls++
		return &agent.TurnResult{Response: "still a note"}, nil
	}
	always := func() []string { return []string{"main-qa-3 (QA)"} }
	if _, err := turnUntilTeamIsDone(context.Background(), turn, always, "task", func(string, ...any) {}); err != nil || calls != 1+teamWaitNudges {
		t.Fatalf("calls = %d err = %v, want the first turn and %d reminders", calls, err, teamWaitNudges)
	}
	calls = 0
	down := errors.New("endpoint down")
	failing := func(context.Context, agent.TurnRequest) (*agent.TurnResult, error) { calls++; return nil, down }
	if _, err := turnUntilTeamIsDone(context.Background(), failing, always, "task", func(string, ...any) {}); !errors.Is(err, down) || calls != 1 {
		t.Fatalf("a failed turn: calls = %d err = %v", calls, err)
	}
	calls = 0
	if _, err := turnUntilTeamIsDone(context.Background(), turn, func() []string { return nil }, "task", func(string, ...any) {}); err != nil || calls != 1 {
		t.Fatalf("no helpers running: calls = %d err = %v, want one turn", calls, err)
	}
}
