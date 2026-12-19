//go:build darwin

package sandbox

import (
	"syscall"

	"golang.org/x/sys/unix"
)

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
