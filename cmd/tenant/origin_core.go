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

	jobScreen bool
}

/*@
// byOperatorHere is one of the two origins the screen tools serve: a person
// stamped it, it is local, and no relay, job or script is behind it.
ghost
decreases
pure func byOperatorHere(o turnOrigin) bool {
	return o.operator && o.surface == surfaceLocal && !o.offsite && !o.script
}

// byAllowedJob is the other: a turn of a scheduled job that makes changes,
// whose own setting allows the computer, with no script behind it.
ghost
decreases
pure func byAllowedJob(o turnOrigin) bool {
	return o.surface == surfaceCronExec && o.jobScreen && !o.script
}
@*/

// @ ensures ok == (byOperatorHere(o) || byAllowedJob(o))
// @ decreases
func screenAllowed(o turnOrigin) (ok bool) {
	if o.script {
		return false
	}
	if o.surface == surfaceCronExec {
		return o.jobScreen
	}
	return o.operator && !o.offsite && o.surface == surfaceLocal
}

// @ ensures ok == (!guarded || switchOn)
// @ decreases
func switchAllows(guarded bool, switchOn bool) (ok bool) {
	if !guarded {
		return true
	}
	return switchOn
}
