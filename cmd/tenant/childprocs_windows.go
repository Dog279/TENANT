//go:build windows

package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

//lint:ignore U1000 never read: it names the handle that is left open
var childJob windows.Handle

func killChildrenOnExit() {
	job, err := windows.CreateJobObject(nil, nil)
	if err == nil {
		info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
		info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE | windows.JOB_OBJECT_LIMIT_BREAKAWAY_OK
		if _, err = windows.SetInformationJobObject(job, uint32(windows.JobObjectExtendedLimitInformation),
			uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err == nil {
			err = windows.AssignProcessToJobObject(job, windows.CurrentProcess())
		}
		if err != nil {
			windows.CloseHandle(job)
		} else {
			childJob = job
		}
	}
	if err != nil {
		sysUnavailable.Log(context.Background(), "component", "the child-process job",
			"effect", "a hard kill can leave the web browser running", "err", err)
	}
	sweepChromeProfiles(os.TempDir(), chromeHoldsProfile)
}

func chromeHoldsProfile(dir string) bool {
	err := os.Remove(filepath.Join(dir, "lockfile"))
	return err != nil && !errors.Is(err, os.ErrNotExist)
}

func breakAway(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_BREAKAWAY_FROM_JOB
}
