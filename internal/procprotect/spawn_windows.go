package procprotect

import (
	"os"
	"os/exec"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Protect makes the restricted access list the default for every object this
// process creates, which is how the Go runtime's threads get it
// (protect_windows.go). The default lands on more than threads, and two of
// those have to be ordinary again:
//
//   - A process Tenant starts would get the restricted list, and its token
//     would carry the restricted default, so it could not open a pipe it had
//     just made: cmd's "a | b", PowerShell and node all failed that way.
//     Child gives it the user's ordinary token and an ordinary access list.
//   - A pipe os/exec makes (os.Pipe) is created with the default list and
//     then opened by name for writing. The restricted list does not let the
//     owner do that, so every os.Pipe failed with "Access is denied" for a
//     user who is not an administrator. Ordinary runs a function on a thread
//     that carries the user's ordinary default.
//
// Both are set by Protect. Until it has run, and in a build that compiles
// the controls out, Child and Ordinary change nothing.
var (
	ordinaryToken  windows.Token                // primary: what a child is started with
	ordinaryThread windows.Token                // impersonation: what Ordinary's thread carries
	ordinarySD     *windows.SECURITY_DESCRIPTOR // the access list the user's objects had before Protect
)

// hasConsole: this process is joined to a console. A variable, so that a test
// can say it is not without leaving the console the tests run on.
var hasConsole = func() bool { return len(consoleClients()) > 0 }

// consoleOfItsOwn are the creation flags by which a caller chooses a child's
// console itself.
const consoleOfItsOwn = windows.CREATE_NEW_CONSOLE | windows.DETACHED_PROCESS | windows.CREATE_NO_WINDOW

// Child prepares cmd to start as an ordinary process of the user: the token
// Tenant itself had before Protect, and an access list given explicitly for
// the process and its first thread. What the caller set already is kept.
//
// It also keeps a Tenant that has no console from putting a window on the
// desktop for every command it starts. Windows gives a console program whose
// parent has no console a new one, with a window that takes the keyboard
// from whatever the operator is doing; a Tenant has no console when it is
// the service, when another program started it detached, and if it left its
// console and could not join it again (console_windows.go). The child is
// then started with CREATE_NO_WINDOW: a console with no window. A Tenant on
// a console starts its commands as before, on that console, hidden or not.
// A program that is not a console program (the browser) ignores the flag.
//
// A program installed from the Microsoft Store is started through a copy of
// this program instead (relayAlias, relay_windows.go): Windows does not start
// one for a process that names a token for it once Protect has run.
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
		SecurityDescriptor: uintptr(unsafe.Pointer(ordinarySD))} // ordinarySD is never freed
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

// reparseTagAppExecLink is IO_REPARSE_TAG_APPEXECLINK, an app execution alias.
const reparseTagAppExecLink = 0x8000001B

// isAppExecAlias reports whether path is an app execution alias: the entry
// under %LOCALAPPDATA%\Microsoft\WindowsApps by which a program installed
// from the Microsoft Store is started by name (python3.exe, winget.exe,
// wt.exe). It is a reparse point with a tag of its own, which the directory
// entry carries, so nothing is opened to find out.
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

// relayAlias turns cmd, when its program is an app execution alias, into a
// start of this program as the relay that starts it (relay_windows.go).
//
// Windows starts such a program by making a token for it out of the one the
// start names. With a token named (CreateProcessAsUser, which is how Child
// gives a command the user's ordinary one) and this process's default access
// list the restricted one, that fails: "The file cannot be accessed by the
// system." Each of the two alone starts it; so does every other way of naming
// the token that was tried (2026-12, Windows 11 26300), and the child's own
// token cannot be put right afterwards, because it is born closed to this
// process. What does start it is a process with the ordinary token that names
// none: the relay, which Child starts as it starts any command.
func relayAlias(cmd *exec.Cmd) {
	if !isAppExecAlias(cmd.Path) {
		return
	}
	self, err := os.Executable()
	if err != nil {
		return // started directly: it fails as it did, and says why
	}
	var args []string
	if len(cmd.Args) > 1 {
		args = cmd.Args[1:]
	}
	cmd.Args = append([]string{self, relayArg, cmd.Path}, args...)
	cmd.Path = self
}

// Ordinary runs f on a thread whose new objects get the user's ordinary
// access list, so that a pipe made in f can be opened. The thread carries a
// copy of Tenant's own token for the length of f: the same user, groups and
// privileges, and only the default access list differs.
//
// The goroutine is locked to its thread for that time. The Go runtime never
// starts a thread from a locked one (it asks a clean thread of its own to),
// so the threads it creates while f runs still get the restricted list.
func Ordinary(f func()) {
	if ordinaryThread == 0 {
		f()
		return
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	var cur windows.Token
	if windows.OpenThreadToken(windows.CurrentThread(), windows.TOKEN_QUERY, true, &cur) == nil {
		cur.Close() // already inside Ordinary: its end must not be this one's
		f()
		return
	}
	if err := windows.SetThreadToken(nil, ordinaryThread); err != nil {
		f() // a pipe made in f will be refused; the caller's error says so
		return
	}
	defer func() {
		if windows.RevertToSelf() != nil {
			// Never hand a thread that still carries the token back to the
			// runtime: locked once more, it ends with this goroutine.
			runtime.LockOSThread()
		}
	}()
	f()
}
