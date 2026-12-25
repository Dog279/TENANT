package main

import (
	"context"
	"strings"
	"sync"

	"tenant/internal/agent"
	"tenant/internal/logs/catalog"
	"tenant/internal/plugins/osys"
)

const maxSecretRefusals = 512

type secretRefusals struct {
	mu   sync.Mutex
	seen map[string]int
}

func newSecretRefusals() *secretRefusals { return &secretRefusals{seen: map[string]int{}} }

func (s *secretRefusals) attempt(conversation, entry string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := conversation + "\x00" + strings.ToLower(entry)
	if _, known := s.seen[key]; !known && len(s.seen) >= maxSecretRefusals {
		clear(s.seen)
	}
	s.seen[key]++
	return s.seen[key]
}

func (s *secretRefusals) note(ctx context.Context, r osys.SecretRefusal) {
	n := s.attempt(agent.Conversation(ctx), r.Entry)
	_ = catalog.SecretFileRefused.Audit(context.WithoutCancel(ctx), "tool", r.Tool, "path", r.Target, "entry", r.Entry,
		"attempt", n, "asked", clipLog(r.Asked), "agent", agent.Caller(ctx), "actor", "agent", "surface", execSurfaceFrom(ctx))
}
