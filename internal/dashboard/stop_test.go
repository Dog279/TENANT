package dashboard

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gobwas/ws"
	"github.com/gobwas/ws/wsutil"

	"tenant/internal/agent"
)

func serveStoppable(t *testing.T, serve func(context.Context, net.Listener) error) (url string, stop func() error) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	served := make(chan error, 1)
	go func() { served <- serve(ctx, ln) }()
	return "http://" + ln.Addr().String(), func() error {
		cancel()
		select {
		case err := <-served:
			return err
		case <-time.After(1800 * time.Millisecond):
			return context.DeadlineExceeded
		}
	}
}

func openRequest(t *testing.T, url string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer tok")
	client := &http.Client{Transport: &http.Transport{}}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s: %s", url, resp.Status)
	}
	return resp
}

func TestStopCutsOpenStreams(t *testing.T) {
	for _, path := range []string{"/events", "/events?only=approvals", "/logs/tail", "/api/events/stream", "/research/live"} {
		t.Run(path, func(t *testing.T) {
			s, _, _ := logsBook(t)
			s.cfg.Addr = "127.0.0.1:0"
			s.SetResearch(newFakeResearch())
			url, stop := serveStoppable(t, s.Serve)
			resp := openRequest(t, url+path)
			if err := stop(); err != nil {
				t.Fatalf("stop with the stream open: %v", err)
			}
			if _, err := io.Copy(io.Discard, resp.Body); err == nil {
				t.Fatal("the stream ended cleanly: a page only reconnects after a broken connection")
			}
		})
	}
}

func TestStopClosesWhatOutlivesTheGrace(t *testing.T) {
	released := make(chan struct{})
	srv := newDashboardHTTPServer("", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		flush(w)
		<-r.Context().Done()
		close(released)
	}), nil)
	url, stop := serveStoppable(t, func(ctx context.Context, ln net.Listener) error {
		return serveUntil(ctx, srv, ln, false, 20*time.Millisecond)
	})
	openRequest(t, url+"/slow")
	if err := stop(); err != nil {
		t.Fatalf("stop with a request held: %v", err)
	}
	select {
	case <-released:
	case <-time.After(time.Second):
		t.Fatal("the held request was not ended")
	}
}

func TestStopClosesTheWebSocket(t *testing.T) {
	turn := &heldRunner{started: make(chan struct{}), ended: make(chan struct{})}
	s := New(Config{Addr: "127.0.0.1:0", Auth: "tok"}, turn, nil, nil, nil, nil)
	url, stop := serveStoppable(t, s.Serve)
	d := ws.Dialer{Header: ws.HandshakeHeaderHTTP{"Authorization": {"Bearer tok"}}}
	conn, _, _, err := d.Dial(context.Background(), "ws"+strings.TrimPrefix(url, "http")+"/ws")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := wsutil.WriteClientText(conn, []byte(`{"type":"turn","text":"hi"}`)); err != nil {
		t.Fatal(err)
	}
	<-turn.started
	if err := stop(); err != nil {
		t.Fatalf("stop with the socket open: %v", err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := io.Copy(io.Discard, conn); errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatal("the socket is still open after the stop")
	}
	select {
	case <-turn.ended:
	case <-time.After(2 * time.Second):
		t.Fatal("the socket's turn goes on after the stop")
	}
}

type heldRunner struct{ started, ended chan struct{} }

func (r *heldRunner) Turn(ctx context.Context, _ agent.TurnRequest) (*agent.TurnResult, error) {
	close(r.started)
	<-ctx.Done()
	close(r.ended)
	return nil, ctx.Err()
}

func (*heldRunner) Interject(string) {}
