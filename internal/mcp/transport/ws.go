package transport

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gobwas/ws"
)

const (
	DefaultWSPingInterval = 30 * time.Second
	DefaultWSWriteTimeout = 10 * time.Second
)

const (
	wsChunk        = 32 << 10
	wsHandshakeMax = 4096
	wsCloseGrace   = time.Second
)

var aLongTimeAgo = time.Unix(1, 0)

type WSConfig struct {
	PingInterval time.Duration
	WriteTimeout time.Duration
	MaxFrameSize int
}

func (c WSConfig) withDefaults() WSConfig {
	if c.PingInterval <= 0 {
		c.PingInterval = DefaultWSPingInterval
	}
	if c.WriteTimeout <= 0 {
		c.WriteTimeout = DefaultWSWriteTimeout
	}
	if c.MaxFrameSize <= 0 {
		c.MaxFrameSize = DefaultMaxFrameSize
	}
	return c
}

type WS struct {
	conn  net.Conn
	br    *bufio.Reader
	state ws.State

	max      int
	wtimeout time.Duration
	patience [2]time.Duration

	wlock chan struct{}

	done   chan struct{}
	down   sync.Once
	cause  error
	closed atomic.Bool

	rctx   context.Context
	rerr   error
	silent bool
}

var _ Transport = (*WS)(nil)

func NewWSClient(conn net.Conn, cfg WSConfig) *WS {
	return newWS(conn, nil, ws.StateClientSide, cfg)
}

func NewWSServer(conn net.Conn, cfg WSConfig) *WS {
	return newWS(conn, nil, ws.StateServerSide, cfg)
}

func newWS(conn net.Conn, early []byte, state ws.State, cfg WSConfig) *WS {
	cfg = cfg.withDefaults()
	w := &WS{
		conn:     conn,
		state:    state,
		max:      cfg.MaxFrameSize,
		wtimeout: cfg.WriteTimeout,
		patience: [2]time.Duration{cfg.PingInterval, cfg.PingInterval},
		wlock:    make(chan struct{}, 1),
		done:     make(chan struct{}),
	}
	if state == ws.StateServerSide {
		quarter := cfg.PingInterval / 4
		w.patience = [2]time.Duration{cfg.PingInterval + quarter, cfg.PingInterval - quarter}
	}
	var src io.Reader = wsReader{w}
	if len(early) > 0 {
		src = io.MultiReader(bytes.NewReader(early), src)
	}
	w.br = bufio.NewReaderSize(src, 4096)
	return w
}

func UpgradeWSClient(ctx context.Context, conn net.Conn, rawURL string, cfg WSConfig) (*WS, error) {
	cfg = cfg.withDefaults()
	u, err := url.Parse(rawURL)
	if err == nil && u.Host == "" {
		err = errors.New("the URL names no host")
	}
	var br *bufio.Reader
	if err == nil {
		_ = conn.SetWriteDeadline(time.Now().Add(cfg.WriteTimeout))
		_ = conn.SetReadDeadline(time.Now().Add(2 * cfg.PingInterval))
		stop := interruptOn(ctx, conn.SetDeadline)
		limited := &io.LimitedReader{R: conn, N: wsHandshakeMax}
		br, _, err = ws.Dialer{}.Upgrade(struct {
			io.Reader
			io.Writer
		}{limited, conn}, u)
		stop()
		if errors.Is(err, io.EOF) && limited.N == 0 {
			err = fmt.Errorf("the answer is longer than %d bytes", wsHandshakeMax)
		}
	}
	if err != nil {
		_ = conn.Close()
		if cerr := ctx.Err(); cerr != nil {
			err = cerr
		}
		return nil, fmt.Errorf("transport: websocket handshake: %w", err)
	}
	var early []byte
	if br != nil {
		buffered, _ := br.Peek(br.Buffered())
		early = bytes.Clone(buffered)
		ws.PutReader(br)
	}
	return newWS(conn, early, ws.StateClientSide, cfg), nil
}

func UpgradeWSServer(w http.ResponseWriter, r *http.Request, cfg WSConfig) (*WS, error) {
	cfg = cfg.withDefaults()
	conn, rw, _, err := ws.HTTPUpgrader{Timeout: cfg.WriteTimeout}.Upgrade(r, w)
	if err == nil && rw.Reader.Buffered() > 0 {
		err = errors.New("the client sent data before the handshake was answered")
	}
	if err != nil {
		if conn != nil {
			_ = conn.Close()
		}
		return nil, fmt.Errorf("transport: websocket handshake: %w", err)
	}
	return newWS(conn, nil, ws.StateServerSide, cfg), nil
}

func (w *WS) Send(ctx context.Context, frame []byte) error {
	if len(frame) > w.max {
		return ErrFrameTooLarge
	}
	select {
	case <-w.done:
		return ErrClosed
	default:
	}
	select {
	case w.wlock <- struct{}{}:
	case <-w.done:
		return ErrClosed
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-w.wlock }()
	defer interruptOn(ctx, w.conn.SetWriteDeadline)()

	started, err := w.writeFrame(ctx, ws.OpBinary, frame, w.wtimeout)
	if err == nil || !started {
		return err
	}
	err = fmt.Errorf("transport: websocket: %w", err)
	ret := err
	if cerr := ctx.Err(); cerr != nil {
		err, ret = fmt.Errorf("transport: websocket: a send was cancelled partway through a frame: %w", cerr), cerr
	}
	if !w.shutdown(err) {
		return ErrClosed
	}
	return ret
}

func (w *WS) Recv(ctx context.Context) ([]byte, error) {
	select {
	case <-w.done:
		return nil, w.err()
	default:
	}
	if w.rerr != nil {
		return nil, w.rerr
	}
	w.rctx = ctx
	stop := interruptOn(ctx, w.conn.SetReadDeadline)
	msg, err := w.readMessage()
	stop()
	switch {
	case err == nil:
		return msg, nil
	case err == ctx.Err():
		w.rerr = err
		return nil, err
	case err != io.EOF && err != ErrFrameTooLarge:
		err = fmt.Errorf("transport: websocket: %w", err)
	}
	w.shutdown(err)
	return nil, w.err()
}

func (w *WS) Close() error {
	if w.closed.Swap(true) {
		return nil
	}
	grace := time.NewTimer(wsCloseGrace)
	defer grace.Stop()
	select {
	case w.wlock <- struct{}{}:
		_, _ = w.writeFrame(context.Background(), ws.OpClose, ws.NewCloseFrameBody(ws.StatusNormalClosure, ""), min(w.wtimeout, wsCloseGrace))
		w.shutdown(ErrClosed)
		<-w.wlock
	case <-w.done:
	case <-grace.C:
	}
	w.shutdown(ErrClosed)
	return nil
}

func (w *WS) shutdown(cause error) (first bool) {
	w.down.Do(func() {
		first = true
		w.cause = cause
		close(w.done)
		_ = w.conn.Close()
	})
	return first
}

func (w *WS) err() error {
	if w.closed.Load() {
		return ErrClosed
	}
	return w.cause
}

func (w *WS) readMessage() ([]byte, error) {
	msg := []byte{}
	state := w.state
	for {
		h, err := ws.ReadHeader(w.br)
		if err != nil {
			return nil, err
		}
		if err := ws.CheckHeader(h, state); err != nil {
			return nil, w.reject(ws.StatusProtocolError, err)
		}
		if h.OpCode.IsControl() {
			var buf [ws.MaxControlFramePayloadSize]byte
			p := buf[:h.Length]
			if _, err := io.ReadFull(w.br, p); err != nil {
				return nil, err
			}
			if h.Masked {
				ws.Cipher(p, h.Mask, 0)
			}
			switch h.OpCode {
			case ws.OpPing:
				if _, err := w.control(ws.OpPong, p, w.wtimeout); err != nil {
					return nil, err
				}
			case ws.OpClose:
				return nil, w.peerClosed(p)
			}
			continue
		}
		if h.OpCode == ws.OpText {
			return nil, w.reject(ws.StatusUnsupportedData, errors.New("text frame refused: the link carries binary messages only"))
		}
		if h.Length > int64(w.max-len(msg)) {
			return nil, w.reject(ws.StatusMessageTooBig, ErrFrameTooLarge)
		}
		n := len(msg)
		msg = slices.Grow(msg, int(h.Length))[:n+int(h.Length)]
		if _, err := io.ReadFull(w.br, msg[n:]); err != nil {
			return nil, err
		}
		if h.Masked {
			ws.Cipher(msg[n:], h.Mask, 0)
		}
		if h.Fin {
			return msg, nil
		}
		state = state.Set(ws.StateFragmented)
	}
}

func (w *WS) reject(code ws.StatusCode, err error) error {
	_, _ = w.control(ws.OpClose, ws.NewCloseFrameBody(code, ""), w.wtimeout)
	return err
}

func (w *WS) peerClosed(payload []byte) error {
	code := ws.StatusNormalClosure
	if len(payload) >= 2 {
		code = ws.StatusCode(binary.BigEndian.Uint16(payload))
		payload = payload[:2]
	}
	_, _ = w.control(ws.OpClose, payload, w.wtimeout)
	if code == ws.StatusNormalClosure || code == ws.StatusGoingAway {
		return io.EOF
	}
	return fmt.Errorf("the peer closed the link with status %d", code)
}

func (w *WS) control(op ws.OpCode, payload []byte, timeout time.Duration) (sent bool, err error) {
	select {
	case w.wlock <- struct{}{}:
	default:
		return false, nil
	}
	defer func() { <-w.wlock }()
	_, err = w.writeFrame(context.Background(), op, payload, timeout)
	return true, err
}

func (w *WS) writeFrame(ctx context.Context, op ws.OpCode, payload []byte, timeout time.Duration) (started bool, err error) {
	h := ws.Header{Fin: true, OpCode: op, Length: int64(len(payload))}
	if w.state == ws.StateClientSide {
		h.Masked, h.Mask = true, ws.NewMask()
	}
	buf := bytes.NewBuffer(make([]byte, 0, ws.MaxHeaderSize+min(len(payload), wsChunk)))
	_ = ws.WriteHeader(buf, h)
	for off := 0; ; buf.Reset() {
		n := min(len(payload)-off, wsChunk)
		buf.Write(payload[off : off+n])
		if h.Masked {
			ws.Cipher(buf.Bytes()[buf.Len()-n:], h.Mask, off)
		}
		_ = w.conn.SetWriteDeadline(time.Now().Add(timeout))
		if err := ctx.Err(); err != nil {
			return off > 0, err
		}
		if _, err := w.conn.Write(buf.Bytes()); err != nil {
			return true, fmt.Errorf("write: %w", err)
		}
		if off += n; off == len(payload) {
			return true, nil
		}
	}
}

type wsReader struct{ w *WS }

func (r wsReader) Read(p []byte) (int, error) {
	w := r.w
	for {
		wait := w.patience[0]
		if w.silent {
			wait = w.patience[1]
		}
		_ = w.conn.SetReadDeadline(time.Now().Add(wait))
		if err := w.rctx.Err(); err != nil {
			return 0, err
		}
		n, err := w.conn.Read(p)
		if err == io.EOF {
			err = io.ErrUnexpectedEOF
		}
		if n > 0 {
			w.silent = false
			if errors.Is(err, os.ErrDeadlineExceeded) {
				err = nil
			}
			return n, err
		}
		if !errors.Is(err, os.ErrDeadlineExceeded) {
			return 0, err
		}
		if err := w.rctx.Err(); err != nil {
			return 0, err
		}
		if w.silent {
			return 0, fmt.Errorf("no data from the peer for %v: %w", w.patience[0]+w.patience[1], os.ErrDeadlineExceeded)
		}
		sent, err := w.control(ws.OpPing, nil, min(w.wtimeout, w.patience[1]))
		if err != nil {
			return 0, err
		}
		w.silent = sent
	}
}

func interruptOn(ctx context.Context, setDeadline func(time.Time) error) (stop func()) {
	if ctx.Done() == nil {
		return func() {}
	}
	ran := make(chan struct{})
	halt := context.AfterFunc(ctx, func() {
		defer close(ran)
		_ = setDeadline(aLongTimeAgo)
	})
	return func() {
		if !halt() {
			<-ran
		}
	}
}
