package sandbox

import (
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

func systemZone() string {
	p := windows.NewLazySystemDLL("icu.dll").NewProc("ucal_getDefaultTimeZone")
	if p.Find() != nil {
		return ""
	}
	buf := make([]uint16, 128)
	var status int32
	n, _, _ := p.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), uintptr(unsafe.Pointer(&status)))
	if status > 0 || int32(n) <= 0 || int(int32(n)) > len(buf) {
		return ""
	}
	return string(utf16.Decode(buf[:int32(n)]))
}
