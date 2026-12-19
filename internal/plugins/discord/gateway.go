package discord

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/gobwas/ws"
	"github.com/gobwas/ws/wsutil"

	"tenant/internal/logs/event"
)

const (
	opDispatch       = 0
	opHeartbeat      = 1
	opIdentify       = 2
	opResume         = 6
	opReconnect      = 7
	opInvalidSession = 9
	opHello          = 10
	opHeartbeatACK   = 11
)

const intentsDMGuilds = (1 << 0) | (1 << 9) | (1 << 12) | (1 << 15)

type gwPayload struct {
	Op int             `json:"op"`
	D  json.RawMessage `json:"d,omitempty"`
	S  *int            `json:"s,omitempty"`
	T  string          `json:"t,omitempty"`
}

type Inbound struct {
	MessageID   string
	ChannelID   string
	GuildID     string
	AuthorID    string
	AuthorBot   bool
	Content     string
	Attachments []Attachment
}

type Attachment struct {
	ID          string
	Filename    string
	Size        int64
	ContentType string
	URL         string
}

type Interaction struct {
	ID        string
	Token     string
	CustomID  string
	UserID    string
	ChannelID string
	MessageID string
}

type gwClose struct {
	code   int
	reason string
}

func (e *gwClose) Error() string { return fmt.Sprintf("gateway closed: %d %s", e.code, e.reason) }

type gwConn interface {
	Read() (gwPayload, error)
	Write(gwPayload) error
	Close() error
}

type dialer func(ctx context.Context, gatewayURL string) (gwConn, error)

type gobwasConn struct {
	conn net.Conn
	rd   *wsutil.Reader
	ctrl wsutil.FrameHandlerFunc
	wmu  sync.Mutex
}

func gobwasDial(ctx context.Context, urlstr string) (gwConn, error) {
	conn, br, _, err := ws.Dial(ctx, urlstr)
	if err != nil {
		return nil, err
	}
	var src io.Reader = conn
	if br != nil {
		src = br
	}
	ctrl := wsutil.ControlFrameHandler(conn, ws.StateClientSide)
	rd := &wsutil.Reader{Source: src, State: ws.StateClientSide, OnIntermediate: ctrl}
	return &gobwasConn{conn: conn, rd: rd, ctrl: ctrl}, nil
}

func (c *gobwasConn) Read() (gwPayload, error) {
	for {
		hdr, err := c.rd.NextFrame()
		if err != nil {
			return gwPayload{}, err
		}
		if hdr.OpCode == ws.OpClose {
			err := c.ctrl(hdr, c.rd)
			var ce wsutil.ClosedError
			if errors.As(err, &ce) {
				return gwPayload{}, &gwClose{code: int(ce.Code), reason: ce.Reason}
			}
			return gwPayload{}, &gwClose{code: 1006}
		}
		if hdr.OpCode.IsControl() {
			if err := c.ctrl(hdr, c.rd); err != nil {
				return gwPayload{}, err
			}
			continue
		}
		if hdr.OpCode != ws.OpText {
			_, _ = io.Copy(io.Discard, c.rd)
			continue
		}
		data, err := io.ReadAll(c.rd)
		if err != nil {
			return gwPayload{}, err
		}
		var p gwPayload
		if err := json.Unmarshal(data, &p); err != nil {
			return gwPayload{}, fmt.Errorf("gateway: bad payload: %w", err)
		}
		return p, nil
	}
}

func (c *gobwasConn) Write(p gwPayload) error {
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	c.wmu.Lock()
	defer c.wmu.Unlock()
	_ = c.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	return wsutil.WriteClientText(c.conn, b)
}

func (c *gobwasConn) Close() error { return c.conn.Close() }

type Gateway struct {
	Token         string
	GetURL        func(ctx context.Context) (string, error)
	OnMessage     func(Inbound)
	OnInteraction func(Interaction)
	OnReady       func(userID string)
	OnFatal       func(error)

	BotUserID string

	dial dialer
	seen *seenSet
}

type sessionState struct {
	sessionID string
	resumeURL string
	lastSeq   *int
}

func (s *sessionState) seq() int {
	if s.lastSeq == nil {
		return 0
	}
	return *s.lastSeq
}

type action int

const (
	actResume action = iota
	actIdentify
	actGiveup
	actStop
)

type outcome struct {
	action   action
	gotReady bool
	err      error
}

func (g *Gateway) Run(ctx context.Context) (err error) {
	ctx, act := event.Start(ctx, Connection)
	defer act.End(&err)
	if g.dial == nil {
		g.dial = gobwasDial
	}
	if g.seen == nil {
		g.seen = newSeenSet(1024)
	}
	bo := newBackoff()
	var st sessionState
	resume := false

	for {
		if ctx.Err() != nil {
			return nil
		}
		urlStr := st.resumeURL
		if !resume || urlStr == "" {
			u, err := g.GetURL(ctx)
			if err != nil {
				ConnectFailed.Log(ctx, "step", "gateway URL", "err", err)
				if !bo.wait(ctx) {
					return nil
				}
				continue
			}
			urlStr = u
		}
		conn, err := g.dial(ctx, withGatewayQuery(urlStr))
		if err != nil {
			ConnectFailed.Log(ctx, "step", "dial", "err", err)
			resume = false
			if !bo.wait(ctx) {
				return nil
			}
			continue
		}
		o := g.session(ctx, conn, &st, resume)
		_ = conn.Close()
		if o.gotReady {
			bo.reset()
		}
		switch o.action {
		case actStop:
			return nil
		case actGiveup:
			if g.OnFatal != nil {
				g.OnFatal(o.err)
			}
			return o.err
		case actIdentify:
			st = sessionState{}
			resume = false
		case actResume:
			resume = st.sessionID != ""
		}
		logEnd(ctx, o, resume)
		if !bo.wait(ctx) {
			return nil
		}
	}
}

func logEnd(ctx context.Context, o outcome, resume bool) {
	next := "re-identifying"
	if resume {
		next = "resuming"
	}
	if o.err != nil {
		SessionEnded.Log(ctx, "next", next, "err", o.err)
		return
	}
	ReconnectAsked.Log(ctx, "next", next)
}

func (g *Gateway) session(ctx context.Context, conn gwConn, st *sessionState, resume bool) outcome {
	first, err := conn.Read()
	if err != nil {
		return classifyReadErr(ctx, err)
	}
	if first.Op != opHello {
		return outcome{action: actIdentify, err: fmt.Errorf("gateway: expected Hello, got op %d", first.Op)}
	}
	var hello struct {
		HeartbeatInterval int `json:"heartbeat_interval"`
	}
	if err := json.Unmarshal(first.D, &hello); err != nil {
		Undecodable.Log(ctx, "payload", "Hello", "effect", "heartbeating every second", "err", err)
	}
	interval := time.Duration(maxInt(hello.HeartbeatInterval, 1000)) * time.Millisecond

	sessCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	hb := &heart{seqv: st.seq()}
	if resume && st.sessionID != "" {
		if err := conn.Write(resumePayload(g.Token, st.sessionID, st.seq())); err != nil {
			return outcome{action: actResume, err: fmt.Errorf("gateway: send RESUME: %w", err)}
		}
	} else {
		if err := conn.Write(identifyPayload(g.Token)); err != nil {
			return outcome{action: actResume, err: fmt.Errorf("gateway: send IDENTIFY: %w", err)}
		}
	}
	go g.heartbeatLoop(sessCtx, conn, interval, hb, cancel)

	gotReady := false
	for {
		p, err := conn.Read()
		if err != nil {
			o := classifyReadErr(ctx, err)
			o.gotReady = gotReady
			return o
		}
		if p.S != nil {
			st.lastSeq = p.S
			hb.setSeq(*p.S)
		}
		switch p.Op {
		case opHeartbeat:
			if err := conn.Write(heartbeatPayload(hb.getSeq())); err != nil {
				HeartbeatFailed.Log(ctx, "err", err)
			}
		case opHeartbeatACK:
			hb.ack()
		case opReconnect:
			return outcome{action: actResume, gotReady: gotReady}
		case opInvalidSession:
			var resumable bool
			if err := json.Unmarshal(p.D, &resumable); err != nil {
				Undecodable.Log(ctx, "payload", "invalid session", "effect", "treated as not resumable", "err", err)
			}
			if resumable {
				return outcome{action: actResume, gotReady: gotReady, err: errors.New("gateway: session invalidated (resumable)")}
			}
			return outcome{action: actIdentify, gotReady: gotReady, err: errors.New("gateway: session invalidated")}
		case opDispatch:
			switch p.T {
			case "READY":
				var rd struct {
					SessionID        string `json:"session_id"`
					ResumeGatewayURL string `json:"resume_gateway_url"`
					User             struct {
						ID string `json:"id"`
					} `json:"user"`
				}
				if err := json.Unmarshal(p.D, &rd); err != nil {
					Undecodable.Log(ctx, "payload", "READY", "effect", "the session cannot resume", "err", err)
				}
				st.sessionID = rd.SessionID
				st.resumeURL = rd.ResumeGatewayURL
				if rd.User.ID != "" {
					g.BotUserID = rd.User.ID
					if g.OnReady != nil {
						g.OnReady(rd.User.ID)
					}
				}
				gotReady = true
				SessionReady.Log(ctx, "mode", "identified", "bot", rd.User.ID)
			case "RESUMED":
				gotReady = true
				SessionReady.Log(ctx, "mode", "resumed")
			case "MESSAGE_CREATE":
				g.dispatchMessage(p.D)
			case "INTERACTION_CREATE":
				go g.dispatchInteraction(p.D)
			}
		}
	}
}

func (g *Gateway) dispatchMessage(d json.RawMessage) {
	var m struct {
		ID        string `json:"id"`
		ChannelID string `json:"channel_id"`
		GuildID   string `json:"guild_id"`
		Content   string `json:"content"`
		Author    struct {
			ID  string `json:"id"`
			Bot bool   `json:"bot"`
		} `json:"author"`
		Attachments []struct {
			ID          string `json:"id"`
			Filename    string `json:"filename"`
			Size        int64  `json:"size"`
			ContentType string `json:"content_type"`
			URL         string `json:"url"`
		} `json:"attachments"`
	}
	if err := json.Unmarshal(d, &m); err != nil {
		Undecodable.Log(context.Background(), "payload", "MESSAGE_CREATE", "effect", "message dropped", "err", err)
		return
	}
	if m.ID == "" {
		return
	}
	if !g.seen.add(m.ID) {
		return
	}
	if g.OnMessage != nil {
		in := Inbound{
			MessageID: m.ID, ChannelID: m.ChannelID, GuildID: m.GuildID,
			AuthorID: m.Author.ID, AuthorBot: m.Author.Bot, Content: m.Content,
		}
		for _, a := range m.Attachments {
			in.Attachments = append(in.Attachments, Attachment{
				ID: a.ID, Filename: a.Filename, Size: a.Size,
				ContentType: a.ContentType, URL: a.URL,
			})
		}
		g.OnMessage(in)
	}
}

func (g *Gateway) dispatchInteraction(d json.RawMessage) {
	var iv struct {
		ID        string `json:"id"`
		Token     string `json:"token"`
		Type      int    `json:"type"`
		ChannelID string `json:"channel_id"`
		Data      struct {
			CustomID string `json:"custom_id"`
		} `json:"data"`
		Message struct {
			ID string `json:"id"`
		} `json:"message"`
		User struct {
			ID string `json:"id"`
		} `json:"user"`
		Member struct {
			User struct {
				ID string `json:"id"`
			} `json:"user"`
		} `json:"member"`
	}
	if err := json.Unmarshal(d, &iv); err != nil {
		Undecodable.Log(context.Background(), "payload", "INTERACTION_CREATE", "effect", "click dropped", "err", err)
		return
	}
	if iv.Type != 3 || iv.Data.CustomID == "" {
		return
	}
	uid := iv.User.ID
	if uid == "" {
		uid = iv.Member.User.ID
	}
	if g.OnInteraction != nil {
		g.OnInteraction(Interaction{
			ID: iv.ID, Token: iv.Token, CustomID: iv.Data.CustomID,
			UserID: uid, ChannelID: iv.ChannelID, MessageID: iv.Message.ID,
		})
	}
}

func (g *Gateway) heartbeatLoop(ctx context.Context, conn gwConn, interval time.Duration, hb *heart, cancel context.CancelFunc) {
	timer := time.NewTimer(time.Duration(rand.Float64() * float64(interval)))
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		if hb.pending() {
			HeartbeatUnacked.Log(ctx)
			cancel()
			_ = conn.Close()
			return
		}
		if err := conn.Write(heartbeatPayload(hb.getSeq())); err != nil {
			HeartbeatFailed.Log(ctx, "err", err)
			cancel()
			_ = conn.Close()
			return
		}
		hb.markPending()
		timer.Reset(interval)
	}
}

func classifyReadErr(ctx context.Context, err error) outcome {
	if ctx.Err() != nil {
		return outcome{action: actStop}
	}
	var ce *gwClose
	if errors.As(err, &ce) {
		o := decideClose(ce.code)
		if o.err == nil {
			o.err = err
		}
		return o
	}
	return outcome{action: actResume, err: err}
}

func decideClose(code int) outcome {
	switch code {
	case 4004, 4010, 4011, 4012, 4013, 4014:
		return outcome{action: actGiveup, err: fmt.Errorf("gateway: fatal close %d (auth/intents — check the bot token + intents)", code)}
	default:
		return outcome{action: actResume}
	}
}

func identifyPayload(token string) gwPayload {
	d, _ := json.Marshal(map[string]any{
		"token":   token,
		"intents": intentsDMGuilds,
		"properties": map[string]string{
			"os": "linux", "browser": "tenant", "device": "tenant",
		},
		"presence": map[string]any{
			"status":     "online",
			"afk":        false,
			"activities": []any{},
		},
	})
	return gwPayload{Op: opIdentify, D: d}
}

func resumePayload(token, sessionID string, seq int) gwPayload {
	d, _ := json.Marshal(map[string]any{"token": token, "session_id": sessionID, "seq": seq})
	return gwPayload{Op: opResume, D: d}
}

func heartbeatPayload(seq int) gwPayload {
	d, _ := json.Marshal(seq)
	return gwPayload{Op: opHeartbeat, D: d}
}

type heart struct {
	mu       sync.Mutex
	seqv     int
	unackedP bool
}

func (h *heart) setSeq(s int)  { h.mu.Lock(); h.seqv = s; h.mu.Unlock() }
func (h *heart) getSeq() int   { h.mu.Lock(); defer h.mu.Unlock(); return h.seqv }
func (h *heart) ack()          { h.mu.Lock(); h.unackedP = false; h.mu.Unlock() }
func (h *heart) markPending()  { h.mu.Lock(); h.unackedP = true; h.mu.Unlock() }
func (h *heart) pending() bool { h.mu.Lock(); defer h.mu.Unlock(); return h.unackedP }

type seenSet struct {
	mu    sync.Mutex
	set   map[string]struct{}
	order []string
	cap   int
}

func newSeenSet(capN int) *seenSet {
	return &seenSet{set: make(map[string]struct{}, capN), cap: capN}
}

func (s *seenSet) add(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.set[id]; ok {
		return false
	}
	s.set[id] = struct{}{}
	s.order = append(s.order, id)
	if len(s.order) > s.cap {
		old := s.order[0]
		s.order = s.order[1:]
		delete(s.set, old)
	}
	return true
}

type backoff struct {
	cur, base, max time.Duration
}

func newBackoff() *backoff {
	return &backoff{base: time.Second, max: 64 * time.Second, cur: time.Second}
}

func (b *backoff) reset() { b.cur = b.base }

func (b *backoff) nextDelay() time.Duration {
	half := b.cur / 2
	d := half + time.Duration(rand.Int63n(int64(half)+1))
	if next := b.cur * 2; next <= b.max {
		b.cur = next
	} else {
		b.cur = b.max
	}
	return d
}

func (b *backoff) wait(ctx context.Context) bool {
	t := time.NewTimer(b.nextDelay())
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}

func withGatewayQuery(u string) string {
	sep := "?"
	if strings.Contains(u, "?") {
		sep = "&"
	}
	return u + sep + "v=10&encoding=json"
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
