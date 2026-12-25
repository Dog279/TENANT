//go:build !windows

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

func killChildrenOnExit() {}

func breakAway(*exec.Cmd) {}

func chromeHoldsProfile(dir string) bool {
	owner, err := os.Readlink(filepath.Join(dir, "SingletonLock"))
	if err != nil {
		return !os.IsNotExist(err)
	}
	pid, err := strconv.Atoi(owner[strings.LastIndex(owner, "-")+1:])
	return err != nil || pid <= 0 || syscall.Kill(pid, 0) != syscall.ESRCH
}
