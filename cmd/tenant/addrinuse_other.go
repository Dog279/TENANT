//go:build !windows

package main

import (
	"errors"
	"syscall"
)

// addrInUse reports a bind refused because the address is taken.
func addrInUse(err error) bool { return errors.Is(err, syscall.EADDRINUSE) }

// addrRefused reports a bind the system does not allow this account: a port
// under 1024, most often.
func addrRefused(err error) bool { return errors.Is(err, syscall.EACCES) }
