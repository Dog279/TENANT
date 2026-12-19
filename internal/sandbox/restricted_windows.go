//go:build windows

package sandbox

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"

	"tenant/internal/procprotect"
)

const (
	_ = uint32(0) - (jobLimitProcessTime ^ uint32(windows.JOB_OBJECT_LIMIT_PROCESS_TIME))
	_ = uint32(0) - (jobLimitActiveProcess ^ uint32(windows.JOB_OBJECT_LIMIT_ACTIVE_PROCESS))
	_ = uint32(0) - (jobLimitJobMemory ^ uint32(windows.JOB_OBJECT_LIMIT_JOB_MEMORY))
	_ = uint32(0) - (jobLimitKillOnClose ^ uint32(windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE))
)

type windowsRestricted struct{}

func newJobObjectBackend() Backend { return &windowsRestricted{} }

func (*windowsRestricted) Name() string         { return "jobobject" }
func (*windowsRestricted) Isolation() Isolation { return IsolationProcess }

func (*windowsRestricted) Probe(context.Context) Capabilities {
	return Capabilities{
		Backend:    "jobobject",
		Isolation:  IsolationProcess,
		Filesystem: EnforceNone,
		Network:    EnforceNone,
		Limits:     EnforceFull,
		Env:        EnforceFull,
		Shell:      "powershell",
		Detail: "windows Job Object limits primitive: " +
			"job memory, active-process, CPU-time and kill-on-close are enforced; no filesystem-root or " +
			"network enforcement",
	}
}

func (b *windowsRestricted) Run(ctx context.Context, cmd Command, pol Policy) (Result, error) {
	if pol.Limits.Wall > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, pol.Limits.Wall)
		defer cancel()
	}

	job, err := newLimitedJob(pol.Limits)
	if err != nil {
		return Result{}, err
	}
	defer windows.CloseHandle(job)

	name, args := shellArgs(cmd)
	c := exec.CommandContext(ctx, name, args...)
	if strings.TrimSpace(cmd.Stdin) != "" {
		c.Stdin = strings.NewReader(cmd.Stdin)
	}
	if pol.WorkDir != "" {
		c.Dir = pol.WorkDir
	}
	c.Env = pol.Env.materialize(os.Environ())
	buf := &headTailBuffer{max: pol.Limits.MaxOutputBytes}
	c.Stdout = buf
	c.Stderr = buf

	c.SysProcAttr = procAttr(windows.CREATE_SUSPENDED)

	if err := procprotect.Start(c); err != nil {
		return Result{}, fmt.Errorf("sandbox: start child: %w", err)
	}

	if err := assignAndResume(job, c.Process.Pid); err != nil {
		_ = c.Process.Kill()
		return Result{}, fmt.Errorf("sandbox: assign+resume: %w", err)
	}

	werr := c.Wait()
	res := Result{Output: buf.String(), PID: pidOf(c)}
	var ee *exec.ExitError
	if errors.As(werr, &ee) {
		res.ExitCode = ee.ExitCode()
		res.ExitStatus = ee.Error()
	}
	if ctx.Err() == context.DeadlineExceeded {
		res.TimedOut = true
		if res.ExitCode == 0 {
			res.ExitCode = -1
		}
		return res, nil
	}
	if werr != nil {
		if ee != nil {
			return res, nil
		}
		return res, werr
	}
	return res, nil
}

func newLimitedJob(l Limits) (windows.Handle, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, fmt.Errorf("sandbox: CreateJobObject: %w", err)
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	jl := jobLimitsFrom(l)
	info.BasicLimitInformation.LimitFlags = jl.Flags
	info.BasicLimitInformation.ActiveProcessLimit = jl.ActiveProcessLimit
	info.BasicLimitInformation.PerProcessUserTimeLimit = jl.PerProcessUserTime100ns
	info.JobMemoryLimit = uintptr(jl.JobMemoryLimit)
	if _, err := windows.SetInformationJobObject(
		job,
		uint32(windows.JobObjectExtendedLimitInformation),
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	); err != nil {
		windows.CloseHandle(job)
		return 0, fmt.Errorf("sandbox: SetInformationJobObject: %w", err)
	}
	return job, nil
}

func (b *windowsRestricted) Start(ctx context.Context, argv []string, pol Policy) (*Process, error) {
	h, err := newLimitedJob(pol.Limits)
	if err != nil {
		return nil, err
	}
	job := &jobHandle{h: h}
	c := exec.CommandContext(ctx, argv[0], argv[1:]...)
	if pol.WorkDir != "" {
		c.Dir = pol.WorkDir
	}
	c.Env = pol.Env.materialize(os.Environ())
	c.SysProcAttr = procAttr(windows.CREATE_SUSPENDED)
	p, err := startProcess(c, pol.Stderr, job.assignAndResume, nil,
		func() { job.close(false) })
	if err != nil {
		return nil, err
	}
	p.kill = job.terminate
	return p, nil
}

type jobHandle struct {
	mu   sync.Mutex
	h    windows.Handle
	hold bool
}

func (j *jobHandle) holdAll() {
	j.mu.Lock()
	j.hold = true
	j.mu.Unlock()
}

func (j *jobHandle) assignAndResume(pid int) error { return assignAndResume(j.h, pid) }

func (j *jobHandle) terminate() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.h == 0 {
		return nil
	}
	return windows.TerminateJobObject(j.h, 1)
}

func (j *jobHandle) close(letGo bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.h == 0 {
		return
	}
	if letGo && !j.hold {
		var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
		_, _ = windows.SetInformationJobObject(j.h, uint32(windows.JobObjectExtendedLimitInformation),
			uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)))
	}
	windows.CloseHandle(j.h)
	j.h = 0
}

func init() { registerJobObject(newJobObjectBackend) }

func assignAndResume(job windows.Handle, pid int) error {
	hProc, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		return fmt.Errorf("OpenProcess: %w", err)
	}
	defer windows.CloseHandle(hProc)
	if err := windows.AssignProcessToJobObject(job, hProc); err != nil {
		return fmt.Errorf("AssignProcessToJobObject: %w", err)
	}
	return resumeMainThread(uint32(pid))
}

func resumeMainThread(pid uint32) error {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return fmt.Errorf("CreateToolhelp32Snapshot: %w", err)
	}
	defer windows.CloseHandle(snap)

	var te windows.ThreadEntry32
	te.Size = uint32(unsafe.Sizeof(te))
	for err := windows.Thread32First(snap, &te); err == nil; err = windows.Thread32Next(snap, &te) {
		if te.OwnerProcessID != pid {
			continue
		}
		th, oerr := windows.OpenThread(windows.THREAD_SUSPEND_RESUME, false, te.ThreadID)
		if oerr != nil {
			return fmt.Errorf("OpenThread: %w", oerr)
		}
		_, rerr := windows.ResumeThread(th)
		windows.CloseHandle(th)
		if rerr != nil {
			return fmt.Errorf("ResumeThread: %w", rerr)
		}
		return nil
	}
	return fmt.Errorf("sandbox: main thread for pid %d not found in snapshot", pid)
}
