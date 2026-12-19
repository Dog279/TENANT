package lifecycle

import (
	"context"
	"sort"
	"strconv"
	"sync"
	"time"

	"tenant/internal/logs/catalog"
	"tenant/internal/logs/event"
)

type Kind string

const (
	Subsystem Kind = "subsystem"
	Connector Kind = "connector"
	Server    Kind = "server"
	Child     Kind = "child"
	Job       Kind = "job"
)

type State string

const (
	Starting State = "starting"
	Running  State = "running"
	Degraded State = "degraded"
	Stopped  State = "stopped"
	Failed   State = "failed"
)

type Component struct {
	Name     string    `json:"name"`
	Kind     Kind      `json:"kind"`
	Log      string    `json:"log"`
	State    State     `json:"state"`
	Since    time.Time `json:"since"`
	Started  time.Time `json:"started,omitzero"`
	Error    string    `json:"error,omitempty"`
	Activity string    `json:"activity,omitempty"`
}

type Comp struct {
	key  string
	base context.Context
	ctx  context.Context
	c    Component
}

var reg = struct {
	sync.Mutex
	m   map[string]*Comp
	seq uint64
}{m: map[string]*Comp{}}

func Track(ctx context.Context, name string, kind Kind, log string, st State, err error) *Comp {
	if ctx == nil {
		ctx = context.Background()
	}
	reg.Lock()
	key := name
	if kind == Child {
		reg.seq++
		key += "#" + strconv.FormatUint(reg.seq, 10)
	}
	c := reg.m[key]
	if c == nil {
		c = &Comp{key: key}
		reg.m[key] = c
	}
	c.c.Name, c.c.Kind, c.c.Log = name, kind, log
	if !c.live() {
		c.base, c.ctx = ctx, ctx
	}
	reg.Unlock()
	c.Set(st, err)
	return c
}

func (c *Comp) live() bool {
	return c.c.State == Starting || c.c.State == Running || c.c.State == Degraded
}

func (c *Comp) Set(st State, err error) {
	var msg string
	if err != nil {
		msg = err.Error()
	}
	reg.Lock()
	defer reg.Unlock()
	if st == c.c.State && (err == nil || msg == c.c.Error) {
		return
	}
	now := time.Now().UTC()
	begin := !c.live() && (st == Starting || st == Running || st == Degraded)
	var uptime time.Duration
	if !c.c.Started.IsZero() {
		uptime = now.Sub(c.c.Started).Round(time.Second)
	}
	c.c.State, c.c.Since = st, now
	if err != nil {
		c.c.Error = msg
	}

	kv := []any{"component", c.c.Name, "kind", string(c.c.Kind), "log", c.c.Log}
	var d *event.Def
	switch st {
	case Starting:
		d = catalog.CompStarting
	case Running:
		d = catalog.CompRunning
	case Degraded:
		d, kv = catalog.CompDegraded, append(kv, "err", msg)
	case Stopped:
		d, kv = catalog.CompStopped, append(kv, "uptime", uptime)
	default:
		d, kv = catalog.CompFailed, append(kv, "err", msg, "uptime", uptime)
		if c.c.Kind == Child {
			d = catalog.ChildFailed
		}
	}
	switch {
	case begin:
		c.c.Started = now
		c.ctx, _ = event.Start(c.base, d, kv...)
		c.c.Activity = event.ActivityFromContext(c.ctx)
	case st == Stopped || st == Failed:
		c.c.Started = time.Time{}
		d.Log(c.ctx, kv...)
		if c.c.Kind == Child {
			delete(reg.m, c.key)
		}
	default:
		d.Log(c.ctx, kv...)
	}
}

func (g *Group) StartFunc(stage Stage, name string, kind Kind, log string, stop func()) {
	c := Track(context.Background(), name, kind, log, Running, nil)
	g.AddFunc(stage, name, func() { stop(); c.Set(Stopped, nil) })
}

func Components() []Component {
	reg.Lock()
	out := make([]Component, 0, len(reg.m))
	for _, c := range reg.m {
		out = append(out, c.c)
	}
	reg.Unlock()
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Kind != b.Kind {
			return a.Kind > b.Kind
		}
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		return a.Started.Before(b.Started)
	})
	return out
}
