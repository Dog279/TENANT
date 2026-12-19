package fleet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"tenant/internal/fleet/shadow"
	"tenant/internal/mcp"
)

const (
	methodMemoryList  = "fleet/memory/list"
	methodMemoryPut   = "fleet/memory/put"
	methodMemoryGet   = "fleet/memory/get"
	methodMemoryPurge = "fleet/memory/purge"

	codeStale    = -32007
	codeConflict = -32008
	codeNoCopy   = -32009

	memoryChunk        = MaxUpdateChunk
	memoryTransferTime = 10 * time.Minute
	memoryIdle         = 2 * time.Minute
)

const maxMemoryBytes = shadow.MaxSnapshotBytes

var (
	ErrNoMemory  = errors.New("fleet: this machine keeps no copy of its memory (its Tenant does not know how yet)")
	errNotServed = errors.New("fleet: the machine does not serve that method")
)

type memoryCopy struct {
	Key  string `json:"key"`
	Gen  uint64 `json:"gen"`
	Hash string `json:"hash"`
}

func wireCopy(c shadow.Copy) memoryCopy { return memoryCopy{Key: c.KeyID, Gen: c.Gen, Hash: c.Hash} }

func (w memoryCopy) copy() shadow.Copy { return shadow.Copy{KeyID: w.Key, Gen: w.Gen, Hash: w.Hash} }

func (w memoryCopy) valid() bool {
	return len(w.Key) == 32 && lowerHex(w.Key) && len(w.Hash) == 64 && lowerHex(w.Hash) && w.Gen >= 1 && w.Gen <= 1<<63-1
}

func lowerHex(s string) bool {
	for i := 0; i < len(s); i++ {
		if c := s[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

type memoryPut struct {
	memoryCopy
	Size   int64  `json:"size"`
	Offset int64  `json:"offset"`
	Data   []byte `json:"data"`
}

type memoryPutAck struct {
	Received int64 `json:"received"`
}

type memoryGet struct {
	memoryCopy
	Offset int64 `json:"offset"`
}

type memoryPiece struct {
	Size int64  `json:"size"`
	Data []byte `json:"data"`
}

func (m *Manager) memoryLink(id string) (*link, error) {
	return m.live(id, true)
}

func memoryErr(err error) error {
	if errors.Is(err, errNotServed) {
		return fmt.Errorf("%w (%v)", ErrNoMemory, err)
	}
	return err
}

func (m *Manager) MemoryList(ctx context.Context, id string) ([]shadow.Copy, error) {
	l, err := m.memoryLink(id)
	if err != nil {
		return nil, err
	}
	var raw json.RawMessage
	if err := l.request(ctx, requestTime, methodMemoryList, nil, &raw); err != nil {
		return nil, memoryErr(err)
	}
	copies, err := shadow.ParseCopies(raw)
	if err != nil {
		return nil, fmt.Errorf("fleet: machine %s: %w", id, err)
	}
	return copies, nil
}

func (m *Manager) MemoryPut(ctx context.Context, id string, c shadow.Copy, blob []byte) error {
	w := wireCopy(c)
	if !w.valid() || len(blob) == 0 || len(blob) > maxMemoryBytes || shadow.Hash(blob) != c.Hash {
		return errors.New("fleet: not a copy that can be sent: its name, size or hash is wrong")
	}
	l, err := m.memoryLink(id)
	if err != nil {
		return err
	}
	ctx, cancel := withDeadline(ctx, memoryTransferTime)
	defer cancel()
	size := int64(len(blob))
	for off := int64(0); ; {
		end := min(off+memoryChunk, size)
		var ack memoryPutAck
		if err := l.request(ctx, requestTime, methodMemoryPut, memoryPut{memoryCopy: w, Size: size, Offset: off, Data: blob[off:end]}, &ack); err != nil {
			return memoryErr(err)
		}
		if ack.Received != end {
			return fmt.Errorf("fleet: machine %s says it holds %d bytes of the copy, not %d", id, ack.Received, end)
		}
		if end == size {
			return nil
		}
		off = end
	}
}

func (m *Manager) MemoryGet(ctx context.Context, id string, c shadow.Copy) ([]byte, error) {
	w := wireCopy(c)
	if !w.valid() {
		return nil, errors.New("fleet: not the name of a copy")
	}
	l, err := m.memoryLink(id)
	if err != nil {
		return nil, err
	}
	ctx, cancel := withDeadline(ctx, memoryTransferTime)
	defer cancel()
	var blob []byte
	size := int64(-1)
	for size < 0 || int64(len(blob)) < size {
		var raw json.RawMessage
		if err := l.request(ctx, requestTime, methodMemoryGet, memoryGet{memoryCopy: w, Offset: int64(len(blob))}, &raw); err != nil {
			return nil, memoryErr(err)
		}
		piece, err := parseMemoryPiece(raw, size, int64(len(blob)))
		if err != nil {
			return nil, fmt.Errorf("fleet: machine %s, copy %d: %w", id, c.Gen, err)
		}
		size = piece.Size
		blob = append(blob, piece.Data...)
	}
	if shadow.Hash(blob) != c.Hash {
		return nil, fmt.Errorf("fleet: machine %s sent a copy whose bytes do not hash to what it listed", id)
	}
	if key, gen, err := shadow.Peek(blob); err != nil || key != c.KeyID || gen != c.Gen {
		return nil, fmt.Errorf("fleet: machine %s sent a copy that is not the generation it listed", id)
	}
	return blob, nil
}

func parseMemoryPiece(raw []byte, size, have int64) (memoryPiece, error) {
	var p memoryPiece
	if len(raw) > 2*memoryChunk {
		return p, errors.New("the piece is too large")
	}
	if err := decodeStrict(raw, &p); err != nil {
		return memoryPiece{}, fmt.Errorf("the piece cannot be read: %w", err)
	}
	switch {
	case p.Size < 1 || p.Size > maxMemoryBytes:
		return memoryPiece{}, fmt.Errorf("a copy of %d bytes is refused", p.Size)
	case size >= 0 && p.Size != size:
		return memoryPiece{}, errors.New("the copy changed its size while it was sent")
	case len(p.Data) == 0 || len(p.Data) > memoryChunk || have+int64(len(p.Data)) > p.Size:
		return memoryPiece{}, errors.New("a piece is empty, too large, or runs past the end of the copy")
	}
	return p, nil
}

func (m *Manager) MemoryPurge(ctx context.Context, id string, keep shadow.Copy) error {
	w := wireCopy(keep)
	if !w.valid() {
		return errors.New("fleet: not the name of a copy")
	}
	l, err := m.memoryLink(id)
	if err != nil {
		return err
	}
	return memoryErr(l.request(ctx, requestTime, methodMemoryPurge, w, nil))
}

type memoryEnd struct {
	mu  sync.Mutex
	in  *transfer
	out *transfer
}

type transfer struct {
	c     shadow.Copy
	size  int64
	buf   []byte
	timer *time.Timer
}

func (e *memoryEnd) drop(t **transfer) {
	if *t != nil && (*t).timer != nil {
		(*t).timer.Stop()
	}
	*t = nil
}

func (e *memoryEnd) keep(t **transfer) {
	tr := *t
	if tr.timer != nil {
		tr.timer.Stop()
	}
	tr.timer = time.AfterFunc(memoryIdle, func() {
		e.mu.Lock()
		defer e.mu.Unlock()
		if *t == tr {
			*t = nil
		}
	})
}

func (c *Client) memory(method string, params json.RawMessage) (json.RawMessage, error) {
	e, store := &c.mem, c.cfg.Memory
	e.mu.Lock()
	defer e.mu.Unlock()
	switch method {
	case methodMemoryList:
		copies, err := store.List()
		if err != nil {
			return nil, mcp.NewError(codeUnavailable, "fleet: this machine cannot list its copies: "+err.Error())
		}
		if copies == nil {
			copies = []shadow.Copy{}
		}
		return encode(copies)
	case methodMemoryPut:
		return e.put(store, params)
	case methodMemoryGet:
		return e.get(store, params)
	}
	var w memoryCopy
	if err := json.Unmarshal(params, &w); err != nil || !w.valid() {
		return nil, mcp.NewError(mcp.ErrInvalidParams, "fleet: fleet/memory/purge needs the name of a copy")
	}
	if err := store.Purge(w.copy()); err != nil {
		return nil, memoryRefusal(err)
	}
	return emptyObject, nil
}

func memoryRefusal(err error) error {
	code := codeUnavailable
	switch {
	case errors.Is(err, shadow.ErrStale):
		code = codeStale
	case errors.Is(err, shadow.ErrConflict):
		code = codeConflict
	case errors.Is(err, shadow.ErrNoCopy):
		code = codeNoCopy
	}
	return mcp.NewError(code, "fleet: "+err.Error())
}

func (e *memoryEnd) put(store *shadow.ChildStore, params json.RawMessage) (json.RawMessage, error) {
	var p memoryPut
	if err := json.Unmarshal(params, &p); err != nil || !p.valid() || p.Size < 1 || p.Size > maxMemoryBytes ||
		len(p.Data) == 0 || len(p.Data) > memoryChunk || p.Offset < 0 || p.Offset+int64(len(p.Data)) > p.Size {
		return nil, mcp.NewError(mcp.ErrInvalidParams, "fleet: not a valid piece of a copy")
	}
	c := p.copy()
	if p.Offset == 0 {
		e.drop(&e.in)
		e.in = &transfer{c: c, size: p.Size}
	}
	in := e.in
	if in == nil || in.c != c || in.size != p.Size || int64(len(in.buf)) != p.Offset {
		e.drop(&e.in)
		return nil, mcp.NewError(mcp.ErrInvalidParams, "fleet: that piece does not follow the copy being received; start again from 0")
	}
	in.buf = append(in.buf, p.Data...)
	if int64(len(in.buf)) < in.size {
		e.keep(&e.in)
		return encode(memoryPutAck{Received: int64(len(in.buf))})
	}
	blob := in.buf
	e.drop(&e.in)
	if err := store.Put(c, blob); err != nil {
		return nil, memoryRefusal(err)
	}
	return encode(memoryPutAck{Received: int64(len(blob))})
}

func (e *memoryEnd) get(store *shadow.ChildStore, params json.RawMessage) (json.RawMessage, error) {
	var p memoryGet
	if err := json.Unmarshal(params, &p); err != nil || !p.valid() || p.Offset < 0 || p.Offset > maxMemoryBytes {
		return nil, mcp.NewError(mcp.ErrInvalidParams, "fleet: fleet/memory/get needs the name of a copy and an offset")
	}
	c := p.copy()
	if out := e.out; p.Offset == 0 || out == nil || out.c != c {
		e.drop(&e.out)
		blob, err := store.Get(c)
		if err != nil {
			return nil, memoryRefusal(err)
		}
		e.out = &transfer{c: c, size: int64(len(blob)), buf: blob}
	}
	out := e.out
	if p.Offset >= out.size {
		return nil, mcp.NewError(mcp.ErrInvalidParams, "fleet: that offset is past the end of the copy")
	}
	end := min(p.Offset+memoryChunk, out.size)
	raw, err := encode(memoryPiece{Size: out.size, Data: out.buf[p.Offset:end]})
	if end == out.size {
		e.drop(&e.out)
	} else {
		e.keep(&e.out)
	}
	return raw, err
}
