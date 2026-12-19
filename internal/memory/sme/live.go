package sme

import "sync"

type Live struct {
	mu   sync.RWMutex
	text string
}

func NewLive() *Live { return &Live{} }

func (l *Live) Set(text string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	l.text = text
	l.mu.Unlock()
}

func (l *Live) String() string {
	if l == nil {
		return ""
	}
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.text
}
