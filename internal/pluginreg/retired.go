package pluginreg

import "tenant/internal/logs/event"

// Catalogs of plugins that are no longer part of Tenant. An event ID is never
// reused, and a log that an older Tenant wrote keeps its explanation in the
// reference, so a removed plugin's events stay declared here, retired.

// The crm plugin ran an external crm-tool program. It was removed; see
// CHANGELOG.md.
var _ = retire(NewEvents("crm", "CRM"), func(p *event.Provider) []*event.Def {
	return []*event.Def{
		p.Event(3101, event.Error, "Tool", "crm-tool {subcommand} could not run: {err}", "subcommand", "err").
			Doc("The external crm-tool did not run to completion, so the CRM tool failed. A run that exits with an error is the tool's answer, and is not logged.",
				"The binary is missing or not executable, or it ran past its timeout.",
				"Check --crm-tool-path (or $CRM_TOOL_PATH), and run the tool by hand to see where it hangs."),
	}
})

// retire marks every event of a removed plugin as no longer written: the
// ones each plugin has, and the plugin's own, which declare builds on the
// plugin's provider.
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
