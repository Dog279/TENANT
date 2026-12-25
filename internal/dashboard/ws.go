package dashboard

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gobwas/ws"
	"github.com/gobwas/ws/wsutil"

	"tenant/internal/agent"
	"tenant/internal/logs/event"
)

const wsWriteTimeout = 10 * time.Second

type wsEventOut struct {
	Kind   string `json:"kind"`
	Iter   int    `json:"iter,omitempty"`
	Text   string `json:"text,omitempty"`
	Tool   string `json:"tool,omitempty"`
	Args   string `json:"args,omitempty"`
	Result string `json:"result,omitempty"`
	IsErr  bool   `json:"isErr,omitempty"`
}

type wsClientMsg struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

func (s *Server) mountWS(mux *http.ServeMux) {
	mux.HandleFunc("GET /ws", s.handleWS)
}

func (s *Server) handleWS(w http.ResponseWriter, r *http.Request) {
	conn, _, _, err := ws.UpgradeHTTP(r, w)
	if err != nil {
		StreamRefused.Log(r.Context(), "remote", r.RemoteAddr, "err", err)
		return
	}
	ctx, act := event.Start(r.Context(), Stream, "stream", "chat", "remote", r.RemoteAddr)
	defer act.End(nil)
	session := ""
	if c, err := r.Cookie(dashCookieName); err == nil && s.validSession(c.Value) {
		session = c.Value
	}
	s.serveWSConn(ctx, conn, r.RemoteAddr, session)
}

type wsConn struct {
	server  *Server
	raw     net.Conn
	wmu     sync.Mutex
	session string
}

func (c *wsConn) signedIn() bool {
	return c.session != "" && c.server.validSession(c.session)
}

func (s *Server) serveWSConn(ctx context.Context, raw net.Conn, remote, session string) {
	defer raw.Close()
	defer context.AfterFunc(ctx, func() { _ = raw.Close() })()
	c := &wsConn{server: s, raw: raw, session: session}

	connCtx, connCancel := context.WithCancel(context.Background())
	defer connCancel()

	ch, unsub := s.broker.Subscribe()
	defer unsub()

	var wg sync.WaitGroup

	wg.Add(1)
	go func() {
		defer wg.Done()
		defer connCancel()
		lagged := false
		for {
			select {
			case <-connCtx.Done():
				return
			case ev, ok := <-ch:
				if !ok {
					return
				}
				behind(ctx, ch, "chat", remote, &lagged)
				if err := c.writeEvent(ev); err != nil {
					return
				}
			}
		}
	}()

	defer s.coord.disconnected(c)

	c.readLoop(connCtx)

	connCancel()
	unsub()
	wg.Wait()
}

func (c *wsConn) readLoop(connCtx context.Context) {
	for {
		if connCtx.Err() != nil {
			return
		}
		data, op, err := wsutil.ReadClientData(c.raw)
		if err != nil {
			if !errors.Is(err, io.EOF) && !errors.Is(err, net.ErrClosed) {
				c.server.log.Debug("dashboard: ws read ended", "err", err)
			}
			return
		}
		if op == ws.OpClose {
			return
		}
		if op != ws.OpText {
			continue
		}

		var msg wsClientMsg
		if err := json.Unmarshal(data, &msg); err != nil {
			c.notice("ignored malformed message")
			continue
		}
		if (msg.Type == "turn" || msg.Type == "interject") && chatCommandLine(msg.Text) {
			c.notice(wsNoCommands)
			continue
		}
		switch msg.Type {
		case "turn":
			c.server.coord.startTurn(c, connCtx, msg.Text)
		case "interject":
			c.interject(msg.Text)
		case "stop":
			c.server.coord.stop(c)
		default:
			c.notice("unknown message type: " + msg.Type)
		}
	}
}

func (c *wsConn) interject(text string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	if res := c.server.coord.interject(text, c.signedIn()); res != sendAdded {
		c.notice("not added: " + res.reason())
	}
}

func (c *wsConn) writeEvent(ev agent.Event) error {
	payload, err := json.Marshal(wsEventOut{
		Kind:   string(ev.Kind),
		Iter:   ev.Iter,
		Text:   ev.Text,
		Tool:   ev.Tool,
		Args:   ev.Args,
		Result: ev.Result,
		IsErr:  ev.IsErr,
	})
	if err != nil {
		return err
	}
	return c.writeFrame(payload)
}

func (c *wsConn) notice(text string) {
	payload, err := json.Marshal(wsEventOut{Kind: "notice", Text: text})
	if err != nil {
		return
	}
	_ = c.writeFrame(payload)
}

func (c *wsConn) writeFrame(payload []byte) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	_ = c.raw.SetWriteDeadline(time.Now().Add(wsWriteTimeout))
	return wsutil.WriteServerText(c.raw, payload)
}
