package logs

import (
	"log/slog"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"tenant/internal/logs/event"
)

type Field struct {
	Key   string
	Value string
}

type Entry struct {
	Seq    uint64
	At     time.Time
	Source string
	Level  slog.Level
	Msg    string
	Fields []Field
}

const DefaultSource = "system"

const LevelCritical = slog.LevelError + 4

func (e Entry) Field(key string) string {
	for _, f := range e.Fields {
		if f.Key == key {
			return f.Value
		}
	}
	return ""
}

func (e Entry) Kind() string { return e.Field("ev") }

func (e Entry) IsErr() bool { return e.Level >= slog.LevelError }

func (e Entry) With(key, value string) Entry {
	fields := make([]Field, 0, len(e.Fields)+1)
	fields = append(fields, e.Fields...)
	fields = append(fields, Field{Key: key, Value: value})
	e.Fields = fields
	return e
}

const timeLayout = "2006-01-02 15:04:05.000"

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

func ParseLevel(s string) (slog.Level, bool) {
	switch strings.ToUpper(strings.TrimSpace(s)) {
	case "DEBUG":
		return slog.LevelDebug, true
	case "INFO", "":
		return slog.LevelInfo, true
	case "WARN", "WARNING":
		return slog.LevelWarn, true
	case "ERROR", "ERR", "FATAL":
		return slog.LevelError, true
	}
	return slog.LevelInfo, false
}

func (e Entry) Line() string {
	var b strings.Builder
	b.Grow(96 + len(e.Msg))
	b.WriteString(e.At.Format(timeLayout))
	b.WriteByte(' ')
	lvl := LevelName(e.Level)
	b.WriteString(lvl)
	for i := len(lvl); i < 5; i++ {
		b.WriteByte(' ')
	}
	b.WriteString(" [")
	src := e.Source
	if src == "" {
		src = DefaultSource
	}
	b.WriteString(src)
	b.WriteString("] ")
	b.WriteString(flattenMsg(e.Msg))
	if len(e.Fields) > 0 {
		b.WriteByte('\t')
		for i, f := range e.Fields {
			if i > 0 {
				b.WriteByte(' ')
			}
			b.WriteString(f.Key)
			b.WriteByte('=')
			b.WriteString(quoteValue(f.Value))
		}
	}
	return b.String()
}

func flattenMsg(s string) string {
	if strings.IndexFunc(s, func(r rune) bool { return unicode.IsControl(r) || r == utf8.RuneError }) < 0 {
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

func ParseLine(line string) (Entry, bool) {
	line = strings.TrimRight(line, "\r\n")
	if len(line) < len(timeLayout)+8 {
		return Entry{}, false
	}
	at, err := time.ParseInLocation(timeLayout, line[:len(timeLayout)], time.Local)
	if err != nil {
		return Entry{}, false
	}
	rest := line[len(timeLayout):]
	if rest == "" || rest[0] != ' ' {
		return Entry{}, false
	}
	rest = strings.TrimLeft(rest, " ")
	sp := strings.IndexByte(rest, ' ')
	if sp < 0 {
		return Entry{}, false
	}
	lvl, ok := ParseLevel(rest[:sp])
	if !ok {
		return Entry{}, false
	}
	rest = strings.TrimLeft(rest[sp:], " ")
	if !strings.HasPrefix(rest, "[") {
		return Entry{}, false
	}
	end := strings.IndexByte(rest, ']')
	if end < 0 {
		return Entry{}, false
	}
	src := rest[1:end]
	rest = strings.TrimPrefix(rest[end+1:], " ")
	e := Entry{At: at, Level: lvl, Source: src}
	if tab := strings.IndexByte(rest, '\t'); tab >= 0 {
		e.Msg = rest[:tab]
		e.Fields = parseFields(rest[tab+1:])
	} else {
		e.Msg = rest
	}
	return e, true
}

func parseFields(s string) []Field {
	var out []Field
	for s != "" {
		s = strings.TrimLeft(s, " ")
		if s == "" {
			break
		}
		eq := strings.IndexByte(s, '=')
		if eq <= 0 || strings.ContainsAny(s[:eq], " \t\"") {
			out = append(out, Field{Key: "raw", Value: s})
			break
		}
		key := s[:eq]
		s = s[eq+1:]
		if strings.HasPrefix(s, `"`) {
			i := 1
			for i < len(s) {
				if s[i] == '\\' {
					i += 2
					continue
				}
				if s[i] == '"' {
					break
				}
				i++
			}
			if i >= len(s) {
				out = append(out, Field{Key: key, Value: s})
				break
			}
			val, err := strconv.Unquote(s[:i+1])
			if err != nil {
				val = s[1:i]
			}
			out = append(out, Field{Key: key, Value: val})
			s = s[i+1:]
			continue
		}
		sp := strings.IndexByte(s, ' ')
		if sp < 0 {
			out = append(out, Field{Key: key, Value: s})
			break
		}
		out = append(out, Field{Key: key, Value: s[:sp]})
		s = s[sp:]
	}
	return out
}

func ValidSource(name string) bool { return event.ValidName(name) }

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
	if !ValidSource(s) {
		return ""
	}
	return s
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
