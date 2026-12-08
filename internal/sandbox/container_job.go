package sandbox

// container_job.go: a background job in a container of its own (TEN-575,
// docs/plans/exec-depth-plan.md). The container's process 1 is a supervisor
// (container_supervisor.py) and the job is its child. Tenant sends the
// supervisor a heartbeat over the container's attached stdin; the supervisor
// ends the container when that stream closes (Tenant is gone) or when the
// heartbeats stop (Tenant hangs). A container job therefore does not outlive
// its Tenant, even one that never starts again.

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

// The heartbeat (operator's ruling, 2026-12-05): a slow cadence, and three
// missed in a row end the container. When Tenant's process dies the stream
// closes and the container ends at once; the heartbeat covers a Tenant that
// is alive but silent. Tests shorten them.
var (
	jobBeatEvery  = 30 * time.Second
	jobBeatMisses = 3
	// jobDeathWatch turns the host-side watcher on; the live tests turn it
	// off to show the supervisor alone ends the container.
	jobDeathWatch = true
)

// jobLostTenantExit is the supervisor's exit status when Tenant is gone, and
// jobSupervisorBroken when it could not do its job and failed closed.
const (
	jobLostTenantExit   = 117
	jobSupervisorBroken = 125
)

// beatChainLen is how many heartbeats one job may receive: a year at the
// default cadence. A job that outlives it loses its heartbeats and ends.
const (
	beatChainLen   = 1 << 20
	beatCheckpoint = 1 << 10
)

// beatChain is a one-way hash chain: value(k) is sha256 applied k times to a
// random seed. The supervisor is given value(n) only; heartbeat i is
// value(n-i), which hashes to the one before it. Nothing in the container can
// make the next value. Checkpoints every beatCheckpoint values keep each
// heartbeat at most that many hashes.
type beatChain struct {
	marks [][32]byte // marks[j] = value(j*beatCheckpoint)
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

// next is the next heartbeat, or false once the chain is spent.
func (c *beatChain) next() (string, bool) {
	if c.i >= c.n {
		return "", false
	}
	c.i++
	v := c.value(c.n - c.i)
	return hex.EncodeToString(v[:]), true
}

// frameStream is the supervisor's stdin: heartbeats and the job's own input,
// one frame per line, written whole under one lock.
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

// Write is the job's stdin as os_process write sees it.
func (f *frameStream) Write(p []byte) (int, error) {
	if err := f.frame("D " + base64.StdEncoding.EncodeToString(p)); err != nil {
		return 0, err
	}
	return len(p), nil
}

// Close closes the stream itself: the supervisor sees it end and ends the
// container, which is what closing a job's stdin means (Process.Close).
func (f *frameStream) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.w.Close()
}

// JobStarter is a backend that starts a background job itself rather than
// through Start, because the job needs more around it than a process.
type JobStarter interface {
	StartJob(ctx context.Context, cmd Command, pol Policy) (*Process, error)
}

// StartJob starts a background job on b under pol: a container job with its
// supervisor where b is the container backend, else Start. Unlike Run, a job
// given Args runs them directly even when Shell is set: Shell then only names
// the job in records (the code runner's long argv is not a name).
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

// StartJob runs cmd.Shell under the container's own sh, supervised. The job
// has no wall clock: it runs until it ends, is killed, or loses its Tenant.
func (b *containerBackend) StartJob(ctx context.Context, cmd Command, pol Policy) (*Process, error) {
	if cmd.Shell == "" && len(cmd.Args) == 0 {
		return nil, errors.New("container: empty command")
	}
	// No work dir: a fresh scratch one, as Run gives a command, gone with the job.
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
	// Not tied to ctx: a background job outlives the call that started it.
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
	// Second layer: if Tenant dies, a watcher kills the container by name at
	// once, besides the supervisor seeing its stream close. There is no
	// watcher on Windows, where the supervisor alone does it.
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

// supervisorMount is this Tenant's supervisor for the engine's architecture,
// as a read-only mount at supervisorInContainer.
func (b *containerBackend) supervisorMount(ctx context.Context) (mount, error) {
	arch := engineArch(runtime.GOARCH) // Docker Desktop's VM runs the host's architecture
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

// heartbeat sends the supervisor one heartbeat at once and then one every
// jobBeatEvery until the job ends.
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

// JobEndedWhy explains a container job's exit status that its supervisor set,
// or "" for any other. asked says Tenant itself ended the job
// (Process.Asked). Closing a job closes its container's input, which is all
// its supervisor can see, so it reports the loss of contact it reports when
// Tenant is gone; a job that was killed on purpose did not lose anybody.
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
