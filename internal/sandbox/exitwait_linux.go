//go:build linux

package sandbox

import "golang.org/x/sys/unix"

// awaitExit blocks until pid, a child of this process, has exited, and leaves
// it unreaped. It reports whether pid is now an exited process that still
// has its id; false means that could not be told, and nothing may be assumed.
func awaitExit(pid int) bool {
	var info unix.Siginfo
	for {
		err := unix.Waitid(unix.P_PID, pid, &info, unix.WEXITED|unix.WNOWAIT, nil)
		if err != unix.EINTR {
			return err == nil
		}
	}
}
