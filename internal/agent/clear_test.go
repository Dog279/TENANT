package agent_test

import (
	"context"
	"sync"
	"testing"

	"tenant/internal/agent"
	"tenant/internal/memory/working"
	"tenant/internal/model"
)

func TestClearContext_RefusedWhileATurnRuns(t *testing.T) {
	a, fake, w, _ := buildAgent(t, model.Profile{}, nil, dispatchOK("unused"))
	started, release := make(chan struct{}), make(chan struct{})
	fake.GenerateFn = func(context.Context, model.GenerateRequest) (*model.GenerateResponse, error) {
		close(started)
		<-release
		return &model.GenerateResponse{Text: "done"}, nil
	}
	ended := make(chan error, 1)
	go func() {
		_, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "hi"})
		ended <- err
	}()
	<-started
	was := a.ConversationID()
	if n, cleared := a.ClearContext(); cleared || n != 0 || a.ClearIdle() {
		t.Error("cleared under a running turn")
	}
	if w.Len() != 1 || a.ConversationID() != was {
		t.Errorf("the refused clear left %d messages, conversation %q (was %q)", w.Len(), a.ConversationID(), was)
	}
	close(release)
	if err := <-ended; err != nil {
		t.Fatal(err)
	}
	if n, cleared := a.ClearContext(); !cleared || n != 2 || w.Len() != 0 {
		t.Errorf("after the turn: cleared %v, %d messages, %d left", cleared, n, w.Len())
	}
}

func TestClearContext_AgainstTurnsStarting(t *testing.T) {
	a, fake, w, _ := buildAgent(t, model.Profile{}, nil, dispatchOK("unused"))
	fake.GenerateFn = func(_ context.Context, req model.GenerateRequest) (*model.GenerateResponse, error) {
		if w.Len() == 0 {
			t.Error("the context was cleared inside a turn")
		}
		return &model.GenerateResponse{Text: "done"}, nil
	}
	var wg sync.WaitGroup
	wg.Go(func() {
		for range 30 {
			if _, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "hi"}); err != nil {
				t.Error(err)
			}
		}
	})
	wg.Go(func() {
		for range 3000 {
			a.ClearContext()
		}
	})
	wg.Wait()
}

type blockedCompactor struct{ started, release chan struct{} }

func (c blockedCompactor) Compact(_ context.Context, msgs []working.Message) ([]working.Message, bool, error) {
	close(c.started)
	<-c.release
	return msgs, true, nil
}

func TestClearContext_RefusedWhileCompacting(t *testing.T) {
	c := blockedCompactor{make(chan struct{}), make(chan struct{})}
	a, _, w, _ := buildAgentFull(t, model.Profile{}, nil, dispatchOK("unused"), nil, nil, func(cfg *agent.Config) { cfg.Compactor = c })
	w.Append(working.Message{Role: "user", Content: "old"})
	ended := make(chan struct{})
	go func() { defer close(ended); _, _, _, _, _ = a.CompactNow(context.Background()) }()
	<-c.started
	if a.ClearIdle() {
		t.Error("cleared while a compaction was about to put the messages back")
	}
	close(c.release)
	<-ended
	if !a.ClearIdle() || w.Len() != 0 {
		t.Error("not cleared after the compaction")
	}
}
