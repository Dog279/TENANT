package capture

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"tenant/internal/lifecycle"
	"tenant/internal/logs/event"
	"tenant/internal/procprotect"
	"tenant/internal/runtrace"
)

const (
	EnvTrace    = "TENANT_TRACE_ID"
	EnvActivity = "TENANT_ACTIVITY_ID"
)

const (
	burst   = 200
	perSec  = 2.0
	maxLine = 16 << 10
)

type Child struct {
	ctx  context.Context
	log  string
	tags []any

	mu      sync.Mutex
	started time.Time
	running bool
	partial []byte
	cut     bool
	tokens  float64
	refill  time.Time
	dropped int
	comp    *lifecycle.Comp
}

func New(ctx context.Context, log string, tags ...any) *Child {
	now := time.Now()
	return &Child{ctx: ctx, log: log, tags: tags, started: now, tokens: burst, refill: now}
}

func (c *Child) Env() []string {
	var env []string
	if id := runtrace.IDFromContext(c.ctx); id != "" {
		env = append(env, EnvTrace+"="+id)
	}
	if id := event.ActivityFromContext(c.ctx); id != "" {
		env = append(env, EnvActivity+"="+id)
	}
	return env
}

func (c *Child) Started(kv ...any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.start(kv)
}

func (c *Child) start(kv []any) {
	c.started, c.running = time.Now(), true
	c.comp = lifecycle.Track(c.ctx, c.name(), lifecycle.Child, c.log, lifecycle.Running, nil)
	c.file(event.Info, "process started", kv)
}

func (c *Child) name() string {
	if len(c.tags) > 1 {
		if s, ok := c.tags[1].(string); ok && s != "" {
			return s
		}
	}
	return c.log
}

func (c *Child) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := len(p)
	for len(p) > 0 {
		i := bytes.IndexByte(p, '\n')
		if i < 0 {
			c.add(p)
			break
		}
		c.add(p[:i])
		if !c.cut {
			c.line()
		}
		c.cut = false
		p = p[i+1:]
	}
	return n, nil
}

func (c *Child) add(p []byte) {
	if c.cut {
		return
	}
	if room := maxLine - len(c.partial); len(p) >= room {
		c.partial = append(c.partial, p[:room]...)
		c.line()
		c.cut = true
		return
	}
	c.partial = append(c.partial, p...)
}

func (c *Child) line() {
	s := strings.TrimSuffix(string(c.partial), "\r")
	c.partial = c.partial[:0]
	if strings.TrimSpace(s) == "" {
		return
	}
	now := time.Now()
	c.tokens = min(burst, c.tokens+now.Sub(c.refill).Seconds()*perSec)
	c.refill = now
	if c.tokens < 1 {
		c.dropped++
		return
	}
	c.tokens--
	c.flushDropped()
	c.file(event.Info, s, []any{"stream", "stderr"})
}

func (c *Child) flushDropped() {
	if c.dropped > 0 {
		c.file(event.Warning, "suppressed "+strconv.Itoa(c.dropped)+" lines of stderr (rate limit)", []any{"suppressed", c.dropped})
		c.dropped = 0
	}
}

func (c *Child) Exited(err error, kv ...any) {
	c.mu.Lock()
	if !c.cut {
		c.line()
	}
	c.partial, c.cut = nil, false
	c.flushDropped()
	running, took, comp := c.running, time.Since(c.started), c.comp
	c.mu.Unlock()

	lvl, msg := event.Info, "process exited"
	var fields []any
	var code interface{ ExitCode() int }
	switch {
	case err == nil:
		fields = append(fields, "exit", 0)
	case !running:
		lvl, msg = event.Warning, "process did not start: "+err.Error()
	default:
		msg += ": " + err.Error()
		if errors.As(err, &code) {
			fields = append(fields, "exit", code.ExitCode())
		}
		if errors.Is(c.ctx.Err(), context.Canceled) {
			fields = append(fields, "cancelled", true)
		} else {
			lvl = event.Warning
		}
	}
	if running {
		fields = append(fields, "duration", took)
	}
	c.file(lvl, msg, append(fields, kv...))
	st := lifecycle.Stopped
	if lvl == event.Warning {
		st = lifecycle.Failed
	}
	switch {
	case comp != nil:
		comp.Set(st, err)
	case st == lifecycle.Failed:
		lifecycle.Track(c.ctx, c.name(), lifecycle.Child, c.log, st, err)
	}
}

func (c *Child) Run(cmd *exec.Cmd) error {
	if env := c.Env(); len(env) > 0 {
		if cmd.Env == nil {
			cmd.Env = os.Environ()
		}
		cmd.Env = slices.Concat(cmd.Env, env)
	}
	c.mu.Lock()
	if err := procprotect.Start(cmd); err != nil {
		c.mu.Unlock()
		c.Exited(err)
		return err
	}
	c.start([]any{"pid", cmd.Process.Pid})
	c.mu.Unlock()
	err := cmd.Wait()
	c.Exited(err)
	return err
}

func (c *Child) file(lvl event.Level, msg string, kv []any) {
	event.Line(c.ctx, c.log, lvl, msg, slices.Concat(c.tags, kv)...)
}
