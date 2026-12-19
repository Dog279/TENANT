package main

import (
	"sync"
	"time"
)

type evalProgress struct {
	mu        sync.Mutex
	running   bool
	done      int
	total     int
	task      string
	startedAt time.Time
}

func (p *evalProgress) begin() {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.running = true
	p.done, p.total = 0, 0
	p.task = ""
	p.startedAt = time.Now()
}

func (p *evalProgress) step(done, total int, task string) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.done, p.total, p.task = done, total, task
}

func (p *evalProgress) finish() {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.running = false
}

func (p *evalProgress) view() (bool, int, int, string, int) {
	if p == nil {
		return false, 0, 0, "", 0
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	mins := 0
	if p.running {
		mins = int(time.Since(p.startedAt).Minutes())
	}
	return p.running, p.done, p.total, p.task, mins
}
