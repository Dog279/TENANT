package main

import (
	"tenant/internal/agent"
	"tenant/internal/dashboard"
	"tenant/internal/memory/archive"
)

type dashChatSessions struct {
	ix *archive.SessionIndex
	ag *agent.Agent
}

func (d dashChatSessions) Sessions() ([]dashboard.ChatSession, error) {
	in, err := d.ix.List(30)
	if err != nil {
		return nil, err
	}
	current := d.ag.SessionID()
	out := make([]dashboard.ChatSession, 0, len(in))
	for _, s := range in {
		out = append(out, dashboard.ChatSession{
			ID: s.ID, Title: s.Title, Used: s.LastUsed, Messages: s.Messages, Tokens: s.Tokens, Current: s.ID == current,
		})
	}
	return out, nil
}

func (d dashChatSessions) Rename(id, title string) error { return d.ix.Rename(id, title) }
