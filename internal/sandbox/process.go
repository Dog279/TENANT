package sandbox

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"tenant/internal/procprotect"
)

type Process struct {
	cmd        *exec.Cmd
	stdin      io.WriteCloser
	stdout     io.ReadCloser
	stderr     *tailBuffer
	done       chan struct{}
	err        error
	release    func()
	kill       func() error
	killed     atomic.Bool
	asked      atomic.Bool
	closing    func()
	pauseBeats atomic.Bool
	container  string
}

type Starter interface {
	Start(ctx context.Context, argv []string, pol Policy) (*Process, error)
}

const StderrTail = 8 << 10

func Start(ctx context.Context, b Backend, argv []string, pol Policy) (*Process, error) {
	if len(argv) == 0 || strings.TrimSpace(argv[0]) == "" {
		return nil, errors.New("sandbox: empty command")
	}
	s, ok := b.(Starter)
	if !ok {
		return nil, fmt.Errorf("sandbox: the %s backend cannot run a long-lived process", b.Name())
	}
	return s.Start(ctx, argv, pol)
}

func startProcess(c *exec.Cmd, stderr io.Writer, afterStart func(pid int) error, beforeReap func(pid int), release func()) (p *Process, err error) {
	procprotect.Child(c)
	procprotect.Ordinary(func() { p, err = startProcessHere(c, stderr, afterStart, beforeReap, release) })
	return p, err
}

func startProcessHere(c *exec.Cmd, stderr io.Writer, afterStart func(pid int) error, beforeReap func(pid int), release func()) (*Process, error) {
	cleanup := func() {
		if release != nil {
			release()
		}
	}
	stdin, err := c.StdinPipe()
	if err != nil {
		cleanup()
		return nil, err
	}
	stdoutR, stdoutW, err := os.Pipe()
	if err != nil {
		cleanup()
		return nil, err
	}
	c.Stdout = stdoutW
	tail := &tailBuffer{max: StderrTail}
	c.Stderr = tail
	if stderr != nil {
		c.Stderr = io.MultiWriter(tail, stderr)
	}
	if err := c.Start(); err != nil {
		stdoutR.Close()
		stdoutW.Close()
		cleanup()
		return nil, fmt.Errorf("sandbox: start %s: %w", c.Path, err)
	}
	stdoutW.Close()
	if afterStart != nil {
		if err := afterStart(c.Process.Pid); err != nil {
			_ = c.Process.Kill()
			_ = c.Wait()
			stdoutR.Close()
			cleanup()
			return nil, err
		}
	}
	p := &Process{cmd: c, stdin: stdin, stdout: &eofCloser{File: stdoutR}, stderr: tail, done: make(chan struct{}), release: release}
	go func() {
		if beforeReap != nil {
			beforeReap(c.Process.Pid)
		}
		p.err = c.Wait()
		cleanup()
		close(p.done)
	}()
	return p, nil
}

func (p *Process) Stdin() io.WriteCloser { return p.stdin }

func (p *Process) Stdout() io.ReadCloser { return p.stdout }

func (p *Process) Stderr() string { return p.stderr.String() }

func (p *Process) Pid() int { return p.cmd.Process.Pid }

func (p *Process) Done() <-chan struct{} { return p.done }

func (p *Process) Wait() error {
	<-p.done
	return p.err
}

func (p *Process) Killed() bool { return p.killed.Load() }

func (p *Process) Asked() bool { return p.asked.Load() }

func (p *Process) Close(grace time.Duration) error {
	p.asked.Store(true)
	if p.closing != nil {
		p.closing()
	}
	_ = p.stdin.Close()
	select {
	case <-p.done:
		return nil
	case <-time.After(grace):
	}
	p.killed.Store(true)
	if p.kill != nil {
		_ = p.kill()
	} else {
		_ = p.cmd.Process.Kill()
	}
	select {
	case <-p.done:
		_ = p.stdout.Close()
		return nil
	case <-time.After(grace):
		return errors.New("sandbox: process did not exit after kill")
	}
}

type eofCloser struct {
	*os.File
	closed atomic.Bool
}

func (e *eofCloser) Read(b []byte) (int, error) {
	if e.closed.Load() {
		return 0, io.EOF
	}
	n, err := e.File.Read(b)
	if errors.Is(err, io.EOF) && !e.closed.Swap(true) {
		_ = e.File.Close()
	}
	return n, err
}

func (e *eofCloser) Close() error {
	if !e.closed.Swap(true) {
		go e.File.Close()
	}
	return nil
}

type tailBuffer struct {
	mu  sync.Mutex
	max int
	b   []byte
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, p...)
	if over := len(t.b) - t.max; over > 0 {
		t.b = append(t.b[:0], t.b[over:]...)
	}
	return len(p), nil
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.b)
}

func posixLimitArgv(argv []string, l Limits) []string {
	var steps []string
	if l.MemoryBytes > 0 {
		kb := (l.MemoryBytes + 1023) / 1024
		steps = append(steps, "ulimit -v "+strconv.FormatInt(kb, 10)+" || exit 125")
	}
	if l.CPU > 0 {
		secs := int64((l.CPU + time.Second - 1) / time.Second)
		steps = append(steps, "ulimit -t "+strconv.FormatInt(secs, 10)+" || exit 125")
	}
	if len(steps) == 0 {
		return argv
	}
	script := strings.Join(steps, "; ") + `; exec "$@"`
	return append([]string{"/bin/sh", "-c", script, "sh"}, argv...)
}

func StartLimits(b Backend) []string {
	switch b.Name() {
	case "host":
		return nil
	case "jobobject":
		return []string{"memory", "cpu", "processes"}
	}
	return []string{"memory", "cpu"}
}
