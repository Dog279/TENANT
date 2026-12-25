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

type ManagerConfig struct {
	Store          *Store
	Identity       Identity
	Addr           string
	Role           string
	Refused, Alert func(Refusal)
	Enrolled       func(m Machine, remote string) bool
	Connected      func(id string)
	Removed        func(m Machine, told bool)
}

type Holder struct {
	PID     int       `json:"pid"`
	Role    string    `json:"role,omitempty"`
	Address string    `json:"address"`
	Since   time.Time `json:"since"`
}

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

type MachineStatus struct {
	Machine
	Online    bool
	Since     time.Time
	Link      int
	Remote    string
	InFlight  int
	LastError string
	Arch      string
	Update    *UpdateReport
}

type Manager struct {
	cfg    ManagerConfig
	store  *Store
	tls    *tls.Config
	holder string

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
	sem     chan struct{}
	wg      sync.WaitGroup
	started time.Time

	mu       sync.Mutex
	closed   bool
	links    map[string]*link
	greeting map[string]*link
	last     map[string]lastSeen
	held     map[string]hold
	holdFor  time.Duration
}

const UpdateHold = 7 * time.Minute

const holdPoll = 100 * time.Millisecond

type hold struct {
	to    string
	until time.Time
}

type lastSeen struct {
	at  time.Time
	err string
}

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

func (m *Manager) hold() error {
	lock, err := takeHolder(m.holder, true)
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

func (m *Manager) label(id string) string {
	if mach, err := m.store.Machine(id); err == nil && mach.Name != "" {
		return mach.Name
	}
	return id
}

type serverErrors struct{ ctx context.Context }

func (w serverErrors) Write(p []byte) (int, error) {
	ServerError.Log(w.ctx, "err", strings.TrimSpace(string(p)))
	return len(p), nil
}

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
		TLSNextProto: map[string]func(*http.Server, *tls.Conn, http.Handler){},
		ConnState: func(_ net.Conn, s http.ConnState) {
			if s == http.StateHijacked || s == http.StateClosed {
				<-m.sem
			}
		},
	}
	httplimits.Configure(m.srv)
	m.srv.ReadHeaderTimeout = m.headerTime
	m.srv.ReadTimeout, m.srv.WriteTimeout, m.srv.IdleTimeout = 3*m.headerTime, 3*m.headerTime, 3*m.headerTime
	m.srv.ErrorLog = log.New(serverErrors{m.ctx}, "", 0)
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
			if now, err := m.store.Addresses(); err == nil && !slices.Equal(now, pushed) {
				pushed = now
				m.each(func(l *link) { l.sendAddresses() })
			}
		}
	}()
}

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

func (m *Manager) Addr() net.Addr { return m.ln.Addr() }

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

func (m *Manager) live(id string, toolCall bool) (*link, error) {
	if err := m.store.Check(id); err != nil {
		return nil, err
	}
	m.mu.Lock()
	l, seen := m.links[id], m.last[id]
	m.mu.Unlock()
	if l != nil && l.sess.Err() != nil {
		l, seen = nil, lastSeen{at: time.Now()}
	}
	if l == nil {
		return nil, &OfflineError{Machine: id, Since: seen.at, Started: m.started}
	}
	if toolCall && !speaks(m.linkVersion, l.version) {
		return nil, fmt.Errorf("%w: %s", ErrIncompatible, incompatible("the master", m.linkVersion, l.version))
	}
	return l, nil
}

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
	asks := &call{ctx: ctx, confirm: c.Confirm}
	l.calls[callID] = asks
	l.mu.Unlock()
	defer func() {
		l.mu.Lock()
		delete(l.calls, callID)
		l.mu.Unlock()
	}()

	deadline, _ := ctx.Deadline()
	room := pictureRoom(frameMax(m.ws))
	var res callResult
	err = l.request(ctx, 0, methodToolsCall, callParams{CallID: callID, Name: c.Tool, Arguments: c.Arguments,
		TimeoutMS: max(1, time.Until(deadline).Milliseconds()), Pictures: room, By: CallerName(c.By)}, &res)
	if err != nil {
		return Result{CallID: callID}, &CallError{Machine: id, CallID: callID, Err: err}
	}
	out := res.result(callID, room)
	l.mu.Lock()
	if asks.tooLong {
		out.Text += "\n" + RefusedByMaster + tooLongToAsk + "]"
	}
	l.mu.Unlock()
	return out, nil
}

func (r callResult) result(callID string, room int) Result {
	text, clipped := cut(r.Text, maxResultText)
	res := Result{CallID: callID, Text: text, IsError: r.IsError, Clipped: r.Clipped || clipped, Unsent: r.Unsent}
	if _, err := parseDigest(r.Audit, 32); err == nil {
		res.Audit = r.Audit
	}
	switch n := len(r.Pictures); {
	case r.Unsent || n == 0:
	case n > maxPictures || room <= 0 || pictureBytes(r.Pictures) > room:
		res.Unsent = true
		res.Text, clipped = cut(noPicture(lostUnasked)+"\n"+text, maxResultText)
		res.Clipped = res.Clipped || clipped
	default:
		res.Pictures = r.Pictures
	}
	res.IsError = res.IsError || res.Unsent
	return res
}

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
		return res.result(callID, 0), nil
	case callRunning:
		return Result{CallID: callID}, ErrCallRunning
	}
	return Result{CallID: callID}, ErrCallUnknown
}

type DesktopState struct {
	Built  bool
	On     bool
	Access *DesktopAccess
}

var ErrNoDesktopSwitch = errors.New("fleet: this machine's Tenant is older than computer use, so it has no switch for it: update the machine first")

var ErrNoDesktopAccess = errors.New("fleet: this machine has no permission of its system's to ask for, or its Tenant is older than asking: update the machine first")

func (m *Manager) Desktop(ctx context.Context, id string, set *bool) (DesktopState, error) {
	return m.desktop(ctx, id, desktopParams{Set: set})
}

func (m *Manager) DesktopAccess(ctx context.Context, id string) (DesktopState, error) {
	return m.desktop(ctx, id, desktopParams{Access: true})
}

func (m *Manager) DesktopAsk(ctx context.Context, id string) (DesktopState, error) {
	st, err := m.desktop(ctx, id, desktopParams{Access: true, Ask: true})
	if err == nil && st.Access == nil {
		return st, ErrNoDesktopAccess
	}
	return st, err
}

func (m *Manager) desktop(ctx context.Context, id string, p desktopParams) (DesktopState, error) {
	l, err := m.live(id, false)
	if err != nil {
		return DesktopState{}, err
	}
	var res desktopResult
	if err := l.request(ctx, requestTime, methodDesktop, p, &res); err != nil {
		if errors.Is(err, errNotServed) {
			return DesktopState{}, ErrNoDesktopSwitch
		}
		return DesktopState{}, err
	}
	if res.Access != nil {
		clean := res.Access.cleaned()
		res.Access = &clean
	}
	return DesktopState(res), nil
}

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
		m.mu.Lock()
		m.held[id] = hold{to: u.Version, until: time.Now().Add(m.holdFor)}
		m.mu.Unlock()
	}
	return ack, err
}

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
			since, to, tick = time.Now(), h.to, time.NewTicker(holdPoll)
			defer tick.Stop()
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("fleet: the call was not sent: the machine is applying an update to %s and has not said how it went: %w", h.to, ctx.Err())
		case <-m.ctx.Done():
			return nil
		case <-tick.C:
		}
	}
}

func (m *Manager) Ping(ctx context.Context, id string) (time.Duration, error) {
	l, err := m.live(id, false)
	if err != nil {
		return 0, err
	}
	start := time.Now()
	err = l.request(ctx, requestTime, methodPing, nil, nil)
	return time.Since(start), err
}

func (m *Manager) serveLink(w http.ResponseWriter, r *http.Request) {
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
		if status == statusRemoved {
			w.WriteHeader(status)
			return
		}
		http.Error(w, answer, status)
		return
	}
	m.mu.Lock()
	if _, busy := m.greeting[mach.ID]; m.closed || busy {
		m.mu.Unlock()
		w.Header().Set("Connection", "close")
		http.Error(w, "another connection from this machine is saying hello", http.StatusTooManyRequests)
		return
	}
	m.greeting[mach.ID] = nil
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
	m.mu.Lock()
	m.greeting[l.id] = l
	m.mu.Unlock()

	if err := l.hello(mach); err != nil {
		greeted()
		if cerr := m.store.Check(l.id); cerr != nil && !errors.Is(cerr, ErrUnreadable) {
			l.refuse(cerr)
			return
		}
		l.end(fmt.Errorf("no hello: %w", err))
		return
	}
	m.mu.Lock()
	delete(m.greeting, l.id)
	if m.closed {
		m.mu.Unlock()
		l.end(errors.New("the master closed the fleet"))
		return
	}
	if l.over {
		m.mu.Unlock()
		return
	}
	old := m.links[l.id]
	m.links[l.id], l.connected = l, time.Now()
	if h, ok := m.held[l.id]; ok && l.update != nil && l.update.To == h.to && l.update.State != UpdateTrial {
		delete(m.held, l.id)
	}
	m.mu.Unlock()
	if old != nil {
		old.end(errors.New("replaced by a newer connection from the machine"))
	}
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

func (m *Manager) onState(id string, state State) {
	if state == StateConfirmed {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return
	}
	for _, l := range []*link{m.links[id], m.greeting[id]} {
		if l != nil {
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
					err = ErrRevoked
				}
				l.refuse(err)
			})
		}
	}
}

func (m *Manager) sockets() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	ids := make([]string, 0, len(m.links)+len(m.greeting))
	for id := range m.links {
		ids = append(ids, id)
	}
	for id, l := range m.greeting {
		if l != nil {
			ids = append(ids, id)
		}
	}
	return ids
}

func (m *Manager) ended(l *link) {
	why := l.reason()
	m.mu.Lock()
	l.over = true
	seen := m.last[l.id]
	switch m.links[l.id] {
	case l:
		delete(m.links, l.id)
		m.last[l.id] = lastSeen{at: time.Now(), err: why}
	case nil:
		m.last[l.id] = lastSeen{at: seen.at, err: why}
	}
	m.mu.Unlock()
	Disconnected.Log(m.ctx, "name", m.label(l.id), "machine", l.id, "remote", l.remote, "why", why)
	m.wg.Done()
}

type link struct {
	m      *Manager
	id     string
	remote string
	sess   *mcp.Session

	version   int
	arch      string
	update    *UpdateReport
	connected time.Time
	over      bool

	slots  chan struct{}
	credit atomic.Int64
	why    atomic.Pointer[error]
	told   atomic.Bool

	pushing sync.Mutex

	mu    sync.Mutex
	calls map[string]*call
}

type call struct {
	ctx      context.Context
	confirm  func(ctx context.Context, action, detail string) bool
	confirms int
	asking   bool
	tooLong  bool
}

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
		case codeUnread:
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
	if rep := res.Reported; rep != mach.Reported && rep.validate() == nil {
		if err := l.m.store.SetReported(l.id, rep); err != nil {
			ReportNotRecorded.Log(l.m.ctx, "name", l.m.label(l.id), "machine", l.id, "err", err)
		}
	}
	return nil
}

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

func (l *link) refuse(err error) {
	l.why.CompareAndSwap(nil, &err)
	mach, merr := l.m.store.Machine(l.id)
	gone := errors.Is(err, ErrRevoked) || errors.Is(err, ErrUnknown)
	wipe := merr == nil && mach.Wipe || errors.Is(merr, ErrUnreadable)
	won := owesNotice(gone, wipe) && l.told.CompareAndSwap(false, true)
	switch refuseStep(gone, wipe, won) {
	case refuseEnd:
		l.end(err)
		return
	case refuseLeave:
		return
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

func (l *link) HandleRequest(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, error) {
	switch method {
	case methodPing:
		return emptyObject, nil
	case methodConfirm:
		return l.confirm(ctx, params)
	}
	return nil, mcp.NewError(mcp.ErrMethodNotFound, "fleet: a child asks its master for fleet/confirm and ping, and nothing else")
}

func (l *link) HandleNotification(context.Context, string, json.RawMessage) {}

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
	detail, long := cut(p.Detail, maxDetailLen)
	c.confirms++
	c.asking = true
	c.tooLong = c.tooLong || long
	l.mu.Unlock()
	defer func() {
		l.mu.Lock()
		c.asking = false
		l.mu.Unlock()
	}()

	allow := false
	if c.confirm != nil && !long {
		cctx, cancel := context.WithCancel(c.ctx)
		defer cancel()
		defer context.AfterFunc(ctx, cancel)()
		shown := machineNote(p.Note)
		kept := shown
		if p.Kept != nil {
			if start := machineNote(*p.Kept); start != "" && strings.HasPrefix(shown, start) {
				kept = start
			}
		}
		allow = c.confirm(model.WithAskNotes(cctx, shown, kept), p.Action, detail) && cctx.Err() == nil
	}
	return encode(confirmResult{Allow: allow})
}

var errStrikes = errors.New("fleet: the machine kept sending what the link does not allow")

type guard struct {
	transport.Transport
	l    *link
	once sync.Once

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

func (g *guard) Close() error {
	err := g.Transport.Close()
	g.once.Do(func() { g.l.m.ended(g.l) })
	return err
}

func (g *guard) admit(raw []byte) (pass []byte, err error) {
	l := g.l
	cerr := l.m.store.Check(l.id)
	unreadable := errors.Is(cerr, ErrUnreadable)
	gone := errors.Is(cerr, ErrRevoked) || errors.Is(cerr, ErrUnknown)
	switch frameStep(cerr == nil, unreadable, gone, l.told.Load()) {
	case frameRead:
	case frameTell:
		l.tell(cerr)
		return nil, nil
	case frameEnd:
		l.end(cerr)
		return nil, cerr
	default:
		if unreadable {
			return g.unread(raw), nil
		}
		return nil, nil
	}
	var msg mcp.Message
	if json.Unmarshal(raw, &msg) != nil {
		return nil, g.strike("bytes that are not a JSON-RPC message")
	}
	switch {
	case msg.IsResponse():
		if msg.Error != nil && msg.Error.Code == codeUnread {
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
			return raw, g.strike("a request for " + clip(msg.Method))
		}
		return raw, nil
	}
	return nil, g.strike("a notification the link does not have")
}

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
		return nil
	}
	return out
}

func (g *guard) refuseConfirm(id *mcp.ID) {
	if id == nil || !g.take() {
		return
	}
	out, err := encode(mcp.Message{Jsonrpc: "2.0", ID: id,
		Error: mcp.NewError(codeUnavailable, "fleet: the master cannot decide right now")})
	if err != nil {
		return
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
		_ = g.Transport.Send(ctx, out)
	})
}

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
