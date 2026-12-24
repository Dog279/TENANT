package agent_test

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"tenant/internal/agent"
	"tenant/internal/memory/working"
	"tenant/internal/model"
)

type compactorFunc func(context.Context, []working.Message) ([]working.Message, bool, error)

func (f compactorFunc) Compact(ctx context.Context, msgs []working.Message) ([]working.Message, bool, error) {
	return f(ctx, msgs)
}

func withCompactor(c agent.Compactor) func(*agent.Config) {
	return func(cfg *agent.Config) { cfg.Compactor = c }
}

func toSummary(context.Context, []working.Message) ([]working.Message, bool, error) {
	return []working.Message{{Role: "user", Content: "the summary"}}, true, nil
}

func TestCompacts(t *testing.T) {
	without, _, _, _ := buildAgentFull(t, model.Profile{}, nil, dispatchOK("unused"), nil, nil)
	if without.Compacts() {
		t.Error("an agent with no compactor says it compacts")
	}
	if _, _, busy, err := without.CompactNow(context.Background()); busy || err == nil {
		t.Errorf("no compactor: busy %v, err %v", busy, err)
	}
	with, _, _, _ := buildAgentFull(t, model.Profile{}, nil, dispatchOK("unused"), nil, nil, withCompactor(compactorFunc(toSummary)))
	if !with.Compacts() {
		t.Error("an agent with a compactor says it does not compact")
	}
}

func TestCompactNow_RefusedWhileATaskRuns(t *testing.T) {
	a, fake, w, _ := buildAgentFull(t, model.Profile{}, nil, dispatchOK("unused"), nil, nil, withCompactor(compactorFunc(toSummary)))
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
	was := w.Messages()
	if before, after, busy, err := a.CompactNow(context.Background()); !busy || err != nil || before != 0 || after != 0 {
		t.Errorf("during a task: %d, %d, busy %v, err %v", before, after, busy, err)
	}
	if got := w.Messages(); !reflect.DeepEqual(got, was) {
		t.Errorf("the refused compaction changed the conversation: %+v, was %+v", got, was)
	}
	close(release)
	if err := <-ended; err != nil {
		t.Fatal(err)
	}
	if before, after, busy, err := a.CompactNow(context.Background()); before != 2 || after != 1 || busy || err != nil {
		t.Errorf("after the task: %d, %d, busy %v, err %v", before, after, busy, err)
	}
	if got := w.Messages(); len(got) != 1 || got[0].Content != "the summary" {
		t.Errorf("after the compaction: %+v", got)
	}
}

func TestATaskWaitsForACompaction(t *testing.T) {
	compacting, release := make(chan struct{}), make(chan struct{})
	c := compactorFunc(func(ctx context.Context, msgs []working.Message) ([]working.Message, bool, error) {
		close(compacting)
		<-release
		return toSummary(ctx, msgs)
	})
	a, fake, w, _ := buildAgentFull(t, model.Profile{}, nil, dispatchOK("unused"), nil, nil, withCompactor(c))
	w.Append(working.Message{Role: "user", Content: "an old message"})
	prompts := make(chan string, 1)
	fake.GenerateFn = func(_ context.Context, req model.GenerateRequest) (*model.GenerateResponse, error) {
		var b strings.Builder
		for _, m := range req.Messages {
			b.WriteString(m.Content + "\n")
		}
		prompts <- b.String()
		return &model.GenerateResponse{Text: "done"}, nil
	}
	compacted := make(chan error, 1)
	go func() {
		_, _, _, err := a.CompactNow(context.Background())
		compacted <- err
	}()
	<-compacting
	ended := make(chan error, 1)
	go func() {
		_, err := a.Turn(context.Background(), agent.TurnRequest{UserQuery: "a new question"})
		ended <- err
	}()
	select {
	case <-prompts:
		t.Error("the task called the model while a compaction ran")
	case <-time.After(200 * time.Millisecond):
	}
	close(release)
	if err := <-compacted; err != nil {
		t.Fatal(err)
	}
	if err := <-ended; err != nil {
		t.Fatal(err)
	}
	if t.Failed() {
		return
	}
	got := <-prompts
	if !strings.Contains(got, "the summary") || !strings.Contains(got, "a new question") || strings.Contains(got, "an old message") {
		t.Errorf("the task's prompt is not the compacted conversation:\n%s", got)
	}
}

func TestCompactNow_EndsWhenItsContextIsCancelled(t *testing.T) {
	compacting := make(chan struct{})
	c := compactorFunc(func(ctx context.Context, msgs []working.Message) ([]working.Message, bool, error) {
		close(compacting)
		<-ctx.Done()
		return msgs, false, ctx.Err()
	})
	a, _, w, _ := buildAgentFull(t, model.Profile{}, nil, dispatchOK("unused"), nil, nil, withCompactor(c))
	w.Append(working.Message{Role: "user", Content: "one"})
	w.Append(working.Message{Role: "assistant", Content: "two"})
	was := w.Messages()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	type result struct {
		busy bool
		err  error
	}
	ended := make(chan result, 1)
	go func() {
		_, _, busy, err := a.CompactNow(ctx)
		ended <- result{busy, err}
	}()
	<-compacting
	cancel()
	select {
	case r := <-ended:
		if r.busy || !errors.Is(r.err, context.Canceled) {
			t.Errorf("a cancelled compaction: busy %v, err %v", r.busy, r.err)
		}
	case <-time.After(time.Second):
		t.Fatal("the compaction did not end when its context was cancelled")
	}
	if got := w.Messages(); !reflect.DeepEqual(got, was) {
		t.Errorf("a cancelled compaction changed the conversation: %+v, was %+v", got, was)
	}
	if n, cleared := a.ClearContext(); !cleared || n != 2 {
		t.Errorf("clear after a cancelled compaction: %d, %v", n, cleared)
	}
}
