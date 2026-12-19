package transport

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"sync"
	"sync/atomic"
)

const sessionParam = "sessionId"

type SSE struct {
	ssePath     string
	messagePath string
	session     string
	maxSize     int

	in      chan []byte
	out     chan []byte
	done    chan struct{}
	sessEnd chan struct{}

	connected   atomic.Bool
	closed      atomic.Bool
	closeOnce   sync.Once
	sessEndOnce sync.Once
}

type SSEConfig struct {
	SSEPath      string
	MessagePath  string
	MaxFrameSize int
}

func NewSSE(cfg SSEConfig) *SSE {
	if cfg.SSEPath == "" {
		cfg.SSEPath = "/sse"
	}
	if cfg.MessagePath == "" {
		cfg.MessagePath = "/message"
	}
	if cfg.MaxFrameSize == 0 {
		cfg.MaxFrameSize = DefaultMaxFrameSize
	}
	id := make([]byte, 16)
	if _, err := rand.Read(id); err != nil {
		panic("transport: crypto/rand failed: " + err.Error())
	}
	return &SSE{
		ssePath:     cfg.SSEPath,
		messagePath: cfg.MessagePath,
		session:     hex.EncodeToString(id),
		maxSize:     cfg.MaxFrameSize,
		in:          make(chan []byte, 16),
		out:         make(chan []byte, 64),
		done:        make(chan struct{}),
		sessEnd:     make(chan struct{}),
	}
}

func (s *SSE) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Method == http.MethodGet && r.URL.Path == s.ssePath:
		s.handleSSE(w, r)
	case r.Method == http.MethodPost && r.URL.Path == s.messagePath:
		s.handleMessage(w, r)
	default:
		http.NotFound(w, r)
	}
}

func (s *SSE) handleSSE(w http.ResponseWriter, r *http.Request) {
	if s.closed.Load() {
		http.Error(w, "transport closed", http.StatusGone)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	if !s.connected.CompareAndSwap(false, true) {
		http.Error(w, "session already active", http.StatusConflict)
		return
	}
	defer func() {
		s.connected.Store(false)
		s.sessEndOnce.Do(func() { close(s.sessEnd) })
	}()

	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)

	fmt.Fprintf(w, "event: endpoint\ndata: %s?%s=%s\n\n", s.messagePath, sessionParam, s.session)
	flusher.Flush()

	for {
		select {
		case frame := <-s.out:
			fmt.Fprintf(w, "event: message\ndata: %s\n\n", frame)
			flusher.Flush()
		case <-r.Context().Done():
			return
		case <-s.done:
			return
		}
	}
}

func (s *SSE) handleMessage(w http.ResponseWriter, r *http.Request) {
	if s.closed.Load() {
		http.Error(w, "transport closed", http.StatusGone)
		return
	}
	if got := r.URL.Query().Get(sessionParam); subtle.ConstantTimeCompare([]byte(got), []byte(s.session)) != 1 {
		http.Error(w, "unknown session: POST to the endpoint the stream's first event named", http.StatusForbidden)
		return
	}
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		http.Error(w, "Content-Type must be application/json", http.StatusUnsupportedMediaType)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, int64(s.maxSize))
	body, err := io.ReadAll(r.Body)
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			http.Error(w, ErrFrameTooLarge.Error(), http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "read error", http.StatusBadRequest)
		return
	}
	select {
	case s.in <- body:
		w.WriteHeader(http.StatusAccepted)
	case <-s.done:
		http.Error(w, "transport closed", http.StatusGone)
	case <-r.Context().Done():
	}
}

func (s *SSE) Send(ctx context.Context, frame []byte) error {
	if s.closed.Load() {
		return ErrClosed
	}
	cp := make([]byte, len(frame))
	copy(cp, frame)
	select {
	case s.out <- cp:
		return nil
	case <-s.done:
		return ErrClosed
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *SSE) Recv(ctx context.Context) ([]byte, error) {
	if s.closed.Load() {
		return nil, ErrClosed
	}
	select {
	case frame := <-s.in:
		return frame, nil
	case <-s.sessEnd:
		return nil, io.EOF
	case <-s.done:
		return nil, ErrClosed
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (s *SSE) Close() error {
	if !s.closed.CompareAndSwap(false, true) {
		return nil
	}
	s.closeOnce.Do(func() { close(s.done) })
	return nil
}

var _ Transport = (*SSE)(nil)
