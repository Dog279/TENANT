package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"

	"tenant/internal/mcp/transport"
)

var ErrSessionClosed = errors.New("mcp: session closed")

var ErrPeerCancelled = errors.New("mcp: the peer cancelled the request")

type Handler interface {
	HandleRequest(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, error)
	HandleNotification(ctx context.Context, method string, params json.RawMessage)
}

type nopHandler struct{}

func (nopHandler) HandleRequest(_ context.Context, method string, _ json.RawMessage) (json.RawMessage, error) {
	return nil, NewError(ErrMethodNotFound, "no handler installed for "+method)
}
func (nopHandler) HandleNotification(_ context.Context, _ string, _ json.RawMessage) {}

type Session struct {
	t       transport.Transport
	handler Handler

	nextID  atomic.Int64
	pending sync.Map

	inflight      sync.Map
	progressSinks sync.Map

	bufPool sync.Pool

	closeOnce sync.Once
	closeCh   chan struct{}
	closeErr  error

	pumpCancel context.CancelFunc
}

func NewSession(t transport.Transport, handler Handler) *Session {
	if handler == nil {
		handler = nopHandler{}
	}
	return &Session{
		t:       t,
		handler: handler,
		closeCh: make(chan struct{}),
		bufPool: sync.Pool{New: func() any { return new(bytes.Buffer) }},
	}
}

func (s *Session) Start(ctx context.Context) {
	pumpCtx, cancel := context.WithCancel(ctx)
	s.pumpCancel = cancel
	go s.readPump(pumpCtx)
}

func (s *Session) Done() <-chan struct{} { return s.closeCh }

func (s *Session) Err() error {
	select {
	case <-s.closeCh:
		return s.closeErr
	default:
		return nil
	}
}

func (s *Session) Call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, error) {
	id := NewIntID(s.nextID.Add(1))
	key := string(id.Raw())
	ch := make(chan *Message, 1)
	s.pending.Store(key, ch)
	defer s.pending.Delete(key)

	if err := s.send(ctx, &Message{ID: &id, Method: method, Params: params}); err != nil {
		return nil, fmt.Errorf("mcp: send %s: %w", method, err)
	}

	select {
	case resp := <-ch:
		if resp.Error != nil {
			return nil, resp.Error
		}
		return resp.Result, nil
	case <-ctx.Done():
		s.sendCancelled(id.Raw(), ctx.Err())
		return nil, ctx.Err()
	case <-s.closeCh:
		return nil, s.closeErr
	}
}

func (s *Session) CallWithProgress(ctx context.Context, method string, params json.RawMessage,
	onProgress func(ProgressParams)) (json.RawMessage, error) {
	if onProgress == nil {
		return s.Call(ctx, method, params)
	}
	token := NewIntID(s.nextID.Add(1)).Raw()
	s.progressSinks.Store(string(token), onProgress)
	defer s.progressSinks.Delete(string(token))

	tagged, err := withProgressToken(params, token)
	if err != nil {
		return nil, err
	}
	return s.Call(ctx, method, tagged)
}

func (s *Session) SendProgress(ctx context.Context, token json.RawMessage, progress float64, total *float64, message string) error {
	b, err := json.Marshal(ProgressParams{ProgressToken: token, Progress: progress, Total: total, Message: message})
	if err != nil {
		return err
	}
	return s.Notify(ctx, MethodProgress, b)
}

func (s *Session) sendCancelled(requestID json.RawMessage, cause error) {
	reason := ""
	if cause != nil {
		reason = cause.Error()
	}
	b, err := json.Marshal(CancelledParams{RequestID: requestID, Reason: reason})
	if err != nil {
		return
	}
	_ = s.Notify(context.Background(), MethodCancelled, b)
}

func (s *Session) Notify(ctx context.Context, method string, params json.RawMessage) error {
	return s.send(ctx, &Message{Method: method, Params: params})
}

func (s *Session) Close() error {
	s.shutdown(ErrSessionClosed)
	return s.t.Close()
}

func CallTyped[Resp any](ctx context.Context, s *Session, method string, params any) (Resp, error) {
	var zero Resp
	var paramsRaw json.RawMessage
	if params != nil {
		b, err := json.Marshal(params)
		if err != nil {
			return zero, fmt.Errorf("mcp: marshal params for %s: %w", method, err)
		}
		paramsRaw = b
	}
	respRaw, err := s.Call(ctx, method, paramsRaw)
	if err != nil {
		return zero, err
	}
	if len(respRaw) == 0 {
		return zero, nil
	}
	var resp Resp
	if err := json.Unmarshal(respRaw, &resp); err != nil {
		return zero, fmt.Errorf("mcp: unmarshal result of %s: %w", method, err)
	}
	return resp, nil
}

func (s *Session) send(ctx context.Context, msg *Message) error {
	msg.Jsonrpc = jsonrpcVersion
	buf := s.bufPool.Get().(*bytes.Buffer)
	buf.Reset()
	defer s.bufPool.Put(buf)

	enc := json.NewEncoder(buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(msg); err != nil {
		return err
	}
	return s.t.Send(ctx, bytes.TrimRight(buf.Bytes(), "\n"))
}

func (s *Session) readPump(ctx context.Context) {
	defer s.Close()
	for {
		if ctx.Err() != nil {
			return
		}
		raw, err := s.t.Recv(ctx)
		if err != nil {
			if err == io.EOF || errors.Is(err, transport.ErrClosed) {
				s.shutdown(ErrSessionClosed)
			} else {
				s.shutdown(fmt.Errorf("mcp: read: %w", err))
			}
			return
		}
		var msg Message
		if err := json.Unmarshal(raw, &msg); err != nil {
			continue
		}
		s.dispatch(ctx, &msg)
	}
}

func (s *Session) dispatch(ctx context.Context, msg *Message) {
	switch {
	case msg.IsResponse():
		s.routeResponse(msg)
	case msg.IsRequest():
		reqCtx, cancel := context.WithCancelCause(ctx)
		s.inflight.Store(string(msg.ID.Raw()), &cancel)
		go s.handleRequest(ctx, reqCtx, &cancel, msg)
	case msg.IsNotification():
		switch msg.Method {
		case MethodCancelled:
			s.handleCancelled(msg.Params)
		case MethodProgress:
			s.handleProgress(msg.Params)
		default:
			go s.handler.HandleNotification(ctx, msg.Method, msg.Params)
		}
	default:
	}
}

func (s *Session) handleCancelled(params json.RawMessage) {
	var p CancelledParams
	if json.Unmarshal(params, &p) != nil || len(p.RequestID) == 0 {
		return
	}
	if v, ok := s.inflight.Load(string(p.RequestID)); ok {
		(*v.(*context.CancelCauseFunc))(ErrPeerCancelled)
	}
}

func (s *Session) handleProgress(params json.RawMessage) {
	var p ProgressParams
	if json.Unmarshal(params, &p) != nil || len(p.ProgressToken) == 0 {
		return
	}
	if v, ok := s.progressSinks.Load(string(p.ProgressToken)); ok {
		v.(func(ProgressParams))(p)
	}
}

func (s *Session) routeResponse(msg *Message) {
	key := string(msg.ID.Raw())
	v, ok := s.pending.LoadAndDelete(key)
	if !ok {
		return
	}
	select {
	case v.(chan *Message) <- msg:
	default:
	}
}

func (s *Session) handleRequest(ctx, reqCtx context.Context, cancel *context.CancelCauseFunc, msg *Message) {
	defer func() {
		s.inflight.CompareAndDelete(string(msg.ID.Raw()), cancel)
		(*cancel)(nil)
	}()
	if reqCtx.Err() != nil {
		return
	}

	result, err := s.handler.HandleRequest(reqCtx, msg.Method, msg.Params)
	resp := &Message{ID: msg.ID}
	if err != nil {
		var rpcErr *Error
		if errors.As(err, &rpcErr) {
			resp.Error = rpcErr
		} else {
			resp.Error = NewError(ErrInternalError, err.Error())
		}
	} else {
		resp.Result = result
	}
	if reqCtx.Err() != nil {
		return
	}
	_ = s.send(ctx, resp)
}

func withProgressToken(params, token json.RawMessage) (json.RawMessage, error) {
	obj := map[string]json.RawMessage{}
	if len(params) > 0 {
		if err := json.Unmarshal(params, &obj); err != nil {
			return nil, fmt.Errorf("mcp: progress requires object params: %w", err)
		}
	}
	meta, _ := json.Marshal(map[string]json.RawMessage{"progressToken": token})
	obj["_meta"] = meta
	return json.Marshal(obj)
}

func (s *Session) shutdown(cause error) {
	s.closeOnce.Do(func() {
		s.closeErr = cause
		close(s.closeCh)
		if s.pumpCancel != nil {
			s.pumpCancel()
		}
	})
}
