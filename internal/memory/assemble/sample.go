package assemble

import (
	"context"

	"tenant/internal/memory/episodic"
	"tenant/internal/memory/semantic"
)

func MemorySample(ctx context.Context, facts *semantic.Store, episodes *episodic.Store, agentID string) int {
	var fs []*semantic.Fact
	var es []*episodic.Episode
	if facts != nil {
		fs, _ = facts.List(ctx, semantic.ListFilter{AgentIDs: []string{agentID}, Limit: defaultFactK})
	}
	if episodes != nil {
		es, _ = episodes.List(ctx, episodic.ListFilter{AgentIDs: []string{agentID}, Limit: defaultEpisodeK})
	}
	return len(buildActiveBlock(fs, es, ""))
}
