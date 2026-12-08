//go:build windows

package main

// pyhost_windows.go: finding this machine's Python on Windows (TEN-584). Two
// things differ from Unix.
//
// A Windows with no Python still answers to `python` and `python3`: App
// Installer puts two stand-ins on the PATH (app execution aliases under
// %LOCALAPPDATA%\Microsoft\WindowsApps) that open the Microsoft Store, or,
// given arguments, print where to get Python and exit 9009. They are passed
// over, so a machine without Python gets Tenant's own answer, and a machine
// whose Python is elsewhere gets that Python.
//
// And the python.org installers set up the `py` launcher whether or not they
// put Python on the PATH. It is the last candidate: a Python on the PATH is
// the one this surface's commands run.

import (
	"encoding/binary"
	"strings"
	"unicode/utf16"

	"golang.org/x/sys/windows"
)

// hostPythonCandidates is what os_python runs on the host, first found first.
var hostPythonCandidates = [][]string{{"python3"}, {"python"}, {"py", "-3"}}

// appInstallerFamily starts the package family name of App Installer, whose
// aliases named python are the stand-ins.
const appInstallerFamily = "Microsoft.DesktopAppInstaller_"

// reparseTagAppExecLink is IO_REPARSE_TAG_APPEXECLINK, an app execution alias.
const reparseTagAppExecLink = 0x8000001B

// notPython reports whether path is one of App Installer's stand-ins for
// Python. Nothing is run to find out: the alias itself names the package it
// starts. A path that cannot be read as an alias is taken to be a real
// program.
func notPython(path string) bool {
	buf, err := readReparsePoint(path)
	if err != nil {
		return false
	}
	return strings.HasPrefix(appExecAliasPackage(buf), appInstallerFamily)
}

// readReparsePoint is path's own reparse data, not that of what it points to.
func readReparsePoint(path string) ([]byte, error) {
	p16, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(p16, 0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(h)
	buf := make([]byte, windows.MAXIMUM_REPARSE_DATA_BUFFER_SIZE)
	var n uint32
	if err := windows.DeviceIoControl(h, windows.FSCTL_GET_REPARSE_POINT, nil, 0, &buf[0], uint32(len(buf)), &n, nil); err != nil {
		return nil, err
	}
	return buf[:n], nil
}

// appExecAliasPackage is the package family name an app execution alias
// starts, "" when buf is not such an alias's reparse data. The data is a tag
// (4 bytes), the length of what follows the header (2), 2 reserved, a version
// (4), then NUL-terminated UTF-16 strings, the package family name first.
func appExecAliasPackage(buf []byte) string {
	const header, version = 8, 4
	if len(buf) < header+version || binary.LittleEndian.Uint32(buf) != reparseTagAppExecLink {
		return ""
	}
	end := header + int(binary.LittleEndian.Uint16(buf[4:]))
	if end > len(buf) {
		end = len(buf)
	}
	var name []uint16
	for i := header + version; i+1 < end; i += 2 {
		u := binary.LittleEndian.Uint16(buf[i:])
		if u == 0 {
			break
		}
		name = append(name, u)
	}
	return string(utf16.Decode(name))
}
