package fleet

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"tenant/internal/datalock"
	"tenant/internal/fleet/shadow"
	"tenant/internal/httplimits"
	"tenant/internal/mcp"
	"tenant/internal/mcp/transport"
	"tenant/internal/model"
)

const holderFileName = "fleet.holder"

// ManagerConfig is what a master needs to hold its fleet.
type ManagerConfig struct {
	// Store is the master's fleet.json and Identity its certificate.
	Store    *Store
	Identity Identity
	// Addr is the host:port the one fleet port is bound to.
	Addr string
	// Role names this process to another that finds the fleet held: "serve",
	// "tui".
	Role string
	// Refused and Alert are the enroll endpoint's audit (NewEnrollHandler).
	Refused, Alert func(Refusal)
	// Enrolled, when not nil, is told of a machine that has just spent its
	// enrollment code, with the address it came from, before the machine is
	// answered. It reports whether it confirmed the machine there and then
	// (TEN-553); the machine is told, and shows no digits.
	Enrolled func(m Machine, remote string) bool
	// Connected, when not nil, is told the id of each machine whose link is
	// up, once per link, on a goroutine of its own: the master's memory
	// compares its copy with the machine's then (TEN-532).
	Connected func(id string)
	// Removed, when not nil, is told of a machine the operator removed whose
	// child has now dialed: told is true when it was answered "removed" and
	// its record deleted, false when its Tenant is too old to know that
	// answer and it was answered "revoked".
	Removed func(m Machine, told bool)
}

// Holder is the process that holds a fleet's links.
type Holder struct {
	PID     int       `json:"pid"`
	Role    string    `json:"role,omitempty"`
	Address string    `json:"address"`
	Since   time.Time `json:"since"`
}

// HeldError is what StartManager fails with when another process holds the
// fleet. Holder is that process, by its own account; its PID is zero if it
// has not said yet.
type HeldError struct{ Holder Holder }

func (e *HeldError) Error() string {
	h := e.Holder
	if h.PID == 0 {
		return "fleet: another process holds the fleet"
	}
	who := fmt.Sprintf("process %d", h.PID)
	if h.Role != "" {
		who = fmt.Sprintf("tenant %s (process %d)", clip(h.Role), h.PID)
	}
	return fmt.Sprintf("fleet: %s holds the fleet, on %s since %s", who, clip(h.Address), h.Since.Local().Format(time.DateTime))
}

// MachineStatus is a machine of the fleet and the state of its link.
type MachineStatus struct {
	Machine
	Online bool
	// Since is when the machine connected, or when its link ended. Zero for a
	// machine that has not connected since this master started.
	Since time.Time
	// Link is the link version the machine said it speaks; zero when offline.
	Link     int
	Remote   string // the address it connected from
	InFlight int    // tool calls in flight
	// LastError is why its last link ended or was not made.
	LastError string
	// Arch is the architecture the machine said it runs on in its hello:
	// amd64 or arm64, "" when it did not say (an older child) or is offline.
	Arch string
	// Update is what the machine said about its last update in its hello;
	// nil when it said nothing or is offline. Its word, like Reported.
	Update *UpdateReport
}

// Manager is the master's end of the fleet: the one fleet port, with the
// enroll endpoint and the link endpoint, and one session per connected
// child. One process holds a fleet at a time: StartManager takes a lock
// beside fleet.json that the operating system drops when the process ends,
// and a second process is told who has it (HeldError).
//
// An idle link costs the master one goroutine, blocked on a read. Everything
// a child sends is checked on that goroutine before the session sees it (see
// guard), so no child can make the master start work it has not asked for.
type Manager struct {
	cfg    ManagerConfig
	store  *Store
	tls    *tls.Config
	holder string // the holder file

	// Replaced by tests, before serve.
	ws           transport.WSConfig
	linkVersion  int
	inFlight     int
	callTime     time.Duration
	helloTime    time.Duration
	headerTime   time.Duration
	addressEvery time.Duration

	ctx     context.Context
	cancel  context.CancelFunc
	srv     *http.Server
	ln      net.Listener
	lock    *datalock.Lock
	sem     chan struct{}  // connections that are not a link yet
	wg      sync.WaitGroup // the manager's goroutines, and one count per link until its transport is closed
	started time.Time

	mu       sync.Mutex
	closed   bool
	links    map[string]*link
	greeting map[string]*link // machines with a connection that is not their link yet: nil while it is upgraded, then the link-to-be until its hello is answered
	last     map[string]lastSeen
	held     map[string]hold // machines applying an update: the calls for them wait (awaitUpdate)
	holdFor  time.Duration   // replaced by tests, before serve
}

// UpdateHold is the longest the master keeps calls back for a machine that
// said it is applying an update: the time the machine gives the calls it is
// running, the two starts of the new version, and room for the restarts. By
// then the machine has said how the update went, or it is not coming back
// soon.
const UpdateHold = 7 * time.Minute

// holdPoll is how often a call that is kept back looks again.
const holdPoll = 100 * time.Millisecond

// hold is a machine that said it is applying an update.
type hold struct {
	to    string // the version it was sent
	until time.Time
}

type lastSeen struct {
	at  time.Time // when the last link ended
	err string
}

// StartManager takes the fleet, binds cfg.Addr and serves it until Close.
// It fails with a *HeldError when another process holds the fleet.
func StartManager(cfg ManagerConfig) (*Manager, error) {
	m, err := newManager(cfg)
	if err != nil {
		return nil, err
	}
	if err := m.hold(); err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp", cfg.Addr)
	if err != nil {
		m.release()
		return nil, fmt.Errorf("fleet: listen on %q: %w", cfg.Addr, err)
	}
	m.serve(ln)
	return m, nil
}

func newManager(cfg ManagerConfig) (*Manager, error) {
	tlsCfg, err := MasterTLS(cfg.Identity, cfg.Store)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Manager{
		cfg: cfg, store: cfg.Store, tls: tlsCfg,
		holder:      filepath.Join(filepath.Dir(cfg.Store.path), holderFileName),
		linkVersion: LinkVersion, inFlight: defaultInFlight, callTime: defaultCallTime, helloTime: helloTime,
		headerTime: httplimits.ReadHeaderTimeout, addressEvery: 2 * time.Second,
		ctx: ctx, cancel: cancel,
		sem:   make(chan struct{}, maxPreUpgrade),
		links: map[string]*link{}, greeting: map[string]*link{}, last: map[string]lastSeen{},
		held: map[string]hold{}, holdFor: UpdateHold,
	}, nil
}

// hold takes the fleet for this process, or says who has it.
func (m *Manager) hold() error {
	lock, err := datalock.ExclusiveFile(m.holder + ".lock")
	if errors.Is(err, datalock.ErrBusy) {
		held := &HeldError{}
		if b, err := os.ReadFile(m.holder); err == nil && len(b) <= 4<<10 {
			_ = json.Unmarshal(b, &held.Holder)
		}
		return held
	}
	if err != nil {
		return fmt.Errorf("fleet: take the fleet: %w", err)
	}
	m.lock = lock
	return nil
}

func (m *Manager) release() {
	m.cancel()
	_ = os.Remove(m.holder)
	_ = m.lock.Release()
}

// label is a machine's name for the fleet log, or its id when fleet.json
// cannot say.
func (m *Manager) label(id string) string {
	if mach, err := m.store.Machine(id); err == nil && mach.Name != "" {
		return mach.Name
	}
	return id
}

// serverErrors files the fleet port's HTTP server's own error log (a refused
// TLS handshake, mostly) in the fleet log.
type serverErrors struct{ ctx context.Context }

func (w serverErrors) Write(p []byte) (int, error) {
	ServerError.Log(w.ctx, "err", strings.TrimSpace(string(p)))
	return len(p), nil
}

// serve starts the manager on a listener it now owns.
func (m *Manager) serve(ln net.Listener) {
	m.ln, m.started = ln, time.Now()
	b, _ := json.Marshal(Holder{PID: os.Getpid(), Role: m.cfg.Role, Address: ln.Addr().String(), Since: m.started.UTC().Truncate(time.Second)})
	if err := writePrivate(m.holder, append(b, '\n')); err != nil {
		HolderNotRecorded.Log(m.ctx, "err", err)
	}

	mux := http.NewServeMux()
	mux.Handle(EnrollPath, m.counted(newEnrollHandler(m.store, m.cfg.Refused, m.cfg.Alert, m.cfg.Enrolled)))
	mux.Handle(LinkPath, m.counted(http.HandlerFunc(m.serveLink)))
	m.srv = &http.Server{
		Handler:      mux,
		TLSNextProto: map[string]func(*http.Server, *tls.Conn, http.Handler){}, // no HTTP/2: a link is an HTTP/1.1 upgrade
		ConnState: func(_ net.Conn, s http.ConnState) {
			if s == http.StateHijacked || s == http.StateClosed {
				<-m.sem
			}
		},
	}
	httplimits.Configure(m.srv)
	// Nothing on this port streams, so the whole of a request and the whole
	// of an answer have a time limit too: a connection has headerTime to
	// finish its handshake and its request line and headers, and a refusal
	// that long again to be read. An upgraded connection leaves the server
	// and lives by the transport's deadlines.
	m.srv.ReadHeaderTimeout = m.headerTime
	m.srv.ReadTimeout, m.srv.WriteTimeout, m.srv.IdleTimeout = 3*m.headerTime, 3*m.headerTime, 3*m.headerTime
	m.srv.ErrorLog = log.New(serverErrors{m.ctx}, "", 0) // refused handshakes are worth a line
	// Seeded with the list as it is: every child is sent it when it connects.
	pushed, _ := m.store.Addresses()
	m.wg.Add(3)
	go func() {
		defer m.wg.Done()
		_ = m.srv.Serve(tls.NewListener(limited{ln, m}, m.tls))
	}()
	go func() {
		defer m.wg.Done()
		m.store.Watch(m.ctx, m.sockets, m.onState)
	}()
	go func() {
		defer m.wg.Done()
		tick := time.NewTicker(m.addressEvery)
		defer tick.Stop()
		for {
			select {
			case <-m.ctx.Done():
				return
			case <-tick.C:
			}
			// One stat while fleet.json is unchanged.
			if now, err := m.store.Addresses(); err == nil && !slices.Equal(now, pushed) {
				pushed = now
				m.each(func(l *link) { l.sendAddresses() })
			}
		}
	}()
}

// counted is a handler of the fleet port that Close waits for, from its
// first line to its last. Both handlers write fleet.json: a code is spent, a
// removed machine's record is deleted, what a hello said is recorded. Close
// must not give the fleet up with such a write still to come, into a config
// dir this process no longer holds (TEN-664). A request that arrives once the
// fleet is closing is turned away.
func (m *Manager) counted(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		if m.closed {
			m.mu.Unlock()
			w.Header().Set("Connection", "close")
			http.Error(w, "the fleet is not available", statusUnavailable)
			return
		}
		m.wg.Add(1)
		m.mu.Unlock()
		defer m.wg.Done()
		h.ServeHTTP(w, r)
	})
}

// limited bounds how many connections can be in their handshake or their
// HTTP request at once: a connection is handed to the server only when there
// is a place for it, and the ones behind it wait in the listener's queue. A
// connection gives its place back when it is closed or becomes a link
// (ConnState).
type limited struct {
	net.Listener
	m *Manager
}

func (l limited) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	select {
	case l.m.sem <- struct{}{}:
		return c, nil
	case <-l.m.ctx.Done():
		_ = c.Close()
		return nil, net.ErrClosed
	}
}

// Addr is the address the fleet port is bound to.
func (m *Manager) Addr() net.Addr { return m.ln.Addr() }

// Close ends every link, closes the port and gives the fleet up. Calls in
// flight end with ErrOutcomeUnknown.
func (m *Manager) Close() error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil
	}
	m.closed = true
	m.mu.Unlock()
	m.cancel()
	_ = m.srv.Close()
	m.each(func(l *link) { l.end(errors.New("the master closed the fleet")) })
	m.wg.Wait()
	m.release()
	return nil
}

// each runs fn for every link, at once, and waits.
func (m *Manager) each(fn func(*link)) {
	m.mu.Lock()
	links := make([]*link, 0, len(m.links))
	for _, l := range m.links {
		links = append(links, l)
	}
	m.mu.Unlock()
	var wg sync.WaitGroup
	for _, l := range links {
		wg.Go(func() { fn(l) })
	}
	wg.Wait()
}

// Machines lists every machine of the fleet with the state of its link.
func (m *Manager) Machines() ([]MachineStatus, error) {
	machines, err := m.store.Machines()
	if err != nil {
		return nil, err
	}
	out := make([]MachineStatus, len(machines))
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, mach := range machines {
		seen := m.last[mach.ID]
		out[i] = MachineStatus{Machine: mach, Since: seen.at, LastError: seen.err}
		if l := m.links[mach.ID]; l != nil {
			out[i].Online, out[i].Since, out[i].Link, out[i].Remote, out[i].InFlight = true, l.connected, l.version, l.remote, len(l.slots)
			out[i].Arch, out[i].Update = l.arch, l.update
		}
	}
	return out, nil
}

// live is the link to a machine calls may be made to right now.
func (m *Manager) live(id string, toolCall bool) (*link, error) {
	if err := m.store.Check(id); err != nil {
		return nil, err
	}
	m.mu.Lock()
	l, seen := m.links[id], m.last[id]
	m.mu.Unlock()
	if l != nil && l.sess.Err() != nil {
		l, seen = nil, lastSeen{at: time.Now()} // it is ending this moment
	}
	if l == nil {
		return nil, &OfflineError{Machine: id, Since: seen.at, Started: m.started}
	}
	if toolCall && !speaks(m.linkVersion, l.version) {
		return nil, fmt.Errorf("%w: %s", ErrIncompatible, incompatible("the master", m.linkVersion, l.version))
	}
	return l, nil
}

// Tools asks a machine which tools it serves right now. Names are checked;
// descriptions and schemas are the machine's own text.
func (m *Manager) Tools(ctx context.Context, id string) ([]model.ToolSpec, error) {
	if err := m.awaitUpdate(ctx, id); err != nil {
		return nil, err
	}
	l, err := m.live(id, true)
	if err != nil {
		return nil, err
	}
	var res toolsResult
	if err := l.request(ctx, requestTime, methodToolsList, nil, &res); err != nil {
		return nil, err
	}
	if len(res.Tools) > maxTools {
		return nil, fmt.Errorf("fleet: machine %s lists more than %d tools", id, maxTools)
	}
	seen := map[string]bool{}
	for i := range res.Tools {
		t := &res.Tools[i]
		if !validToolName(t.Name) || seen[t.Name] {
			return nil, fmt.Errorf("fleet: machine %s lists a tool whose name is not valid or is there twice", id)
		}
		seen[t.Name] = true
		t.Description, _ = cut(t.Description, maxToolDesc)
		if len(t.Parameters) == 0 || t.Parameters[0] != '{' {
			t.Parameters = json.RawMessage(`{"type":"object"}`)
		}
	}
	return res.Tools, nil
}

// Call runs one tool on a machine and waits for its result. The call gets an
// id, which the result or the *CallError carries. It fails at once for a
// machine that is offline (*OfflineError), not confirmed, at its limit of
// calls in flight (ErrBusy), or unreadable in fleet.json. A context without
// a deadline gets one of fifteen minutes; when the context ends the machine is
// told to stop. A link that drops mid-call ends it with ErrOutcomeUnknown,
// and nothing is sent again; so does a result that comes while fleet.json
// cannot be read (ErrAnswerUnread). A call for a machine that is applying an
// update is kept back, unsent, until the machine says how the update went
// (awaitUpdate).
func (m *Manager) Call(ctx context.Context, id string, c Call) (Result, error) {
	if err := m.awaitUpdate(ctx, id); err != nil {
		return Result{}, err
	}
	l, err := m.live(id, true)
	if err != nil {
		return Result{}, err
	}
	select {
	case l.slots <- struct{}{}:
	default:
		return Result{}, fmt.Errorf("%w: %d", ErrBusy, cap(l.slots))
	}
	defer func() { <-l.slots }()
	ctx, cancel := withDeadline(ctx, m.callTime)
	defer cancel()

	callID := newCallID()
	l.mu.Lock()
	l.calls[callID] = &call{ctx: ctx, confirm: c.Confirm}
	l.mu.Unlock()
	defer func() {
		l.mu.Lock()
		delete(l.calls, callID)
		l.mu.Unlock()
	}()

	deadline, _ := ctx.Deadline()
	var res callResult
	err = l.request(ctx, 0, methodToolsCall, callParams{CallID: callID, Name: c.Tool, Arguments: c.Arguments,
		TimeoutMS: max(1, time.Until(deadline).Milliseconds())}, &res)
	if err != nil {
		return Result{CallID: callID}, &CallError{Machine: id, CallID: callID, Err: err}
	}
	return res.result(callID), nil
}

// result bounds what a machine sent as a tool result, whatever it promised.
func (r callResult) result(callID string) Result {
	text, clipped := cut(r.Text, maxResultText)
	res := Result{CallID: callID, Text: text, IsError: r.IsError, Clipped: r.Clipped || clipped}
	if _, err := parseDigest(r.Audit, 32); err == nil {
		res.Audit = r.Audit
	}
	return res
}

// Result asks a machine for the result of an earlier call, by its id: the
// way to learn what became of a call that ended with ErrOutcomeUnknown. It
// fails with ErrCallRunning while the call runs, and with ErrCallUnknown
// when the machine never got it or no longer keeps it.
func (m *Manager) Result(ctx context.Context, id, callID string) (Result, error) {
	if !validCallID(callID) {
		return Result{}, ErrCallUnknown
	}
	l, err := m.live(id, true)
	if err != nil {
		return Result{}, err
	}
	var res resultResult
	if err := l.request(ctx, requestTime, methodResult, resultParams{CallID: callID}, &res); err != nil {
		return Result{}, err
	}
	switch res.State {
	case callDone:
		return res.result(callID), nil
	case callRunning:
		return Result{CallID: callID}, ErrCallRunning
	}
	return Result{CallID: callID}, ErrCallUnknown
}

// DesktopState is a machine's switch for computer use, as the machine says.
type DesktopState struct {
	Built bool // the screen tools exist for its operating system
	On    bool
}

// ErrNoDesktopSwitch means the machine's Tenant is older than the switch
// for computer use: it does not know the question.
var ErrNoDesktopSwitch = errors.New("fleet: this machine's Tenant is older than computer use, so it has no switch for it: update the machine first")

// Desktop asks a connected machine how its switch for computer use stands,
// and with set turns it first. The machine saves it in its own child.json;
// its ceiling, which the master cannot lift, still decides what the screen
// may be used for.
func (m *Manager) Desktop(ctx context.Context, id string, set *bool) (DesktopState, error) {
	l, err := m.live(id, false)
	if err != nil {
		return DesktopState{}, err
	}
	var res desktopResult
	if err := l.request(ctx, requestTime, methodDesktop, desktopParams{Set: set}, &res); err != nil {
		var rpc *mcp.Error
		if errors.As(err, &rpc) && rpc.Code == mcp.ErrMethodNotFound {
			return DesktopState{}, ErrNoDesktopSwitch
		}
		return DesktopState{}, err
	}
	return DesktopState(res), nil
}

// Update sends a machine one piece of a new Tenant. It is the one operation
// besides Ping that a machine of any link version is sent.
func (m *Manager) Update(ctx context.Context, id string, u Update) (UpdateAck, error) {
	if err := u.validate(); err != nil {
		return UpdateAck{}, err
	}
	l, err := m.live(id, false)
	if err != nil {
		return UpdateAck{}, err
	}
	var ack UpdateAck
	err = l.request(ctx, requestTime, methodUpdate, u, &ack)
	if errors.Is(err, ErrAnswerUnread) && len(u.Data) > 0 {
		ack, err = l.askUpdateAgain(ctx, u)
	}
	if err == nil && ack.Applying {
		// From here the machine restarts into the new version, more than once.
		m.mu.Lock()
		m.held[id] = hold{to: u.Version, until: time.Now().Add(m.holdFor)}
		m.mu.Unlock()
	}
	return ack, err
}

// awaitUpdate keeps a call back while its machine is applying an update
// (TEN-552). A machine that takes an update finishes the calls it is running
// and restarts into the new version; a call that reached it in between would
// end with the process that had it, failed as offline or with an outcome
// nobody knows. So from the machine's "applying" until a link on which it
// says how that update went (done, or rolled back), a call waits here and is
// not sent. It goes on when the machine has said so or the hold's limit has
// passed, and whatever the machine is then decides it as it does any call. It
// fails when ctx ends first, or when fleet.json no longer lets the machine
// have a link.
//
// A link that drops and comes back between "applying" and the restart is
// read like any other: if what the machine says then is of an earlier try at
// the same version, the hold ends early and a call may still meet the
// restart, as every call did before there was a hold.
func (m *Manager) awaitUpdate(ctx context.Context, id string) error {
	var (
		since time.Time
		to    string
		tick  *time.Ticker
	)
	for {
		m.mu.Lock()
		h, ok := m.held[id]
		if ok && !time.Now().Before(h.until) {
			delete(m.held, id)
			ok = false
		}
		m.mu.Unlock()
		if !ok {
			if !since.IsZero() {
				CallHeld.Log(m.ctx, "name", m.label(id), "machine", id, "to", to, "waited", time.Since(since).Round(time.Millisecond))
			}
			return nil
		}
		if err := m.store.Check(id); err != nil {
			return err
		}
		if tick == nil {
			// ponytail: each held call polls; one broadcast for all of them if
			// held calls are ever many.
			since, to, tick = time.Now(), h.to, time.NewTicker(holdPoll)
			defer tick.Stop()
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("fleet: the call was not sent: the machine is applying an update to %s and has not said how it went: %w", h.to, ctx.Err())
		case <-m.ctx.Done():
			return nil // the fleet is closing: live says so
		case <-tick.C:
		}
	}
}

// Ping asks a machine's session whether it answers, and how fast.
func (m *Manager) Ping(ctx context.Context, id string) (time.Duration, error) {
	l, err := m.live(id, false)
	if err != nil {
		return 0, err
	}
	start := time.Now()
	err = l.request(ctx, requestTime, methodPing, nil, nil)
	return time.Since(start), err
}

// --- the link endpoint ---

func (m *Manager) serveLink(w http.ResponseWriter, r *http.Request) {
	// Who is asking comes from the certificate the handshake checked, and
	// whether it may have a link from its record as that same read of
	// fleet.json found it: its state, and whether the operator removed it, are
	// of one moment. Asked for separately, a removal that landed between the
	// two reads was answered "revoked", which stops a child for good with all
	// its files and leaves its record behind (TEN-664). A change after this
	// read is found by the checks below, once there is a connection to close.
	mach, err := m.store.Identify(r.TLS)
	if err == nil {
		err = mach.check()
	}
	if err != nil {
		status, answer := statusUnknown, "this machine is not part of the fleet"
		switch {
		case errors.Is(err, ErrPending):
			status, answer = statusWaiting, WaitingForConfirmation
		case errors.Is(err, ErrPaused):
			status, answer = statusPaused, "paused"
		case errors.Is(err, ErrRevoked) && mach.Wipe:
			// The operator removed it, and this is its child, by its
			// certificate. A child that knows the answer deletes itself; the
			// record is deleted first, so the answer is given once.
			told := r.URL.RawQuery == wipesQuery
			if werr := m.store.Wiped(mach.ID, told); werr != nil {
				status, answer = statusUnavailable, "the fleet is not available"
				break
			}
			status, answer = statusRevoked, "revoked"
			if told {
				status, answer = statusRemoved, "removed"
				WipeTold.Log(m.ctx, "name", mach.Name, "machine", mach.ID, "remote", r.RemoteAddr)
			} else {
				WipeNotKnown.Log(m.ctx, "name", mach.Name, "machine", mach.ID)
			}
			if m.cfg.Removed != nil {
				go m.cfg.Removed(mach, told)
			}
		case errors.Is(err, ErrRevoked):
			status, answer = statusRevoked, "revoked"
		case errors.Is(err, ErrUnreadable):
			status, answer = statusUnavailable, "the fleet is not available"
		}
		w.Header().Set("Connection", "close")
		if status == statusRemoved { // a 205 carries no content (RFC 9110, 15.3.6); the child reads the status alone
			w.WriteHeader(status)
			return
		}
		http.Error(w, answer, status)
		return
	}
	// One connection per machine at a time gets as far as the hello: a machine
	// holds its link and at most one more that is not a link yet, however many
	// times it dials.
	m.mu.Lock()
	if _, busy := m.greeting[mach.ID]; m.closed || busy {
		m.mu.Unlock()
		w.Header().Set("Connection", "close")
		http.Error(w, "another connection from this machine is saying hello", http.StatusTooManyRequests)
		return
	}
	m.greeting[mach.ID] = nil
	// The link's count for Close to wait on, given back when its transport is
	// closed (guard.Close). This handler has one of its own (counted): a
	// machine counts itself linked before its hello, so it can hang up while
	// the handler is still recording what the hello said (store.SetReported),
	// and Close must not give the fleet up with that write still to come.
	m.wg.Add(1)
	m.mu.Unlock()
	greeted := func() {
		m.mu.Lock()
		delete(m.greeting, mach.ID)
		m.mu.Unlock()
	}
	t, err := transport.UpgradeWSServer(w, r, m.ws)
	if err != nil {
		greeted()
		m.wg.Done()
		LinkNotUpgraded.Log(m.ctx, "machine", mach.ID, "remote", r.RemoteAddr, "err", err)
		return
	}
	l := &link{m: m, id: mach.ID, remote: r.RemoteAddr, slots: make(chan struct{}, m.inFlight), calls: map[string]*call{}}
	l.sess = mcp.NewSession(&guard{Transport: t, l: l, tokens: requestBurst, refilled: time.Now()}, l)
	l.sess.Start(m.ctx)
	// From here onState finds the connection: a machine that is revoked or
	// paused while its hello is out is told and hung up on like one that has
	// its link. Left unfound, a revoked machine whose hello then failed would
	// never be told, and would dial on for good.
	m.mu.Lock()
	m.greeting[l.id] = l
	m.mu.Unlock()

	if err := l.hello(mach); err != nil {
		greeted()
		// The watch may have reported the machine before there was a connection
		// to close, so fleet.json is asked once more: a machine it no longer
		// lets have a link is told so, whatever its hello failed of. This does
		// nothing more to a link that was refused already.
		if cerr := m.store.Check(l.id); cerr != nil && !errors.Is(cerr, ErrUnreadable) {
			l.refuse(cerr)
			return
		}
		l.end(fmt.Errorf("no hello: %w", err))
		return
	}
	// One step under the lock from "saying hello" to "the machine's link", so
	// that onState finds the connection as the one or the other at any moment.
	m.mu.Lock()
	delete(m.greeting, l.id)
	if m.closed {
		m.mu.Unlock()
		l.end(errors.New("the master closed the fleet"))
		return
	}
	if l.over {
		// It ended while its hello was read (refused, or the machine hung up):
		// ended has run and would not run again to take it out of the links.
		m.mu.Unlock()
		return
	}
	old := m.links[l.id]
	m.links[l.id], l.connected = l, time.Now()
	// A machine that says how the update went is over it, and the calls kept
	// back for it go on. A trial run's hello is not that: the trial is stopped
	// as soon as it has said hello.
	if h, ok := m.held[l.id]; ok && l.update != nil && l.update.To == h.to && l.update.State != UpdateTrial {
		delete(m.held, l.id)
	}
	m.mu.Unlock()
	if old != nil {
		// The machine connected again: the link it had is one it has given up.
		old.end(errors.New("replaced by a newer connection from the machine"))
	}
	// A revoke or a pause since the check above found no link to close.
	if err := m.store.Check(l.id); err != nil && !errors.Is(err, ErrUnreadable) {
		l.refuse(err)
		return
	}
	Connected.Log(m.ctx, "name", m.label(l.id), "machine", l.id, "remote", l.remote, "link", l.version)
	if m.cfg.Connected != nil {
		go m.cfg.Connected(l.id)
	}
	l.sendAddresses()
}

// onState is told by Store.Watch of every machine that is not what it was:
// a link to a machine that is no longer confirmed is closed, and so is a
// connection of the machine's that is still saying hello. Watch tells of a
// change once, so a connection that is not found here is not found later.
//
// The report is as old as the watch's read of fleet.json, and a connection
// found here may be newer: a machine read as pending can have been confirmed
// and linked since. So nothing is closed on the report alone. For each
// connection fleet.json is asked again, after the connection is in hand, and
// what it says then decides: a machine it lets have a link keeps this one
// (TEN-664). While the file cannot be read the question waits, for as long
// as the connection lasts: the report is not acted on in its place, and a
// machine that is revoked is still told when the file reads again.
func (m *Manager) onState(id string, state State) {
	if state == StateConfirmed {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return
	}
	// A machine that dialed again with its link still up has both.
	for _, l := range []*link{m.links[id], m.greeting[id]} {
		if l != nil {
			// Not on Watch's goroutine: a machine that is slow to hang up must
			// not hold up the news about the next one.
			m.wg.Go(func() {
				err := m.store.Check(id)
				for errors.Is(err, ErrUnreadable) {
					select {
					case <-m.ctx.Done():
						return
					case <-l.sess.Done():
						return
					case <-time.After(holdPoll):
					}
					err = m.store.Check(id)
				}
				switch {
				case err == nil:
					return
				case errors.Is(err, ErrUnknown):
					err = ErrRevoked // a record that is gone, as Watch reports it
				}
				l.refuse(err)
			})
		}
	}
}

// sockets names for Store.Watch the machines with a connection onState can
// close: a link, or one that is saying hello. A machine whose record was
// written and removed between two reads of fleet.json is one the watch never
// read, and it is reported all the same because its connection is named here.
func (m *Manager) sockets() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	ids := make([]string, 0, len(m.links)+len(m.greeting))
	for id := range m.links {
		ids = append(ids, id)
	}
	for id, l := range m.greeting {
		// nil while the connection is upgraded: onState has nothing to close
		// yet, and is told once, so the machine is not named before it has.
		if l != nil {
			ids = append(ids, id)
		}
	}
	return ids
}

// ended records that a link's transport is closed. It runs once per link.
func (m *Manager) ended(l *link) {
	why := l.reason()
	m.mu.Lock()
	l.over = true
	seen := m.last[l.id]
	switch m.links[l.id] {
	case l:
		delete(m.links, l.id)
		m.last[l.id] = lastSeen{at: time.Now(), err: why}
	case nil: // it never got as far as being the machine's link
		m.last[l.id] = lastSeen{at: seen.at, err: why}
	}
	m.mu.Unlock()
	Disconnected.Log(m.ctx, "name", m.label(l.id), "machine", l.id, "remote", l.remote, "why", why)
	m.wg.Done()
}

// --- one link ---

// link is the master's end of one child's link.
type link struct {
	m      *Manager
	id     string // the machine
	remote string
	sess   *mcp.Session

	version   int           // the link version the child said in its hello
	arch      string        // the architecture it said, when it is a known one
	update    *UpdateReport // what it said about its last update, bounded
	connected time.Time     // set when the hello is done, under m.mu
	over      bool          // its transport is closed (ended has run), under m.mu

	slots  chan struct{}         // tools/call in flight
	credit atomic.Int64          // results the child may still send: one per request sent
	why    atomic.Pointer[error] // why the master ended the link
	told   atomic.Bool           // the notice that it is revoked went out, or is being sent

	pushing sync.Mutex // one push of the address list at a time (sendAddresses)

	mu    sync.Mutex
	calls map[string]*call // tools/call in flight, by call id
}

// call is one tools/call in flight.
type call struct {
	ctx      context.Context
	confirm  func(ctx context.Context, action, detail string) bool
	confirms int  // how often the child has asked during this call
	asking   bool // a confirm is being decided
}

// request sends the child a request and waits for the answer. ctx gets a
// deadline of d unless it has one. What it returns for a failure:
// the context's error; ErrBusy or ErrIncompatible when the child said so;
// ErrOutcomeUnknown when the link ended first; ErrAnswerUnread when the
// answer came while fleet.json could not be read; otherwise the reason the
// request did not go out or its answer could not be read.
func (l *link) request(ctx context.Context, d time.Duration, method string, params, out any) error {
	ctx, cancel := withDeadline(ctx, d)
	defer cancel()
	var raw json.RawMessage
	if params != nil {
		var err error
		if raw, err = encode(params); err != nil {
			return fmt.Errorf("fleet: %s: %w", method, err)
		}
	}
	l.credit.Add(1)
	res, err := l.sess.Call(ctx, method, raw)
	var refused *mcp.Error
	switch {
	case err == nil:
	case errors.As(err, &refused):
		text := fmt.Sprintf("the machine refused %s: %s (%d)", method, clip(refused.Message), refused.Code)
		switch refused.Code {
		case codeBusy:
			return fmt.Errorf("%w: %s", ErrBusy, text)
		case codeIncompatible:
			return fmt.Errorf("%w: %s", ErrIncompatible, text)
		case mcp.ErrMethodNotFound:
			return fmt.Errorf("%w: %s", errNotServed, text)
		case codeStale:
			return fmt.Errorf("%w: %s", shadow.ErrStale, text)
		case codeConflict:
			return fmt.Errorf("%w: %s", shadow.ErrConflict, text)
		case codeNoCopy:
			return fmt.Errorf("%w: %s", shadow.ErrNoCopy, text)
		case codeUnread: // the guard's word, not the machine's
			return ErrAnswerUnread
		}
		return errors.New("fleet: " + text)
	case ctx.Err() != nil && errors.Is(err, ctx.Err()):
		return ctx.Err()
	case l.sess.Err() != nil:
		return fmt.Errorf("%w (%s)", ErrOutcomeUnknown, l.reason())
	default:
		return fmt.Errorf("fleet: %s was not sent: %w", method, err)
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(res, out); err != nil {
		return fmt.Errorf("fleet: the machine's answer to %s cannot be read: %w", method, err)
	}
	return nil
}

func (l *link) hello(mach Machine) error {
	var res helloResult
	hello := helloParams{Link: l.m.linkVersion}
	if err := l.request(l.m.ctx, l.m.helloTime, methodHello, hello, &res); err != nil {
		return err
	}
	if res.Link < 1 || res.Link > maxLinkVersion {
		return fmt.Errorf("fleet: the machine claims link version %d", res.Link)
	}
	l.version, l.update = res.Link, res.Update.check()
	if knownArch[res.Arch] {
		l.arch = res.Arch
	}
	// What a machine says about itself is its word, kept to show the operator:
	// its version after an update, for one.
	if rep := res.Reported; rep != mach.Reported && rep.validate() == nil {
		if err := l.m.store.SetReported(l.id, rep); err != nil {
			ReportNotRecorded.Log(l.m.ctx, "name", l.m.label(l.id), "machine", l.id, "err", err)
		}
	}
	return nil
}

// sendAddresses gives the child the master's address list as it is now.
//
// One push per link at a time, from reading the list to the child's answer.
// A child takes every request on a goroutine of its own, so of two pushes on
// their way at once either could be the one it saves last: the push made when
// it connected, holding the list it read, and the one for a list that changed
// just then. The older list then stayed in its child.json, and nothing pushed
// again until the list changed once more (TEN-664).
// ponytail: one try per connection and per change of the list; a child that
// fails to take it is sent it again when it reconnects.
func (l *link) sendAddresses() {
	l.pushing.Lock()
	defer l.pushing.Unlock()
	addrs, err := l.m.store.Addresses()
	if err != nil || len(addrs) == 0 {
		return
	}
	if err := l.request(l.m.ctx, requestTime, methodAddresses, addressParams{Addresses: addrs}, nil); err != nil {
		AddressesNotTaken.Log(l.m.ctx, "name", l.m.label(l.id), "machine", l.id, "err", err)
	}
}

// refuse ends the link of a machine that fleet.json no longer lets have one.
// A revoked machine is told first, so that it stops dialing, and is given up
// to a second to hang up itself: a connection closed while the other side is
// still sending, or on data it has not read yet, can lose what was sent just
// before, the notice with it. If the notice is lost all the same, the
// machine's next handshake is refused.
//
// The machine is told once, by the first refuse that finds it revoked, and
// that call is the one that ends the link. refuse runs again for a link it
// has refused (a hello that failed of it asks fleet.json once more, and the
// watch and the machine's own messages find the same change): those calls
// leave the link to the one that is telling. Ending it there cut the second
// short, right behind the notice (TEN-663), and before that a second notice
// went out (TEN-647).
//
// refuse must not run on the goroutine that reads the link: only that
// goroutine sees the machine hang up, and it has to go on reading what the
// machine sends meanwhile (guard.admit starts it with told).
func (l *link) refuse(err error) {
	l.why.CompareAndSwap(nil, &err)
	// A removed machine is not told "revoked", which would stop it: it dials
	// again at once and is told "removed" then (serveLink).
	// Nor is one whose record cannot be read at this moment, which may be one
	// the operator removed: the notice stops a child for good, and its next
	// dial is answered from a fleet.json that reads.
	mach, merr := l.m.store.Machine(l.id)
	gone := errors.Is(err, ErrRevoked) || errors.Is(err, ErrUnknown)
	wipe := merr == nil && mach.Wipe || errors.Is(merr, ErrUnreadable)
	// The one step on told, taken only for a machine that is owed the notice.
	// refuseStep decides what this call does (refuse_core.go).
	won := owesNotice(gone, wipe) && l.told.CompareAndSwap(false, true)
	switch refuseStep(gone, wipe, won) {
	case refuseEnd:
		l.end(err)
		return
	case refuseLeave:
		return // being told: that call ends the link within its second
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	if l.sess.Notify(ctx, noticeRevoked, nil) == nil {
		select {
		case <-l.sess.Done():
		case <-ctx.Done():
		}
	}
	cancel()
	l.end(err)
}

// tell is refuse for the goroutine that reads the link, which cannot wait
// for what only it can read: the telling runs on another goroutine, and this
// one goes on reading. While the fleet is closing there is nobody to wait,
// and the link is ended.
func (l *link) tell(err error) {
	l.why.CompareAndSwap(nil, &err)
	m := l.m
	m.mu.Lock()
	closed := m.closed
	if !closed {
		m.wg.Go(func() { l.refuse(err) })
	}
	m.mu.Unlock()
	if closed {
		l.end(err)
	}
}

// end closes the link for a reason of the master's. The first reason stands.
func (l *link) end(why error) {
	l.why.CompareAndSwap(nil, &why)
	_ = l.sess.Close()
}

func (l *link) reason() string {
	if why := l.why.Load(); why != nil {
		return (*why).Error()
	}
	if err := l.sess.Err(); err != nil && !errors.Is(err, mcp.ErrSessionClosed) {
		return err.Error()
	}
	return "the machine closed the link"
}

// HandleRequest serves what a child may ask its master: fleet/confirm and
// ping. The guard has let the request through.
func (l *link) HandleRequest(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, error) {
	switch method {
	case methodPing:
		return emptyObject, nil
	case methodConfirm:
		return l.confirm(ctx, params)
	}
	return nil, mcp.NewError(mcp.ErrMethodNotFound, "fleet: a child asks its master for fleet/confirm and ping, and nothing else")
}

// HandleNotification: a child has no notification to send that the session
// does not consume itself, and the guard lets no other through.
func (l *link) HandleNotification(context.Context, string, json.RawMessage) {}

// confirm decides an approval a child asks for. It is valid only for a call
// the master started to this child that is still in flight, one at a time
// per call and not more often than maxConfirms; the decision is the caller's
// of that call, and anything that goes wrong on the way is a denial.
func (l *link) confirm(ctx context.Context, params json.RawMessage) (json.RawMessage, error) {
	var p confirmParams
	if err := json.Unmarshal(params, &p); err != nil || !validCallID(p.CallID) || !validAction(p.Action) {
		return nil, mcp.NewError(mcp.ErrInvalidParams, "fleet: fleet/confirm needs a call id and an action")
	}
	if err := l.m.store.Check(l.id); err != nil {
		return nil, mcp.NewError(codeUnavailable, "fleet: the master cannot decide right now")
	}
	l.mu.Lock()
	c := l.calls[p.CallID]
	switch {
	case c == nil:
		l.mu.Unlock()
		return nil, mcp.NewError(codeNoCall, "fleet: no such call is in flight to this machine")
	case c.asking || c.confirms >= maxConfirms:
		l.mu.Unlock()
		return nil, mcp.NewError(codeTooMany, "fleet: too many confirmations for one call")
	}
	c.confirms++
	c.asking = true
	l.mu.Unlock()
	defer func() {
		l.mu.Lock()
		c.asking = false
		l.mu.Unlock()
	}()

	allow := false
	if c.confirm != nil {
		// The call's context, so the decision sees the caller's values and ends
		// with the call; and it ends when the child stops asking or the link
		// drops, which is the request's context.
		cctx, cancel := context.WithCancel(c.ctx)
		defer cancel()
		defer context.AfterFunc(ctx, cancel)()
		detail, _ := cut(p.Detail, maxDetailLen)
		allow = c.confirm(cctx, p.Action, detail) && cctx.Err() == nil
	}
	return encode(confirmResult{Allow: allow})
}

// --- the guard ---

// errStrikes ends the link of a child that keeps sending what the link does
// not have.
var errStrikes = errors.New("fleet: the machine kept sending what the link does not allow")

// guard is the link's transport as the master's session reads it. The
// session starts a goroutine for every request and notification it reads, so
// what a child may make the master do is decided here, on the one goroutine
// that reads, before the session sees a frame:
//
//   - the machine's state is checked for every frame. A machine that is no
//     longer confirmed loses the link; while fleet.json cannot be read,
//     every frame is dropped, a request of the master's whose result was
//     dropped so is answered that it was, and a machine's ask for a
//     decision is answered no (unread).
//   - a result is let through only against a request the master sent.
//   - a request or a cancellation is paid for from a bucket (requestBurst,
//     requestsPerSec), which bounds the goroutines one child can cause.
//   - everything else (bytes that are not JSON-RPC, other notifications,
//     anything unpaid) is dropped and counted, and so is a request for a
//     method a child may not call, which is let through to be refused. At
//     maxStrikes the link ends.
type guard struct {
	transport.Transport
	l    *link
	once sync.Once

	// Owned by the one goroutine that calls Recv.
	tokens   float64
	refilled time.Time
	strikes  int
}

func (g *guard) Recv(ctx context.Context) ([]byte, error) {
	for {
		raw, err := g.Transport.Recv(ctx)
		if err != nil {
			return nil, err
		}
		pass, err := g.admit(raw)
		if err != nil {
			return nil, err
		}
		if pass != nil {
			return pass, nil
		}
	}
}

// Close closes the transport and tells the manager the link is over. The
// session calls it when its read loop ends, however it ends.
func (g *guard) Close() error {
	err := g.Transport.Close()
	g.once.Do(func() { g.l.m.ended(g.l) })
	return err
}

// admit decides what the session is handed for a frame the machine sent:
// the frame, or nil for one that is dropped, or, for a result that came while
// fleet.json could not be read, the answer its caller gets in its place
// (unread).
func (g *guard) admit(raw []byte) (pass []byte, err error) {
	l := g.l
	cerr := l.m.store.Check(l.id)
	unreadable := errors.Is(cerr, ErrUnreadable)
	gone := errors.Is(cerr, ErrRevoked) || errors.Is(cerr, ErrUnknown)
	// frameStep decides (refuse_core.go): only a confirmed machine's frame
	// goes on to the checks below.
	switch frameStep(cerr == nil, unreadable, gone, l.told.Load()) {
	case frameRead:
	case frameTell:
		// Told, and given its second to hang up, on another goroutine. Until
		// the link ends, what the machine sends is read here and dropped: no
		// frame of a machine that is no longer confirmed reaches the session,
		// and the connection is not closed on the machine while it sends,
		// which is how the notice was lost (TEN-663). A removed machine is
		// not told, and its link ends at once (refuse).
		l.tell(cerr)
		return nil, nil
	case frameEnd:
		l.end(cerr)
		return nil, cerr
	default:
		// Dropped: a machine that is being told is read and not heard, and
		// the fleet refuses everything until fleet.json can be read. A request
		// of the master's whose result is dropped for that is answered here.
		if unreadable {
			return g.unread(raw), nil
		}
		return nil, nil
	}
	// Decoded exactly as the session will decode it, so the two cannot
	// disagree about what a frame is.
	var msg mcp.Message
	if json.Unmarshal(raw, &msg) != nil {
		return nil, g.strike("bytes that are not a JSON-RPC message")
	}
	switch {
	case msg.IsResponse():
		if msg.Error != nil && msg.Error.Code == codeUnread {
			// The guard's own word (unread), in a machine's mouth: it would have
			// the master say of itself that it could not read its fleet.json.
			return nil, g.strike("an answer with a code that is the master's own")
		}
		if l.credit.Add(-1) < 0 {
			l.credit.Add(1)
			return nil, g.strike("a result for a request that was not made")
		}
		return raw, nil
	case msg.IsRequest(), msg.Method == mcp.MethodCancelled:
		if !g.take() {
			return nil, g.strike("more requests than the link allows")
		}
		if msg.IsRequest() && msg.Method != methodConfirm && msg.Method != methodPing {
			// Let through to be refused by name, and counted.
			return raw, g.strike("a request for " + clip(msg.Method))
		}
		return raw, nil
	}
	return nil, g.strike("a notification the link does not have")
}

// unread is what the session is handed for a frame that came while
// fleet.json could not be read. The frame is dropped, as every frame is then.
// For the result of a request the master made, an answer made here takes its
// place: that the result was not read. The machine's own answer reaches
// nobody, and the request is answered. Dropped with nothing in its place, it
// left its caller waiting out its deadline, fifteen minutes for a tool call,
// for a result that had come and gone (TEN-664); the caller of a tool call
// now asks the machine for the result by the call's id (ErrAnswerUnread).
//
// A machine's ask to have an action decided (fleet/confirm) is answered here
// too, the other way: the machine is told no at once (refuseConfirm), and
// nothing of the ask reaches the master's handlers. Dropped, it left the
// machine's tool waiting on the answer for the call's whole time (TEN-664).
// A frame too large to be an ask, while no request of the master's waits,
// is not so much as parsed.
func (g *guard) unread(raw []byte) []byte {
	if len(raw) > maxConfirmFrame && g.l.credit.Load() <= 0 {
		return nil
	}
	var msg mcp.Message
	if json.Unmarshal(raw, &msg) != nil {
		return nil
	}
	if msg.IsRequest() && msg.Method == methodConfirm {
		g.refuseConfirm(msg.ID)
		return nil
	}
	if !msg.IsResponse() || g.l.credit.Load() <= 0 {
		return nil
	}
	if g.l.credit.Add(-1) < 0 {
		g.l.credit.Add(1)
		return nil
	}
	out, err := encode(mcp.Message{Jsonrpc: "2.0", ID: msg.ID,
		Error: mcp.NewError(codeUnread, "the answer came while fleet.json could not be read")})
	if err != nil {
		return nil // an id is JSON as it came, and so is the rest: encoding cannot fail
	}
	return out
}

// refuseConfirm answers a machine's fleet/confirm with no, on the link,
// without the session: what link.confirm answers when the master cannot read
// fleet.json, and what the machine takes as a denial. The ask is paid for from
// the bucket like any request, so a machine cannot have the master write to it
// faster than it may ask; past that it is dropped, and its tool waits on it.
// The answer is sent on a goroutine of its own: the reader never waits for a
// sender (internal/mcp/transport), and a large send of the master's on a slow
// link would otherwise hold up every frame behind it.
func (g *guard) refuseConfirm(id *mcp.ID) {
	if id == nil || !g.take() {
		return
	}
	out, err := encode(mcp.Message{Jsonrpc: "2.0", ID: id,
		Error: mcp.NewError(codeUnavailable, "fleet: the master cannot decide right now")})
	if err != nil {
		return // an id is JSON as it came, and so is the rest: encoding cannot fail
	}
	m := g.l.m
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return
	}
	m.wg.Go(func() {
		ctx, cancel := context.WithTimeout(m.ctx, requestTime)
		defer cancel()
		_ = g.Transport.Send(ctx, out) // not sent within that: the link is failing, and the call ends with it
	})
}

// askUpdateAgain asks a machine again what it has of an update, after its
// answer to a piece with data came while fleet.json could not be read and was
// not read: the machine may be applying it, and the calls kept back while it
// does are kept back only on an answer that says so (TEN-664). The question is
// a piece with no data and none of the release's material: a machine answers
// it with what it has of the archive, or that it is applying it. That is its
// first answer again, unless the first was a refusal (the archive arrived
// damaged, say): then the transfer goes on from what the machine has, and the
// refusal comes again if the cause is still there. The opening piece, which
// carries the material, is not asked again: the machine would verify again
// with no material and refuse for that instead. It is asked every holdPoll
// while the answers still come unread, for requestTime at most, and while the
// link is up: a machine that applies an update drops its link about a second
// after it says so, and a moment longer than that ends as a dropped link.
func (l *link) askUpdateAgain(ctx context.Context, u Update) (UpdateAck, error) {
	ctx, cancel := context.WithTimeout(ctx, requestTime)
	defer cancel()
	again := Update{Version: u.Version, SHA256: u.SHA256, Size: u.Size, Offset: u.Offset}
	for {
		select {
		case <-ctx.Done():
			return UpdateAck{}, ErrAnswerUnread
		case <-time.After(holdPoll):
		}
		var ack UpdateAck
		if err := l.request(ctx, requestTime, methodUpdate, again, &ack); !errors.Is(err, ErrAnswerUnread) {
			return ack, err
		}
	}
}

// take pays for one request from the bucket.
func (g *guard) take() bool {
	now := time.Now()
	g.tokens = min(requestBurst, g.tokens+now.Sub(g.refilled).Seconds()*requestsPerSec)
	g.refilled = now
	if g.tokens < 1 {
		return false
	}
	g.tokens--
	return true
}

// strike counts something the link does not allow.
func (g *guard) strike(what string) error {
	g.strikes++
	if g.strikes == 1 {
		NotAllowed.Log(g.l.m.ctx, "name", g.l.m.label(g.l.id), "machine", g.l.id, "what", what)
	}
	if g.strikes < maxStrikes {
		return nil
	}
	g.l.end(fmt.Errorf("%w: %s", errStrikes, what))
	return errStrikes
}
