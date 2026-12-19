package sandbox

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"sync"
	"time"
)

var (
	jobBeatEvery  = 30 * time.Second
	jobBeatMisses = 3
	jobDeathWatch = true
)

const (
	jobLostTenantExit   = 117
	jobSupervisorBroken = 125
)

const (
	beatChainLen   = 1 << 20
	beatCheckpoint = 1 << 10
)

type beatChain struct {
	marks [][32]byte
	n, i  int
}

func newBeatChain(n int) (*beatChain, error) {
	var v [32]byte
	if _, err := rand.Read(v[:]); err != nil {
		return nil, err
	}
	c := &beatChain{n: n}
	for k := 0; k <= n; k++ {
		if k%beatCheckpoint == 0 {
			c.marks = append(c.marks, v)
		}
		v = sha256.Sum256(v[:])
	}
	return c, nil
}

func (c *beatChain) value(k int) [32]byte {
	v := c.marks[k/beatCheckpoint]
	for j := 0; j < k%beatCheckpoint; j++ {
		v = sha256.Sum256(v[:])
	}
	return v
}

func (c *beatChain) anchor() string { v := c.value(c.n); return hex.EncodeToString(v[:]) }

func (c *beatChain) next() (string, bool) {
	if c.i >= c.n {
		return "", false
	}
	c.i++
	v := c.value(c.n - c.i)
	return hex.EncodeToString(v[:]), true
}

type frameStream struct {
	mu sync.Mutex
	w  io.WriteCloser
}

func (f *frameStream) frame(line string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, err := io.WriteString(f.w, line+"\n")
	return err
}

func (f *frameStream) Write(p []byte) (int, error) {
	if err := f.frame("D " + base64.StdEncoding.EncodeToString(p)); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (f *frameStream) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.w.Close()
}

type JobStarter interface {
	StartJob(ctx context.Context, cmd Command, pol Policy) (*Process, error)
}

func StartJob(ctx context.Context, b Backend, cmd Command, pol Policy) (*Process, error) {
	if j, ok := b.(JobStarter); ok {
		return j.StartJob(ctx, cmd, pol)
	}
	argv := cmd.Args
	if len(argv) == 0 {
		argv = ShellArgv(cmd.Shell)
	}
	return Start(ctx, b, argv, pol)
}

func (b *containerBackend) StartJob(ctx context.Context, cmd Command, pol Policy) (*Process, error) {
	if cmd.Shell == "" && len(cmd.Args) == 0 {
		return nil, errors.New("container: empty command")
	}
	dropScratch := func() {}
	if pol.WorkDir == "" {
		dir, err := scratchWorkDir()
		if err != nil {
			return nil, err
		}
		pol.WorkDir, dropScratch = dir, func() { os.RemoveAll(dir) }
	}
	spec, err := b.specFor(cmd, pol)
	if err != nil {
		dropScratch()
		return nil, err
	}
	b.settledIdentity(ctx).apply(&spec)
	chain, err := newBeatChain(beatChainLen)
	if err != nil {
		dropScratch()
		return nil, err
	}
	spec.limits.Wall = 0
	spec.argv = cmd.Args
	if spec.supervisorFile, err = b.supervisorMount(ctx); err != nil {
		dropScratch()
		return nil, err
	}
	spec.supervisor = []string{chain.anchor(), strconv.FormatFloat(jobBeatEvery.Seconds(), 'f', -1, 64), strconv.Itoa(jobBeatMisses)}
	argv, err := buildRunArgv(spec)
	if err != nil {
		dropScratch()
		return nil, err
	}
	c, err := b.command(context.Background(), argv...)
	if err != nil {
		dropScratch()
		return nil, err
	}
	name := spec.name
	stopWatch := func() {}
	release := func() {
		stopWatch()
		_ = b.reap(name)
		dropScratch()
	}
	p, err := startProcess(c, pol.Stderr, nil, nil, release)
	if err != nil {
		return nil, err
	}
	stream := &frameStream{w: p.stdin}
	p.stdin = stream
	p.container = name
	p.kill = func() error {
		err := b.reap(name)
		_ = p.cmd.Process.Kill()
		return err
	}
	if runtime.GOOS != "windows" && jobDeathWatch {
		if kc, err := b.command(context.Background(), "kill", name); err == nil {
			if stop, err := deathWatch(`exec "$@"`, append([]string{kc.Path}, kc.Args[1:]...), kc.Env); err == nil {
				stopWatch = stop
			}
		}
	}
	go heartbeat(p, stream, chain)
	return p, nil
}

func (b *containerBackend) supervisorMount(ctx context.Context) (mount, error) {
	arch := engineArch(runtime.GOARCH)
	if f, err := b.facts(ctx); err == nil && f != nil {
		if a := engineArch(f.engine.Architecture); a != "" {
			arch = a
		} else if f.engine.Architecture != "" {
			return mount{}, fmt.Errorf("container: no job supervisor for an engine on %s", f.engine.Architecture)
		}
	}
	path, err := supervisorPath(arch)
	if err != nil {
		return mount{}, err
	}
	m, err := containerMount(path, true)
	if err != nil {
		return mount{}, fmt.Errorf("container: the job supervisor's file: %w", err)
	}
	m.ctr = supervisorInContainer
	return m, nil
}

func heartbeat(p *Process, stream *frameStream, chain *beatChain) {
	t := time.NewTicker(jobBeatEvery)
	defer t.Stop()
	for {
		if !p.pauseBeats.Load() {
			v, ok := chain.next()
			if !ok || stream.frame("H "+v) != nil {
				return
			}
		}
		select {
		case <-p.done:
			return
		case <-t.C:
		}
	}
}

func JobEndedWhy(err error, asked bool) string {
	var ee *exec.ExitError
	if !errors.As(err, &ee) {
		return ""
	}
	switch ee.ExitCode() {
	case jobLostTenantExit:
		if asked {
			return ""
		}
		return "its container ended because it lost contact with Tenant"
	case jobSupervisorBroken:
		return "its container's supervisor could not start, so the job did not run"
	}
	return ""
}
