package procprotect

import (
	"errors"
	"os"
	"slices"
	"strings"
	"sync"
)

type Control struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	OK        bool   `json:"ok"`
	Reason    string `json:"reason,omitempty"`
	Detail    string `json:"detail,omitempty"`
	Leaves    string `json:"leaves"`
	Note      string `json:"note,omitempty"`
	Undone    bool   `json:"undone,omitempty"`
	AsAtStart bool   `json:"as_at_start,omitempty"`
}

type Report struct {
	Disabled bool      `json:"disabled"`
	Controls []Control `json:"controls"`
	PID      int       `json:"pid,omitempty"`
	System   []string  `json:"system,omitempty"`
}

func (r Report) Missing() []Control {
	var out []Control
	for _, c := range r.Controls {
		if !c.OK {
			out = append(out, c)
		}
	}
	return out
}

func Protect() Report {
	if Disabled {
		return Report{Disabled: true}
	}
	r := Report{Controls: protect()}
	appliedMu.Lock()
	applied = r
	appliedMu.Unlock()
	return r
}

var (
	appliedMu sync.Mutex
	applied   Report
)

const ExclusionPutBack = "this start put the program on the list: it was not on it"

const undone = "it was in force when Tenant started and is not any more: "

func Now() Report {
	appliedMu.Lock()
	r := Report{Disabled: Disabled, Controls: slices.Clone(applied.Controls), PID: os.Getpid()}
	appliedMu.Unlock()
	for i := range r.Controls {
		c := &r.Controls[i]
		if !c.OK {
			continue
		}
		switch found, whole := reread(c.ID); {
		case found != "":
			c.OK, c.Undone, c.Reason = false, true, undone+found
		case !whole:
			c.AsAtStart = true
		}
	}
	if systemIsOfTheProcess {
		r.System = system()
	}
	return r
}

var (
	forcedMu sync.Mutex
	forced   = map[string]string{}
)

func ForceFail(id, reason string) {
	forcedMu.Lock()
	defer forcedMu.Unlock()
	if reason == "" {
		delete(forced, id)
		return
	}
	forced[id] = reason
}

func apply(c Control, do func() error) Control {
	forcedMu.Lock()
	reason, skip := forced[c.ID]
	forcedMu.Unlock()
	if skip {
		c.Reason = reason
		return c
	}
	if err := do(); err != nil {
		c.Reason = err.Error()
		var f *failure
		if errors.As(err, &f) {
			c.Detail = f.detail
		}
		return c
	}
	c.OK = true
	return c
}

type failure struct{ reason, detail string }

func (f *failure) Error() string { return f.reason }

var stillOpen = map[string]string{
	"linux":   "the command line and basic status stay readable to the user's other programs; swap and hibernation are the disk's business",
	"darwin":  "the command line and the environment the process started with stay readable to the user's other programs",
	"windows": "the command line, the program's path and its account details stay readable to the user's other programs; the page file and hibernation are the disk's business",
}

func StillOpen(goos string) string { return stillOpen[goos] }

var notStopped = map[string][]string{
	"windows": {
		"a program of the same user can end Tenant, and can end, wait for and resume each of its threads; ending threads stops work and reads nothing",
		"a program of the same user can read the access list of each of Tenant's threads (READ_CONTROL), which says nothing of their memory or their registers; it could always read Tenant's exit code, times, priority, counters, the paths of its modules and where its memory lies and how it is protected, and the right taskkill /F and Stop-Process -Force need (PROCESS_QUERY_INFORMATION; plain Stop-Process and Python's os.kill ask for more and are still refused) adds which of its pages are resident and shared (the working set), its handles by number, kind and rights, its mitigation policy, and a walk of its threads that gives no more than opening each by id: nothing of its memory's content, no handle out of it, no thread redirected",
		"whoever started Tenant holds a handle to it from before these controls, with full access, for as long as it keeps it (a shell waiting for the command, for one), and a program of the same user can copy that handle out of the starter",
		"the controls refuse a program that starts after Tenant has finished starting; a program already running when Tenant starts (so also one that ends Tenant and waits for it to be started again) can still get in, through the instant before the controls or through the full-access handle the console host holds until Tenant has joined its console again, and what it takes then keeps working; closing that takes Tenant being started already closed, which this version does not do",
		"a program of the same user can make the Windows Error Reporting exclusion fail at start (delete the value and deny writes to the key), so that Tenant asks at a terminal whether to go on without it or, as a hidden serve, refuses to start",
	},
}

func NotStopped(goos string) []string { return notStopped[goos] }

func System() []string { return system() }

func statusLine(what string, out []byte, err error) string {
	line, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
	line = strings.TrimSpace(line)
	if err != nil || line == "" {
		return what + ": could not be read"
	}
	if !strings.Contains(line, what) {
		line = what + ": " + line
	}
	return line
}
