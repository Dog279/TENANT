package main

import (
	"context"
	"strings"

	"tenant/internal/agent"
)

const teamWaitNudges = 3

func stillWorkingNote(running []string) string {
	return "[Tenant] You gave a final answer, but these helpers are still working: " + strings.Join(running, ", ") +
		". Nothing they are doing has been delivered yet, and ending now stops them. Call team_await to wait for them " +
		"(or cancel one you no longer need), check what they produced, and only then give your final answer."
}

func turnUntilTeamIsDone(ctx context.Context, turn func(context.Context, agent.TurnRequest) (*agent.TurnResult, error), running func() []string, task string, say func(string, ...any)) (*agent.TurnResult, error) {
	res, err := turn(ctx, agent.TurnRequest{UserQuery: task})
	for n := 0; err == nil && n < teamWaitNudges; n++ {
		still := running()
		if len(still) == 0 {
			break
		}
		say("  the orchestrator answered while %d helper(s) were still working; asking it to wait for them", len(still))
		res, err = turn(ctx, agent.TurnRequest{UserQuery: stillWorkingNote(still)})
	}
	return res, err
}
