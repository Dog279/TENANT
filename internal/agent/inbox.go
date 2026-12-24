package agent

import (
	"context"
	"strings"
	"sync"
	"time"

	"tenant/internal/memory/archive"
	"tenant/internal/memory/working"
)

const InboxCap = 8

const (
	midTaskKind = archive.KindMidTask
	midTaskLead = "[The user interjected mid-task. Address this now, then resume your " +
		"original task — unless it overrides the task.]\n"
)

type Inbox struct {
	mu    sync.Mutex
	queue []injection
	wake  context.CancelFunc
}

func (b *Inbox) Add(text string) bool {
	text = strings.TrimSpace(text)
	if b == nil || text == "" {
		return false
	}
	b.mu.Lock()
	n := len(b.queue)
	if n > 0 && b.queue[n-1].text == text {
		b.mu.Unlock()
		return true
	}
	if n >= InboxCap {
		b.mu.Unlock()
		return false
	}
	b.queue = append(b.queue, injection{text: text})
	wake := b.wake
	b.mu.Unlock()
	if wake != nil {
		wake()
	}
	return true
}

func (b *Inbox) Waiting() []string {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]string, len(b.queue))
	for i, inj := range b.queue {
		out[i] = inj.text
	}
	return out
}

func (b *Inbox) take() []injection {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	out := b.queue
	b.queue = nil
	return out
}

func (b *Inbox) setWake(c context.CancelFunc) bool {
	if b == nil {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.wake = c
	return len(b.queue) > 0
}

func MidTask(m working.Message) (string, bool) {
	if m.Role != "user" || m.Meta["kind"] != midTaskKind {
		return "", false
	}
	return strings.TrimPrefix(m.Content, midTaskLead), true
}

func (a *Agent) foldInjections(ctx context.Context, box *Inbox, iter int, jt *judgeTurn) {
	injs := box.take()
	if box == nil {
		injs = a.takeInjections()
	}
	for _, inj := range injs {
		ts := time.Now().UTC()
		a.cfg.Working.Append(working.Message{
			Role:      "user",
			Content:   midTaskLead + inj.text,
			Images:    inj.images,
			Timestamp: ts,
			Meta:      map[string]any{"kind": midTaskKind},
		})
		meta := imagesMeta(inj.images)
		if meta == nil {
			meta = map[string]any{}
		}
		meta["kind"] = midTaskKind
		a.archiveEvent(ctx, archive.Event{
			Timestamp: ts, AgentID: a.cfg.AgentID, SessionID: a.SessionID(),
			Role: "user", Content: inj.text, Metadata: meta,
		})
		a.emit(Event{Kind: EventInterject, Iter: iter, Text: inj.text})
		if jt != nil {
			jt.request.WriteString("\n" + inj.text)
		}
	}
}
