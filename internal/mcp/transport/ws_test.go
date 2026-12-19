package transport_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gobwas/ws"

	"tenant/internal/mcp/transport"
)

const waitLong = 5 * time.Second

type scriptConn struct {
	r     *bytes.Reader
	read  int
	wrote int
}

func newScriptConn(script []byte) *scriptConn { return &scriptConn{r: bytes.NewReader(script)} }

func (c *scriptConn) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.read += n
	return n, err
}
func (c *scriptConn) Write(p []byte) (int, error)      { c.wrote += len(p); return len(p), nil }
func (c *scriptConn) Close() error                     { return nil }
func (c *scriptConn) LocalAddr() net.Addr              { return nil }
func (c *scriptConn) RemoteAddr() net.Addr             { return nil }
func (c *scriptConn) SetDeadline(time.Time) error      { return nil }
func (c *scriptConn) SetReadDeadline(time.Time) error  { return nil }
func (c *scriptConn) SetWriteDeadline(time.Time) error { return nil }

type trackConn struct {
	net.Conn
	open   *atomic.Int32
	once   sync.Once
	mu     sync.Mutex
	writes []written
}

type written struct {
	first byte
	size  int
}

func (c *trackConn) Close() error {
	c.once.Do(func() { c.open.Add(-1) })
	return c.Conn.Close()
}

func (c *trackConn) Write(p []byte) (int, error) {
	if len(p) > 0 {
		c.mu.Lock()
		c.writes = append(c.writes, written{p[0], len(p)})
		c.mu.Unlock()
	}
	return c.Conn.Write(p)
}

func (c *trackConn) tally() (count, largest map[byte]int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	count, largest = map[byte]int{}, map[byte]int{}
	for _, w := range c.writes {
		count[w.first]++
		largest[w.first] = max(largest[w.first], w.size)
	}
	return count, largest
}

func track(conn net.Conn, open *atomic.Int32) *trackConn {
	open.Add(1)
	return &trackConn{Conn: conn, open: open}
}

type trackListener struct {
	net.Listener
	open *atomic.Int32
	mu   sync.Mutex
	last *trackConn
}

func (l *trackListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	tc := track(c, l.open)
	l.mu.Lock()
	l.last = tc
	l.mu.Unlock()
	return tc, nil
}

type peer struct {
	t      *testing.T
	conn   net.Conn
	client bool
	got    chan ws.Frame
}

func newPeer(t *testing.T, conn net.Conn, client bool) *peer {
	p := &peer{t: t, conn: conn, client: client, got: make(chan ws.Frame, 4096)}
	go func() {
		defer close(p.got)
		for {
			//lint:ignore SA1019 the peer is this test's own, on a local connection
			f, err := ws.ReadFrame(conn)
			if err != nil {
				return
			}
			if f.Header.Masked {
				ws.Cipher(f.Payload, f.Header.Mask, 0)
			}
			p.got <- f
		}
	}()
	return p
}

func (p *peer) write(b []byte) error {
	_ = p.conn.SetWriteDeadline(time.Now().Add(waitLong))
	_, err := p.conn.Write(b)
	return err
}

func (p *peer) frame(op ws.OpCode, fin bool, payload []byte) []byte {
	return encode(ws.NewFrame(op, fin, bytes.Clone(payload)), p.client)
}

func encode(f ws.Frame, mask bool) []byte {
	if mask {
		f = ws.MaskFrameInPlace(f)
	}
	return ws.MustCompileFrame(f)
}

func header(h ws.Header) []byte {
	var b bytes.Buffer
	if err := ws.WriteHeader(&b, h); err != nil {
		panic(err)
	}
	return b.Bytes()
}

func (p *peer) next() ws.Frame {
	p.t.Helper()
	select {
	case f, ok := <-p.got:
		if !ok {
			p.t.Fatal("the transport closed the connection before writing the expected frame")
		}
		return f
	case <-time.After(waitLong):
		p.t.Fatal("the transport wrote no frame")
	}
	panic("unreachable")
}

func (p *peer) closeStatus() ws.StatusCode {
	p.t.Helper()
	for {
		f := p.next()
		if f.Header.OpCode == ws.OpClose {
			code, _ := ws.ParseCloseFrameData(f.Payload)
			return code
		}
	}
}

func pipeLink(t *testing.T, asServer bool, cfg transport.WSConfig) (*transport.WS, *peer) {
	t.Helper()
	a, b := net.Pipe()
	var tr *transport.WS
	if asServer {
		tr = transport.NewWSServer(a, cfg)
	} else {
		tr = transport.NewWSClient(a, cfg)
	}
	p := newPeer(t, b, asServer)
	t.Cleanup(func() {
		_ = b.Close()
		_ = tr.Close()
	})
	return tr, p
}

func rawPipe(t *testing.T, asServer bool, cfg transport.WSConfig) (*transport.WS, net.Conn) {
	t.Helper()
	a, b := net.Pipe()
	return rawPipeOn(t, a, b, asServer, cfg), b
}

func rawPipeOn(t *testing.T, a, b net.Conn, asServer bool, cfg transport.WSConfig) *transport.WS {
	t.Helper()
	tr := transport.NewWSClient(a, cfg)
	if asServer {
		tr = transport.NewWSServer(a, cfg)
	}
	t.Cleanup(func() {
		_ = b.Close()
		_ = tr.Close()
	})
	return tr
}

type result struct {
	msg []byte
	err error
}

func recvAsync(ctx context.Context, tr transport.Transport) <-chan result {
	ch := make(chan result, 1)
	go func() {
		msg, err := tr.Recv(ctx)
		ch <- result{msg, err}
	}()
	return ch
}

func await[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(waitLong):
		t.Fatalf("timed out waiting for %s", what)
	}
	panic("unreachable")
}

var bg = context.Background()

func sides(t *testing.T, fn func(t *testing.T, asServer bool)) {
	t.Helper()
	t.Run("accepting", func(t *testing.T) { fn(t, true) })
	t.Run("dialing", func(t *testing.T) { fn(t, false) })
}

func TestWS_RefusesBadFrames(t *testing.T) {
	const max = 1024
	big := bytes.Repeat([]byte("x"), max)
	cases := []struct {
		name   string
		script func(p *peer) []byte
		is     error
		says   string
		status ws.StatusCode
	}{
		{"reserved opcode", func(p *peer) []byte { return p.frame(0x3, true, []byte("x")) },
			ws.ErrProtocolOpCodeReserved, "", ws.StatusProtocolError},
		{"reserved bit with no extension", func(p *peer) []byte {
			return header(ws.Header{Fin: true, Rsv: ws.Rsv(true, false, false), OpCode: ws.OpBinary, Masked: p.client})
		}, ws.ErrProtocolNonZeroRsv, "", ws.StatusProtocolError},
		{"continuation with nothing to continue", func(p *peer) []byte { return p.frame(ws.OpContinuation, true, []byte("x")) },
			ws.ErrProtocolContinuationUnexpected, "", ws.StatusProtocolError},
		{"new message inside a fragmented one", func(p *peer) []byte {
			return append(p.frame(ws.OpBinary, false, []byte("a")), p.frame(ws.OpBinary, true, []byte("b"))...)
		}, ws.ErrProtocolContinuationExpected, "", ws.StatusProtocolError},
		{"control frame over 125 bytes", func(p *peer) []byte {
			return header(ws.Header{Fin: true, OpCode: ws.OpPing, Masked: p.client, Length: 126})
		}, ws.ErrProtocolControlPayloadOverflow, "", ws.StatusProtocolError},
		{"fragmented control frame", func(p *peer) []byte {
			return header(ws.Header{OpCode: ws.OpPing, Masked: p.client})
		}, ws.ErrProtocolControlNotFinal, "", ws.StatusProtocolError},
		{"length with the top bit set", func(p *peer) []byte {
			b := header(ws.Header{Fin: true, OpCode: ws.OpBinary, Length: 1 << 62})
			b[2] |= 0x80
			return b
		}, ws.ErrHeaderLengthMSB, "", 0},
		{"text frame", func(p *peer) []byte { return p.frame(ws.OpText, true, []byte(`{}`)) },
			nil, "text frame", ws.StatusUnsupportedData},
		{"text frame as the first fragment", func(p *peer) []byte { return p.frame(ws.OpText, false, []byte(`{`)) },
			nil, "text frame", ws.StatusUnsupportedData},
		{"one frame over the limit", func(p *peer) []byte {
			return header(ws.Header{Fin: true, OpCode: ws.OpBinary, Masked: p.client, Length: max + 1})
		}, transport.ErrFrameTooLarge, "", ws.StatusMessageTooBig},
		{"a frame claiming 2^63-1 bytes", func(p *peer) []byte {
			return header(ws.Header{Fin: true, OpCode: ws.OpBinary, Masked: p.client, Length: 1<<63 - 1})
		}, transport.ErrFrameTooLarge, "", ws.StatusMessageTooBig},
		{"fragments that add up over the limit", func(p *peer) []byte {
			return append(p.frame(ws.OpBinary, false, big),
				header(ws.Header{Fin: true, OpCode: ws.OpContinuation, Masked: p.client, Length: 1})...)
		}, transport.ErrFrameTooLarge, "", ws.StatusMessageTooBig},
		{"many small fragments over the limit", func(p *peer) []byte {
			var b []byte
			for i := 0; i < max/100+1; i++ {
				op := ws.OpContinuation
				if i == 0 {
					op = ws.OpBinary
				}
				b = append(b, p.frame(op, false, big[:100])...)
			}
			return b
		}, transport.ErrFrameTooLarge, "", ws.StatusMessageTooBig},
		{"an HTTP request where a frame belongs", func(p *peer) []byte { return []byte("GET / HTTP/1.1\r\nHost: x\r\n\r\n") },
			ws.ErrProtocolOpCodeReserved, "", ws.StatusProtocolError},
	}
	sides(t, func(t *testing.T, asServer bool) {
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				tr, p := pipeLink(t, asServer, transport.WSConfig{MaxFrameSize: max})
				got := recvAsync(bg, tr)
				_ = p.write(tc.script(p))
				refused := func(err error) bool {
					if tc.is != nil {
						return errors.Is(err, tc.is)
					}
					return err != nil && strings.Contains(err.Error(), tc.says)
				}
				r := await(t, got, "Recv")
				if !refused(r.err) {
					t.Fatalf("Recv error = %v, want %v%s", r.err, tc.is, tc.says)
				}
				if tc.status != 0 {
					if code := p.closeStatus(); code != tc.status {
						t.Errorf("close status = %d, want %d", code, tc.status)
					}
				}
				if _, err := tr.Recv(bg); !refused(err) {
					t.Errorf("second Recv = %v, want the same error", err)
				}
				if err := tr.Send(bg, []byte("x")); !errors.Is(err, transport.ErrClosed) {
					t.Errorf("Send after a refusal = %v, want ErrClosed", err)
				}
			})
		}
	})
}

func TestWS_RefusesWrongMasking(t *testing.T) {
	t.Run("unmasked frame from the dialing side", func(t *testing.T) {
		tr, p := pipeLink(t, true, transport.WSConfig{})
		got := recvAsync(bg, tr)
		_ = p.write(encode(ws.NewBinaryFrame([]byte("x")), false))
		if r := await(t, got, "Recv"); !errors.Is(r.err, ws.ErrProtocolMaskRequired) {
			t.Fatalf("Recv error = %v, want %v", r.err, ws.ErrProtocolMaskRequired)
		}
		if code := p.closeStatus(); code != ws.StatusProtocolError {
			t.Errorf("close status = %d, want %d", code, ws.StatusProtocolError)
		}
	})
	t.Run("masked frame from the accepting side", func(t *testing.T) {
		tr, p := pipeLink(t, false, transport.WSConfig{})
		got := recvAsync(bg, tr)
		_ = p.write(encode(ws.NewBinaryFrame([]byte("x")), true))
		if r := await(t, got, "Recv"); !errors.Is(r.err, ws.ErrProtocolMaskUnexpected) {
			t.Fatalf("Recv error = %v, want %v", r.err, ws.ErrProtocolMaskUnexpected)
		}
		if code := p.closeStatus(); code != ws.StatusProtocolError {
			t.Errorf("close status = %d, want %d", code, ws.StatusProtocolError)
		}
	})
}

func TestWS_OversizeClaimCostsNothing(t *testing.T) {
	const max = 1 << 20
	claims := []int64{max + 1, 1 << 31, 1 << 40, 1<<63 - 1}
	for _, claim := range claims {
		script := header(ws.Header{Fin: true, OpCode: ws.OpBinary, Masked: true, Length: claim})
		conn := newScriptConn(script)
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		tr := transport.NewWSServer(conn, transport.WSConfig{MaxFrameSize: max})
		_, err := tr.Recv(bg)
		runtime.ReadMemStats(&after)
		if !errors.Is(err, transport.ErrFrameTooLarge) {
			t.Fatalf("claim %d: Recv error = %v, want ErrFrameTooLarge", claim, err)
		}
		if grew := after.TotalAlloc - before.TotalAlloc; grew > 64<<10 {
			t.Errorf("claim %d: refusing it allocated %d bytes", claim, grew)
		}
	}
}

func TestWS_FragmentedMessageStaysNearTheLimit(t *testing.T) {
	const max = 1 << 20
	var script []byte
	chunk := bytes.Repeat([]byte("y"), 1000)
	for sent := 0; sent+len(chunk) <= max; sent += len(chunk) {
		op := ws.OpContinuation
		if sent == 0 {
			op = ws.OpBinary
		}
		script = append(script, encode(ws.NewFrame(op, false, bytes.Clone(chunk)), true)...)
	}
	script = append(script, encode(ws.NewFrame(ws.OpContinuation, true, nil), true)...)
	conn := newScriptConn(script)
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	tr := transport.NewWSServer(conn, transport.WSConfig{MaxFrameSize: max})
	msg, err := tr.Recv(bg)
	runtime.ReadMemStats(&after)
	if err != nil {
		t.Fatalf("Recv: %v", err)
	}
	if want := max / len(chunk) * len(chunk); len(msg) != want {
		t.Fatalf("message is %d bytes, want %d", len(msg), want)
	}
	if grew := after.TotalAlloc - before.TotalAlloc; grew > 8*max {
		t.Errorf("a %d-byte message in 1000-byte fragments allocated %d bytes in total", len(msg), grew)
	}
}

func TestWS_RefusesOversizeOutbound(t *testing.T) {
	sides(t, func(t *testing.T, asServer bool) {
		const max = 1024
		tr, p := pipeLink(t, asServer, transport.WSConfig{MaxFrameSize: max})
		if err := tr.Send(bg, make([]byte, max+1)); !errors.Is(err, transport.ErrFrameTooLarge) {
			t.Fatalf("Send over the limit = %v, want ErrFrameTooLarge", err)
		}
		if err := tr.Send(bg, bytes.Repeat([]byte("z"), max)); err != nil {
			t.Fatalf("Send at the limit: %v", err)
		}
		f := p.next()
		if f.Header.OpCode != ws.OpBinary || len(f.Payload) != max {
			t.Fatalf("first frame on the wire: opcode %v, %d bytes; want the %d-byte message", f.Header.OpCode, len(f.Payload), max)
		}
	})
}

type wsServer struct {
	*httptest.Server
	open     atomic.Int32
	accepted chan *transport.WS
	failed   chan error
	ln       *trackListener
}

func newWSServer(t *testing.T, cfg transport.WSConfig, useTLS bool) *wsServer {
	t.Helper()
	s := &wsServer{accepted: make(chan *transport.WS, 16), failed: make(chan error, 16)}
	s.Server = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tr, err := transport.UpgradeWSServer(w, r, cfg)
		if err != nil {
			s.failed <- err
			return
		}
		s.accepted <- tr
	}))
	s.ln = &trackListener{Listener: s.Listener, open: &s.open}
	s.Listener = s.ln
	if useTLS {
		s.StartTLS()
	} else {
		s.Start()
	}
	t.Cleanup(s.Close)
	return s
}

func (s *wsServer) addr() string { return s.Listener.Addr().String() }

func (s *wsServer) dial(t *testing.T, open *atomic.Int32) net.Conn {
	t.Helper()
	var conn net.Conn
	var err error
	if s.TLS != nil {
		conf := s.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
		conn, err = tls.Dial("tcp", s.addr(), conf)
	} else {
		conn, err = net.Dial("tcp", s.addr())
	}
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	if open != nil {
		return track(conn, open)
	}
	return conn
}

func (s *wsServer) link(t *testing.T, cfg transport.WSConfig, open *atomic.Int32) (client, server *transport.WS) {
	t.Helper()
	scheme := "ws"
	if s.TLS != nil {
		scheme = "wss"
	}
	client, err := transport.UpgradeWSClient(bg, s.dial(t, open), scheme+"://"+s.addr()+"/link", cfg)
	if err != nil {
		t.Fatalf("UpgradeWSClient: %v", err)
	}
	select {
	case server = <-s.accepted:
	case err := <-s.failed:
		t.Fatalf("UpgradeWSServer: %v", err)
	case <-time.After(waitLong):
		t.Fatal("the server never upgraded")
	}
	t.Cleanup(func() {
		_ = client.Close()
		_ = server.Close()
	})
	return client, server
}

func waitClosed(t *testing.T, open *atomic.Int32, what string) {
	t.Helper()
	deadline := time.Now().Add(waitLong)
	for open.Load() != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("%s: %d connection(s) left open", what, open.Load())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestWSUpgradeServer_RefusesAPlainRequest(t *testing.T) {
	s := newWSServer(t, transport.WSConfig{}, false)
	conn, err := net.Dial("tcp", s.addr())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	fmt.Fprintf(conn, "GET /link HTTP/1.1\r\nHost: %s\r\n\r\n", s.addr())
	if err := await(t, s.failed, "the refusal"); !errors.Is(err, ws.ErrHandshakeBadUpgrade) {
		t.Fatalf("UpgradeWSServer error = %v, want %v", err, ws.ErrHandshakeBadUpgrade)
	}
	_ = conn.SetReadDeadline(time.Now().Add(waitLong))
	reply, err := io.ReadAll(conn)
	if err != nil {
		t.Fatalf("the server left the refused connection open: %v", err)
	}
	if !bytes.HasPrefix(reply, []byte("HTTP/1.1 400 ")) {
		t.Errorf("reply = %q, want a 400", reply)
	}
	waitClosed(t, &s.open, "after a refused upgrade")
}

func TestWSUpgradeServer_RefusesDataBeforeTheAnswer(t *testing.T) {
	s := newWSServer(t, transport.WSConfig{}, false)
	conn, err := net.Dial("tcp", s.addr())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	req := fmt.Sprintf("GET /link HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n"+
		"Sec-WebSocket-Version: 13\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n\r\n", s.addr())
	early := encode(ws.NewBinaryFrame([]byte("too soon")), true)
	if _, err := conn.Write(append([]byte(req), early...)); err != nil {
		t.Fatal(err)
	}
	if err := await(t, s.failed, "the refusal"); !strings.Contains(err.Error(), "before the handshake") {
		t.Fatalf("UpgradeWSServer error = %v, want the early-data refusal", err)
	}
	waitClosed(t, &s.open, "after early data")
}

func rawServer(t *testing.T, serve func(conn net.Conn)) (addr string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		serve(conn)
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		<-done
	})
	return ln.Addr().String()
}

func readRequest(conn net.Conn) (accept string, err error) {
	req, err := http.ReadRequest(bufio.NewReader(conn))
	if err != nil {
		return "", err
	}
	sum := sha1.Sum([]byte(req.Header.Get("Sec-WebSocket-Key") + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	return base64.StdEncoding.EncodeToString(sum[:]), nil
}

func TestWSUpgradeClient_Refusals(t *testing.T) {
	until := func(conn net.Conn) { _, _ = io.Copy(io.Discard, conn) }
	cases := []struct {
		name  string
		serve func(conn net.Conn)
		check func(t *testing.T, err error)
	}{
		{"an ordinary HTTP answer", func(conn net.Conn) {
			_, _ = readRequest(conn)
			_, _ = io.WriteString(conn, "HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\nok")
			until(conn)
		}, func(t *testing.T, err error) {
			if !errors.Is(err, ws.StatusError(200)) {
				t.Errorf("error = %v, want the 200 status", err)
			}
		}},
		{"the wrong accept key", func(conn net.Conn) {
			_, _ = readRequest(conn)
			_, _ = io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n"+
				"Sec-WebSocket-Accept: AAAAAAAAAAAAAAAAAAAAAAAAAAA=\r\n\r\n")
			until(conn)
		}, func(t *testing.T, err error) {
			if !errors.Is(err, ws.ErrHandshakeBadSecAccept) {
				t.Errorf("error = %v, want %v", err, ws.ErrHandshakeBadSecAccept)
			}
		}},
		{"an extension nobody asked for", func(conn net.Conn) {
			accept, _ := readRequest(conn)
			_, _ = io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n"+
				"Sec-WebSocket-Accept: "+accept+"\r\nSec-WebSocket-Extensions: permessage-deflate\r\n\r\n")
			until(conn)
		}, func(t *testing.T, err error) {
			if !errors.Is(err, ws.ErrHandshakeBadExtensions) {
				t.Errorf("error = %v, want %v", err, ws.ErrHandshakeBadExtensions)
			}
		}},
		{"frames where the answer belongs", func(conn net.Conn) {
			_, _ = readRequest(conn)
			_, _ = conn.Write(encode(ws.NewBinaryFrame([]byte("hello")), false))
			until(conn)
		}, func(t *testing.T, err error) {
			if !errors.Is(err, os.ErrDeadlineExceeded) {
				t.Errorf("error = %v, want a deadline error", err)
			}
		}},
		{"a header line that never ends", func(conn net.Conn) {
			_, _ = readRequest(conn)
			junk := bytes.Repeat([]byte("a"), 64<<10)
			_, _ = io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\nX-Filler: ")
			for {
				if _, err := conn.Write(junk); err != nil {
					return
				}
			}
		}, func(t *testing.T, err error) {
			if !strings.Contains(err.Error(), "longer than 4096 bytes") {
				t.Errorf("error = %v, want the size refusal", err)
			}
		}},
		{"no answer at all", func(conn net.Conn) { until(conn) }, func(t *testing.T, err error) {
			if !errors.Is(err, os.ErrDeadlineExceeded) {
				t.Errorf("error = %v, want a deadline error", err)
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			addr := rawServer(t, tc.serve)
			raw, err := net.Dial("tcp", addr)
			if err != nil {
				t.Fatal(err)
			}
			var open atomic.Int32
			conn := &countConn{Conn: track(raw, &open)}
			start := time.Now()
			tr, err := transport.UpgradeWSClient(bg, conn, "ws://"+addr+"/link", transport.WSConfig{PingInterval: 150 * time.Millisecond})
			if err == nil {
				_ = tr.Close()
				t.Fatal("the handshake succeeded")
			}
			tc.check(t, err)
			if took := time.Since(start); took > 2*time.Second {
				t.Errorf("the refusal took %v", took)
			}
			if n := conn.read.Load(); n > 4096 {
				t.Errorf("the client read %d bytes of handshake answer, want at most 4096", n)
			}
			waitClosed(t, &open, "after a refused handshake")
		})
	}
}

type countConn struct {
	net.Conn
	read atomic.Int64
}

func (c *countConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	c.read.Add(int64(n))
	return n, err
}

func TestWSUpgradeClient_RefusesABadURL(t *testing.T) {
	for _, u := range []string{"", "/link", "127.0.0.1:1/link", "ws://host with space/link", "ws://host/\r\nX-Injected: 1"} {
		a, b := net.Pipe()
		var open atomic.Int32
		tr, err := transport.UpgradeWSClient(bg, track(a, &open), u, transport.WSConfig{})
		if err == nil {
			_ = tr.Close()
			t.Errorf("URL %q was accepted", u)
		}
		if open.Load() != 0 {
			t.Errorf("URL %q: the connection was left open", u)
		}
		_ = b.Close()
	}
}

func TestWSUpgradeClient_ContextCancels(t *testing.T) {
	addr := rawServer(t, func(conn net.Conn) { _, _ = io.Copy(io.Discard, conn) })
	raw, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	var open atomic.Int32
	ctx, cancel := context.WithCancel(bg)
	time.AfterFunc(50*time.Millisecond, cancel)
	start := time.Now()
	_, err = transport.UpgradeWSClient(ctx, track(raw, &open), "ws://"+addr+"/link", transport.WSConfig{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("cancelling took %v", took)
	}
	waitClosed(t, &open, "after a cancelled handshake")
}

func TestWSUpgradeClient_KeepsFramesSentWithTheAnswer(t *testing.T) {
	addr := rawServer(t, func(conn net.Conn) {
		accept, err := readRequest(conn)
		if err != nil {
			return
		}
		answer := "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " + accept + "\r\n\r\n"
		first := encode(ws.NewBinaryFrame([]byte("first")), false)
		second := encode(ws.NewBinaryFrame([]byte("second")), false)
		_, _ = conn.Write(append(append([]byte(answer), first...), second[:3]...))
		time.Sleep(20 * time.Millisecond)
		_, _ = conn.Write(second[3:])
		_, _ = io.Copy(io.Discard, conn)
	})
	raw, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	tr, err := transport.UpgradeWSClient(bg, raw, "ws://"+addr+"/link", transport.WSConfig{})
	if err != nil {
		t.Fatalf("UpgradeWSClient: %v", err)
	}
	defer tr.Close()
	for _, want := range []string{"first", "second"} {
		msg, err := tr.Recv(bg)
		if err != nil || string(msg) != want {
			t.Fatalf("Recv = %q, %v; want %q", msg, err, want)
		}
	}
}

func TestWS_GarbageAfterTheUpgrade(t *testing.T) {
	t.Run("at the accepting side", func(t *testing.T) {
		s := newWSServer(t, transport.WSConfig{}, false)
		conn := s.dial(t, nil)
		defer conn.Close()
		br, _, err := ws.Dialer{}.Upgrade(conn, mustURL("ws://"+s.addr()+"/link"))
		if err != nil {
			t.Fatal(err)
		}
		if br != nil {
			ws.PutReader(br)
		}
		tr := await(t, s.accepted, "the upgrade")
		defer tr.Close()
		_, _ = conn.Write(bytes.Repeat([]byte{0xff, 0x00, 0x13, 0x37}, 64))
		if _, err := tr.Recv(bg); err == nil || err == io.EOF {
			t.Fatalf("Recv = %v, want a refusal", err)
		}
		waitClosed(t, &s.open, "after garbage")
	})
	t.Run("at the dialing side", func(t *testing.T) {
		addr := rawServer(t, func(conn net.Conn) {
			accept, err := readRequest(conn)
			if err != nil {
				return
			}
			_, _ = io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: "+accept+"\r\n\r\n")
			_, _ = conn.Write(bytes.Repeat([]byte{0xff, 0x00, 0x13, 0x37}, 64))
			_, _ = io.Copy(io.Discard, conn)
		})
		raw, err := net.Dial("tcp", addr)
		if err != nil {
			t.Fatal(err)
		}
		var open atomic.Int32
		tr, err := transport.UpgradeWSClient(bg, track(raw, &open), "ws://"+addr+"/link", transport.WSConfig{})
		if err != nil {
			t.Fatalf("UpgradeWSClient: %v", err)
		}
		defer tr.Close()
		if _, err := tr.Recv(bg); err == nil || err == io.EOF {
			t.Fatalf("Recv = %v, want a refusal", err)
		}
		waitClosed(t, &open, "after garbage")
	})
}

func TestWS_RoundTripSizes(t *testing.T) {
	sides(t, func(t *testing.T, asServer bool) {
		const max = 200 << 10
		tr, p := pipeLink(t, asServer, transport.WSConfig{MaxFrameSize: max})
		for _, n := range []int{0, 1, 125, 126, 65535, 65536, 32<<10 - 1, 32 << 10, 32<<10 + 1, max} {
			want := make([]byte, n)
			for i := range want {
				want[i] = byte(i*7 + n)
			}
			sent := bytes.Clone(want)
			if err := tr.Send(bg, sent); err != nil {
				t.Fatalf("Send %d bytes: %v", n, err)
			}
			if !bytes.Equal(sent, want) {
				t.Fatalf("Send changed the caller's %d-byte buffer", n)
			}
			f := p.next()
			if f.Header.OpCode != ws.OpBinary || !f.Header.Fin || f.Header.Rsv != 0 {
				t.Fatalf("%d bytes went out as %+v", n, f.Header)
			}
			if f.Header.Masked == asServer {
				t.Fatalf("%d bytes: masked = %v on the wire from the %s side", n, f.Header.Masked, map[bool]string{true: "accepting", false: "dialing"}[asServer])
			}
			if !bytes.Equal(f.Payload, want) {
				t.Fatalf("%d bytes arrived changed", n)
			}
			got := recvAsync(bg, tr)
			if err := p.write(p.frame(ws.OpBinary, true, want)); err != nil {
				t.Fatalf("peer write %d bytes: %v", n, err)
			}
			r := await(t, got, "Recv")
			if r.err != nil || !bytes.Equal(r.msg, want) {
				t.Fatalf("Recv of %d bytes: %d bytes, %v", n, len(r.msg), r.err)
			}
			if r.msg == nil {
				t.Fatalf("Recv of %d bytes returned a nil frame", n)
			}
		}
	})
}

func TestWS_FragmentsAndControlFramesBetweenThem(t *testing.T) {
	sides(t, func(t *testing.T, asServer bool) {
		tr, p := pipeLink(t, asServer, transport.WSConfig{})
		got := recvAsync(bg, tr)
		for _, b := range [][]byte{
			p.frame(ws.OpBinary, false, []byte("one ")),
			p.frame(ws.OpPing, true, []byte("are you there")),
			p.frame(ws.OpContinuation, false, nil),
			p.frame(ws.OpPong, true, []byte("nobody asked")),
			p.frame(ws.OpContinuation, false, []byte("two ")),
			p.frame(ws.OpContinuation, true, []byte("three")),
		} {
			if err := p.write(b); err != nil {
				t.Fatalf("peer write: %v", err)
			}
		}
		if r := await(t, got, "Recv"); r.err != nil || string(r.msg) != "one two three" {
			t.Fatalf("Recv = %q, %v", r.msg, r.err)
		}
		if f := p.next(); f.Header.OpCode != ws.OpPong || string(f.Payload) != "are you there" {
			t.Fatalf("answer to the ping: opcode %v, payload %q", f.Header.OpCode, f.Payload)
		}
	})
}

func TestWS_PeerClose(t *testing.T) {
	sides(t, func(t *testing.T, asServer bool) {
		body := func(code ws.StatusCode) []byte { return ws.NewCloseFrameBody(code, "bye") }
		for _, tc := range []struct {
			name    string
			payload []byte
			clean   bool
		}{
			{"normal closure", body(ws.StatusNormalClosure), true},
			{"going away", body(ws.StatusGoingAway), true},
			{"no status", nil, true},
			{"message too big", body(ws.StatusMessageTooBig), false},
			{"protocol error", body(ws.StatusProtocolError), false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				tr, p := pipeLink(t, asServer, transport.WSConfig{})
				got := recvAsync(bg, tr)
				if err := p.write(p.frame(ws.OpClose, true, tc.payload)); err != nil {
					t.Fatal(err)
				}
				r := await(t, got, "Recv")
				if tc.clean && r.err != io.EOF {
					t.Fatalf("Recv = %v, want io.EOF", r.err)
				}
				if !tc.clean {
					code, _ := ws.ParseCloseFrameData(tc.payload)
					if r.err == nil || r.err == io.EOF || !strings.Contains(r.err.Error(), fmt.Sprint(int(code))) {
						t.Fatalf("Recv = %v, want an error naming status %d", r.err, code)
					}
					if strings.Contains(r.err.Error(), "bye") {
						t.Errorf("the error carries the peer's text: %v", r.err)
					}
				}
				if f := p.next(); f.Header.OpCode != ws.OpClose {
					t.Fatalf("answer to the close: opcode %v", f.Header.OpCode)
				}
				if err := tr.Send(bg, []byte("x")); !errors.Is(err, transport.ErrClosed) {
					t.Errorf("Send after the peer closed = %v, want ErrClosed", err)
				}
			})
		}
	})
}

func TestWS_DroppedConnectionIsNotEOF(t *testing.T) {
	sides(t, func(t *testing.T, asServer bool) {
		for _, tc := range []struct {
			name   string
			script func(p *peer) []byte
		}{
			{"between frames", func(p *peer) []byte { return nil }},
			{"inside a header", func(p *peer) []byte { return p.frame(ws.OpBinary, true, bytes.Repeat([]byte("x"), 300))[:3] }},
			{"before a payload", func(p *peer) []byte {
				return header(ws.Header{Fin: true, OpCode: ws.OpBinary, Masked: p.client, Length: 10})
			}},
			{"inside a payload", func(p *peer) []byte { return p.frame(ws.OpBinary, true, []byte("0123456789"))[:9] }},
			{"inside a ping", func(p *peer) []byte { return p.frame(ws.OpPing, true, []byte("0123456789"))[:9] }},
		} {
			t.Run(tc.name, func(t *testing.T) {
				tr, p := pipeLink(t, asServer, transport.WSConfig{})
				got := recvAsync(bg, tr)
				if b := tc.script(p); len(b) > 0 {
					if err := p.write(b); err != nil {
						t.Fatal(err)
					}
				}
				_ = p.conn.Close()
				if r := await(t, got, "Recv"); !errors.Is(r.err, io.ErrUnexpectedEOF) {
					t.Fatalf("Recv = %v, want io.ErrUnexpectedEOF", r.err)
				}
			})
		}
	})
}

func TestWS_Close(t *testing.T) {
	sides(t, func(t *testing.T, asServer bool) {
		t.Run("says goodbye and is idempotent", func(t *testing.T) {
			tr, p := pipeLink(t, asServer, transport.WSConfig{})
			if err := tr.Close(); err != nil {
				t.Fatalf("Close: %v", err)
			}
			if code := p.closeStatus(); code != ws.StatusNormalClosure {
				t.Errorf("close status = %d, want %d", code, ws.StatusNormalClosure)
			}
			if _, ok := <-p.got; ok {
				t.Error("something followed the close frame")
			}
			if err := tr.Close(); err != nil {
				t.Errorf("second Close: %v", err)
			}
			if err := tr.Send(bg, []byte("x")); !errors.Is(err, transport.ErrClosed) {
				t.Errorf("Send after Close = %v, want ErrClosed", err)
			}
			if _, err := tr.Recv(bg); !errors.Is(err, transport.ErrClosed) {
				t.Errorf("Recv after Close = %v, want ErrClosed", err)
			}
		})
		t.Run("unblocks a pending Recv", func(t *testing.T) {
			tr, _ := pipeLink(t, asServer, transport.WSConfig{})
			got := recvAsync(bg, tr)
			time.Sleep(20 * time.Millisecond)
			_ = tr.Close()
			if r := await(t, got, "Recv"); !errors.Is(r.err, transport.ErrClosed) {
				t.Fatalf("pending Recv = %v, want ErrClosed", r.err)
			}
		})
		t.Run("unblocks a pending Send and one waiting behind it", func(t *testing.T) {
			tr, _ := rawPipe(t, asServer, transport.WSConfig{})
			errs := make(chan error, 2)
			for i := 0; i < 2; i++ {
				go func() { errs <- tr.Send(bg, []byte("stuck")) }()
			}
			time.Sleep(20 * time.Millisecond)
			start := time.Now()
			_ = tr.Close()
			near(t, "Close with a Send blocked", time.Since(start), 900*time.Millisecond, time.Second)
			for i := 0; i < 2; i++ {
				if err := await(t, errs, "Send"); !errors.Is(err, transport.ErrClosed) {
					t.Fatalf("pending Send = %v, want ErrClosed", err)
				}
			}
		})
		t.Run("says goodbye right behind a Send", func(t *testing.T) {
			for i := 0; i < 200; i++ {
				a, b := net.Pipe()
				tr := rawPipeOn(t, a, b, asServer, transport.WSConfig{})
				p := newPeer(t, b, asServer)
				go func() { _ = tr.Send(bg, []byte("last words")) }()
				if f := p.next(); string(f.Payload) != "last words" {
					t.Fatalf("frame on the wire = %q", f.Payload)
				}
				_ = tr.Close()
				if f := p.next(); f.Header.OpCode != ws.OpClose {
					t.Fatalf("round %d: after the last frame came opcode %v, not a close frame", i, f.Header.OpCode)
				}
			}
		})
		t.Run("after a failure", func(t *testing.T) {
			tr, p := pipeLink(t, asServer, transport.WSConfig{})
			got := recvAsync(bg, tr)
			_ = p.write(p.frame(ws.OpText, true, []byte("x")))
			if r := await(t, got, "Recv"); r.err == nil || !strings.Contains(r.err.Error(), "text frame") {
				t.Fatalf("Recv = %v", r.err)
			}
			if err := tr.Close(); err != nil {
				t.Fatalf("Close: %v", err)
			}
			if _, err := tr.Recv(bg); !errors.Is(err, transport.ErrClosed) {
				t.Errorf("Recv after Close = %v, want ErrClosed", err)
			}
		})
	})
}

func TestWS_ContextCancellation(t *testing.T) {
	sides(t, func(t *testing.T, asServer bool) {
		t.Run("aborts a blocked Recv", func(t *testing.T) {
			tr, p := pipeLink(t, asServer, transport.WSConfig{})
			ctx, cancel := context.WithCancel(bg)
			got := recvAsync(ctx, tr)
			time.Sleep(20 * time.Millisecond)
			start := time.Now()
			cancel()
			if r := await(t, got, "Recv"); !errors.Is(r.err, context.Canceled) {
				t.Fatalf("Recv = %v, want context.Canceled", r.err)
			}
			if took := time.Since(start); took > time.Second {
				t.Errorf("Recv took %v to notice", took)
			}
			if _, err := tr.Recv(bg); !errors.Is(err, context.Canceled) {
				t.Errorf("Recv afterwards = %v, want the same error", err)
			}
			if err := tr.Send(bg, []byte("still open")); err != nil {
				t.Errorf("Send afterwards: %v", err)
			}
			if f := p.next(); string(f.Payload) != "still open" {
				t.Errorf("frame on the wire = %q", f.Payload)
			}
			_ = tr.Close()
			if code := p.closeStatus(); code != ws.StatusNormalClosure {
				t.Errorf("close status = %d, want %d", code, ws.StatusNormalClosure)
			}
			if _, err := tr.Recv(bg); !errors.Is(err, transport.ErrClosed) {
				t.Errorf("Recv after Close = %v, want ErrClosed", err)
			}
		})
		t.Run("Recv with a context that is already done", func(t *testing.T) {
			tr, _ := pipeLink(t, asServer, transport.WSConfig{})
			ctx, cancel := context.WithCancel(bg)
			cancel()
			if _, err := tr.Recv(ctx); !errors.Is(err, context.Canceled) {
				t.Fatalf("Recv = %v, want context.Canceled", err)
			}
		})
		t.Run("aborts a Send blocked on a peer that is not reading", func(t *testing.T) {
			tr, _ := rawPipe(t, asServer, transport.WSConfig{})
			ctx, cancel := context.WithCancel(bg)
			errs := make(chan error, 1)
			go func() { errs <- tr.Send(ctx, []byte("stuck")) }()
			time.Sleep(20 * time.Millisecond)
			start := time.Now()
			cancel()
			if err := await(t, errs, "Send"); !errors.Is(err, context.Canceled) {
				t.Fatalf("Send = %v, want context.Canceled", err)
			}
			if took := time.Since(start); took > time.Second {
				t.Errorf("Send took %v to notice", took)
			}
			if err := tr.Send(bg, []byte("x")); !errors.Is(err, transport.ErrClosed) {
				t.Errorf("Send afterwards = %v, want ErrClosed", err)
			}
		})
		t.Run("a Send that has not started leaves the link alone", func(t *testing.T) {
			tr, p := pipeLink(t, asServer, transport.WSConfig{})
			done, cancel := context.WithCancel(bg)
			cancel()
			if err := tr.Send(done, []byte("never sent")); !errors.Is(err, context.Canceled) {
				t.Fatalf("Send with a finished context = %v, want context.Canceled", err)
			}
			if err := tr.Send(bg, []byte("sent")); err != nil {
				t.Fatalf("Send afterwards: %v", err)
			}
			if f := p.next(); string(f.Payload) != "sent" {
				t.Fatalf("first frame on the wire = %q", f.Payload)
			}
		})
		t.Run("a Send waiting its turn leaves the link alone", func(t *testing.T) {
			tr, b := rawPipe(t, asServer, transport.WSConfig{})
			first := make(chan error, 1)
			go func() { first <- tr.Send(bg, []byte("first")) }()
			time.Sleep(20 * time.Millisecond)
			ctx, cancel := context.WithCancel(bg)
			second := make(chan error, 1)
			go func() { second <- tr.Send(ctx, []byte("second")) }()
			time.Sleep(20 * time.Millisecond)
			cancel()
			if err := await(t, second, "the waiting Send"); !errors.Is(err, context.Canceled) {
				t.Fatalf("waiting Send = %v, want context.Canceled", err)
			}
			p := newPeer(t, b, asServer)
			if err := await(t, first, "the first Send"); err != nil {
				t.Fatalf("first Send: %v", err)
			}
			if f := p.next(); string(f.Payload) != "first" {
				t.Fatalf("frame on the wire = %q", f.Payload)
			}
		})
	})
}

func TestWS_ConcurrentSend(t *testing.T) {
	sides(t, func(t *testing.T, asServer bool) {
		const senders, each = 16, 40
		tr, p := pipeLink(t, asServer, transport.WSConfig{})
		var wg sync.WaitGroup
		for s := 0; s < senders; s++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := 0; i < each; i++ {
					msg := bytes.Repeat([]byte{byte('a' + s)}, 1+(i%4)*20000)
					if err := tr.Send(bg, msg); err != nil {
						t.Errorf("Send: %v", err)
						return
					}
				}
			}()
		}
		for i := 0; i < senders*each; i++ {
			f := p.next()
			if f.Header.OpCode != ws.OpBinary || len(f.Payload) == 0 {
				t.Fatalf("frame %d: opcode %v, %d bytes", i, f.Header.OpCode, len(f.Payload))
			}
			if !bytes.Equal(f.Payload, bytes.Repeat(f.Payload[:1], len(f.Payload))) {
				t.Fatalf("frame %d mixes two senders", i)
			}
		}
		wg.Wait()
	})
}

func near(t *testing.T, what string, got, lo, hi time.Duration) {
	t.Helper()
	if got < lo || got > hi+750*time.Millisecond {
		t.Errorf("%s took %v, want between %v and %v", what, got, lo, hi)
	}
}

func TestWS_SilentPeerDetectedWithinTwoIntervals(t *testing.T) {
	const interval = 200 * time.Millisecond
	sides(t, func(t *testing.T, asServer bool) {
		tr, p := pipeLink(t, asServer, transport.WSConfig{PingInterval: interval})
		start := time.Now()
		got := recvAsync(bg, tr)
		f := p.next()
		pinged := time.Since(start)
		if f.Header.OpCode != ws.OpPing || len(f.Payload) != 0 {
			t.Fatalf("first frame to a silent peer: opcode %v, %d bytes; want an empty ping", f.Header.OpCode, len(f.Payload))
		}
		r := await(t, got, "Recv")
		gaveUp := time.Since(start)
		if !errors.Is(r.err, os.ErrDeadlineExceeded) {
			t.Fatalf("Recv = %v, want a deadline error", r.err)
		}
		if asServer {
			near(t, "the ping", pinged, interval+interval/4, interval+interval/4)
		} else {
			near(t, "the ping", pinged, interval, interval)
		}
		near(t, "giving up", gaveUp, 2*interval-interval/10, 2*interval)
		if err := tr.Send(bg, []byte("x")); !errors.Is(err, transport.ErrClosed) {
			t.Errorf("Send to a dead link = %v, want ErrClosed", err)
		}
	})
}

func TestWS_PeerThatStopsReadingAndWritingIsDetected(t *testing.T) {
	const interval = 200 * time.Millisecond
	sides(t, func(t *testing.T, asServer bool) {
		tr, _ := rawPipe(t, asServer, transport.WSConfig{PingInterval: interval})
		start := time.Now()
		_, err := tr.Recv(bg)
		if !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("Recv = %v, want a deadline error", err)
		}
		near(t, "giving up", time.Since(start), 2*interval-interval/10, 2*interval)
	})
}

func TestWS_AnsweringPeerStaysAlive(t *testing.T) {
	const interval = 250 * time.Millisecond
	sides(t, func(t *testing.T, asServer bool) {
		for _, answer := range []ws.OpCode{ws.OpPong, ws.OpPing, ws.OpBinary} {
			t.Run(fmt.Sprintf("answers with opcode %d", answer), func(t *testing.T) {
				tr, b := rawPipe(t, asServer, transport.WSConfig{PingInterval: interval})
				p := &peer{t: t, conn: b, client: asServer}
				msgs := make(chan result, 64)
				go func() {
					for {
						msg, err := tr.Recv(bg)
						msgs <- result{msg, err}
						if err != nil {
							return
						}
					}
				}()
				pings := 0
				for pings < 3 {
					_ = b.SetReadDeadline(time.Now().Add(waitLong))
					//lint:ignore SA1019 the peer is this test's own, on a local connection
					f, err := ws.ReadFrame(b)
					if err != nil {
						t.Fatalf("after %d pings the link ended: %v", pings, err)
					}
					if f.Header.OpCode != ws.OpPing {
						continue
					}
					pings++
					if err := p.write(p.frame(answer, true, nil)); err != nil {
						t.Fatalf("answering ping %d: %v", pings, err)
					}
				}
				select {
				case r := <-msgs:
					if r.err != nil {
						t.Fatalf("Recv ended on a live link: %v", r.err)
					}
				default:
				}
			})
		}
	})
}

func TestWS_WriteDeadline(t *testing.T) {
	const patience = 150 * time.Millisecond
	t.Run("over a pipe", func(t *testing.T) {
		sides(t, func(t *testing.T, asServer bool) {
			tr, _ := rawPipe(t, asServer, transport.WSConfig{WriteTimeout: patience})
			start := time.Now()
			err := tr.Send(bg, []byte("anyone?"))
			if !errors.Is(err, os.ErrDeadlineExceeded) {
				t.Fatalf("Send = %v, want a deadline error", err)
			}
			near(t, "the write deadline", time.Since(start), patience-patience/10, patience)
			if err := tr.Send(bg, []byte("x")); !errors.Is(err, transport.ErrClosed) {
				t.Errorf("Send after a write timed out = %v, want ErrClosed", err)
			}
			if _, err := tr.Recv(bg); !errors.Is(err, os.ErrDeadlineExceeded) {
				t.Errorf("Recv after a write timed out = %v, want the write's deadline error", err)
			}
		})
	})
	t.Run("over TCP", func(t *testing.T) {
		s := newWSServer(t, transport.WSConfig{}, false)
		client, _ := s.link(t, transport.WSConfig{WriteTimeout: patience, MaxFrameSize: 1 << 20}, nil)
		msg := make([]byte, 1<<20)
		var err error
		var took time.Duration
		for i := 0; i < 4096 && err == nil; i++ {
			start := time.Now()
			err = client.Send(bg, msg)
			took = time.Since(start)
		}
		if !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("Send to a peer that never reads = %v, want a deadline error", err)
		}
		if took > 5*time.Second {
			t.Errorf("the stalled Send took %v", took)
		}
	})
}

func TestWS_SlowReaderIsNotAStalledReader(t *testing.T) {
	const patience = 400 * time.Millisecond
	tr, b := rawPipe(t, false, transport.WSConfig{WriteTimeout: patience, PingInterval: time.Hour})
	msg := bytes.Repeat([]byte("s"), 300<<10)
	go func() {
		buf := make([]byte, 64<<10)
		for {
			if _, err := b.Read(buf); err != nil {
				return
			}
			time.Sleep(patience / 8)
		}
	}()
	start := time.Now()
	if err := tr.Send(bg, msg); err != nil {
		t.Fatalf("Send to a slow reader: %v", err)
	}
	if took := time.Since(start); took < patience {
		t.Skipf("the slow reader finished in %v, inside one deadline: nothing was shown", took)
	}
}

func TestWS_LongSendDoesNotLookLikeADeadPeer(t *testing.T) {
	const interval = 100 * time.Millisecond
	tr, b := rawPipe(t, false, transport.WSConfig{PingInterval: interval, WriteTimeout: 2 * time.Second})
	got := recvAsync(bg, tr)
	go func() {
		buf := make([]byte, 64<<10)
		for {
			if _, err := b.Read(buf); err != nil {
				return
			}
			time.Sleep(interval / 2)
		}
	}()
	if err := tr.Send(bg, make([]byte, 320<<10)); err != nil {
		t.Fatalf("Send: %v", err)
	}
	select {
	case r := <-got:
		t.Fatalf("Recv gave up on a peer that was reading all along: %v", r.err)
	default:
	}
}

func TestWS_IdleLinkCost(t *testing.T) {
	const interval = 400 * time.Millisecond
	const intervals = 4
	for _, useTLS := range []bool{false, true} {
		t.Run(map[bool]string{false: "tcp", true: "tls"}[useTLS], func(t *testing.T) {
			cfg := transport.WSConfig{PingInterval: interval}
			s := newWSServer(t, cfg, useTLS)
			var open atomic.Int32
			clientConn := s.dial(t, &open).(*trackConn)
			client, err := transport.UpgradeWSClient(bg, clientConn, "ws://"+s.addr()+"/link", cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			server := await(t, s.accepted, "the upgrade")
			defer server.Close()
			s.ln.mu.Lock()
			serverConn := s.ln.last
			s.ln.mu.Unlock()

			before := runtime.NumGoroutine()
			fromServer, fromClient := recvAsync(bg, client), recvAsync(bg, server)
			extra := 0
			for i := range 10 {
				time.Sleep(20 * time.Millisecond)
				if extra = runtime.NumGoroutine() - before - 2; extra <= 0 {
					if i > 0 {
						t.Logf("the goroutine count was right at reading %d, not before", i+1)
					}
					break
				}
			}
			if extra > 0 {
				stacks := make([]byte, 1<<20)
				t.Errorf("an idle link holds %d goroutines beyond the two callers of Recv:\n%s", extra, stacks[:runtime.Stack(stacks, true)])
			}
			time.Sleep(intervals*interval + interval/2)

			if err := client.Send(bg, []byte("to the server")); err != nil {
				t.Fatalf("Send from the dialing side after idling: %v", err)
			}
			if r := await(t, fromClient, "the server's Recv"); r.err != nil || string(r.msg) != "to the server" {
				t.Fatalf("the accepting side's Recv = %q, %v", r.msg, r.err)
			}
			if err := server.Send(bg, []byte("to the client")); err != nil {
				t.Fatalf("Send from the accepting side after idling: %v", err)
			}
			if r := await(t, fromServer, "the client's Recv"); r.err != nil || string(r.msg) != "to the client" {
				t.Fatalf("the dialing side's Recv = %q, %v", r.msg, r.err)
			}
			if useTLS {
				return
			}

			const ping, pong, binary = 0x89, 0x8a, 0x82
			c, cSize := clientConn.tally()
			sv, svSize := serverConn.tally()
			delete(c, 'G')
			delete(sv, 'H')
			t.Logf("idle for %d intervals: dialing side wrote %d pings, accepting side %d pongs", intervals, c[ping], sv[pong])
			if c[ping] < intervals-2 || c[ping] > intervals+1 {
				t.Errorf("the dialing side sent %d pings in %d intervals", c[ping], intervals)
			}
			if sv[pong] != c[ping] {
				t.Errorf("the accepting side answered %d of %d pings", sv[pong], c[ping])
			}
			if sv[ping] > 1 || c[pong] != sv[ping] {
				t.Errorf("the accepting side pinged %d times and was answered %d times", sv[ping], c[pong])
			}
			delete(c, pong)
			delete(sv, ping)
			if c[binary] != 1 || sv[binary] != 1 || len(c) != 2 || len(sv) != 2 {
				t.Errorf("unexpected writes: dialing side %v, accepting side %v", c, sv)
			}
			if cSize[ping] != 6 || svSize[pong] != 2 {
				t.Errorf("a ping is %d bytes on the wire and a pong %d; want 6 and 2", cSize[ping], svSize[pong])
			}
		})
	}
}

func TestWS_PingFromAPeerThatNeverReads(t *testing.T) {
	const patience = 150 * time.Millisecond
	sides(t, func(t *testing.T, asServer bool) {
		tr, far := rawPipe(t, asServer, transport.WSConfig{WriteTimeout: patience})
		got := recvAsync(bg, tr)
		p := &peer{t: t, conn: far, client: asServer}
		start := time.Now()
		if err := p.write(p.frame(ws.OpPing, true, []byte("answer me"))); err != nil {
			t.Fatal(err)
		}
		if r := await(t, got, "Recv"); !errors.Is(r.err, os.ErrDeadlineExceeded) {
			t.Fatalf("Recv = %v, want a deadline error", r.err)
		}
		near(t, "giving up on the pong", time.Since(start), patience-patience/10, patience)
	})
}

func TestWS_ContextEndingInsideAFrameEndsTheLink(t *testing.T) {
	a, b := net.Pipe()
	ctx, cancel := context.WithCancel(bg)
	tr := rawPipeOn(t, cancelConn{a, cancel}, b, false, transport.WSConfig{})
	go func() { _, _ = io.Copy(io.Discard, b) }()
	if err := tr.Send(ctx, make([]byte, 100<<10)); !errors.Is(err, context.Canceled) {
		t.Fatalf("Send = %v, want context.Canceled", err)
	}
	if err := tr.Send(bg, []byte("x")); !errors.Is(err, transport.ErrClosed) {
		t.Errorf("Send afterwards = %v, want ErrClosed", err)
	}
	_, err := tr.Recv(bg)
	if !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "partway through a frame") {
		t.Errorf("Recv afterwards = %v, want the reason the link ended", err)
	}
}

type cancelConn struct {
	net.Conn
	cancel context.CancelFunc
}

func (c cancelConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	c.cancel()
	return n, err
}

func TestWSUpgradeServer_NeedsAConnectionItCanTakeOver(t *testing.T) {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "http://example/link", nil)
	if _, err := transport.UpgradeWSServer(rec, req, transport.WSConfig{}); !errors.Is(err, ws.ErrNotHijacker) {
		t.Fatalf("UpgradeWSServer = %v, want %v", err, ws.ErrNotHijacker)
	}
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", rec.Code)
	}
}

func TestWS_DataThatArrivesWithATimeoutCounts(t *testing.T) {
	a, b := net.Pipe()
	tr := rawPipeOn(t, lateConn{a}, b, true, transport.WSConfig{})
	got := recvAsync(bg, tr)
	p := &peer{t: t, conn: b, client: true}
	if err := p.write(p.frame(ws.OpBinary, true, []byte("in time"))); err != nil {
		t.Fatal(err)
	}
	if r := await(t, got, "Recv"); r.err != nil || string(r.msg) != "in time" {
		t.Fatalf("Recv = %q, %v", r.msg, r.err)
	}
}

type lateConn struct{ net.Conn }

func (c lateConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if n > 0 && err == nil {
		err = os.ErrDeadlineExceeded
	}
	return n, err
}

func mustURL(s string) *url.URL {
	u, err := url.Parse(s)
	if err != nil {
		panic(err)
	}
	return u
}
