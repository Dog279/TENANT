//go:build windows

package main

import (
	"encoding/binary"
	"strings"
	"unicode/utf16"

	"golang.org/x/sys/windows"
)

var hostPythonCandidates = [][]string{{"python3"}, {"python"}, {"py", "-3"}}

const appInstallerFamily = "Microsoft.DesktopAppInstaller_"

const reparseTagAppExecLink = 0x8000001B

func notPython(path string) bool {
	buf, err := readReparsePoint(path)
	if err != nil {
		return false
	}
	return strings.HasPrefix(appExecAliasPackage(buf), appInstallerFamily)
}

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
