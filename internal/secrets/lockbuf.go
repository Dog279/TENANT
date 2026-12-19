package secrets

import (
	"errors"
	"fmt"
	"io"
	"runtime"
	"sync"
	"unsafe"
)

var ErrBufferReleased = errors.New("secrets: locked buffer released")

type LockedBuffer struct {
	mu     sync.Mutex
	addr   uintptr
	size   int
	n      int
	locked bool
	reason string
}

func (b *LockedBuffer) pages() []byte {
	return unsafe.Slice((*byte)(unsafe.Add(nil, b.addr)), b.size)
}

func NewLockedBuffer(src []byte) (*LockedBuffer, error) {
	mem, err := mapPages(max(len(src), 1))
	if err != nil {
		return nil, fmt.Errorf("secrets: locked buffer: %w", err)
	}
	b := &LockedBuffer{addr: uintptr(unsafe.Pointer(unsafe.SliceData(mem))), size: len(mem), n: len(src)}
	b.locked, b.reason = lockPages(mem)
	copy(mem, src)
	clear(src)
	runtime.SetFinalizer(b, func(b *LockedBuffer) { _ = b.Release() })
	return b, nil
}

func (b *LockedBuffer) With(fn func(p []byte) error) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.addr == 0 {
		return ErrBufferReleased
	}
	return fn(b.pages()[:b.n:b.n])
}

func (b *LockedBuffer) Locked() (locked bool, reason string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.locked, b.reason
}

func (b *LockedBuffer) Release() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.addr == 0 {
		return nil
	}
	runtime.SetFinalizer(b, nil)
	mem, locked := b.pages(), b.locked
	b.addr, b.size, b.n, b.locked, b.reason = 0, 0, 0, false, "released"
	clear(mem)
	return freePages(mem, locked)
}

func (*LockedBuffer) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, "[locked buffer]") }

var freePages = unmapPages
