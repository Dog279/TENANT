package fleet

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gobwas/ws"

	"tenant/internal/fleet/shadow"
	"tenant/internal/mcp"
	"tenant/internal/mcp/transport"
	"tenant/internal/model"
	"tenant/internal/secrets"
)

const (
	childStatusFileName = "child-link.json"
	notOfTheFleet       = "the master rejected this machine: it is not part of the fleet"
)

type LinkState string

const (
	LinkOffline   LinkState = "offline"
	LinkConnected LinkState = "connected"
	LinkWaiting   LinkState = "waiting"
	LinkPaused    LinkState = "paused"
	LinkRejected  LinkState = "rejected"
	LinkRevoked   LinkState = "revoked"
	LinkRemoved   LinkState = "removed"
)

var ErrRemoved = errors.New("fleet: the master removed this machine from its fleet")

type ChildStatus struct {
	State       LinkState `json:"state"`
	Since       time.Time `json:"since"`
	Address     string    `json:"address,omitempty"`
	Detail      string    `json:"detail,omitempty"`
	Certificate string    `json:"certificate"`
}

func ChildStatusPath(dir string) string { return filepath.Join(dir, childStatusFileName) }

func ReadChildStatus(dir string) (ChildStatus, error) {
	var st ChildStatus
	b, err := secrets.Peek(ChildStatusPath(dir))
	if err != nil {
		return st, fmt.Errorf("fleet: child status: %w", err)
	}
	if len(b) > maxChildBytes {
		return st, errors.New("fleet: child status: the file is too large")
	}
	if err := json.Unmarshal(b, &st); err != nil {
		return ChildStatus{}, fmt.Errorf("fleet: child status: %w", err)
	}
	return st, nil
}

type ClientConfig struct {
	Dir           string
	Tools         Tools
	Version, User string
	Update        func(ctx context.Context, u Update) (UpdateAck, error)
	Hello         func() *UpdateReport
	Memory        *shadow.ChildStore
	Jobs          *JobRunner
	DesktopBuilt  bool
	DesktopSet    func(on bool)
	DesktopAccess func(ctx context.Context, on, ask bool) *DesktopAccess
	Log           *slog.Logger
}

type Client struct {
	cfg  ClientConfig
	log  *slog.Logger
	id   Identity
	file *ChildFile

	ws          transport.WSConfig
	linkVersion int
	inFlight    int
	backoffMin  time.Duration
	backoffMax  time.Duration
	dialTime    time.Duration
	dial        func(ctx context.Context, network, addr string) (net.Conn, error)
	noWipe      bool

	runCtx context.Context

	mu      sync.Mutex
	status  ChildStatus
	sess    *mcp.Session
	pushed  []string
	stopped bool
	running map[string]struct{}
	kept    []keptResult
	keptLen int
	calls   sync.WaitGroup

	mem memoryEnd
}

type keptResult struct {
	id  string
	at  time.Time
	res callResult
}

func NewClient(cfg ClientConfig) (*Client, error) {
	if cfg.Tools == nil {
		return nil, errors.New("fleet: a child needs the tools it serves")
	}
	if _, err := LoadChild(ChildPath(cfg.Dir)); err != nil {
		return nil, err
	}
	id, err := LoadIdentity(ChildIdentityPath(cfg.Dir))
	if errors.Is(err, ErrOldIdentity) {
		return nil, fmt.Errorf("%w. Start the Tenant that ran here before (0.4.0-beta.3 or older) once: it finishes a move to a new certificate that was under way. "+
			"Or `tenant child uninstall`, and enroll the machine again", err)
	}
	if err != nil {
		return nil, err
	}
	_ = os.Remove(ChildNextIdentityPath(cfg.Dir))
	log := cfg.Log
	if log == nil {
		log = slog.Default()
	}
	return &Client{
		cfg: cfg, log: log, id: id, file: OpenChild(ChildPath(cfg.Dir)),
		linkVersion: LinkVersion, inFlight: defaultInFlight,
		backoffMin: time.Second, backoffMax: time.Minute, dialTime: 15 * time.Second,
		dial:    (&net.Dialer{}).DialContext,
		running: map[string]struct{}{},
	}, nil
}

func (c *Client) Status() ChildStatus {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.status
}

func (c *Client) Running() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.running)
}

func (c *Client) Run(ctx context.Context) error {
	if st, err := ReadChildStatus(c.cfg.Dir); err == nil && st.State == LinkRevoked && st.Certificate == c.id.Fingerprint {
		c.mu.Lock()
		c.status = st
		c.mu.Unlock()
		return ErrRevoked
	}
	ctx, cancel := context.WithCancel(ctx)
	c.runCtx = ctx
	defer func() {
		c.mu.Lock()
		c.stopped = true
		c.mu.Unlock()
		cancel()
		c.calls.Wait()
	}()
	wait := c.backoffMin
	for {
		state, addr, detail, served := c.connect(ctx)
		if ctx.Err() != nil {
			c.setStatus(LinkOffline, "", "the child stopped")
			return ctx.Err()
		}
		c.setStatus(state, addr, detail)
		c.log.Debug("fleet: no link to the master", "state", state, "address", addr, "why", detail)
		limit := c.backoffMax
		switch state {
		case LinkRevoked:
			return ErrRevoked
		case LinkRemoved:
			return ErrRemoved
		case LinkWaiting:
			limit = min(limit, 5*time.Second)
		case LinkRejected:
			limit *= 5
		}
		if served {
			wait = c.backoffMin
		}
		pause := time.NewTimer(wait/2 + rand.N(wait/2+1))
		select {
		case <-ctx.Done():
			pause.Stop()
			c.setStatus(LinkOffline, "", "the child stopped")
			return ctx.Err()
		case <-pause.C:
		}
		wait = min(2*wait, limit)
	}
}

func (c *Client) Ping(ctx context.Context) error {
	c.mu.Lock()
	sess := c.sess
	c.mu.Unlock()
	if sess == nil {
		return ErrOffline
	}
	ctx, cancel := withDeadline(ctx, requestTime)
	defer cancel()
	_, err := sess.Call(ctx, methodPing, nil)
	return err
}

func (c *Client) setStatus(state LinkState, addr, detail string) {
	c.mu.Lock()
	moved := c.status.State != state || c.status.Address != addr
	write := moved || c.status.Detail != detail && (state == LinkConnected || detail == notOfTheFleet)
	if moved {
		c.status = ChildStatus{State: state, Since: time.Now().UTC().Truncate(time.Second), Address: addr, Certificate: c.id.Fingerprint}
	}
	c.status.Detail = detail
	st := c.status
	c.mu.Unlock()
	if !write {
		return
	}
	b, _ := json.MarshalIndent(st, "", "  ")
	if err := writePrivate(ChildStatusPath(c.cfg.Dir), append(b, '\n')); err != nil {
		c.log.Warn("fleet: could not record the link's state", "err", err)
	}
}

func (c *Client) connect(ctx context.Context) (state LinkState, addr, detail string, served bool) {
	child, err := c.file.Current()
	if err != nil {
		return LinkOffline, "", err.Error(), false
	}
	c.mu.Lock()
	id := c.id
	addrs := append(child.MasterAddresses, c.pushed...)
	c.mu.Unlock()
	cfg, err := ChildTLS(id, child.MasterFingerprint)
	if err != nil {
		return LinkOffline, "", err.Error(), false
	}
	var failed []string
	for i, addr := range addrs {
		if slices.Contains(addrs[:i], addr) {
			continue
		}
		t, state, err := c.dialLink(ctx, cfg, addr)
		if t != nil {
			return c.serve(ctx, t, addr)
		}
		if state != LinkOffline {
			return state, addr, err.Error(), false
		}
		failed = append(failed, addr+": "+err.Error())
	}
	return LinkOffline, "", strings.Join(failed, "; "), false
}

func (c *Client) dialLink(ctx context.Context, cfg *tls.Config, addr string) (*transport.WS, LinkState, error) {
	ctx, cancel := context.WithTimeout(ctx, c.dialTime)
	defer cancel()
	raw, err := c.dial(ctx, "tcp", addr)
	if err != nil {
		return nil, LinkOffline, err
	}
	conn := tls.Client(raw, cfg)
	if err := conn.HandshakeContext(ctx); err != nil {
		_ = raw.Close()
		return nil, LinkOffline, err
	}
	url := "wss://" + addr + LinkPath
	if !c.noWipe {
		url += "?" + wipesQuery
	}
	t, err := transport.UpgradeWSClient(ctx, conn, url, c.ws)
	if err == nil {
		return t, LinkConnected, nil
	}
	var status ws.StatusError
	switch {
	case ctx.Err() != nil:
		return nil, LinkOffline, err
	case !errors.As(err, &status):
		return nil, LinkRejected, fmt.Errorf("the master rejected this machine: %w", err)
	}
	switch int(status) {
	case statusWaiting:
		return nil, LinkWaiting, errors.New(WaitingForConfirmation)
	case statusPaused:
		return nil, LinkPaused, errors.New("the operator paused this machine on the master")
	case statusRevoked:
		return nil, LinkRevoked, errors.New("the master rejected this machine: it is revoked")
	case statusRemoved:
		return nil, LinkRemoved, errors.New("the master's operator removed this machine from the fleet")
	case statusUnknown:
		return nil, LinkRejected, errors.New(notOfTheFleet)
	}
	return nil, LinkOffline, fmt.Errorf("the master answered %d", int(status))
}

func (c *Client) serve(ctx context.Context, t *transport.WS, addr string) (LinkState, string, string, bool) {
	l := &childLink{c: c, addr: addr}
	l.sess = mcp.NewSession(noticing{t, l}, l)
	c.setStatus(LinkConnected, addr, "")
	c.log.Info("fleet: linked to the master", "address", addr)
	l.sess.Start(ctx)
	c.mu.Lock()
	c.sess = l.sess
	c.mu.Unlock()
	select {
	case <-l.sess.Done():
	case <-ctx.Done():
	}
	_ = l.sess.Close()
	c.mu.Lock()
	c.sess = nil
	c.mu.Unlock()
	if l.revoked.Load() {
		return LinkRevoked, addr, "the master rejected this machine: it is revoked", true
	}
	why := "the master closed the link"
	if err := l.sess.Err(); err != nil && !errors.Is(err, mcp.ErrSessionClosed) {
		why = err.Error()
	}
	return LinkOffline, addr, why, true
}

type childLink struct {
	c    *Client
	addr string
	sess *mcp.Session

	master  atomic.Int32
	revoked atomic.Bool
}

func (l *childLink) HandleRequest(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, error) {
	c := l.c
	switch method {
	case methodHello:
		return l.hello(params)
	case methodPing:
		return emptyObject, nil
	case methodUpdate:
		return c.update(ctx, params)
	case methodAddresses:
		return c.addresses(params)
	case methodDesktop:
		return c.desktop(ctx, params)
	case methodMemoryList, methodMemoryPut, methodMemoryGet, methodMemoryPurge:
		if c.cfg.Memory == nil {
			break
		}
		if v := int(l.master.Load()); !speaks(c.linkVersion, v) {
			return nil, mcp.NewError(codeIncompatible, incompatible("this machine", c.linkVersion, v))
		}
		return c.memory(method, params)
	case methodJobs:
		if c.cfg.Jobs == nil {
			break
		}
		if v := int(l.master.Load()); !speaks(c.linkVersion, v) {
			return nil, mcp.NewError(codeIncompatible, incompatible("this machine", c.linkVersion, v))
		}
		return c.cfg.Jobs.serve(params)
	case methodToolsList, methodToolsCall, methodResult:
		if v := int(l.master.Load()); !speaks(c.linkVersion, v) {
			return nil, mcp.NewError(codeIncompatible, incompatible("this machine", c.linkVersion, v))
		}
		switch method {
		case methodToolsList:
			raw, err := encode(toolsResult{Tools: c.cfg.Tools.All()})
			if err != nil || len(raw) > frameMax(c.ws)-frameReserve {
				return nil, mcp.NewError(mcp.ErrInternalError, "fleet: this machine's tool list does not fit in a frame")
			}
			return raw, nil
		case methodToolsCall:
			return l.call(ctx, params)
		}
		var p resultParams
		if err := json.Unmarshal(params, &p); err != nil || !validCallID(p.CallID) {
			return nil, mcp.NewError(mcp.ErrInvalidParams, "fleet: fleet/result needs a call id")
		}
		return encode(c.lookup(p.CallID))
	}
	return nil, mcp.NewError(mcp.ErrMethodNotFound, "fleet: this machine does not know that method")
}

func (l *childLink) HandleNotification(_ context.Context, method string, _ json.RawMessage) {
	if method == noticeRevoked {
		_ = l.sess.Close()
	}
}

type noticing struct {
	transport.Transport
	l *childLink
}

func (n noticing) Recv(ctx context.Context) ([]byte, error) {
	raw, err := n.Transport.Recv(ctx)
	if err == nil && len(raw) <= 256 {
		var msg mcp.Message
		if json.Unmarshal(raw, &msg) == nil && msg.IsNotification() && msg.Method == noticeRevoked {
			n.l.revoked.Store(true)
		}
	}
	return raw, err
}

func (l *childLink) hello(params json.RawMessage) (json.RawMessage, error) {
	var p helloParams
	if err := json.Unmarshal(params, &p); err != nil || p.Link < 1 || p.Link > maxLinkVersion {
		return nil, mcp.NewError(mcp.ErrInvalidParams, "fleet: the hello carries a link version")
	}
	c := l.c
	l.master.Store(int32(p.Link))
	if !speaks(c.linkVersion, p.Link) {
		c.setStatus(LinkConnected, l.addr, incompatible("this machine", c.linkVersion, p.Link))
	}
	child, _ := c.file.Current()
	res := helloResult{Link: c.linkVersion, Arch: runtime.GOARCH, Reported: Reported{
		OS: runtime.GOOS, User: c.cfg.User, Version: c.cfg.Version, Sandbox: child.Sandbox, Ceiling: string(child.Ceiling)}}
	if c.cfg.Hello != nil {
		res.Update = c.cfg.Hello()
	}
	return encode(res)
}

func (l *childLink) call(ctx context.Context, params json.RawMessage) (json.RawMessage, error) {
	var p callParams
	if err := json.Unmarshal(params, &p); err != nil || !validCallID(p.CallID) || !validToolName(p.Name) {
		return nil, mcp.NewError(mcp.ErrInvalidParams, "fleet: tools/call needs a call id and a tool name")
	}
	c := l.c
	if err := c.begin(p.CallID); err != nil {
		return nil, err
	}
	timeout := maxCallTime
	if p.TimeoutMS > 0 && p.TimeoutMS < maxCallTime.Milliseconds() {
		timeout = time.Duration(p.TimeoutMS) * time.Millisecond
	}
	tctx, cancel := context.WithTimeout(c.runCtx, timeout+callGrace)
	defer cancel()
	defer context.AfterFunc(ctx, func() {
		if errors.Is(context.Cause(ctx), mcp.ErrPeerCancelled) {
			cancel()
		}
	})()
	ask := &asker{id: p.CallID, sess: l.sess, by: CallerName(p.By), room: min(max(p.Pictures, 0), pictureRoom(frameMax(c.ws)))}
	res := c.dispatch(context.WithValue(tctx, askKey{}, ask), p)
	res.Audit, res.Pictures, res.Unsent = ask.audit, ask.pictures, ask.unsent
	return c.finish(p.CallID, res), nil
}

func (c *Client) begin(id string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, dup := c.running[id]
	switch {
	case c.stopped:
		return mcp.NewError(codeUnavailable, "fleet: this machine's child is stopping")
	case dup || slices.ContainsFunc(c.kept, func(k keptResult) bool { return k.id == id }):
		return mcp.NewError(codeDuplicate, "fleet: this machine has seen that call id")
	case len(c.running) >= c.inFlight:
		return mcp.NewError(codeBusy, fmt.Sprintf("fleet: this machine already runs %d calls", c.inFlight))
	}
	c.running[id] = struct{}{}
	c.calls.Add(1)
	return nil
}

func (c *Client) dispatch(ctx context.Context, p callParams) (res callResult) {
	defer func() {
		if r := recover(); r != nil {
			res = callResult{Text: fmt.Sprintf("fleet: the tool panicked: %v", r), IsError: true}
		}
	}()
	text, isError, err := c.cfg.Tools.Dispatch(ctx, model.ToolCall{ID: p.CallID, Name: p.Name, Arguments: p.Arguments})
	if err != nil {
		return callResult{Text: err.Error(), IsError: true}
	}
	return callResult{Text: text, IsError: isError}
}

func (c *Client) finish(id string, res callResult) json.RawMessage {
	res, raw := fit(res, frameMax(c.ws))
	kept := res
	if len(res.Pictures) > 0 {
		kept.Pictures, kept.Unsent, kept.IsError = nil, true, true
		kept.Text = noPicture(lostNotKept) + "\n" + res.Text
		kept, _ = fit(kept, frameMax(c.ws))
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.running, id)
	c.calls.Done()
	c.kept = append(c.kept, keptResult{id: id, at: time.Now(), res: kept})
	c.keptLen += len(kept.Text)
	c.expire()
	return raw
}

func (c *Client) expire() {
	n := 0
	for n < len(c.kept) && (len(c.kept)-n > resultsKept || c.keptLen > resultBytesKept || time.Since(c.kept[n].at) > resultKeep) {
		c.keptLen -= len(c.kept[n].res.Text)
		n++
	}
	c.kept = slices.Delete(c.kept, 0, n)
}

func (c *Client) lookup(id string) resultResult {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.expire()
	if _, ok := c.running[id]; ok {
		return resultResult{State: callRunning}
	}
	for _, k := range c.kept {
		if k.id == id {
			return resultResult{State: callDone, callResult: k.res}
		}
	}
	return resultResult{State: callUnknown}
}

func (c *Client) addresses(params json.RawMessage) (json.RawMessage, error) {
	var p addressParams
	if err := json.Unmarshal(params, &p); err != nil || len(p.Addresses) == 0 || validAddresses(p.Addresses) != nil {
		return nil, mcp.NewError(mcp.ErrInvalidParams, "fleet: fleet/addresses needs a list of host:port addresses")
	}
	if cur, err := c.file.Current(); err == nil && slices.Equal(cur.MasterAddresses, p.Addresses) {
		return emptyObject, nil
	}
	err := UpdateChild(ChildPath(c.cfg.Dir), func(child *Child) error {
		child.MasterAddresses = p.Addresses
		return nil
	})
	c.mu.Lock()
	c.pushed = nil
	if err != nil {
		c.pushed = p.Addresses
	}
	c.mu.Unlock()
	if err != nil {
		c.log.Warn("fleet: could not save the master's addresses", "err", err)
		return nil, mcp.NewError(codeUnavailable, "fleet: this machine could not save the addresses: "+err.Error())
	}
	return emptyObject, nil
}

func (c *Client) desktop(ctx context.Context, params json.RawMessage) (json.RawMessage, error) {
	var p desktopParams
	if len(params) > 0 {
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, mcp.NewError(mcp.ErrInvalidParams, "fleet: fleet/desktop takes set, access and ask, each true or false, or nothing")
		}
	}
	cur, err := c.file.Current()
	if err != nil {
		return nil, mcp.NewError(codeUnavailable, "fleet: this machine could not read its settings: "+err.Error())
	}
	ask := p.Ask
	if p.Set != nil && *p.Set != cur.Desktop {
		if *p.Set && !c.cfg.DesktopBuilt {
			return nil, mcp.NewError(codeUnavailable, "fleet: the screen tools are not built for this machine's operating system, so there is nothing to switch on")
		}
		if c.cfg.DesktopSet != nil {
			c.cfg.DesktopSet(*p.Set)
		}
		if err := UpdateChild(ChildPath(c.cfg.Dir), func(child *Child) error {
			child.Desktop = *p.Set
			return nil
		}); err != nil {
			return nil, mcp.NewError(codeUnavailable, "fleet: this machine could not save the switch: "+err.Error())
		}
		cur.Desktop = *p.Set
		if cur.Desktop {
			ask, ctx = true, context.WithoutCancel(ctx)
		}
	}
	if p.Ask && !cur.Desktop {
		return nil, mcp.NewError(codeUnavailable, "fleet: computer use is switched off on this machine, so its system is not asked to allow it: switch it on first")
	}
	res := desktopResult{Built: c.cfg.DesktopBuilt, On: cur.Desktop}
	if (p.Access || ask) && c.cfg.DesktopAccess != nil {
		res.Access = c.cfg.DesktopAccess(ctx, cur.Desktop, ask)
	}
	return encode(res)
}

func (c *Client) update(ctx context.Context, params json.RawMessage) (json.RawMessage, error) {
	if c.cfg.Update == nil {
		return nil, mcp.NewError(codeUnavailable, "fleet: this machine cannot be updated over the link")
	}
	var u Update
	if err := json.Unmarshal(params, &u); err != nil || u.validate() != nil {
		return nil, mcp.NewError(mcp.ErrInvalidParams, "fleet: not a valid piece of an update")
	}
	ack, err := c.cfg.Update(ctx, u)
	if err != nil {
		return nil, mcp.NewError(codeUnavailable, "fleet: update: "+err.Error())
	}
	return encode(ack)
}

type askKey struct{}

type asker struct {
	id       string
	sess     *mcp.Session
	by       string
	audit    string
	room     int
	pictures []Picture
	unsent   bool
}

type jobKey struct{}

type jobGrant struct{ action, command string }

func withJob(ctx context.Context, action, command string) context.Context {
	return context.WithValue(ctx, jobKey{}, jobGrant{action, command})
}

func Confirm(ctx context.Context, action, detail string) bool {
	if g, job := ctx.Value(jobKey{}).(jobGrant); job {
		return action == g.action && detail == g.command
	}
	a, _ := ctx.Value(askKey{}).(*asker)
	if a == nil {
		return false
	}
	detail, long := cut(detail, maxDetailLen)
	if long {
		return false
	}
	ask := confirmParams{CallID: a.id, Action: action, Detail: detail, Note: cutNote(model.AskNote(ctx))}
	if kept := cutNote(strings.TrimSuffix(model.KeptNote(ctx), model.MoreWasShown)); kept != ask.Note {
		ask.Kept = &kept
	}
	params, _ := encode(ask)
	raw, err := a.sess.Call(ctx, methodConfirm, params)
	var res confirmResult
	return err == nil && json.Unmarshal(raw, &res) == nil && res.Allow
}
