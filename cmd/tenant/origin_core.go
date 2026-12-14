// +gobra

package main

// origin_core.go: who may have the screen tools, and what the exec switches
// of the relay and of scheduled jobs unlock, as a verified core
// (docs/VERIFIED-CORES.md). operatorTurn (plugin_desktop.go) reads what is
// stamped on a turn, the Discord relay's lock and the cron runner read their
// switches, and this file decides (TEN-634).
//
// The file has no imports. The lines that start with "// @", and the text
// between "/*@" and "@*/", are specifications: Go reads them as comments, and
// the Gobra verifier checks them against the code beside them for every input.
// The claims built on these functions are in origin_claims.gobra.

// Exec surfaces: where a process spawn originates. A turn nobody stamped
// counts as local for its exec profile (execSurfaceFrom), and as nobody's for
// the screen tools (screenAllowed).
const (
	surfaceLocal     = "local"      // the terminal app, the dashboard, serve's chat
	surfaceDiscord   = "discord"    // the Discord relay
	surfaceIMessage  = "imessage"   // the iMessage responder
	surfaceTelegram  = "telegram"   // the Telegram relay
	surfaceCronExec  = "cron-exec"  // an exec=true scheduled prompt job
	surfaceCronShell = "cron-shell" // a scheduled shell job
)

// turnOrigin is what a turn's context says about who is behind it.
type turnOrigin struct {
	// operator: the terminal app started it, or the dashboard for a
	// signed-in browser, or a turn of theirs that started this one
	// (agent.ByOperator). Nothing else sets it.
	operator bool
	// surface: the exec surface stamped on the turn, surfaceLocal when none.
	surface string
	// offsite: a relay or a scheduled job stamped its own approver on it.
	offsite bool
	// script: the dashboard took it with the API key and no sign-in.
	script bool
}

/*@
// byOperatorHere is the one origin the screen tools serve: a person stamped
// it, it is local, and no relay, job or script is behind it.
ghost
decreases
pure func byOperatorHere(o turnOrigin) bool {
	return o.operator && o.surface == surfaceLocal && !o.offsite && !o.script
}
@*/

// screenAllowed decides whether a turn may have the screen tools, on this
// machine or a fleet machine's through fleet_call: only one an operator
// stamped, with nothing that says a relay, a scheduled job or a script is
// behind it. A turn nobody stamped is refused, and so is a surface this
// function does not know.
//
// claim: ok exactly when byOperatorHere(o). Checked by Gobra.
//
// @ ensures ok == byOperatorHere(o)
// @ decreases
func screenAllowed(o turnOrigin) (ok bool) {
	if !o.operator || o.offsite || o.script {
		return false
	}
	return o.surface == surfaceLocal
}

// switchAllows decides whether an action may run for a turn from the Discord
// relay or a scheduled job, given what that surface's exec switch says
// (relay.allow_exec, cron.allow_exec). guarded says the action is one the
// switch guards: for the relay, an action in relayExecCategories other than
// Discord's own post and reaction; for a scheduled job, a shell job or a
// prompt job that runs commands.
//
// claim: a guarded action runs only with the switch on, and the switch is
// all it takes. Checked by Gobra.
//
// @ ensures ok == (!guarded || switchOn)
// @ decreases
func switchAllows(guarded bool, switchOn bool) (ok bool) {
	if !guarded {
		return true
	}
	return switchOn
}
