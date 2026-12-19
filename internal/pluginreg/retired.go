package pluginreg

import "tenant/internal/logs/event"

var _ = retire(NewEvents("crm", "CRM"), func(p *event.Provider) []*event.Def {
	return []*event.Def{
		p.Event(3101, event.Error, "Tool", "crm-tool {subcommand} could not run: {err}", "subcommand", "err").
			Doc("The external crm-tool did not run to completion, so the CRM tool failed. A run that exits with an error is the tool's answer, and is not logged.",
				"The binary is missing or not executable, or it ran past its timeout.",
				"Check --crm-tool-path (or $CRM_TOOL_PATH), and run the tool by hand to see where it hangs."),
	}
})

func retire(e *Events, declare func(*event.Provider) []*event.Def) *Events {
	defs := []*event.Def{e.Started, e.Enabled, e.Disabled, e.StartFailed}
	if declare != nil {
		defs = append(defs, declare(e.Provider)...)
	}
	for _, d := range defs {
		d.Retired()
	}
	return e
}
