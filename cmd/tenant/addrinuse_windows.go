//go:build windows

package main

import (
	"errors"

	"golang.org/x/sys/windows"
)

// addrInUse reports a bind refused because the address is taken. Winsock's
// code for it is not the syscall package's EADDRINUSE.
func addrInUse(err error) bool { return errors.Is(err, windows.WSAEADDRINUSE) }

// addrRefused reports a bind Windows does not allow: the port is in a range
// it has set aside (Hyper-V and WSL reserve some), which reads as "forbidden
// by its access permissions".
func addrRefused(err error) bool { return errors.Is(err, windows.WSAEACCES) }
