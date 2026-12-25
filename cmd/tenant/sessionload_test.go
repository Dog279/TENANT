package main

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"tenant/internal/agent"
	"tenant/internal/control"
	"tenant/internal/memory/archive"
	"tenant/internal/memory/working"
)

func TestSessionLoadDropsSessionGrants(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	c := &commonFlags{backend: "echo", agent: "main", dataDir: t.TempDir(), cfgDir: t.TempDir()}
	router, err := buildRouter(c, log)
	if err != nil {
		t.Fatal(err)
	}
	st, closeStores, err := openStores(c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(closeStores)
	for _, e := range []archive.Event{{Role: "user", Content: "hello"}, {Role: "assistant", Content: "hi"}} {
		e.Timestamp, e.AgentID, e.SessionID, e.Origin = time.Now(), "main", "sess_earlier", archive.OriginOperator
		if err := st.archive.Append(e); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.archive.Flush(); err != nil {
		t.Fatal(err)
	}

	broker := newApprovalBroker(log)
	answer, asked := control.ApproveSession, 0
	broker.SetAsk(func(context.Context, control.ApprovalRequest) control.ApprovalDecision {
		asked++
		return answer
	})
	ag, err := agent.New(agent.Config{
		AgentID: "main", Router: router, Working: working.New(), Archive: st.archive, Origin: archive.OriginOperator,
		Episodic: st.episodic, Tools: newToolMux(), Dispatcher: newToolMux(), Logger: log, OnSessionLoad: broker.DropSessionGrants,
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx := agent.ByOperator(context.Background())
	if !broker.Confirm(ctx, "os_edit", "edit notes.txt") || !broker.Confirm(ctx, "os_edit", "edit more.txt") || asked != 1 {
		t.Fatalf("the session grant did not take: asked %d times, want 1", asked)
	}
	if got, err := newTurnGate(ag).LoadSession(ctx, "sess_earlier"); err != nil || got.Messages != 2 {
		t.Fatalf("load = %+v, %v", got, err)
	}
	answer = control.DenyOnce
	if broker.Confirm(ctx, "os_edit", "edit again.txt") || asked != 2 {
		t.Errorf("after the load the edit went ahead on the old grant: asked %d times, want 2", asked)
	}
}
