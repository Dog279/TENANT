package main

import (
	"tenant/internal/agent"
	"tenant/internal/cmdreg"
	"tenant/internal/dashboard"
	"tenant/internal/memory/episodic"
)

func dashChat(c *commonFlags, pf *pluginFlags, ag *agent.Agent, mc *modelControl, es *episodic.Store) dashboard.ChatControl {
	fb := feedbackControl{es: es, agentID: c.agent}
	cmds := cmdreg.ChatHost{Expand: ag.ExpandText, Whoami: whoami(c, mc), Ack: fb.Ack, Undo: fb.Undo}
	if ag.Compacts() {
		cmds.Compact = ag.CompactNow
	}
	return dashboard.ChatControl{Context: ag.ContextReport, Commands: cmds}
}

func launchModelName(c *commonFlags) string {
	if c.backend == "echo" || c.vllmModel == "" {
		return c.backend
	}
	return c.vllmModel
}

func whoami(c *commonFlags, mc *modelControl) func() (agentID, backend, model string) {
	return func() (string, string, string) {
		for _, p := range mc.ModelList() {
			if p.Active && p.Model != "" {
				return c.agent, c.backend, p.Model
			}
		}
		return c.agent, c.backend, launchModelName(c)
	}
}
