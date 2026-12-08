//go:build darwin

package sandbox

import (
	"syscall"

	"golang.org/x/sys/unix"
)

// awaitExit blocks until pid, a child of this process, has exited, and leaves
// it unreaped. It reports whether pid is now an exited process that still
// has its id; false means that could not be told, and nothing may be assumed.
//
// waitid is no use for this on macOS: it also returns for a process that has
// only stopped, which is why Go's own os package gave it up here
// (golang.org/issue/19314). The kernel's notice of the exit is asked for
// instead. A process that had already exited cannot be watched and answers
// "no such process", which means the same here: nothing but the caller reaps
// pid, and the caller has not yet. (libdispatch reads that answer the same
// way for its process sources.)
func awaitExit(pid int) bool {
	kq, err := unix.Kqueue()
	if err != nil {
		return false
	}
	defer unix.Close(kq)
	watch := []unix.Kevent_t{{
		Ident:  uint64(pid),
		Filter: unix.EVFILT_PROC,
		Flags:  unix.EV_ADD | unix.EV_ONESHOT,
		Fflags: unix.NOTE_EXIT,
	}}
	events := make([]unix.Kevent_t, 1)
	for {
		// Interrupted, the watch is already set; setting it again changes
		// nothing.
		n, err := unix.Kevent(kq, watch, events, nil)
		if err == unix.EINTR || (err == nil && n == 0) {
			continue
		}
		if err != nil {
			return err == unix.ESRCH
		}
		ev := events[0]
		if ev.Flags&unix.EV_ERROR != 0 {
			return syscall.Errno(ev.Data) == syscall.ESRCH
		}
		return ev.Fflags&unix.NOTE_EXIT != 0
	}
}
