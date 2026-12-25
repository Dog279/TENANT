package main

import (
	"context"
	"time"

	"tenant/internal/agent"
	"tenant/internal/dashboard"
	"tenant/internal/memory/archive"
)

const chatSizeWait = 2 * time.Second

type dashChatSessions struct {
	ix *archive.SessionIndex
	ag *agent.Agent
}

func (d dashChatSessions) Sessions() ([]dashboard.ChatSession, error) {
	d.ix.SetResultCap(d.ag.ResultBytes())
	in, err := d.ix.List(30)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), chatSizeWait)
	defer cancel()
	size := d.ag.Continuation(ctx)
	current := d.ag.SessionID()
	out := make([]dashboard.ChatSession, 0, len(in))
	for _, s := range in {
		out = append(out, dashboard.ChatSession{
			ID: s.ID, Title: s.Title, Used: s.LastUsed, Messages: s.Messages, Tokens: size(s), Current: s.ID == current,
		})
	}
	return out, nil
}

func (d dashChatSessions) Rename(id, title string) error { return d.ix.Rename(id, title) }
