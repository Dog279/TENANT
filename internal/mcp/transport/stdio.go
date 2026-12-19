package transport

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"

	"tenant/internal/procprotect"
)

const DefaultMaxFrameSize = 4 * 1024 * 1024

type Stdio struct {
	in  io.ReadCloser
	out io.WriteCloser
	cmd *exec.Cmd

	br      *bufio.Reader
	wmu     sync.Mutex
	maxSize int
	closed  atomic.Bool
}

type StdioOption func(*Stdio)

func WithMaxFrameSize(n int) StdioOption {
	return func(s *Stdio) { s.maxSize = n }
}

func NewStdioSelf(opts ...StdioOption) *Stdio {
	return newStdio(os.Stdin, os.Stdout, nil, opts...)
}

func NewStdioStreams(r io.ReadCloser, w io.WriteCloser, opts ...StdioOption) *Stdio {
	return newStdio(r, w, nil, opts...)
}

func NewStdioProcess(cmd *exec.Cmd, opts ...StdioOption) (s *Stdio, err error) {
	procprotect.Child(cmd)
	procprotect.Ordinary(func() { s, err = newStdioProcess(cmd, opts...) })
	return s, err
}

func newStdioProcess(cmd *exec.Cmd, opts ...StdioOption) (*Stdio, error) {
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, err
	}
	if cmd.Stderr == nil {
		cmd.Stderr = os.Stderr
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, err
	}
	return newStdio(stdout, stdin, cmd, opts...), nil
}

func newStdio(r io.ReadCloser, w io.WriteCloser, cmd *exec.Cmd, opts ...StdioOption) *Stdio {
	s := &Stdio{
		in:      r,
		out:     w,
		cmd:     cmd,
		br:      bufio.NewReaderSize(r, 64*1024),
		maxSize: DefaultMaxFrameSize,
	}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

func (s *Stdio) Send(_ context.Context, frame []byte) error {
	if s.closed.Load() {
		return ErrClosed
	}
	s.wmu.Lock()
	defer s.wmu.Unlock()
	if _, err := s.out.Write(frame); err != nil {
		return err
	}
	if len(frame) == 0 || frame[len(frame)-1] != '\n' {
		if _, err := s.out.Write([]byte{'\n'}); err != nil {
			return err
		}
	}
	return nil
}

func (s *Stdio) Recv(_ context.Context) ([]byte, error) {
	if s.closed.Load() {
		return nil, ErrClosed
	}
	line, err := s.br.ReadBytes('\n')
	if err != nil {
		if s.closed.Load() {
			return nil, ErrClosed
		}
		return nil, err
	}
	if len(line) > s.maxSize {
		return nil, ErrFrameTooLarge
	}
	return bytes.TrimRight(line, "\r\n"), nil
}

func (s *Stdio) Close() error {
	if !s.closed.CompareAndSwap(false, true) {
		return nil
	}
	var errs []error
	if err := s.in.Close(); err != nil {
		errs = append(errs, err)
	}
	if err := s.out.Close(); err != nil {
		errs = append(errs, err)
	}
	if s.cmd != nil {
		if err := s.cmd.Wait(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
