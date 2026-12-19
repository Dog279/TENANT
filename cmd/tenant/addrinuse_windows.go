//go:build windows

package main

import (
	"errors"

	"golang.org/x/sys/windows"
)

func addrInUse(err error) bool { return errors.Is(err, windows.WSAEADDRINUSE) }

func addrRefused(err error) bool { return errors.Is(err, windows.WSAEACCES) }
