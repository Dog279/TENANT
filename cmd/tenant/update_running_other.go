//go:build !windows

package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"

	"tenant/internal/procprotect"
)

func processesOf(exe string) (out []string) {
	want, err := os.Stat(exe)
	if err != nil {
		return nil
	}
	ents, err := os.ReadDir("/proc")
	if err != nil || len(ents) == 0 {
		return processesByPS(want)
	}
	for _, e := range ents {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid == os.Getpid() || !sameFile(want, "/proc/"+e.Name()+"/exe") {
			continue
		}
		args, _ := os.ReadFile("/proc/" + e.Name() + "/cmdline")
		out = append(out, strings.TrimSpace(fmt.Sprintf("pid %d  %s", pid, bytes.ReplaceAll(bytes.TrimRight(args, "\x00"), []byte{0}, []byte{' '}))))
	}
	return out
}

func sameFile(want os.FileInfo, path string) bool {
	fi, err := os.Stat(path)
	return err == nil && os.SameFile(want, fi)
}

func ps(args ...string) string {
	out, _ := procprotect.CombinedOutput(exec.Command("ps", args...))
	return string(out)
}

func processesByPS(want os.FileInfo) (out []string) {
	listing := ps("-axww", "-o", "pid=", "-o", "comm=")
	for _, line := range strings.Split(listing, "\n") {
		num, comm, _ := strings.Cut(strings.TrimSpace(line), " ")
		pid, err := strconv.Atoi(num)
		if err != nil || pid == os.Getpid() {
			continue
		}
		if comm = strings.TrimSpace(comm); !strings.Contains(comm, "/") {
			comm, _ = exec.LookPath(comm)
		}
		if !sameFile(want, comm) {
			continue
		}
		out = append(out, strings.TrimSpace(fmt.Sprintf("pid %d  %s", pid, strings.TrimSpace(ps("-ww", "-o", "args=", "-p", num)))))
	}
	return out
}

func tasksOf(context.Context, string) []string { return nil }
