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

// The relay is this program started to start one other program: a program
// installed from the Microsoft Store, which a Tenant that has called Protect
// cannot start itself (relayAlias, spawn_windows.go). Tenant starts the relay
// as it starts any command, so the relay is an ordinary process of the user;
// the relay starts the program the plain way, with the input, output and
// working directory it was given, waits for it, and ends with its exit code.
// To Tenant the relay is the program: its pipes are the program's, and so is
// how it ends.
//
// Windows starts a Store program outside every Job Object its starter is in,
// whether or not those jobs allow a process to leave, and in a job of the
// system's own (2026-12, Windows 11 26300; what the program starts in turn
// stays with it). Left at that, the program would be in none of the jobs
// Tenant ends a command with: not the command's own (internal/sandbox), not
// the one Tenant itself is in (TEN-401), and ending the relay would end the
// relay alone. So the relay holds the program itself. It makes a Job Object
// that kills what is in it when its last handle closes, starts the program
// suspended, and assigns it to that job before it runs any code. The relay
// holds the only handle, and is itself in every job Tenant put it in: Tenant
// ends the relay (a tool server it closes, a Python runner past its timeout,
// Tenant's own exit), and Windows ends the program and everything the program
// started. The same goes for what the program left running when it ended by
// itself: the relay cannot tell a program that was done from one that ended
// because Tenant closed its input, and after the second nothing may be left.
//
// The relay is not in that job: a job that has a process from outside the
// system's job in it cannot take the program ("Access is denied"). So the
// program is not in the job Tenant put the relay in either, and what that
// job caps (memory, processor time, a count of processes: the jobobject
// sandbox, internal/sandbox) would not reach it. The relay gives its own job
// the same caps: the program is held to what Tenant set, counted apart from
// the relay.
//
// A program that cannot be put in the job is not run: the relay ends it
// before it has run any code and says why.
//
// The relay never calls Protect and holds nothing worth reading: it is given
// a program's path and arguments, which any process of the user can read off
// the program itself.

// relayArg is the first argument of the relay; the program and its own
// arguments follow.
const relayArg = "__relay"

// relayFailed is the relay's exit code when the program could not be
// started. What went wrong is on its standard error.
const relayFailed = 127

// relay runs program with args as this process's only work, and exits.
func relay(program string, args []string) {
	// Ctrl-C at a console they share is the program's to answer, as it is
	// when Tenant starts a program directly.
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
		_ = c.Process.Kill() // it has run nothing yet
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

// capFlags are the limits of a job that cap what the processes in it use.
const capFlags = windows.JOB_OBJECT_LIMIT_ACTIVE_PROCESS | windows.JOB_OBJECT_LIMIT_JOB_MEMORY |
	windows.JOB_OBJECT_LIMIT_PROCESS_MEMORY | windows.JOB_OBJECT_LIMIT_PROCESS_TIME

// programJob makes the Job Object the program runs in. It ends everything in
// it when its last handle closes, which the relay never does: the system
// closes it when the relay ends, however it ends. It caps what the job the
// relay itself is in caps.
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

// capsOfOwnJob is what the job this process is in caps, the innermost one
// when they nest, and nothing when it is in none. A job whose caps cannot be
// read is an error: the program is not run uncapped.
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

// assignAndResume puts the process pid, created suspended, in the job and
// lets it run. A process created suspended has one thread; it is found in a
// snapshot because os/exec does not give out its handle.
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
