package sandbox

import (
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

// systemZone asks the ICU library that ships with Windows (icu.dll, Windows
// 10 1903 and later) for the system's zone by its IANA name. Windows' own
// names ("Pacific Standard Time") mean nothing in a Linux container, and ICU
// holds the table that maps them. "" when the library or the answer is
// missing.
func systemZone() string {
	p := windows.NewLazySystemDLL("icu.dll").NewProc("ucal_getDefaultTimeZone")
	if p.Find() != nil {
		return ""
	}
	buf := make([]uint16, 128)
	var status int32 // UErrorCode: above zero is a failure
	n, _, _ := p.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), uintptr(unsafe.Pointer(&status)))
	if status > 0 || int32(n) <= 0 || int(int32(n)) > len(buf) {
		return ""
	}
	return string(utf16.Decode(buf[:int32(n)]))
}
