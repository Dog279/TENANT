package event

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

type Level int8

const (
	Critical Level = 1 + iota
	Error
	Warning
	Info
	Verbose
)

var levelNames = [...]string{Critical: "critical", Error: "error", Warning: "warning", Info: "info", Verbose: "verbose"}

func (l Level) String() string {
	if l >= Critical && l <= Verbose {
		return levelNames[l]
	}
	return "level(" + strconv.Itoa(int(l)) + ")"
}

func ParseLevel(s string) (Level, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "critical":
		return Critical, true
	case "error", "err":
		return Error, true
	case "warning", "warn":
		return Warning, true
	case "info":
		return Info, true
	case "verbose", "debug":
		return Verbose, true
	}
	return 0, false
}

func (l Level) Slog() slog.Level {
	switch l {
	case Critical:
		return slog.LevelError + 4
	case Error:
		return slog.LevelError
	case Warning:
		return slog.LevelWarn
	case Verbose:
		return slog.LevelDebug
	}
	return slog.LevelInfo
}

func LevelFromSlog(l slog.Level) Level {
	switch {
	case l >= slog.LevelError+4:
		return Critical
	case l >= slog.LevelError:
		return Error
	case l >= slog.LevelWarn:
		return Warning
	case l >= slog.LevelInfo:
		return Info
	}
	return Verbose
}

type Channel uint8

const (
	Operational Channel = iota
	Diagnostic
)

const (
	OpStart = "start"
	OpStop  = "stop"
	OpFail  = "fail"
)

type Field struct {
	Key       string
	Value     any
	Sensitive bool
}

const Masked = "«sensitive»"

func (f Field) Text() string {
	switch v := f.Value.(type) {
	case string:
		return v
	case int64:
		return strconv.FormatInt(v, 10)
	case float64:
		return strconv.FormatFloat(v, 'g', -1, 64)
	case bool:
		return strconv.FormatBool(v)
	case time.Time:
		return v.Format(time.RFC3339Nano)
	case time.Duration:
		return v.String()
	case json.RawMessage:
		return string(v)
	case nil:
		return ""
	}
	return fmt.Sprint(f.Value)
}

func value(v any) any {
	switch x := v.(type) {
	case nil, string, int64, bool, time.Duration, json.RawMessage:
		return x
	case float64:
		return finite(x)
	case time.Time:
		return x.UTC()
	case int:
		return int64(x)
	case error:
		return x.Error()
	case fmt.Stringer:
		return x.String()
	case []byte:
		return string(x)
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.String:
		return rv.String()
	case reflect.Bool:
		return rv.Bool()
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return rv.Int()
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		if u := rv.Uint(); u <= math.MaxInt64 {
			return int64(u)
		}
		return strconv.FormatUint(rv.Uint(), 10)
	case reflect.Float32, reflect.Float64:
		return finite(rv.Float())
	}
	if b, err := json.Marshal(v); err == nil {
		return json.RawMessage(b)
	}
	return fmt.Sprint(v)
}

func finite(f float64) any {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return strconv.FormatFloat(f, 'g', -1, 64)
	}
	return f
}

type Correlation struct {
	TraceID    string
	ActivityID string
	RelatedID  string
	SessionID  string
	ApprovalID string
	ToolCallID string
}

type Process struct {
	PID     int
	Role    string
	BootID  string
	Host    string
	Version string
}

type Event struct {
	Seq            uint64
	Log, Provider  string
	ID             uint32
	Version        uint8
	Time           time.Time
	Level          Level
	Channel        Channel
	Task, Opcode   string
	Keywords       []string
	Msg            string
	Data           []Field
	Corr           Correlation
	Actor, Surface string
	Proc           Process
}

type Emitter interface {
	Emit(ctx context.Context, e *Event)
	Audit(ctx context.Context, e *Event) error
}

var emitter atomic.Pointer[Emitter]

func Install(em Emitter) {
	if em == nil {
		emitter.Store(nil)
		return
	}
	emitter.Store(&em)
}

var ErrNoEmitter = errors.New("event: no emitter installed; the record was not written")

func (d *Def) Log(ctx context.Context, kv ...any) { emit(ctx, d.build(ctx, "", kv)) }

func Line(ctx context.Context, log string, lvl Level, msg string, kv ...any) {
	d := Def{spec: Spec{Provider: log, Log: log, Level: lvl}}
	e := d.build(ctx, "", kv)
	e.Msg = msg
	emit(ctx, e)
}

func (d *Def) Build(ctx context.Context, kv ...any) *Event { return d.build(ctx, "", kv) }

func (d *Def) Audit(ctx context.Context, kv ...any) error {
	em := emitter.Load()
	if em == nil {
		return ErrNoEmitter
	}
	return (*em).Audit(ctx, d.build(ctx, "", kv))
}

const badKey = "!BADKEY"

func (d *Def) build(ctx context.Context, op string, kv []any) *Event {
	s := &d.spec
	e := &Event{
		Log: s.Log, Provider: s.Provider, ID: s.ID, Time: time.Now().UTC(),
		Level: s.Level, Channel: s.Channel, Task: s.Task, Opcode: op, Keywords: s.Keywords,
		Data: make([]Field, 0, (len(kv)+1)/2),
		Corr: Correlation{ActivityID: ActivityFromContext(ctx)},
	}
	if ctx != nil {
		if log, ok := ctx.Value(logKey(s.Provider)).(string); ok {
			e.Log = log
		}
	}
	for len(kv) > 0 {
		key, ok := kv[0].(string)
		if !ok || len(kv) == 1 {
			e.Data = append(e.Data, Field{Key: badKey, Value: value(kv[0])})
			kv = kv[1:]
			continue
		}
		e.Data = append(e.Data, Field{Key: key, Value: value(kv[1]), Sensitive: slices.Contains(s.Sensitive, key)})
		kv = kv[2:]
	}
	attribute(ctx, e)
	e.Msg = d.render(e)
	return e
}

func emit(ctx context.Context, e *Event) {
	if em := emitter.Load(); em != nil {
		(*em).Emit(ctx, e)
		return
	}
	Fallback(ctx, e)
}

func Fallback(ctx context.Context, e *Event) {
	if e.Level > Warning {
		return
	}
	attrs := make([]slog.Attr, 0, len(e.Data)+3)
	attrs = append(attrs, slog.String("log", e.Log), slog.String("event", e.Provider+"/"+strconv.FormatUint(uint64(e.ID), 10)))
	if e.Opcode != "" {
		attrs = append(attrs, slog.String("opcode", e.Opcode))
	}
	for _, f := range e.Data {
		if f.Sensitive {
			attrs = append(attrs, slog.String(f.Key, Masked))
		} else {
			attrs = append(attrs, slog.Any(f.Key, f.Value))
		}
	}
	slog.Default().LogAttrs(ctx, e.Level.Slog(), e.Msg, attrs...)
}

type activityKey struct{}

func ActivityFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	id, _ := ctx.Value(activityKey{}).(string)
	return id
}

type logKey string

func WithLog(ctx context.Context, p *Provider, log string) context.Context {
	if !ValidName(log) {
		return ctx
	}
	return context.WithValue(ctx, logKey(p.Name), log)
}

type Activity struct {
	d     *Def
	ctx   context.Context
	kv    []any
	start time.Time
}

func Start(ctx context.Context, d *Def, kv ...any) (context.Context, *Activity) {
	start := time.Now()
	parent := ActivityFromContext(ctx)
	ctx = context.WithValue(ctx, activityKey{}, newID())
	e := d.build(ctx, OpStart, kv)
	e.Corr.RelatedID = parent
	emit(ctx, e)
	return ctx, &Activity{d: d, ctx: ctx, kv: kv, start: start}
}

func (a *Activity) End(errp *error, kv ...any) {
	kv = append(append(a.kv[:len(a.kv):len(a.kv)], kv...), "duration", time.Since(a.start))
	op := OpStop
	var err error
	if errp != nil {
		err = *errp
	}
	if err != nil {
		op = OpFail
		kv = append(kv, "error", err)
	}
	e := a.d.build(a.ctx, op, kv)
	if err != nil && e.Level > Error {
		e.Level = Error
	}
	emit(a.ctx, e)
}

func newID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
