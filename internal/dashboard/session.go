package dashboard

// Server-wide turn coordination (TEN-80). The agent is a SINGLE shared
// instance, so a turn must be serialized across ALL connections — not just
// per-socket as the TEN-78 handler did. wsCoordinator is that one coordinator:
// at most one Turn runs on the agent at any moment, server-wide.
//
// Concurrency model: a single mutex guards the small active-turn state
// (whether a turn is running, its cancel func, the owning connection, and a
// monotonic turn id). The turn body itself runs in its own goroutine and
// streams its events through the broker like before; the coordinator only
// gates entry and tracks the owner so stop/disconnect can cancel the right
// turn.

import (
	"context"
	"errors"
	"sync"
	"time"

	"tenant/internal/agent"
)

// wsCoordinator serializes Turn execution across the whole Server. Only one
// turn is active at a time; the connection that started it is its owner, so
// that connection's "stop" (or its disconnect) cancels it while other clients
// keep streaming the shared event feed.
type wsCoordinator struct {
	runner AgentRunner
	broker *agent.Broker // the chat stream a failed turn is reported on

	mu      sync.Mutex
	active  bool               // a Turn is currently running on the agent
	started time.Time          // when the active turn started (the busy strip's age)
	owner   *wsConn            // the connection that started the active turn
	cancel  context.CancelFunc // cancels the active turn's context
	id      uint64             // monotonic id of the active turn (and counter)
	byOp    bool               // the active turn is the signed-in operator's (markTurn)
}

// newWSCoordinator builds the coordinator over the shared agent runner. The
// runner may be nil (bare health-only server); startTurn handles that by
// declining with a notice rather than calling a nil agent.
func newWSCoordinator(runner AgentRunner, broker *agent.Broker) *wsCoordinator {
	return &wsCoordinator{runner: runner, broker: broker}
}

// startTurn launches a turn on behalf of conn unless one is already running
// anywhere on the server. When a turn is already active, conn gets a "busy"
// notice and no second Turn call is made (the single-active-turn invariant).
//
// The turn runs under a child of conn's connection context (parent) so that
// conn's teardown cancels its own turn; the coordinator additionally holds the
// cancel func so "stop" and an owner disconnect can cancel it explicitly.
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
	co.started = time.Now()
	co.owner = conn
	co.cancel = cancel
	co.mu.Unlock()

	go func() {
		defer co.finish(turnID, cancel)
		co.runTurn(turnCtx, query, nil)
	}()
}

// runTurn drives one chat turn. Turn streams its own events through the
// broker (the server's Observer is broker.Publish), so every client's writer
// pump relays them and the buffered result is dropped. Its error is not: a
// turn-gate rejection or a failure before the loop starts reaches no event at
// all, so a failed turn is logged and posted to the chat, as the TUI does —
// the operator sent that message. The chat says so plainly and the log keeps
// the error, unless it is a PlainError (D21). A turn the operator stopped did
// not fail.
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

// finish clears the active-turn state after a turn goroutine returns. It only
// clears state still owned by turnID so a late finish can't stomp a turn that
// another client started in the meantime.
func (co *wsCoordinator) finish(turnID uint64, cancel context.CancelFunc) {
	co.mu.Lock()
	if co.active && co.id == turnID {
		co.active = false
		co.owner = nil
		co.cancel = nil
	}
	co.mu.Unlock()
	cancel() // release the context's resources regardless
}

// interject forwards a mid-turn message to the shared agent, from any
// client, while a turn runs: one sent when none does is dropped, since the
// agent would hold it for whatever turn starts next. Into the signed-in
// operator's turn only an operator's message goes (byOp, the sender's own
// sign-in as it is now): a script with the API key, or a page left open after
// a sign-out, cannot put words into a turn that has the screen tools
// (TEN-634).
func (co *wsCoordinator) interject(msg string, byOp bool) {
	co.mu.Lock()
	defer co.mu.Unlock()
	if co.runner == nil || !co.active || co.byOp && !byOp {
		return
	}
	co.runner.Interject(msg)
}

// stop cancels the active turn if conn owns it. A stop from a non-owner (a
// client that didn't start the running turn) is ignored so one browser can't
// cancel another's turn.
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

// disconnected is called when conn's handler tears down. If conn owned the
// active turn, that turn is canceled; a non-owner disconnect leaves the
// running turn alone. (conn's own connection context is also canceled by the
// caller, which would cancel its turn too — this makes that intent explicit
// and central, and is a no-op for non-owners.)
func (co *wsCoordinator) disconnected(conn *wsConn) {
	co.stop(conn)
}

type scriptTurnKey struct{}

// ScriptTurn marks ctx as a chat turn whose message came with no sign-in
// session: the API key (Authorization: Bearer) is what a script holds, not a
// person at a browser. A signed-in browser's turn is not marked, on this
// computer or another: until computer use could be worked from a server's
// dashboard, a browser elsewhere was marked too. FromScript reads the mark.
func ScriptTurn(ctx context.Context) context.Context {
	return context.WithValue(ctx, scriptTurnKey{}, true)
}

// FromScript reports whether ctx is a chat turn nobody signed in for. A tool
// that needs a person behind the turn (the screen tools) asks.
func FromScript(ctx context.Context) bool {
	v, _ := ctx.Value(scriptTurnKey{}).(bool)
	return v
}

// markTurn says who is behind a chat turn: a script, with the API key and no
// sign-in, or the operator in a signed-in browser (agent.ByOperator). A turn
// is one or the other; one that is neither would have nobody behind it, and
// a tool that needs a person refuses it (TEN-634).
func markTurn(ctx context.Context, script bool) context.Context {
	if script {
		return ScriptTurn(ctx)
	}
	return agent.ByOperator(ctx)
}

// startBackground launches a turn with NO connection owner — the SSR/SSE path
// (TEN-109), where a stateless POST starts the turn and its events fan out to
// every /events SSE stream via the broker. Returns false if the agent is
// unavailable or a turn is already running. The turn runs under a background
// context (not a request), so it survives the POST returning; stopActive (or a
// natural finish) ends it. Single-active-turn is preserved.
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
	co.started = time.Now()
	co.owner = nil // connection-less
	co.cancel = cancel
	co.mu.Unlock()

	go func() {
		defer co.finish(turnID, cancel)
		co.runTurn(turnCtx, query, meta)
	}()
	return true
}

// stopActive cancels the active turn regardless of owner — the SSR Stop button
// (a local single-operator panel has no cross-client ownership to protect).
func (co *wsCoordinator) stopActive() {
	co.mu.Lock()
	cancel := co.cancel
	co.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// busy reports whether a turn this dashboard started is running, and for how
// long (the status strip, TEN-211).
func (co *wsCoordinator) busy() (bool, time.Duration) {
	co.mu.Lock()
	defer co.mu.Unlock()
	if !co.active {
		return false, 0
	}
	return true, time.Since(co.started)
}
