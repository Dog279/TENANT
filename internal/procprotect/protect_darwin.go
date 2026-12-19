package procprotect

import (
	"context"
	"os/exec"
	"time"

	"golang.org/x/sys/unix"
)

func protect() []Control {
	return []Control{
		apply(Control{ID: "darwin.deny-attach",
			Name:   "debugger attach refused (PT_DENY_ATTACH)",
			Note:   "attach denied, not verified",
			Leaves: "a debugger run by the same user can attach to Tenant and read its memory once macOS's own check lets it (by default it asks for an administrator's password)",
		}, unix.PtraceDenyAttach),
		apply(Control{ID: "darwin.core-limit",
			Name:   "no core file (soft core limit 0)",
			Leaves: "a crash can write Tenant's memory to a core file, where core files are turned on",
		}, noCoreFile),
	}
}

func reread(id string) (found string, whole bool) {
	if id == "darwin.core-limit" {
		return coreLimitNow()
	}
	return "", false
}

const systemIsOfTheProcess = false

func system() []string {
	say := func(what, tool string) string {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, tool, "status").Output()
		return statusLine(what, out, err)
	}
	return []string{say("System Integrity Protection", "/usr/bin/csrutil"), say("FileVault", "/usr/bin/fdesetup")}
}
