package dashboard

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"tenant/internal/agent"
)

const (
	notReadStopped   = "Not sent: the task was stopped before your agent read this message: "
	notReadSignedOut = "Not sent: nobody was signed in when the task ended, and your agent had not read this message: "
)

const sameSendWindow = 2 * time.Second

type sendResult int

const (
	sendStarted sendResult = iota
	sendAdded
	sendRepeat
	sendOff
	sendBusy
	sendIdle
	sendNotOperator
	sendFull
	sendStopping
)

func (r sendResult) reason() string {
	switch r {
	case sendOff:
		return "chat is not available on this Tenant"
	case sendIdle:
		return "no task is running"
	case sendNotOperator:
		return "only a signed-in browser can add a message to the task that is running"
	case sendFull:
		return strconv.Itoa(agent.InboxCap) + " messages are already waiting for this task"
	case sendStopping:
		return "the task that is running is being stopped"
	}
	return ""
}

type wsCoordinator struct {
	runner AgentRunner
	broker *agent.Broker
	live   func() bool
	next   func(agent.TurnRequest) agent.TurnRequest

	waitDrawn atomic.Int64

	mu      sync.Mutex
	active  bool
	opening bool
	started time.Time
	running context.Context
	owner   *wsConn
	cancel  context.CancelFunc
	id      uint64
	byOp    bool
	query   string
	meta    map[string]any
	inbox   *agent.Inbox
	carried bool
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
	if co.active || co.opening {
		co.mu.Unlock()
		conn.notice("a turn is already running")
		return
	}
	co.launch(parent, conn, query, nil, conn.signedIn())
	co.mu.Unlock()
}

func (co *wsCoordinator) launch(parent context.Context, owner *wsConn, query string, meta map[string]any, byOp bool) {
	base, cancel := context.WithCancel(parent)
	ctx := markTurn(base, !byOp)
	co.id++
	id := co.id
	co.active, co.started, co.running = true, time.Now(), base
	co.owner, co.cancel, co.byOp = owner, cancel, byOp
	co.query, co.meta = query, meta
	co.inbox, co.carried = &agent.Inbox{}, false
	req := agent.TurnRequest{
		UserQuery: query, RouteSurface: agent.RouteSurfaceDashboard, Meta: meta, Inbox: co.inbox,
	}
	if byOp && co.next != nil {
		req = co.next(req)
	}
	go func() {
		defer func() { co.finish(id, cancel, ctx.Err() != nil) }()
		co.runTurn(ctx, req)
	}()
}

func (co *wsCoordinator) runTurn(ctx context.Context, req agent.TurnRequest) {
	_, err := co.runner.Turn(ctx, req)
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

func (co *wsCoordinator) finish(turnID uint64, cancel context.CancelFunc, stopped bool) {
	why, withheld := co.endTurn(turnID, stopped)
	cancel()
	for _, text := range withheld {
		co.broker.Publish(agent.Event{Kind: agent.EventError, Text: why + text})
	}
}

func (co *wsCoordinator) endTurn(turnID uint64, stopped bool) (why string, withheld []string) {
	co.mu.Lock()
	defer co.mu.Unlock()
	if !co.active || co.id != turnID {
		return "", nil
	}
	left := co.inbox.Waiting()
	co.active, co.running, co.owner, co.cancel, co.inbox = false, nil, nil, nil, nil
	switch {
	case len(left) == 0:
		return "", nil
	case stopped:
		return notReadStopped, left
	case co.byOp && (co.live == nil || !co.live()):
		return notReadSignedOut, left
	}
	co.launch(context.Background(), nil, strings.Join(left, "\n\n"), nil, co.byOp)
	co.carried = true
	return "", nil
}

func (co *wsCoordinator) send(query string, meta map[string]any, byOp, mayAdd bool) sendResult {
	co.mu.Lock()
	defer co.mu.Unlock()
	switch {
	case co.runner == nil:
		return sendOff
	case co.opening:
		return sendBusy
	case !co.active:
		co.launch(context.Background(), nil, query, meta, byOp)
		return sendStarted
	case co.running.Err() == nil && query == co.query && byOp == co.byOp && time.Since(co.started) < sameSendWindow:
		return sendRepeat
	case !mayAdd:
		return sendBusy
	}
	return co.addLocked(query, byOp)
}

func (co *wsCoordinator) interject(msg string, byOp bool) sendResult {
	co.mu.Lock()
	defer co.mu.Unlock()
	switch {
	case co.runner == nil:
		return sendOff
	case !co.active:
		return sendIdle
	}
	return co.addLocked(msg, byOp)
}

func (co *wsCoordinator) addLocked(msg string, byOp bool) sendResult {
	switch {
	case co.byOp && !byOp:
		return sendNotOperator
	case co.running.Err() != nil:
		return sendStopping
	case !co.inbox.Add(msg):
		return sendFull
	}
	return sendAdded
}

func (co *wsCoordinator) waiting() []string {
	co.mu.Lock()
	defer co.mu.Unlock()
	return co.inbox.Waiting()
}

func (co *wsCoordinator) carriedTask() (id uint64, query string) {
	co.mu.Lock()
	defer co.mu.Unlock()
	if !co.active || !co.carried {
		return 0, ""
	}
	return co.id, co.query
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

func (co *wsCoordinator) stopActive() {
	co.mu.Lock()
	cancel := co.cancel
	co.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (co *wsCoordinator) asked(last time.Time) (id uint64, query string, meta map[string]any) {
	co.mu.Lock()
	defer co.mu.Unlock()
	switch {
	case !co.active:
		return 0, "", nil
	case !last.Before(co.started):
		return co.id, "", nil
	}
	return co.id, co.query, co.meta
}

func (co *wsCoordinator) busy() (bool, time.Duration) {
	co.mu.Lock()
	defer co.mu.Unlock()
	if !co.active && !co.opening {
		return false, 0
	}
	return true, time.Since(co.started)
}

func (co *wsCoordinator) hold(cancel context.CancelFunc) bool {
	co.mu.Lock()
	defer co.mu.Unlock()
	if co.active || co.opening {
		return false
	}
	co.opening, co.started, co.cancel = true, time.Now(), cancel
	return true
}

func (co *wsCoordinator) release() {
	co.mu.Lock()
	co.opening, co.cancel = false, nil
	co.mu.Unlock()
}

func (co *wsCoordinator) isOpening() bool {
	co.mu.Lock()
	defer co.mu.Unlock()
	return co.opening
}
