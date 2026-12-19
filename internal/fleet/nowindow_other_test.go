//go:build !windows

package fleet

import "os/exec"

func noWindow(*exec.Cmd) {}
