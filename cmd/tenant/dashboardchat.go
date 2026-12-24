package main

import (
	"tenant/internal/agent"
	"tenant/internal/dashboard"
	"tenant/internal/memory/episodic"
)

func dashChat(c *commonFlags, pf *pluginFlags, ag *agent.Agent, mc *modelControl, es *episodic.Store) dashboard.ChatControl {
	return dashboard.ChatControl{Context: ag.ContextReport}
}
