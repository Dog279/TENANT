package transport

import (
	"context"
	"errors"
)

type Transport interface {
	Send(ctx context.Context, frame []byte) error

	Recv(ctx context.Context) ([]byte, error)

	Close() error
}

var (
	ErrClosed = errors.New("transport: closed")

	ErrFrameTooLarge = errors.New("transport: frame exceeds size limit")
)
