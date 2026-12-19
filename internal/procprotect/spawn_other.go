//go:build !windows

package procprotect

import "os/exec"

func Child(*exec.Cmd) {}

func Ordinary(f func()) { f() }
