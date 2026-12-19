package tenantlog

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	Debug = slog.LevelDebug
	Info  = slog.LevelInfo
	Warn  = slog.LevelWarn
	Error = slog.LevelError
)

type Config struct {
	Source   string
	URL      string
	Token    string
	DataDir  string
	LogDir   string
	FileOnly bool
	Timeout  time.Duration
	Retry    time.Duration
	Defaults map[string]string
	MinLevel slog.Level
	Stderr   io.Writer
	Trace    string
	Activity string
}

type Logger struct {
	cfg    Config
	source string
	log    string
	httpc  *http.Client

	mu     sync.Mutex
	downAt time.Time
}

func New(source string) *Logger {
	l, err := NewWithConfig(Config{Source: source})
	if err != nil {
		panic("tenantlog: " + err.Error())
	}
	return l
}

func NewWithConfig(cfg Config) (*Logger, error) {
	src := NormalizeSource(cfg.Source)
	if src == "" {
		return nil, fmt.Errorf("source %q has no usable characters (letters, digits, . _ -)", cfg.Source)
	}
	disc := discover()
	if cfg.URL == "" {
		cfg.URL = disc.url
	}
	cfg.URL = strings.TrimRight(cfg.URL, "/")
	if !strings.HasPrefix(cfg.URL, "http://") && !strings.HasPrefix(cfg.URL, "https://") {
		cfg.URL = "http://" + cfg.URL
	}
	if cfg.Token == "" {
		cfg.Token = disc.token
	}
	if cfg.DataDir == "" {
		cfg.DataDir = disc.dataDir
	}
	if cfg.LogDir == "" {
		cfg.LogDir = filepath.Join(cfg.DataDir, "logs")
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 3 * time.Second
	}
	if cfg.Retry <= 0 {
		cfg.Retry = 30 * time.Second
	}
	if cfg.MinLevel == 0 {
		cfg.MinLevel = Info
	}
	if cfg.Trace == "" {
		cfg.Trace = disc.trace
	}
	if cfg.Activity == "" {
		cfg.Activity = disc.activity
	}
	return &Logger{cfg: cfg, source: src, log: LogName(src), httpc: &http.Client{Timeout: cfg.Timeout}}, nil
}

func (l *Logger) Source() string { return l.source }

func LogName(source string) string {
	s := NormalizeSource(source)
	if s != "" && !strings.HasPrefix(s, "ext.") {
		s = NormalizeSource("ext." + s)
	}
	return s
}

func (l *Logger) Sub(source string) *Logger {
	cfg := l.cfg
	cfg.Source = source
	n, err := NewWithConfig(cfg)
	if err != nil {
		panic("tenantlog: " + err.Error())
	}
	return n
}

func (l *Logger) Debug(msg string, kv ...any) { _ = l.Log(Debug, msg, kvFields(kv)) }
func (l *Logger) Info(msg string, kv ...any)  { _ = l.Log(Info, msg, kvFields(kv)) }
func (l *Logger) Warn(msg string, kv ...any)  { _ = l.Log(Warn, msg, kvFields(kv)) }
func (l *Logger) Error(msg string, kv ...any) { _ = l.Log(Error, msg, kvFields(kv)) }

func (l *Logger) Event(kind, msg string, fields map[string]string) error {
	f := map[string]string{}
	for k, v := range fields {
		f[k] = v
	}
	f["kind"] = kind
	lvl := Info
	if kind == "error" || strings.HasSuffix(kind, "_failed") {
		lvl = Error
	}
	return l.Log(lvl, msg, f)
}

func (l *Logger) Log(level slog.Level, msg string, fields map[string]string) error {
	e := l.entry(level, msg, fields)
	if l.cfg.Stderr != nil {
		fmt.Fprintln(l.cfg.Stderr, e.line())
	}
	body := e.json()
	if !l.cfg.FileOnly && l.hubOK() {
		err := l.post(body)
		if err == nil {
			return nil
		}
		var ce *connError
		if errors.As(err, &ce) {
			l.markDown()
		} else {
			_ = l.spool(body)
			return err
		}
	}
	return l.spool(body)
}

func (l *Logger) Ping() error {
	ctx, cancel := context.WithTimeout(context.Background(), l.cfg.Timeout)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, l.cfg.URL+"/healthz", nil)
	resp, err := l.httpc.Do(req)
	if err != nil {
		return fmt.Errorf("no hub at %s: %w", l.cfg.URL, err)
	}
	resp.Body.Close()
	req, _ = http.NewRequestWithContext(ctx, http.MethodGet, l.cfg.URL+"/api/logbook/views", nil)
	l.auth(req)
	resp, err = l.httpc.Do(req)
	if err != nil {
		return fmt.Errorf("hub at %s: %w", l.cfg.URL, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized {
		return fmt.Errorf("hub at %s is up but rejected the token (set Config.Token / TENANT_TOKEN to the hub's dashboard.auth or dashboard-auth-token)", l.cfg.URL)
	}
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("hub at %s answered HTTP %d", l.cfg.URL, resp.StatusCode)
	}
	return nil
}

func (l *Logger) Handler() slog.Handler { return &handler{l: l} }

type entry struct {
	at              time.Time
	source, log     string
	level           slog.Level
	msg             string
	fields          []field
	trace, activity string
}

type field struct{ key, value string }

const maxFieldBytes = 4096

func (l *Logger) entry(level slog.Level, msg string, fields map[string]string) entry {
	merged := make(map[string]string, len(fields)+len(l.cfg.Defaults))
	for k, v := range l.cfg.Defaults {
		merged[k] = v
	}
	for k, v := range fields {
		merged[k] = v
	}
	keys := make([]string, 0, len(merged))
	for k := range merged {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	e := entry{at: time.Now(), source: l.source, log: l.log, level: level, msg: capValue(msg, maxFieldBytes),
		trace: l.cfg.Trace, activity: l.cfg.Activity}
	for _, k := range keys {
		e.fields = append(e.fields, field{key: cleanKey(k), value: capValue(merged[k], maxFieldBytes)})
	}
	return e
}

func (l *Logger) auth(req *http.Request) {
	if l.cfg.Token != "" {
		req.Header.Set("Authorization", "Bearer "+l.cfg.Token)
	}
}

func (l *Logger) post(body []byte) error {
	ctx, cancel := context.WithTimeout(context.Background(), l.cfg.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, l.cfg.URL+"/api/events", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	l.auth(req)
	resp, err := l.httpc.Do(req)
	if err != nil {
		return &connError{err}
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("hub rejected the line: HTTP %d %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	return nil
}

type connError struct{ err error }

func (c *connError) Error() string { return c.err.Error() }
func (c *connError) Unwrap() error { return c.err }

func (l *Logger) hubOK() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.downAt.IsZero() || time.Since(l.downAt) > l.cfg.Retry
}

func (l *Logger) markDown() {
	l.mu.Lock()
	l.downAt = time.Now()
	l.mu.Unlock()
}

var spooled atomic.Int64

func (l *Logger) spool(body []byte) error {
	dir := filepath.Join(l.cfg.LogDir, "spool")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	name := filepath.Join(dir, fmt.Sprintf("%s-%d-%d-%d", l.source, time.Now().UnixNano(), os.Getpid(), spooled.Add(1)))
	f, err := os.OpenFile(name+".tmp", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(append(body, '\n'))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(name+".tmp", name+".ndjson")
	}
	if err != nil {
		_ = os.Remove(name + ".tmp")
	}
	return err
}

func (e entry) json() []byte {
	var b bytes.Buffer
	b.WriteString(`{"time":`)
	b.Write(jsonString(e.at.UTC().Format(time.RFC3339Nano)))
	b.WriteString(`,"log":`)
	b.Write(jsonString(e.log))
	b.WriteString(`,"level":`)
	b.Write(jsonString(eventLevel(e.level)))
	b.WriteString(`,"msg":`)
	b.Write(jsonString(e.msg))
	if len(e.fields) > 0 {
		b.WriteString(`,"data":{`)
		for i, f := range e.fields {
			if i > 0 {
				b.WriteByte(',')
			}
			b.Write(jsonString(f.key))
			b.WriteByte(':')
			b.Write(jsonString(f.value))
		}
		b.WriteString(`},"dtypes":`)
		b.Write(jsonString(strings.Repeat("s", len(e.fields))))
	}
	if e.trace != "" {
		b.WriteString(`,"trace":`)
		b.Write(jsonString(e.trace))
	}
	if e.activity != "" {
		b.WriteString(`,"activity":`)
		b.Write(jsonString(e.activity))
	}
	b.WriteByte('}')
	return b.Bytes()
}

func jsonString(s string) []byte {
	b, _ := json.Marshal(s)
	return b
}

func eventLevel(l slog.Level) string {
	switch {
	case l >= slog.LevelError+4:
		return "critical"
	case l >= slog.LevelError:
		return "error"
	case l >= slog.LevelWarn:
		return "warning"
	case l >= slog.LevelInfo:
		return "info"
	}
	return "verbose"
}

const timeLayout = "2006-01-02 15:04:05.000"

func (e entry) line() string { return e.lineFor(e.source) }

func (e entry) lineFor(source string) string {
	var b strings.Builder
	b.WriteString(e.at.Format(timeLayout))
	b.WriteByte(' ')
	lvl := LevelName(e.level)
	b.WriteString(lvl)
	for i := len(lvl); i < 5; i++ {
		b.WriteByte(' ')
	}
	b.WriteString(" [")
	b.WriteString(source)
	b.WriteString("] ")
	b.WriteString(flattenMsg(e.msg))
	if len(e.fields) > 0 {
		b.WriteByte('\t')
		for i, f := range e.fields {
			if i > 0 {
				b.WriteByte(' ')
			}
			b.WriteString(f.key)
			b.WriteByte('=')
			b.WriteString(quoteValue(f.value))
		}
	}
	return b.String()
}

func LevelName(l slog.Level) string {
	switch {
	case l < slog.LevelInfo:
		return "DEBUG"
	case l < slog.LevelWarn:
		return "INFO"
	case l < slog.LevelError:
		return "WARN"
	default:
		return "ERROR"
	}
}

func flattenMsg(s string) string {
	clean := true
	for _, r := range s {
		if unicode.IsControl(r) || r == utf8.RuneError {
			clean = false
			break
		}
	}
	if clean {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); {
		r, n := utf8.DecodeRuneInString(s[i:])
		switch {
		case strings.HasPrefix(s[i:], "\r\n"):
			b.WriteByte(' ')
			n = 2
		case r == '\r' || r == '\n' || r == '\t':
			b.WriteByte(' ')
		case unicode.IsControl(r) || r == utf8.RuneError && n == 1:
			q := strconv.Quote(s[i : i+n])
			b.WriteString(q[1 : len(q)-1])
		default:
			b.WriteString(s[i : i+n])
		}
		i += n
	}
	return b.String()
}

func quoteValue(v string) string {
	if v == "" {
		return `""`
	}
	for _, r := range v {
		if r <= ' ' || r == '"' || r == '\\' || r == '=' || unicode.IsControl(r) || r == utf8.RuneError {
			return strconv.Quote(v)
		}
	}
	return v
}

func capValue(v string, max int) string {
	if max <= 0 || len(v) <= max {
		return v
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(v[cut]) {
		cut--
	}
	return v[:cut] + "…(+" + strconv.Itoa(len(v)-cut) + " bytes)"
}

func cleanKey(k string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(k) {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '_', r == '-':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	out := b.String()
	if out == "" {
		out = "field"
	}
	if len(out) > 64 {
		out = out[:64]
	}
	return out
}

func NormalizeSource(name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	var b strings.Builder
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '.', r == '_', r == '-':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	s := strings.Trim(b.String(), "-._")
	if len(s) > 40 {
		s = strings.Trim(s[:40], "-._")
	}
	if s == "" || !(s[0] >= 'a' && s[0] <= 'z' || s[0] >= '0' && s[0] <= '9') {
		return ""
	}
	switch base, _, _ := strings.Cut(s, "."); {
	case base == "con", base == "prn", base == "aux", base == "nul":
		return ""
	case len(base) == 4 && (base[:3] == "com" || base[:3] == "lpt") && base[3] >= '0' && base[3] <= '9':
		return ""
	}
	return s
}

func kvFields(kv []any) map[string]string {
	if len(kv) == 0 {
		return nil
	}
	out := make(map[string]string, len(kv)/2+1)
	for i := 0; i < len(kv); i += 2 {
		k := fmt.Sprint(kv[i])
		if i+1 < len(kv) {
			out[k] = valueString(kv[i+1])
		} else {
			out[k] = ""
		}
	}
	return out
}

func valueString(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case error:
		return x.Error()
	case time.Time:
		return x.Format(time.RFC3339)
	case fmt.Stringer:
		return x.String()
	case []byte:
		return string(x)
	}
	return fmt.Sprint(v)
}

type discovered struct{ url, token, dataDir, trace, activity string }

func discover() discovered {
	d := discovered{url: os.Getenv("TENANT_URL"), token: os.Getenv("TENANT_TOKEN"), dataDir: os.Getenv("TENANT_DATA"),
		trace: os.Getenv("TENANT_TRACE_ID"), activity: os.Getenv("TENANT_ACTIVITY_ID")}
	if d.url == "" || d.token == "" {
		if cfgDir, err := os.UserConfigDir(); err == nil {
			cfgDir = filepath.Join(cfgDir, "tenant")
			if b, err := os.ReadFile(filepath.Join(cfgDir, "config.json")); err == nil {
				var cfg struct {
					Dashboard struct {
						Addr string `json:"addr"`
						Auth string `json:"auth"`
					} `json:"dashboard"`
				}
				if json.Unmarshal(b, &cfg) == nil {
					if d.url == "" && cfg.Dashboard.Addr != "" {
						d.url = cfg.Dashboard.Addr
					}
					if d.token == "" {
						d.token = cfg.Dashboard.Auth
					}
				}
			}
			if d.token == "" {
				if b, err := os.ReadFile(filepath.Join(cfgDir, "dashboard-auth-token")); err == nil {
					d.token = strings.TrimSpace(string(b))
				}
			}
		}
	}
	if d.url == "" {
		d.url = "http://127.0.0.1:8770"
	}
	if d.dataDir == "" {
		d.dataDir = defaultDataDir()
	}
	return d
}

func defaultDataDir() string {
	home, _ := os.UserHomeDir()
	switch runtime.GOOS {
	case "windows":
		if d := os.Getenv("LOCALAPPDATA"); d != "" {
			return filepath.Join(d, "tenant")
		}
		return filepath.Join(home, "AppData", "Local", "tenant")
	case "darwin":
		return filepath.Join(home, "Library", "Application Support", "tenant")
	default:
		if x := os.Getenv("XDG_DATA_HOME"); x != "" {
			return filepath.Join(x, "tenant")
		}
		return filepath.Join(home, ".local", "share", "tenant")
	}
}

type handler struct {
	l      *Logger
	attrs  []field
	prefix string
}

func (h *handler) Enabled(_ context.Context, lvl slog.Level) bool { return lvl >= h.l.cfg.MinLevel }

func (h *handler) Handle(_ context.Context, r slog.Record) error {
	fields := make(map[string]string, len(h.attrs)+r.NumAttrs())
	for _, a := range h.attrs {
		fields[a.key] = a.value
	}
	r.Attrs(func(a slog.Attr) bool {
		addAttr(fields, h.prefix, a)
		return true
	})
	return h.l.Log(r.Level, r.Message, fields)
}

func addAttr(fields map[string]string, prefix string, a slog.Attr) {
	a.Value = a.Value.Resolve()
	if a.Equal(slog.Attr{}) {
		return
	}
	if a.Value.Kind() == slog.KindGroup {
		p := prefix
		if a.Key != "" {
			p = prefix + a.Key + "."
		}
		for _, g := range a.Value.Group() {
			addAttr(fields, p, g)
		}
		return
	}
	fields[prefix+a.Key] = attrString(a.Value)
}

func attrString(v slog.Value) string {
	switch v.Kind() {
	case slog.KindString:
		return v.String()
	case slog.KindTime:
		return v.Time().Format(time.RFC3339)
	case slog.KindDuration:
		return v.Duration().String()
	case slog.KindAny:
		return valueString(v.Any())
	}
	return v.String()
}

func (h *handler) WithAttrs(attrs []slog.Attr) slog.Handler {
	if len(attrs) == 0 {
		return h
	}
	n := *h
	n.attrs = append([]field(nil), h.attrs...)
	tmp := map[string]string{}
	for _, a := range attrs {
		addAttr(tmp, h.prefix, a)
	}
	keys := make([]string, 0, len(tmp))
	for k := range tmp {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		n.attrs = append(n.attrs, field{key: k, value: tmp[k]})
	}
	return &n
}

func (h *handler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	n := *h
	n.prefix = h.prefix + name + "."
	return &n
}
