package dashboard

import (
	"context"
	"errors"
	"sync"
	"time"

	"tenant/internal/agent"
)

type wsCoordinator struct {
	runner AgentRunner
	broker *agent.Broker

	mu      sync.Mutex
	active  bool
	started time.Time
	owner   *wsConn
	cancel  context.CancelFunc
	id      uint64
	byOp    bool
	query   string
	meta    map[string]any
}

func newWSCoordinator(runner AgentRunner, broker *agent.Broker) *wsCoordinator {
	return &wsCoordinator{runner: runner, broker: broker}
}

func (co *wsCoordinator) startTurn(conn *wsConn, parent context.Context, query string) {
	if co.runner == nil {
		conn.notice("agent unavailable")
		return
	}
	co.mu.Lock()
	if co.active {
		co.mu.Unlock()
		conn.notice("a turn is already running")
		return
	}
	turnCtx, cancel := context.WithCancel(parent)
	co.byOp = conn.signedIn()
	turnCtx = markTurn(turnCtx, !co.byOp)
	co.id++
	turnID := co.id
	co.active = true
	co.query, co.meta = query, nil
	co.started = time.Now()
	co.owner = conn
	co.cancel = cancel
	co.mu.Unlock()

	go func() {
		defer co.finish(turnID, cancel)
		co.runTurn(turnCtx, query, nil)
	}()
}

func (co *wsCoordinator) runTurn(ctx context.Context, query string, meta map[string]any) {
	_, err := co.runner.Turn(ctx, agent.TurnRequest{
		UserQuery: query, RouteSurface: agent.RouteSurfaceDashboard, Meta: meta,
	})
	if err == nil || ctx.Err() != nil {
		return
	}
	ChatTurnFailed.Log(ctx, "err", err)
	msg := "Your agent couldn't answer that message. The Logs page has the reason."
	var pe PlainError
	if errors.As(err, &pe) {
		msg = "Your agent couldn't answer: " + string(pe)
	}
	co.broker.Publish(agent.Event{Kind: agent.EventError, Text: msg})
}

func (co *wsCoordinator) finish(turnID uint64, cancel context.CancelFunc) {
	co.mu.Lock()
	if co.active && co.id == turnID {
		co.active = false
		co.owner = nil
		co.cancel = nil
	}
	co.mu.Unlock()
	cancel()
}

func (co *wsCoordinator) interject(msg string, byOp bool) {
	co.mu.Lock()
	defer co.mu.Unlock()
	if co.runner == nil || !co.active || co.byOp && !byOp {
		return
	}
	co.runner.Interject(msg)
}

func (co *wsCoordinator) stop(conn *wsConn) {
	co.mu.Lock()
	var cancel context.CancelFunc
	if co.active && co.owner == conn {
		cancel = co.cancel
	}
	co.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (co *wsCoordinator) disconnected(conn *wsConn) {
	co.stop(conn)
}

type scriptTurnKey struct{}

func ScriptTurn(ctx context.Context) context.Context {
	return context.WithValue(ctx, scriptTurnKey{}, true)
}

func FromScript(ctx context.Context) bool {
	v, _ := ctx.Value(scriptTurnKey{}).(bool)
	return v
}

func markTurn(ctx context.Context, script bool) context.Context {
	if script {
		return ScriptTurn(ctx)
	}
	return agent.ByOperator(ctx)
}

func (co *wsCoordinator) startBackground(query string, meta map[string]any, script bool) bool {
	co.mu.Lock()
	if co.runner == nil || co.active {
		co.mu.Unlock()
		return false
	}
	turnCtx, cancel := context.WithCancel(context.Background())
	co.byOp = !script
	turnCtx = markTurn(turnCtx, script)
	co.id++
	turnID := co.id
	co.active = true
	co.query, co.meta = query, meta
	co.started = time.Now()
	co.owner = nil
	co.cancel = cancel
	co.mu.Unlock()

	go func() {
		defer co.finish(turnID, cancel)
		co.runTurn(turnCtx, query, meta)
	}()
	return true
}

func (co *wsCoordinator) stopActive() {
	co.mu.Lock()
	cancel := co.cancel
	co.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (co *wsCoordinator) asked(last time.Time) (string, map[string]any) {
	co.mu.Lock()
	defer co.mu.Unlock()
	if !co.active || !last.Before(co.started) {
		return "", nil
	}
	return co.query, co.meta
}

func (co *wsCoordinator) busy() (bool, time.Duration) {
	co.mu.Lock()
	defer co.mu.Unlock()
	if !co.active {
		return false, 0
	}
	return true, time.Since(co.started)
}
