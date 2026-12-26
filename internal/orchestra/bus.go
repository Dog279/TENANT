package orchestra

import (
	"fmt"
	"slices"
	"sync"
	"time"
)

type Message struct {
	From    string
	To      string
	Content string
	At      time.Time
}

func (m Message) Broadcast() bool { return m.To == "" }

type Bus struct {
	mu         sync.Mutex
	order      []string
	mailboxes  map[string][]Message
	log        []Message
	logBase    int
	historyCap int
	notify     chan struct{}
	closed     bool
}

func NewBus() *Bus {
	return NewBusWithHistoryCap(DefaultBudgets().BusHistoryCap)
}

func NewBusWithHistoryCap(cap int) *Bus {
	if cap <= 0 {
		cap = DefaultBudgets().BusHistoryCap
	}
	return &Bus{mailboxes: map[string][]Message{}, notify: make(chan struct{}, 1), historyCap: cap}
}

func (b *Bus) SetHistoryCap(n int) {
	if n <= 0 {
		return
	}
	b.mu.Lock()
	b.historyCap = n
	b.mu.Unlock()
}

func (b *Bus) Register(agentID string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.mailboxes[agentID]; ok {
		return
	}
	b.mailboxes[agentID] = nil
	b.order = append(b.order, agentID)
}

func (b *Bus) Unregister(agentID string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.mailboxes[agentID]; !ok {
		return
	}
	delete(b.mailboxes, agentID)
	b.order = slices.DeleteFunc(b.order, func(id string) bool { return id == agentID })
}

func (b *Bus) Members() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]string, len(b.order))
	copy(out, b.order)
	return out
}

func (b *Bus) Send(m Message) error {
	if m.At.IsZero() {
		m.At = time.Now().UTC()
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return fmt.Errorf("orchestra: bus closed")
	}
	if m.Broadcast() {
		for _, id := range b.order {
			if id == m.From {
				continue
			}
			b.mailboxes[id] = appendBounded(b.mailboxes[id], m, b.historyCap)
		}
	} else {
		if _, ok := b.mailboxes[m.To]; !ok {
			return fmt.Errorf("orchestra: no such agent %q", m.To)
		}
		b.mailboxes[m.To] = appendBounded(b.mailboxes[m.To], m, b.historyCap)
	}
	b.log = append(b.log, m)
	if drop := len(b.log) - b.historyCap; drop > 0 {
		copy(b.log, b.log[drop:])
		b.log = b.log[:len(b.log)-drop]
		b.logBase += drop
	}
	select {
	case b.notify <- struct{}{}:
	default:
	}
	return nil
}

func (b *Bus) Inbox(agentID string) []Message {
	b.mu.Lock()
	defer b.mu.Unlock()
	msgs := b.mailboxes[agentID]
	b.mailboxes[agentID] = nil
	return msgs
}

func (b *Bus) PendingWhere(agentID string, keep func(Message) bool) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := 0
	for _, m := range b.mailboxes[agentID] {
		if keep(m) {
			n++
		}
	}
	return n
}

func (b *Bus) Take(agentID string, keep func(Message) bool) []Message {
	b.mu.Lock()
	defer b.mu.Unlock()
	var taken, rest []Message
	for _, m := range b.mailboxes[agentID] {
		if keep(m) {
			taken = append(taken, m)
		} else {
			rest = append(rest, m)
		}
	}
	b.mailboxes[agentID] = rest
	return taken
}

func (b *Bus) Pending(agentID string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.mailboxes[agentID])
}

func (b *Bus) Since(cursor int) ([]Message, int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if cursor < b.logBase {
		cursor = b.logBase
	}
	head := b.logBase + len(b.log)
	if cursor >= head {
		return nil, head
	}
	start := cursor - b.logBase
	out := make([]Message, len(b.log)-start)
	copy(out, b.log[start:])
	return out, head
}

func (b *Bus) Notify() <-chan struct{} { return b.notify }

func (b *Bus) History(agentID string) []Message {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []Message
	for _, m := range b.log {
		if m.From == agentID || m.To == agentID || m.Broadcast() {
			out = append(out, m)
		}
	}
	return out
}

func (b *Bus) Close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	b.closed = true
	close(b.notify)
}

func appendBounded(dst []Message, m Message, cap int) []Message {
	if drop := len(dst) + 1 - cap; drop > 0 {
		dst = dst[:copy(dst, dst[drop:])]
	}
	return append(dst, m)
}
