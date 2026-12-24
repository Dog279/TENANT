package alerts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"tenant/internal/logs"
	"tenant/internal/logs/event"
	"tenant/internal/logs/query"
	"tenant/internal/logs/store"
)

const (
	Dashboard   = "dashboard"
	Discord     = "discord"
	IMessage    = "imessage"
	Cron        = "cron"
	Investigate = "investigate"
)

const (
	DefaultThrottle = 15 * time.Minute
	minThrottle     = time.Minute
	lookback        = 5 * time.Minute
	msgMax          = 300
	metaKey         = "alerts"
)

type Spec struct {
	Name     string
	Filter   string
	Count    int
	Window   string
	Action   string
	Target   string
	Throttle string
	Disabled bool
}

var Builtin = []Spec{
	{Name: "unexpected-exit", Filter: "provider:system id:3,4"},
	{Name: "sandbox-unattended", Filter: "provider:sandbox id:2001,2002 data.surface:cron-*"},
	{Name: "audit-failures", Filter: "tag:audit.failure", Count: 5, Window: "10m"},
	{Name: "logbook-full", Filter: "provider:logbook id:2004 data.percent>=95"},
	{Name: "embedder-silent", Filter: "provider:system id:3110"},
	{Name: "eval-not-scored", Filter: "provider:eval id:3002"},
	{Name: "secret-file-retry", Filter: "provider:security id:4401 data.attempt>=2"},
	{Name: "fleet-job-missed", Filter: "provider:cron id:2012"},
	{Name: "critical", Filter: "level:critical"},
}

type Rule struct {
	Spec
	filter           query.Filter
	window, throttle time.Duration
}

func Merge(specs []Spec) []Spec {
	out := append([]Spec(nil), Builtin...)
	for _, s := range specs {
		i := slices.IndexFunc(out[:len(Builtin)], func(b Spec) bool { return b.Name == s.Name })
		if i < 0 {
			out = append(out, s)
			continue
		}
		b := &out[i]
		b.Disabled = s.Disabled
		if s.Filter != "" {
			b.Filter = s.Filter
		}
		if s.Count != 0 || s.Window != "" {
			b.Count, b.Window = s.Count, s.Window
		}
		if s.Action != "" {
			b.Action, b.Target = s.Action, s.Target
		}
		if s.Throttle != "" {
			b.Throttle = s.Throttle
		}
	}
	return out
}

func IsBuiltin(name string) bool {
	return slices.ContainsFunc(Builtin, func(s Spec) bool { return s.Name == name })
}

func Rules(specs []Spec) (rules []Rule, bad map[string]error) {
	bad, seen := map[string]error{}, map[string]bool{}
	for _, s := range Merge(specs) {
		if seen[s.Name] {
			bad[s.Name] = errors.New("two rules have this name")
			continue
		}
		seen[s.Name] = true
		r, err := Compile(s)
		switch {
		case err != nil:
			bad[s.Name] = err
		case !s.Disabled:
			rules = append(rules, r)
		}
	}
	return rules, bad
}

func Compile(s Spec) (Rule, error) {
	r := Rule{Spec: s, throttle: DefaultThrottle}
	var err error
	switch {
	case !event.ValidName(s.Name):
		return r, fmt.Errorf("name %q: want 1–40 of a-z, 0-9, '.', '_' and '-'", s.Name)
	case strings.TrimSpace(s.Filter) == "":
		return r, errors.New("filter: empty; a rule needs a filter")
	}
	if r.filter, err = query.Parse(s.Filter + " -log:" + Events.Log); err != nil {
		return r, fmt.Errorf("filter: %w", err)
	}
	switch {
	case s.Count > 1:
		if r.window, err = time.ParseDuration(s.Window); err != nil || r.window <= 0 {
			return r, fmt.Errorf("threshold.window %q: want a duration such as 10m", s.Window)
		}
	case s.Window != "":
		return r, errors.New("threshold.window needs a threshold.count of 2 or more")
	}
	if s.Throttle != "" {
		if r.throttle, err = time.ParseDuration(s.Throttle); err != nil || r.throttle < minThrottle {
			return r, fmt.Errorf("throttle %q: want a duration of at least %s", s.Throttle, minThrottle)
		}
	}
	switch s.Action {
	case "", Dashboard:
		r.Action = Dashboard
	case Discord, IMessage:
		if s.Target != "" {
			return r, fmt.Errorf("action.target: %s alerts go to the operator; leave it empty", s.Action)
		}
	case Cron:
		if strings.TrimSpace(s.Target) == "" {
			return r, errors.New("action.target: a cron action needs the prompt to run")
		}
	case Investigate:
		if s.Target != "" && s.Target != Discord && s.Target != IMessage {
			return r, fmt.Errorf("action.target %q: where an investigation's result also goes: empty (the dashboard alone), discord or imessage", s.Target)
		}
	default:
		return r, fmt.Errorf("action.kind %q: want dashboard, discord, imessage, cron or investigate", s.Action)
	}
	return r, nil
}

type Alert struct {
	Rule, Action, Target string
	Seq                  uint64
	Time                 time.Time
	Level                event.Level
	Log, Provider        string
	ID                   uint32
	Msg                  string
	Count                int
	Window               time.Duration
}

func newAlert(r Rule, e event.Event, n int64) Alert {
	return Alert{Rule: r.Name, Action: r.Action, Target: r.Target, Seq: e.Seq, Time: e.Time, Level: e.Level,
		Log: name(e.Log), Provider: name(e.Provider), ID: e.ID, Msg: clip(logs.Scrub(e.Msg), msgMax), Count: int(n), Window: r.window}
}

func name(s string) string {
	if event.ValidName(s) {
		return s
	}
	return "(unnamed)"
}

func clip(s string, n int) string {
	s = strings.Join(strings.FieldsFunc(s, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }), " ")
	if r := []rune(s); len(r) > n {
		s = string(r[:n]) + "…"
	}
	return s
}

func Link(base string, seq uint64) string {
	return strings.TrimRight(base, "/") + "/logs/event/" + strconv.FormatUint(seq, 10)
}

func (a Alert) head() string {
	s := fmt.Sprintf("Tenant alert %s: %s event %s/%d in log %s at %s (event %d)",
		a.Rule, a.Level, a.Provider, a.ID, a.Log, a.Time.UTC().Format(time.RFC3339), a.Seq)
	if a.Count > 1 {
		s += fmt.Sprintf(", the latest of %d within %s", a.Count, a.Window)
	}
	return s
}

func (a Alert) Facts(link string) string { return a.head() + "\n" + link }

func (a Alert) Text(link string) string {
	s := a.head()
	if a.Msg != "" {
		s += "\n`" + strings.ReplaceAll(a.Msg, "`", "'") + "`"
	}
	return s + "\n" + link
}

type Evaluator struct {
	Store  *store.Store
	Specs  func() []Spec
	Act    func(context.Context, Alert) error
	Notify func(line string)

	now     func() time.Time
	invalid map[string]string
}

type state struct {
	Cursor string               `json:"cursor"`
	Fired  map[string]time.Time `json:"fired,omitempty"`
}

func (e *Evaluator) Run(ctx context.Context) error {
	now := time.Now()
	if e.now != nil {
		now = e.now()
	}
	var specs []Spec
	if e.Specs != nil {
		specs = e.Specs()
	}
	rules, bad := Rules(specs)
	e.report(ctx, bad)

	var st state
	if v, err := e.Store.Meta(ctx, metaKey); err != nil {
		return err
	} else if v != "" {
		_ = json.Unmarshal([]byte(v), &st)
	}
	if st.Fired == nil {
		st.Fired = map[string]time.Time{}
	}
	id := e.Store.StoreID()
	from, err := store.ParseCursor(st.Cursor)
	var since time.Time
	if err != nil || from.StoreID != id {
		from, since = store.Cursor{StoreID: id}, now.Add(-lookback)
	}
	newest, _, _, err := e.Store.Query(ctx, query.Filter{}, store.Cursor{}, 1, true)
	if err != nil || len(newest) == 0 || newest[0].Seq <= from.Seq {
		return err
	}
	head := newest[0].Seq

	var fire []Alert
	sent := map[string]bool{}
	for _, r := range rules {
		f := r.filter
		if !since.IsZero() {
			f = after(f, since)
		}
		evs, _, _, err := e.Store.Query(ctx, f, from, 1, false)
		if err != nil {
			return err
		}
		if len(evs) == 0 || evs[0].Seq > head {
			continue
		}
		var n int64
		if r.Count > 1 {
			if n, err = e.Store.Count(ctx, after(r.filter, now.Add(-r.window))); err != nil {
				return err
			}
			if n < int64(r.Count) {
				continue
			}
		}
		if last, ok := st.Fired[r.Name]; ok && now.Sub(last) < r.throttle {
			continue
		}
		key := fmt.Sprint(evs[0].Seq, "\x00", r.Action, "\x00", r.Target)
		if sent[key] {
			continue
		}
		sent[key] = true
		st.Fired[r.Name] = now
		fire = append(fire, newAlert(r, evs[0], n))
	}
	st.Cursor = store.Cursor{StoreID: id, Seq: head}.String()
	b, _ := json.Marshal(st)
	if err := e.Store.SetMeta(ctx, metaKey, string(b)); err != nil {
		return err
	}
	for _, a := range fire {
		e.fire(ctx, a)
	}
	return nil
}

func after(f query.Filter, t time.Time) query.Filter {
	terms := append(f.Terms[:len(f.Terms):len(f.Terms)], query.Term{Field: "since", Op: query.Match, Values: []query.Value{{Text: t.Format(time.RFC3339Nano), Time: t}}})
	return query.Filter{Terms: terms}
}

func (e *Evaluator) fire(ctx context.Context, a Alert) {
	Fired.Log(ctx, "rule", a.Rule, "action", a.Action, "seq", a.Seq, "source", a.Provider+"/"+strconv.FormatUint(uint64(a.ID), 10),
		"source_level", a.Level.String(), "message", a.Msg, "count", a.Count)
	if e.Notify != nil {
		e.Notify(fmt.Sprintf("⚠ alert %s: %s (%s event %d)", a.Rule, a.Msg, a.Level, a.Seq))
	}
	if a.Action == Dashboard {
		return
	}
	err := errors.New("no action runs in this process")
	if e.Act != nil {
		err = e.Act(ctx, a)
	}
	if err != nil {
		ActionFailed.Log(ctx, "rule", a.Rule, "action", a.Action, "seq", a.Seq, "err", err)
	}
}

func (e *Evaluator) report(ctx context.Context, bad map[string]error) {
	seen := map[string]string{}
	for name, err := range bad {
		seen[name] = err.Error()
		if e.invalid[name] != seen[name] {
			RuleInvalid.Log(ctx, "rule", name, "err", err)
		}
	}
	e.invalid = seen
}
