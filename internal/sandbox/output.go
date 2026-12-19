package sandbox

import (
	"bytes"
	"strings"
	"sync"
)

type cappedBuffer struct {
	max   int
	onCap func()

	mu        sync.Mutex
	buf       strings.Builder
	total     int64
	truncated bool
}

func (c *cappedBuffer) Total() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.total
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	c.mu.Lock()
	c.total += int64(len(p))
	fire := false
	switch {
	case c.max <= 0:
		c.buf.Write(p)
	default:
		if room := c.max - c.buf.Len(); room > 0 {
			if len(p) > room {
				c.buf.Write(p[:room])
				fire = !c.truncated
				c.truncated = true
			} else {
				c.buf.Write(p)
			}
		} else if len(p) > 0 {
			fire = !c.truncated
			c.truncated = true
		}
	}
	c.mu.Unlock()
	if fire && c.onCap != nil {
		c.onCap()
	}
	return len(p), nil
}

func (c *cappedBuffer) String() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.truncated {
		return c.buf.String() + "\n…[truncated]"
	}
	return c.buf.String()
}

func (c *cappedBuffer) Truncated() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.truncated
}

type headTailBuffer struct {
	max int

	mu       sync.Mutex
	head     []byte
	tail     []byte
	tailPos  int
	tailFull bool
	total    int64
}

func (h *headTailBuffer) caps() (headCap, tailCap int) {
	headCap = h.max / 3
	return headCap, h.max - headCap
}

func (h *headTailBuffer) Write(p []byte) (int, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := len(p)
	h.total += int64(n)
	if h.max <= 0 {
		h.head = append(h.head, p...)
		return n, nil
	}
	headCap, tailCap := h.caps()
	if room := headCap - len(h.head); room > 0 {
		take := min(room, len(p))
		h.head = append(h.head, p[:take]...)
		p = p[take:]
	}
	if len(p) == 0 || tailCap == 0 {
		return n, nil
	}
	if h.tail == nil {
		h.tail = make([]byte, tailCap)
	}
	if len(p) >= tailCap {
		copy(h.tail, p[len(p)-tailCap:])
		h.tailPos, h.tailFull = 0, true
		return n, nil
	}
	first := copy(h.tail[h.tailPos:], p)
	if first < len(p) {
		copy(h.tail, p[first:])
		h.tailFull = true
	}
	h.tailPos = (h.tailPos + len(p)) % tailCap
	if h.tailPos == 0 {
		h.tailFull = true
	}
	return n, nil
}

func (h *headTailBuffer) tailBytes() []byte {
	if h.tail == nil {
		return nil
	}
	if !h.tailFull {
		return h.tail[:h.tailPos]
	}
	out := make([]byte, 0, len(h.tail))
	out = append(out, h.tail[h.tailPos:]...)
	return append(out, h.tail[:h.tailPos]...)
}

func (h *headTailBuffer) String() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.max <= 0 || h.total <= int64(h.max) {
		return string(h.head) + string(h.tailBytes())
	}
	return string(h.head) + "\n…[truncated]…\n" + string(h.tailBytes())
}

func (h *headTailBuffer) Truncated() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.max > 0 && h.total > int64(h.max)
}

type refusalWitness struct {
	mu   sync.Mutex
	line []byte

	erofs, enoent, limit, netCut, notFound bool
	erofsLine, enoentLine                  string
	eacces                                 bool
	guardRefused                           bool
}

const witnessLineCap = 16 << 10

func (w *refusalWitness) Write(p []byte) (int, error) {
	n := len(p)
	w.mu.Lock()
	defer w.mu.Unlock()
	for len(p) > 0 {
		i := bytes.IndexByte(p, '\n')
		if i < 0 {
			w.take(p)
			break
		}
		w.take(p[:i])
		w.evalLine()
		w.line = w.line[:0]
		p = p[i+1:]
	}
	return n, nil
}

func (w *refusalWitness) take(b []byte) {
	for len(b) > 0 {
		room := witnessLineCap - len(w.line)
		if room <= 0 {
			w.evalLine()
			w.line = w.line[:0]
			room = witnessLineCap
		}
		n := min(room, len(b))
		w.line = append(w.line, b[:n]...)
		b = b[n:]
	}
}

func (w *refusalWitness) flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.evalLine()
	w.line = w.line[:0]
}

func (w *refusalWitness) evalLine() {
	if len(w.line) == 0 {
		return
	}
	orig := string(w.line)
	low := strings.ToLower(orig)
	if !w.erofs && strings.Contains(low, "read-only file system") {
		w.erofs, w.erofsLine = true, orig
	}
	if !w.enoent && strings.Contains(low, "no such file or directory") {
		w.enoent, w.enoentLine = true, orig
	}
	if !w.limit && (strings.Contains(low, "out of memory") || strings.Contains(low, "cannot fork") ||
		strings.Contains(low, "resource temporarily unavailable")) {
		w.limit = true
	}
	if !w.notFound && strings.Contains(low, "not found") {
		w.notFound = true
	}
	if !w.eacces && strings.Contains(low, "permission denied") {
		w.eacces = true
	}
	if !w.guardRefused && strings.HasPrefix(orig, mappedRootRefusal) {
		w.guardRefused = true
	}
	if !w.netCut {
		for _, sig := range netCutSigns {
			if strings.Contains(low, sig) {
				w.netCut = true
				break
			}
		}
	}
}
