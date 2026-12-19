// +gobra

package main

const (
	surfaceLocal     = "local"
	surfaceDiscord   = "discord"
	surfaceIMessage  = "imessage"
	surfaceTelegram  = "telegram"
	surfaceCronExec  = "cron-exec"
	surfaceCronShell = "cron-shell"
)

type turnOrigin struct {
	operator bool
	surface  string
	offsite  bool
	script   bool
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

// @ ensures ok == byOperatorHere(o)
// @ decreases
func screenAllowed(o turnOrigin) (ok bool) {
	if !o.operator || o.offsite || o.script {
		return false
	}
	return o.surface == surfaceLocal
}

// @ ensures ok == (!guarded || switchOn)
// @ decreases
func switchAllows(guarded bool, switchOn bool) (ok bool) {
	if !guarded {
		return true
	}
	return switchOn
}
