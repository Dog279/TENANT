//go:build windows

package main

import (
	"errors"
	"os/exec"
	"strconv"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func e2eQuiet(cmd *exec.Cmd) {
	hideWindow(cmd)
	cmd.SysProcAttr.CreationFlags |= windows.BELOW_NORMAL_PRIORITY_CLASS
}

func e2eProtected(pid string) error {
	if windows.GetCurrentProcessToken().IsElevated() {
		return nil
	}
	n, err := strconv.ParseUint(pid, 10, 32)
	if err != nil {
		return err
	}
	h, err := windows.OpenProcess(windows.PROCESS_VM_READ, false, uint32(n))
	if err == nil {
		windows.CloseHandle(h)
		return errors.New("it can be opened to read its memory")
	}
	if !errors.Is(err, windows.ERROR_ACCESS_DENIED) && !errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
		return err
	}
	return nil
}

var procGetProcessMemoryInfo = windows.NewLazySystemDLL("psapi.dll").NewProc("GetProcessMemoryInfo")

func selfUsage() (cpu time.Duration, rss int64) {
	var created, exited, kernel, user windows.Filetime
	if windows.GetProcessTimes(windows.CurrentProcess(), &created, &exited, &kernel, &user) == nil {
		ticks := int64(kernel.HighDateTime)<<32 | int64(kernel.LowDateTime)
		ticks += int64(user.HighDateTime)<<32 | int64(user.LowDateTime)
		cpu = time.Duration(ticks) * 100
	}
	var mem struct {
		cb                         uint32
		pageFaultCount             uint32
		peakWorkingSetSize         uintptr
		workingSetSize             uintptr
		quotaPeakPagedPoolUsage    uintptr
		quotaPagedPoolUsage        uintptr
		quotaPeakNonPagedPoolUsage uintptr
		quotaNonPagedPoolUsage     uintptr
		pagefileUsage              uintptr
		peakPagefileUsage          uintptr
	}
	mem.cb = uint32(unsafe.Sizeof(mem))
	if ok, _, _ := procGetProcessMemoryInfo.Call(uintptr(windows.CurrentProcess()), uintptr(unsafe.Pointer(&mem)), uintptr(mem.cb)); ok != 0 {
		rss = int64(mem.workingSetSize)
	}
	return cpu, rss
}
