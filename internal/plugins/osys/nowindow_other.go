//go:build !windows

package osys

import "os/exec"

func noWindow(*exec.Cmd) {}
