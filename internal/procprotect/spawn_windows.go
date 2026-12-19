package procprotect

import (
	"os"
	"os/exec"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	ordinaryToken  windows.Token
	ordinaryThread windows.Token
	ordinarySD     *windows.SECURITY_DESCRIPTOR
)

var hasConsole = func() bool { return len(consoleClients()) > 0 }

const consoleOfItsOwn = windows.CREATE_NEW_CONSOLE | windows.DETACHED_PROCESS | windows.CREATE_NO_WINDOW

func Child(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	a := cmd.SysProcAttr
	if a.CreationFlags&consoleOfItsOwn == 0 && !hasConsole() {
		a.CreationFlags |= windows.CREATE_NO_WINDOW
	}
	if ordinaryToken == 0 {
		return
	}
	relayAlias(cmd)
	sa := &syscall.SecurityAttributes{Length: uint32(unsafe.Sizeof(syscall.SecurityAttributes{})),
		SecurityDescriptor: uintptr(unsafe.Pointer(ordinarySD))}
	if a.Token == 0 {
		a.Token = syscall.Token(ordinaryToken)
	}
	if a.ProcessAttributes == nil {
		a.ProcessAttributes = sa
	}
	if a.ThreadAttributes == nil {
		a.ThreadAttributes = sa
	}
}

const reparseTagAppExecLink = 0x8000001B

func isAppExecAlias(path string) bool {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false
	}
	var d windows.Win32finddata
	h, err := windows.FindFirstFile(p, &d)
	if err != nil {
		return false
	}
	_ = windows.FindClose(h)
	return d.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 && d.Reserved0 == reparseTagAppExecLink
}

func relayAlias(cmd *exec.Cmd) {
	if !isAppExecAlias(cmd.Path) {
		return
	}
	self, err := os.Executable()
	if err != nil {
		return
	}
	var args []string
	if len(cmd.Args) > 1 {
		args = cmd.Args[1:]
	}
	cmd.Args = append([]string{self, relayArg, cmd.Path}, args...)
	cmd.Path = self
}

func Ordinary(f func()) {
	if ordinaryThread == 0 {
		f()
		return
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	var cur windows.Token
	if windows.OpenThreadToken(windows.CurrentThread(), windows.TOKEN_QUERY, true, &cur) == nil {
		cur.Close()
		f()
		return
	}
	if err := windows.SetThreadToken(nil, ordinaryThread); err != nil {
		f()
		return
	}
	defer func() {
		if windows.RevertToSelf() != nil {
			runtime.LockOSThread()
		}
	}()
	f()
}
