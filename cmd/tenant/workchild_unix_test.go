//go:build !windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
)

func processRuns(pid int) bool {
	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if runtime.GOOS == "linux" {
		return err == nil && !strings.Contains(string(stat), ") Z ")
	}
	return exec.Command("kill", "-0", strconv.Itoa(pid)).Run() == nil
}
