//go:build linux || darwin

package main

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func e2eQuiet(*exec.Cmd) {}

func e2eProtected(pid string) error {
	if runtime.GOOS != "linux" || os.Geteuid() == 0 {
		return nil
	}
	if _, err := os.ReadFile("/proc/" + pid + "/environ"); !os.IsPermission(err) && !os.IsNotExist(err) {
		return fmt.Errorf("its /proc/%s/environ can be read (%v)", pid, err)
	}
	return nil
}

func selfUsage() (cpu time.Duration, rss int64) {
	var ru syscall.Rusage
	if syscall.Getrusage(syscall.RUSAGE_SELF, &ru) == nil {
		cpu = time.Duration(ru.Utime.Nano() + ru.Stime.Nano())
		if runtime.GOOS == "darwin" {
			rss = int64(ru.Maxrss)
		}
	}
	if raw, err := os.ReadFile("/proc/self/statm"); err == nil {
		if f := strings.Fields(string(raw)); len(f) > 1 {
			if pages, err := strconv.ParseInt(f[1], 10, 64); err == nil {
				rss = pages * int64(os.Getpagesize())
			}
		}
	}
	return cpu, rss
}
