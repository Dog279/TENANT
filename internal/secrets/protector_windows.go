//go:build windows

package secrets

import (
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

type dpapiProtector struct{ machine bool }

func newUserProtector() (Protector, error) {
	id, err := currentIdentity()
	if err != nil {
		return nil, err
	}
	return dpapiProtector{machine: id.machine()}, nil
}

func (p dpapiProtector) Name() string {
	if p.machine {
		return "Windows DPAPI (local machine)"
	}
	return "Windows DPAPI (current user)"
}

func (p dpapiProtector) Protect(plaintext []byte) ([]byte, error) {
	flags := uint32(windows.CRYPTPROTECT_UI_FORBIDDEN)
	if p.machine {
		flags |= windows.CRYPTPROTECT_LOCAL_MACHINE
	}
	return cryptData(plaintext, true, flags)
}

func (dpapiProtector) Unprotect(ciphertext []byte) ([]byte, error) {
	return cryptData(ciphertext, false, windows.CRYPTPROTECT_UI_FORBIDDEN)
}

func cryptData(data []byte, protect bool, flags uint32) ([]byte, error) {
	in := windows.DataBlob{Size: uint32(len(data))}
	if len(data) > 0 {
		in.Data = &data[0]
	}
	var out windows.DataBlob
	var err error
	if protect {
		err = windows.CryptProtectData(&in, nil, nil, 0, nil, flags, &out)
	} else {
		err = windows.CryptUnprotectData(&in, nil, nil, 0, nil, flags, &out)
	}
	runtime.KeepAlive(data)
	if err != nil {
		return nil, err
	}
	if out.Data == nil {
		return []byte{}, nil
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
	theirs := unsafe.Slice(out.Data, out.Size)
	result := make([]byte, out.Size)
	copy(result, theirs)
	clear(theirs)
	return result, nil
}
