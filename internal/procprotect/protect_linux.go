package procprotect

import (
	"errors"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

func protect() []Control {
	return []Control{
		apply(Control{ID: "linux.dumpable",
			Name:   "memory reads, debugger attach and crash dumps refused (the dumpable flag is off)",
			Leaves: "another program running as the same user can read Tenant's memory and its environment (ptrace, /proc/<pid>/mem, process_vm_readv, /proc/<pid>/environ) wherever kernel.yama.ptrace_scope lets it, and a crash can leave a memory dump",
		}, func() error {
			if err := unix.Prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0); err != nil {
				return err
			}
			if v, err := unix.PrctlRetInt(unix.PR_GET_DUMPABLE, 0, 0, 0, 0); err != nil || v != 0 {
				return errors.Join(errors.New("the dumpable flag did not stay off"), err)
			}
			return nil
		}),
		apply(Control{ID: "linux.core-limit",
			Name:   "no core file (soft core limit 0)",
			Leaves: "nothing while the dumpable flag is off; without it a crash can write Tenant's memory to a core file",
		}, noCoreFile),
	}
}

func reread(id string) (found string, whole bool) {
	switch id {
	case "linux.dumpable":
		v, err := unix.PrctlRetInt(unix.PR_GET_DUMPABLE, 0, 0, 0, 0)
		if err == nil && v != 0 {
			found = "the dumpable flag is on"
		}
		return found, err == nil
	case "linux.core-limit":
		return coreLimitNow()
	}
	return "", false
}

const systemIsOfTheProcess = false

func system() []string {
	b, err := os.ReadFile("/proc/sys/kernel/yama/ptrace_scope")
	if err != nil {
		return []string{"kernel.yama.ptrace_scope: not present (this kernel has no Yama)"}
	}
	return []string{"kernel.yama.ptrace_scope=" + strings.TrimSpace(string(b)) + " (the system's own setting, not what protects Tenant)"}
}
