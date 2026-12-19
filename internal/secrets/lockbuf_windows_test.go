package secrets

import (
	"bytes"
	"os"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func init() {
	osLocked = func(addr uintptr) bool { return workingSet(addr)>>22&1 == 1 }
	osWatch = func(mem []byte) func() bool {
		addr, page := addrOf(mem), uintptr(os.Getpagesize())
		size := (uintptr(len(mem)) + page - 1) &^ (page - 1)
		var old uint32
		if err := windows.VirtualProtect(addr, size, windows.PAGE_READONLY, &old); err != nil {
			panic(err)
		}
		return func() bool {
			var region windows.MemoryBasicInformation
			if err := windows.VirtualQuery(addr, &region, unsafe.Sizeof(region)); err != nil {
				panic(err)
			}
			return region.AllocationBase == addr &&
				(region.Protect == windows.PAGE_READONLY || region.State == windows.MEM_RESERVE && region.RegionSize == size)
		}
	}
}

var wsBlock struct{ addr, attributes uintptr }

func workingSet(addr uintptr) uintptr {
	wsBlock.addr, wsBlock.attributes = addr, 0
	if err := windows.QueryWorkingSetEx(windows.CurrentProcess(), uintptr(unsafe.Pointer(&wsBlock)), uint32(unsafe.Sizeof(wsBlock))); err != nil {
		panic(err)
	}
	return wsBlock.attributes
}

func TestLockedBufferWorkingSet(t *testing.T) {
	watchFree(t)
	b, err := NewLockedBuffer([]byte("key"))
	if err != nil {
		t.Fatal(err)
	}
	var addr uintptr
	b.With(func(p []byte) error { addr = addrOf(p); return nil })
	attributes := workingSet(addr)
	t.Logf("QueryWorkingSetEx for the buffer's page: %#x (Valid %d, Locked %d)", attributes, attributes&1, attributes>>22&1)
	if attributes&1 != 1 || attributes>>22&1 != 1 {
		t.Fatalf("want a page that is in the working set and locked; got %#x", attributes)
	}
	if err := b.Release(); err != nil {
		t.Fatal(err)
	}
}

func TestLockedBufferLockRefused(t *testing.T) {
	var minimum, maximum uintptr
	var flags uint32
	windows.GetProcessWorkingSetSizeEx(windows.CurrentProcess(), &minimum, &maximum, &flags)
	if minimum == 0 {
		t.Fatal("no minimum working set size")
	}
	size := int(minimum) * 2
	b, reason := refusedLock(t, bytes.Repeat([]byte("k"), size), "VirtualLock")
	t.Logf("%d bytes against a minimum working set of %d: not locked: %s", size, minimum, reason)
	if err := b.Release(); err != nil {
		t.Fatal(err)
	}
}
