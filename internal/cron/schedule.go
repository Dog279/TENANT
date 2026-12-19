package cron

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

const minEvery = time.Minute

const yearSearchCap = 5

type Schedule struct {
	raw      string
	interval time.Duration

	min, hour, dom, month, dow   uint64
	domRestricted, dowRestricted bool
}

func (s *Schedule) String() string {
	if s == nil {
		return ""
	}
	return s.raw
}

func (s *Schedule) IsInterval() bool { return s != nil && s.interval > 0 }

func Parse(spec string) (*Schedule, error) {
	raw := strings.TrimSpace(spec)
	if raw == "" {
		return nil, fmt.Errorf("cron: empty schedule")
	}

	if strings.HasPrefix(raw, "@") {
		return parseMacro(raw)
	}

	fields := strings.Fields(raw)
	if len(fields) != 5 {
		return nil, fmt.Errorf("cron: expected 5 fields (m h dom mon dow) or an @macro, got %d in %q", len(fields), raw)
	}
	return parseCronFields(raw, fields)
}

func parseMacro(raw string) (*Schedule, error) {
	lower := strings.ToLower(raw)
	if strings.HasPrefix(lower, "@every") {
		durStr := strings.TrimSpace(raw[len("@every"):])
		if durStr == "" {
			return nil, fmt.Errorf("cron: @every needs a duration, e.g. @every 30m")
		}
		d, err := time.ParseDuration(durStr)
		if err != nil {
			return nil, fmt.Errorf("cron: bad @every duration %q: %w", durStr, err)
		}
		if d <= 0 {
			return nil, fmt.Errorf("cron: @every duration must be positive, got %v", d)
		}
		if d < minEvery {
			return nil, fmt.Errorf("cron: @every duration must be at least %v, got %v", minEvery, d)
		}
		return &Schedule{raw: raw, interval: d}, nil
	}

	var expanded string
	switch lower {
	case "@hourly":
		expanded = "0 * * * *"
	case "@daily", "@midnight":
		expanded = "0 0 * * *"
	case "@weekly":
		expanded = "0 0 * * 0"
	case "@monthly":
		expanded = "0 0 1 * *"
	case "@yearly", "@annually":
		expanded = "0 0 1 1 *"
	default:
		return nil, fmt.Errorf("cron: unknown macro %q", raw)
	}
	s, err := parseCronFields(raw, strings.Fields(expanded))
	if err != nil {
		return nil, err
	}
	return s, nil
}

func parseCronFields(raw string, f []string) (*Schedule, error) {
	min, _, err := parseField(f[0], 0, 59)
	if err != nil {
		return nil, fmt.Errorf("cron: minute field: %w", err)
	}
	hour, _, err := parseField(f[1], 0, 23)
	if err != nil {
		return nil, fmt.Errorf("cron: hour field: %w", err)
	}
	dom, domR, err := parseField(f[2], 1, 31)
	if err != nil {
		return nil, fmt.Errorf("cron: day-of-month field: %w", err)
	}
	month, _, err := parseField(f[3], 1, 12)
	if err != nil {
		return nil, fmt.Errorf("cron: month field: %w", err)
	}
	dow, dowR, err := parseField(f[4], 0, 7)
	if err != nil {
		return nil, fmt.Errorf("cron: day-of-week field: %w", err)
	}
	if dow&(1<<7) != 0 {
		dow |= 1 << 0
		dow &^= 1 << 7
	}
	return &Schedule{
		raw: raw, min: min, hour: hour, dom: dom, month: month, dow: dow,
		domRestricted: domR, dowRestricted: dowR,
	}, nil
}

func parseField(expr string, lo, hi int) (set uint64, restricted bool, err error) {
	expr = strings.TrimSpace(expr)
	if expr == "" {
		return 0, false, fmt.Errorf("empty field")
	}
	restricted = expr != "*"
	for _, part := range strings.Split(expr, ",") {
		bits, perr := parsePart(strings.TrimSpace(part), lo, hi)
		if perr != nil {
			return 0, false, perr
		}
		set |= bits
	}
	if set == 0 {
		return 0, false, fmt.Errorf("no values in %q", expr)
	}
	return set, restricted, nil
}

func parsePart(part string, lo, hi int) (uint64, error) {
	if part == "" {
		return 0, fmt.Errorf("empty list element")
	}
	step := 1
	rangePart := part
	if i := strings.IndexByte(part, '/'); i >= 0 {
		rangePart = part[:i]
		stepStr := part[i+1:]
		s, err := strconv.Atoi(stepStr)
		if err != nil {
			return 0, fmt.Errorf("bad step %q", stepStr)
		}
		if s < 1 {
			return 0, fmt.Errorf("step must be >= 1, got %d", s)
		}
		step = s
	}

	var start, end int
	switch {
	case rangePart == "*":
		start, end = lo, hi
	case strings.IndexByte(rangePart, '-') >= 0:
		i := strings.IndexByte(rangePart, '-')
		a, err := strconv.Atoi(strings.TrimSpace(rangePart[:i]))
		if err != nil {
			return 0, fmt.Errorf("bad range start %q", rangePart[:i])
		}
		b, err := strconv.Atoi(strings.TrimSpace(rangePart[i+1:]))
		if err != nil {
			return 0, fmt.Errorf("bad range end %q", rangePart[i+1:])
		}
		if a > b {
			return 0, fmt.Errorf("inverted range %d-%d", a, b)
		}
		start, end = a, b
	default:
		v, err := strconv.Atoi(rangePart)
		if err != nil {
			return 0, fmt.Errorf("bad value %q", rangePart)
		}
		start = v
		if step > 1 {
			end = hi
		} else {
			end = v
		}
	}

	if start < lo || end > hi {
		return 0, fmt.Errorf("value out of range [%d,%d]: %d-%d", lo, hi, start, end)
	}

	var bits uint64
	for v := start; v <= end; v += step {
		bits |= 1 << uint(v)
	}
	return bits, nil
}

func (s *Schedule) Next(after time.Time) time.Time {
	if s == nil {
		return time.Time{}
	}
	if s.interval > 0 {
		return after.Add(s.interval)
	}

	loc := after.Location()
	t := after.Truncate(time.Minute).Add(time.Minute)
	capYear := after.Year() + yearSearchCap

	for {
		if t.Year() > capYear {
			return time.Time{}
		}
		var next time.Time
		switch {
		case !bitSet(s.month, int(t.Month())):
			next = time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, loc).AddDate(0, 1, 0)
		case !s.dayMatches(t):
			next = time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, loc).AddDate(0, 0, 1)
		case !bitSet(s.hour, t.Hour()):
			next = t.Add(time.Duration(60-t.Minute()) * time.Minute)
		case !bitSet(s.min, t.Minute()):
			next = t.Add(time.Minute)
		default:
			return t
		}
		if !next.After(t) {
			next = t.Add(time.Minute)
		}
		t = next
	}
}

func (s *Schedule) dayMatches(t time.Time) bool {
	domMatch := bitSet(s.dom, t.Day())
	dowMatch := bitSet(s.dow, int(t.Weekday()))
	if s.domRestricted && s.dowRestricted {
		return domMatch || dowMatch
	}
	return domMatch && dowMatch
}

func bitSet(set uint64, n int) bool {
	if n < 0 || n > 63 {
		return false
	}
	return set&(1<<uint(n)) != 0
}
