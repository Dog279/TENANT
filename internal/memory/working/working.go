package working

import (
	"sync"
	"time"

	"tenant/internal/model"
)

type Message struct {
	Role       string
	Content    string
	ToolCalls  []model.ToolCall
	ToolCallID string
	ToolError  bool
	Timestamp  time.Time
	Kind       string
	Meta       map[string]any
	Images     []model.Image
}

type Set struct {
	mu       sync.Mutex
	messages []Message
}

func New() *Set { return &Set{} }

func (s *Set) Append(m Message) {
	if m.Timestamp.IsZero() {
		m.Timestamp = time.Now().UTC()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.messages = append(s.messages, m)
}

func (s *Set) Messages() []Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Message, len(s.messages))
	copy(out, s.messages)
	return out
}

func (s *Set) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.messages)
}

func (s *Set) Trim(n int) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if n < 0 {
		n = 0
	}
	if n >= len(s.messages) {
		return 0
	}
	dropped := len(s.messages) - n
	s.messages = s.messages[dropped:]
	return dropped
}

func (s *Set) Replace(msgs []Message) {
	cp := make([]Message, len(msgs))
	copy(cp, msgs)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.messages = cp
}

func (s *Set) Reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.messages = nil
}
