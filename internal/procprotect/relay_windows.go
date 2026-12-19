package procprotect

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const relayArg = "__relay"

const relayFailed = 127

func relay(program string, args []string) {
	signal.Ignore(os.Interrupt)
	failed := func(err error) {
		fmt.Fprintln(os.Stderr, "tenant: starting "+program+":", err)
		os.Exit(relayFailed)
	}
	job, err := programJob()
	if err != nil {
		failed(err)
	}
	c := exec.Command(program, args...)
	c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
	c.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_SUSPENDED}
	if err := c.Start(); err != nil {
		failed(err)
	}
	if err := assignAndResume(job, uint32(c.Process.Pid)); err != nil {
		_ = c.Process.Kill()
		failed(err)
	}
	err = c.Wait()
	var exited *exec.ExitError
	switch {
	case err == nil:
		os.Exit(0)
	case errors.As(err, &exited):
		os.Exit(exited.ExitCode())
	}
	failed(err)
}

const capFlags = windows.JOB_OBJECT_LIMIT_ACTIVE_PROCESS | windows.JOB_OBJECT_LIMIT_JOB_MEMORY |
	windows.JOB_OBJECT_LIMIT_PROCESS_MEMORY | windows.JOB_OBJECT_LIMIT_PROCESS_TIME

func programJob() (windows.Handle, error) {
	info, err := capsOfOwnJob()
	if err != nil {
		return 0, err
	}
	info.BasicLimitInformation.LimitFlags |= windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, fmt.Errorf("CreateJobObject: %w", err)
	}
	if _, err := windows.SetInformationJobObject(job, uint32(windows.JobObjectExtendedLimitInformation),
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		windows.CloseHandle(job)
		return 0, fmt.Errorf("SetInformationJobObject: %w", err)
	}
	return job, nil
}

func capsOfOwnJob() (caps windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION, err error) {
	var inJob int32
	if r, _, e := windows.NewLazySystemDLL("kernel32.dll").NewProc("IsProcessInJob").Call(
		uintptr(windows.CurrentProcess()), 0, uintptr(unsafe.Pointer(&inJob))); r == 0 {
		return caps, fmt.Errorf("IsProcessInJob: %w", e)
	}
	if inJob == 0 {
		return caps, nil
	}
	var own windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	if err := windows.QueryInformationJobObject(0, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&own)), uint32(unsafe.Sizeof(own)), nil); err != nil {
		return caps, fmt.Errorf("QueryInformationJobObject: %w", err)
	}
	caps.BasicLimitInformation.LimitFlags = own.BasicLimitInformation.LimitFlags & capFlags
	caps.BasicLimitInformation.ActiveProcessLimit = own.BasicLimitInformation.ActiveProcessLimit
	caps.BasicLimitInformation.PerProcessUserTimeLimit = own.BasicLimitInformation.PerProcessUserTimeLimit
	caps.ProcessMemoryLimit = own.ProcessMemoryLimit
	caps.JobMemoryLimit = own.JobMemoryLimit
	return caps, nil
}

func assignAndResume(job windows.Handle, pid uint32) error {
	h, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, pid)
	if err != nil {
		return fmt.Errorf("OpenProcess: %w", err)
	}
	defer windows.CloseHandle(h)
	if err := windows.AssignProcessToJobObject(job, h); err != nil {
		return fmt.Errorf("AssignProcessToJobObject: %w", err)
	}
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return fmt.Errorf("CreateToolhelp32Snapshot: %w", err)
	}
	defer windows.CloseHandle(snap)
	var te windows.ThreadEntry32
	te.Size = uint32(unsafe.Sizeof(te))
	resumed := false
	for err := windows.Thread32First(snap, &te); err == nil; err = windows.Thread32Next(snap, &te) {
		if te.OwnerProcessID != pid {
			continue
		}
		th, err := windows.OpenThread(windows.THREAD_SUSPEND_RESUME, false, te.ThreadID)
		if err != nil {
			return fmt.Errorf("OpenThread: %w", err)
		}
		_, err = windows.ResumeThread(th)
		windows.CloseHandle(th)
		if err != nil {
			return fmt.Errorf("ResumeThread: %w", err)
		}
		resumed = true
	}
	if !resumed {
		return errors.New("the new process has no thread to resume")
	}
	return nil
}
