package procprotect

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	processSDDL    = "D:P(A;;GA;;;SY)(A;;GA;;;BA)(A;;0x101401;;;OW)"
	threadSDDL     = "D:P(A;;GA;;;SY)(A;;GA;;;BA)(A;;0x121001;;;OW)"
	threadReadBack = "D:P(A;;0x1fffff;;;SY)(A;;0x1fffff;;;BA)(A;;0x121001;;;OW)"

	ownerProcessRights = 0x101401
	ownerThreadRights  = 0x121001
)

const tokenSDDL = "D:P(A;;GA;;;SY)(A;;GA;;;BA)(A;;0x2000a;;;OW)" // NOSONAR: an access list in SDDL, not a secret

var (
	procNtOpenThread  = windows.NewLazySystemDLL("ntdll.dll").NewProc("NtOpenThread")
	procNtQueryObject = windows.NewLazySystemDLL("ntdll.dll").NewProc("NtQueryObject")
)

const (
	threadNotClosed  = "its access list, read back, is not the restricted one, and does not let its owner change it"
	threadChanged    = "its access list, read again, is not the restricted one"
	threadUnreadable = "its access list cannot be read back"
	threadHidden     = "a thread does not let this process open it at all, so its access list cannot be checked"
	threadsTooMany   = "the process has more threads than a starting Tenant has, so they were not checked one by one"
)

const maxThreads = 512

func grantedAccess(h windows.Handle) (uint32, error) {
	var info [14]uint32
	if st, _, _ := procNtQueryObject.Call(uintptr(h), 0, uintptr(unsafe.Pointer(&info[0])), unsafe.Sizeof(info), 0); st != 0 {
		return 0, fmt.Errorf("NtQueryObject: %w", windows.NTStatus(st))
	}
	return info[1], nil
}

type systemThread struct {
	KernelTime, UserTime, CreateTime int64
	WaitTime                         uint32
	StartAddress                     uintptr
	UniqueProcess, UniqueThread      uintptr
	Priority, BasePriority           int32
	ContextSwitches                  uint32
	ThreadState, WaitReason          uint32
}

func ownThreadIDs() ([]uintptr, error) {
	buf := make([]byte, 1<<20)
	for {
		var n uint32
		err := windows.NtQuerySystemInformation(windows.SystemProcessInformation, unsafe.Pointer(&buf[0]), uint32(len(buf)), &n)
		if err == windows.STATUS_INFO_LENGTH_MISMATCH {
			buf = make([]byte, n+1<<16)
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("NtQuerySystemInformation: %w", err)
		}
		break
	}
	pid := uintptr(windows.GetCurrentProcessId())
	for off := uintptr(0); off < uintptr(len(buf)); {
		p := (*windows.SYSTEM_PROCESS_INFORMATION)(unsafe.Pointer(&buf[off]))
		if p.UniqueProcessID == pid {
			first := off + unsafe.Sizeof(*p)
			if first+uintptr(p.NumberOfThreads)*unsafe.Sizeof(systemThread{}) > uintptr(len(buf)) {
				return nil, errors.New("the system's list of this process's threads is cut short")
			}
			ids := make([]uintptr, p.NumberOfThreads)
			for i, th := range unsafe.Slice((*systemThread)(unsafe.Pointer(&buf[first])), p.NumberOfThreads) {
				if th.UniqueProcess != pid {
					return nil, errors.New("the system's list of this process's threads names another process")
				}
				ids[i] = th.UniqueThread
			}
			return ids, nil
		}
		if p.NextEntryOffset == 0 {
			break
		}
		off += uintptr(p.NextEntryOffset)
	}
	return nil, errors.New("this process is not in the system's list of processes")
}

func openThread(id uintptr) (windows.Handle, windows.NTStatus) {
	var h windows.Handle
	oa := windows.OBJECT_ATTRIBUTES{Length: uint32(unsafe.Sizeof(windows.OBJECT_ATTRIBUTES{}))}
	cid := [2]uintptr{uintptr(windows.GetCurrentProcessId()), id}
	st, _, _ := procNtOpenThread.Call(uintptr(unsafe.Pointer(&h)), windows.MAXIMUM_ALLOWED, uintptr(unsafe.Pointer(&oa)), uintptr(unsafe.Pointer(&cid)))
	return h, windows.NTStatus(st)
}

func checkThreads(set *windows.SECURITY_DESCRIPTOR, limit int) error {
	want, err := windows.SecurityDescriptorFromString(threadReadBack)
	if err != nil {
		return err
	}
	wantACL, _, err := want.DACL()
	if err != nil {
		return err
	}
	list, err := ownThreadIDs()
	if err != nil {
		return err
	}
	if limit > 0 && len(list) > limit {
		return &failure{reason: threadsTooMany, detail: strconv.Itoa(len(list)) + " threads"}
	}
	mismatch := threadChanged
	if set != nil {
		mismatch = threadNotClosed
	}
	var causes, ids []string
	for _, id := range list {
		cause := ""
		h, st := openThread(id)
		switch {
		case st == windows.STATUS_INVALID_CID:
			continue
		case st == windows.STATUS_ACCESS_DENIED:
			cause = threadHidden
		case st != 0:
			cause = "opening it: " + st.Error()
		default:
			cause = checkThread(h, set, wantACL, mismatch)
			windows.CloseHandle(h)
		}
		if cause != "" {
			if !slices.Contains(causes, cause) {
				causes = append(causes, cause)
			}
			ids = append(ids, strconv.FormatUint(uint64(id), 10))
		}
	}
	if len(causes) > 0 {
		slices.Sort(causes)
		return &failure{reason: strings.Join(causes, "; "), detail: "thread ids " + strings.Join(ids, ", ")}
	}
	return nil
}

func checkThread(h windows.Handle, set *windows.SECURITY_DESCRIPTOR, wantACL *windows.ACL, mismatch string) string {
	g, err := grantedAccess(h)
	if err == nil && set != nil && g&windows.WRITE_DAC != 0 {
		err = windows.SetKernelObjectSecurity(h, windows.DACL_SECURITY_INFORMATION, set)
	}
	switch {
	case err != nil:
		return err.Error()
	case g&windows.READ_CONTROL == 0:
		return threadUnreadable
	}
	got, err := windows.GetSecurityInfo(h, windows.SE_KERNEL_OBJECT, windows.DACL_SECURITY_INFORMATION)
	var acl *windows.ACL
	if err == nil {
		acl, _, err = got.DACL()
	}
	switch {
	case err != nil:
		return threadUnreadable
	case !sameACL(acl, wantACL):
		return mismatch
	}
	return ""
}

func sameACL(a, b *windows.ACL) bool {
	if a == nil || b == nil || a.AceCount != b.AceCount {
		return false
	}
	for i := uint32(0); i < uint32(a.AceCount); i++ {
		var x, y *windows.ACCESS_ALLOWED_ACE
		if windows.GetAce(a, i, &x) != nil || windows.GetAce(b, i, &y) != nil {
			return false
		}
		if x.Header != y.Header || x.Mask != y.Mask ||
			!(*windows.SID)(unsafe.Pointer(&x.SidStart)).Equals((*windows.SID)(unsafe.Pointer(&y.SidStart))) {
			return false
		}
	}
	return true
}

var ownToken windows.Token

const leavesThreads = "another program running as the same user can open one of Tenant's threads and redirect it (SetThreadContext, QueueUserAPC), which runs code inside Tenant and so reads its memory"

func protect() []Control {
	if len(os.Args) == 2 && os.Args[1] == anchorArg {
		anchor()
	}
	if len(os.Args) >= 3 && os.Args[1] == relayArg {
		relay(os.Args[2], os.Args[3:])
	}
	sd, err := windows.SecurityDescriptorFromString(processSDDL)
	var threadSD *windows.SECURITY_DESCRIPTOR
	if err == nil {
		threadSD, err = windows.SecurityDescriptorFromString(threadSDDL)
	}
	set := func(do func() error) func() error {
		return func() error {
			if err != nil {
				return err
			}
			return do()
		}
	}
	threads := apply(Control{ID: "windows.thread-dacl",
		Name:   "reading or redirecting a thread refused (every thread's access list, and the default for new ones); the owner can still end, wait for and resume a thread, and read its access list",
		Leaves: leavesThreads,
	}, set(func() error { return restrictThreads(threadSD) }))
	process := apply(Control{ID: "windows.process-dacl",
		Name:   "reading memory, writing a dump and attaching a debugger refused (the process's access list)",
		Leaves: "another program running as the same user can read Tenant's memory (ReadProcessMemory), write a dump of it (Task Manager's \"Create dump file\"), attach a debugger and start a thread in it",
	}, set(func() error {
		return windows.SetKernelObjectSecurity(windows.CurrentProcess(), windows.DACL_SECURITY_INFORMATION, sd)
	}))
	var note string
	console := apply(Control{ID: "windows.console-host",
		Name:   "the console host's handle to this process carries the rights the owner keeps and no more (the console is left and joined again once the access list is set)",
		Leaves: "another program running as the same user can copy the full-access handle the console host (conhost.exe) holds on Tenant, and read Tenant's memory through it",
	}, func() (err error) {
		if !process.OK {
			return errors.New("the process's access list is not the restricted one, so the console host would open the process with everything again")
		}
		note, err = rejoinConsole()
		return err
	})
	console.Note = note
	wasMissing := false
	wer := apply(Control{ID: "windows.wer-exclusion",
		Name:   "no crash dump by Windows Error Reporting (the program is on the user's exclusion list)",
		Leaves: "Windows Error Reporting, which runs as SYSTEM, can write a dump of Tenant's memory when it crashes",
	}, func() error {
		found, _ := reread("windows.wer-exclusion")
		if wasMissing = found != ""; !wasMissing {
			return nil
		}
		return excludeFromErrorReporting()
	})
	if wer.OK && wasMissing {
		wer.Note = ExclusionPutBack
	}
	return []Control{threads, process, console, wer}
}

type tokenDefaultDACL struct{ DefaultDacl *windows.ACL }

func tokenDefaultDACLOf(t windows.Token) (*windows.ACL, error) {
	var n uint32
	_ = windows.GetTokenInformation(t, windows.TokenDefaultDacl, nil, 0, &n)
	if n == 0 {
		return nil, errors.New("the token has no default access list to read")
	}
	buf := make([]byte, n)
	if err := windows.GetTokenInformation(t, windows.TokenDefaultDacl, &buf[0], n, &n); err != nil {
		return nil, err
	}
	return (*tokenDefaultDACL)(unsafe.Pointer(&buf[0])).DefaultDacl, nil
}

func restrictThreads(sd *windows.SECURITY_DESCRIPTOR) error {
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	tokenSD, err := windows.SecurityDescriptorFromString(tokenSDDL)
	if err != nil {
		return err
	}
	if ownToken == 0 {
		if err := windows.OpenProcessToken(windows.CurrentProcess(),
			windows.TOKEN_QUERY|windows.TOKEN_DUPLICATE|windows.TOKEN_ADJUST_DEFAULT|windows.WRITE_DAC, &ownToken); err != nil {
			return fmt.Errorf("OpenProcessToken: %w", err)
		}
	}
	tok := ownToken
	if ordinaryToken == 0 {
		if err := keepOrdinary(tok); err != nil {
			return fmt.Errorf("keeping the ordinary access list for the commands Tenant starts: %w", err)
		}
	}
	def := tokenDefaultDACL{DefaultDacl: dacl}
	if err := windows.SetTokenInformation(tok, windows.TokenDefaultDacl, (*byte)(unsafe.Pointer(&def)), uint32(unsafe.Sizeof(def))); err != nil {
		return fmt.Errorf("SetTokenInformation(TokenDefaultDacl): %w", err)
	}
	if err := windows.SetKernelObjectSecurity(windows.Handle(tok), windows.DACL_SECURITY_INFORMATION, tokenSD); err != nil {
		return fmt.Errorf("the token's own access list: %w", err)
	}

	err = checkThreads(sd, maxThreads)
	var f *failure
	if errors.As(err, &f) && f.reason != threadsTooMany {
		f.reason = "a thread that existed at start could not be given the access list: " + f.reason
	}
	return err
}

func keepOrdinary(tok windows.Token) error {
	acl, err := tokenDefaultDACLOf(tok)
	if err != nil {
		return err
	}
	abs, err := windows.NewSecurityDescriptor()
	if err != nil {
		return err
	}
	if err := abs.SetDACL(acl, true, false); err != nil {
		return err
	}
	sd, err := abs.ToSelfRelative()
	if err != nil {
		return err
	}
	var primary, thread windows.Token
	if err := windows.DuplicateTokenEx(tok, windows.MAXIMUM_ALLOWED, nil, windows.SecurityImpersonation, windows.TokenPrimary, &primary); err != nil {
		return fmt.Errorf("DuplicateTokenEx: %w", err)
	}
	if err := windows.DuplicateTokenEx(tok, windows.MAXIMUM_ALLOWED, nil, windows.SecurityImpersonation, windows.TokenImpersonation, &thread); err != nil {
		primary.Close()
		return fmt.Errorf("DuplicateTokenEx: %w", err)
	}
	ordinarySD, ordinaryToken, ordinaryThread = sd, primary, thread
	return nil
}

func excludeFromErrorReporting() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	name, err := windows.UTF16PtrFromString(filepath.Base(exe))
	if err != nil {
		return err
	}
	add := windows.NewLazySystemDLL("wer.dll").NewProc("WerAddExcludedApplication")
	if err := add.Find(); err != nil {
		return err
	}
	if hr, _, _ := add.Call(uintptr(unsafe.Pointer(name)), 0); int32(hr) < 0 {
		return fmt.Errorf("WerAddExcludedApplication: HRESULT %#x", uint32(hr))
	}
	return nil
}

const werExcluded = `Software\Microsoft\Windows\Windows Error Reporting\ExcludedApplications`

func reread(id string) (found string, whole bool) {
	switch id {
	case "windows.process-dacl":
		sd, err := windows.GetSecurityInfo(windows.CurrentProcess(), windows.SE_KERNEL_OBJECT, windows.DACL_SECURITY_INFORMATION)
		if err != nil {
			return "", false
		}
		if dacl, _, err := sd.DACL(); err != nil || !closedToTheUser(dacl, ownerProcessRights) {
			found = "the process's access list gives the user's other programs more than the rights the owner keeps"
		}
		return found, true
	case "windows.thread-dacl":
		if dacl, err := tokenDefaultDACLOf(ownToken); err == nil && !closedToTheUser(dacl, ownerThreadRights) {
			return "the access list a new thread gets gives the user's other programs more than the rights the owner keeps", true
		}
		var f *failure
		switch err := checkThreads(nil, 0); {
		case err == nil:
			return "", true
		case errors.As(err, &f):
			return "a thread: " + f.reason, true
		}
		return "", false
	case "windows.wer-exclusion":
		exe, err := os.Executable()
		if err != nil {
			return "", false
		}
		k, err := registry.OpenKey(registry.CURRENT_USER, werExcluded, registry.QUERY_VALUE)
		if err == nil {
			defer k.Close()
			if v, _, err := k.GetIntegerValue(filepath.Base(exe)); err == nil && v != 0 {
				return "", true
			}
		}
		return "this program is not on the user's Windows Error Reporting exclusion list", true
	}
	return "", false
}

func closedToTheUser(dacl *windows.ACL, ownerMask uint32) bool {
	if dacl == nil {
		return false
	}
	system, _ := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
	admins, _ := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	owner, _ := windows.CreateWellKnownSid(windows.WinCreatorOwnerRightsSid)
	for i := uint32(0); i < uint32(dacl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if windows.GetAce(dacl, i, &ace) != nil || ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			return false
		}
		switch sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart)); {
		case sid.Equals(system), sid.Equals(admins):
		case sid.Equals(owner) && uint32(ace.Mask)&^ownerMask == 0:
		default:
			return false
		}
	}
	return true
}

const systemIsOfTheProcess = true

func system() []string {
	if windows.GetCurrentProcessToken().IsElevated() {
		return []string{"this process is elevated: other elevated programs and SYSTEM keep full access to it, by design"}
	}
	return []string{"this process is not elevated: the user's other programs, which are not elevated either, are the ones refused"}
}
