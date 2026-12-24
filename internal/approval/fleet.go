package approval

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"tenant/internal/control"
	"tenant/internal/logs"
)

type Machine struct {
	ID, Name string
	why      string
}

var machineID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

const (
	maxNameRunes = 48
	maxWhyRunes  = 400
	MaxDetail    = 16 << 10
	maxAction    = 200
)

func plain(s string, max int) string {
	cut := len(s) > utf8.UTFMax*max
	if cut {
		s = s[:utf8.UTFMax*max]
	}
	r := []rune(s)
	if len(r) > max {
		r, cut = r[:max], true
	}
	q := strconv.QuoteToASCII(string(r))
	q = strings.NewReplacer("[", `\x5b`, "]", `\x5d`).Replace(q[1 : len(q)-1])
	if cut {
		q += "..."
	}
	return q
}

func (m Machine) safe() Machine {
	if !machineID.MatchString(m.ID) {
		m.ID = "?" + plain(m.ID, 64)
	}
	m.Name = plain(m.Name, maxNameRunes)
	return m
}

func (m Machine) label() string {
	l := "[host " + m.ID + ` "` + m.Name + `"] `
	if m.why != "" {
		l += "[asked because " + m.why + "] "
	}
	return l
}

type Scheme struct {
	Permissions map[string]string `json:"permissions,omitempty"`
	ToolRules   map[string]string `json:"tool_rules,omitempty"`
}

func (s Scheme) normal() (Scheme, error) {
	out := Scheme{Permissions: make(map[string]string, len(Categories))}
	for cat, mode := range s.Permissions {
		m, ok := ParseMode(mode)
		switch {
		case !isCategory(cat):
			return Scheme{}, fmt.Errorf("permissions: %q is not a category", cat)
		case !ok:
			return Scheme{}, fmt.Errorf("permissions: %s is %q, not ask, allow or deny", cat, mode)
		}
		out.Permissions[cat] = m.String()
	}
	for _, c := range Categories {
		if out.Permissions[c] == "" {
			out.Permissions[c] = ModeAsk.String()
		}
	}
	var err error
	out.ToolRules, err = strictRules(s.ToolRules)
	return out, err
}

func strictRules(rules map[string]string) (map[string]string, error) {
	out := make(map[string]string, len(rules))
	for p, mode := range rules {
		p = strings.TrimSpace(p)
		if err := validRulePattern(p); err != nil {
			return nil, fmt.Errorf("tool rule %q: %w", p, err)
		}
		m, ok := ParseMode(mode)
		if !ok {
			return nil, fmt.Errorf("tool rule %q is %q, not ask, allow or deny", p, mode)
		}
		if _, twice := out[p]; twice {
			return nil, fmt.Errorf("tool rule %q is there twice", p)
		}
		out[p] = m.String()
	}
	return out, nil
}

func strictJSON(raw json.RawMessage, v any, fields bool) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("more than one JSON value")
	}
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return errors.New("null")
	}
	return twice(raw, fields)
}

func twice(raw json.RawMessage, fold bool) error {
	type object struct {
		keys map[string]bool
		key  bool
	}
	var open []object
	dec := json.NewDecoder(bytes.NewReader(raw))
	for {
		tok, err := dec.Token()
		if err != nil {
			return nil
		}
		top := len(open) - 1
		switch d, delim := tok.(json.Delim); {
		case delim && d == '{':
			open = append(open, object{keys: map[string]bool{}, key: true})
			continue
		case delim && d == '[':
			open = append(open, object{})
			continue
		case delim:
			open, top = open[:top], top-1
		case top >= 0 && open[top].key:
			k := tok.(string)
			dup := open[top].keys[k]
			if fold && top == 0 {
				for other := range open[top].keys {
					dup = dup || strings.EqualFold(other, k)
				}
			}
			if dup {
				return fmt.Errorf("the key %q is there twice", k)
			}
			open[top].keys[k], open[top].key = true, false
			continue
		}
		if top >= 0 && open[top].keys != nil {
			open[top].key = true
		}
	}
}

func decodeScheme(raw json.RawMessage) (Scheme, error) {
	var s Scheme
	if err := strictJSON(raw, &s, true); err != nil {
		return Scheme{}, err
	}
	return s.normal()
}

func decodeRules(raw json.RawMessage) (map[string]string, error) {
	if len(raw) == 0 {
		return map[string]string{}, nil
	}
	var m map[string]string
	if err := strictJSON(raw, &m, false); err != nil {
		return nil, err
	}
	return strictRules(m)
}

func short(err error) string {
	s := err.Error()
	if len(s) > 300 {
		s = strings.ToValidUTF8(s[:300], "") + "..."
	}
	return s
}

func syncKey(s Scheme, err error) string {
	if err != nil {
		return ""
	}
	b, _ := json.Marshal(s)
	return string(b)
}

func rawKey(raw json.RawMessage) string {
	var b bytes.Buffer
	if json.Compact(&b, raw) != nil {
		return "!" + string(raw)
	}
	return "!" + b.String()
}

func answers(p, own string) bool {
	if p == own {
		return true
	}
	pBody, pCmd := commandRuleBody(p)
	oBody, oCmd := commandRuleBody(own)
	switch {
	case pCmd && oCmd:
		pre, wild := strings.CutSuffix(pBody, " *")
		cmd := strings.TrimSuffix(oBody, " *")
		return wild && (cmd == pre || strings.HasPrefix(cmd, pre+" "))
	case pCmd || oCmd:
		return false
	case strings.Contains(p, "?") && strings.ContainsAny(own, "*?"):
		return false
	}
	_, hit := matchRank(p, own)
	return hit
}

func (s Scheme) Overlay(rules map[string]string) Scheme {
	out := Scheme{Permissions: maps.Clone(s.Permissions), ToolRules: make(map[string]string, len(s.ToolRules)+len(rules))}
	for own, mode := range s.ToolRules {
		covered := false
		for p := range rules {
			if covered = answers(p, own); covered {
				break
			}
		}
		if !covered {
			out.ToolRules[own] = mode
		}
	}
	maps.Copy(out.ToolRules, rules)
	return out
}

type Drift struct {
	Rule            bool
	Key, Have, Want string
}

func (s Scheme) Drift(want Scheme) []Drift {
	var out []Drift
	have, wanted := SavedModes(s.Permissions), SavedModes(want.Permissions)
	for _, c := range Categories {
		if have[c] != wanted[c] {
			out = append(out, Drift{Key: c, Have: have[c].String(), Want: wanted[c].String()})
		}
	}
	patterns := slices.Collect(maps.Keys(s.ToolRules))
	for p := range want.ToolRules {
		if _, ok := s.ToolRules[p]; !ok {
			patterns = append(patterns, p)
		}
	}
	slices.Sort(patterns)
	for _, p := range patterns {
		if s.ToolRules[p] != want.ToolRules[p] {
			out = append(out, Drift{Rule: true, Key: p, Have: s.ToolRules[p], Want: want.ToolRules[p]})
		}
	}
	return out
}

const (
	askBurst = 10
	askEvery = 6 * time.Second
)

type askLimit struct {
	mu    sync.Mutex
	spent float64
	last  time.Time
}

func (l *askLimit) take(now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if back := now.Sub(l.last).Seconds() / askEvery.Seconds(); back > 0 {
		l.spent = max(0, l.spent-back)
		l.last = now
	}
	if l.spent > askBurst-1 {
		return false
	}
	l.spent++
	return true
}

type Origin struct {
	Name     string
	Open     bool
	Machines []string
	Verdict  func(action, detail string) Mode
	Asker    *Broker
	Why      string
	Once     bool
}

func LocalOrigin(host *Broker) Origin { return Origin{Name: "local", Open: true, Asker: host} }

func RelayOrigin(relay *Broker, open bool) Origin {
	return Origin{Name: relay.origin, Open: open, Asker: relay,
		Verdict: func(action, _ string) Mode { return relay.SurfaceMode(action) }}
}

func CronOrigin(machines []string, allows func(action, detail string) bool) Origin {
	return Origin{Name: "cron", Open: len(machines) > 0, Machines: append([]string{}, machines...),
		Verdict: func(action, detail string) Mode {
			if allows != nil && allows(action, detail) {
				return ModeAllow
			}
			return ModeDeny
		}}
}

type Fleet struct {
	categorize func(action string) string
	log        *slog.Logger

	mu          sync.Mutex
	machines    map[string]*machine
	rules       *Rules
	rulesErr    error
	rulesRaw    json.RawMessage
	synced      map[string]string
	syncedRules string
	persist     func(snapshot func() (schemes map[string]json.RawMessage, rules json.RawMessage))

	defaults                     map[string]string
	defaultsErr                  error
	defaultsRaw                  json.RawMessage
	groups                       map[string]Group
	groupsErr                    error
	groupsRaw                    json.RawMessage
	syncedDefaults, syncedGroups string
	persistLayers                func(snapshot func() (defaults, groups json.RawMessage))
}

type machine struct {
	b   *Broker
	raw json.RawMessage
	err error
}

func NewFleet(categorize func(action string) string) *Fleet {
	f := &Fleet{
		categorize: categorizeOrDestructive(categorize), log: logs.For("approvals"),
		machines: map[string]*machine{}, rules: NewRules(), synced: map[string]string{},
		defaults: map[string]string{}, groups: map[string]Group{},
	}
	f.syncedRules = syncKey(Scheme{ToolRules: map[string]string{}}, nil)
	f.syncedDefaults = layerKey(f.defaults, nil, nil)
	f.syncedGroups = layerKey(encodeGroups(f.groups), nil, nil)
	f.rules.SetPersist(func(map[string]string) {
		f.mu.Lock()
		f.rulesErr, f.rulesRaw = nil, nil
		f.mu.Unlock()
		f.save()
	})
	return f
}

func (f *Fleet) SetPersist(persist func(snapshot func() (schemes map[string]json.RawMessage, rules json.RawMessage))) {
	f.mu.Lock()
	f.persist = persist
	f.mu.Unlock()
}

func (f *Fleet) Rules() *Rules { return f.rules }

func (f *Fleet) save() {
	f.mu.Lock()
	persist := f.persist
	f.mu.Unlock()
	if persist != nil {
		persist(f.snapshot)
	}
}

func (f *Fleet) snapshot() (schemes map[string]json.RawMessage, rules json.RawMessage) {
	f.mu.Lock()
	defer f.mu.Unlock()
	schemes = make(map[string]json.RawMessage, len(f.machines))
	clear(f.synced)
	for id, m := range f.machines {
		if m.b == nil {
			schemes[id], f.synced[id] = m.raw, rawKey(m.raw)
			continue
		}
		f.synced[id] = syncKey(m.scheme(), nil)
		schemes[id] = json.RawMessage(f.synced[id])
	}
	if f.rulesErr != nil {
		f.syncedRules = rawKey(f.rulesRaw)
		return schemes, f.rulesRaw
	}
	set := f.rules.Snapshot()
	f.syncedRules = syncKey(Scheme{ToolRules: set}, nil)
	if len(set) > 0 {
		rules, _ = json.Marshal(set)
	}
	return schemes, rules
}

func (m *machine) scheme() Scheme {
	return Scheme{Permissions: m.b.Modes(), ToolRules: m.b.rules.Snapshot()}
}

func (f *Fleet) Load(schemes map[string]json.RawMessage, rules json.RawMessage) (changed int, problems []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for id, raw := range schemes {
		s, err := decodeScheme(raw)
		if err == nil && !machineID.MatchString(id) {
			err = errors.New("its key is not a machine id")
		}
		key := syncKey(s, err)
		if err != nil {
			key = rawKey(raw)
		}
		if old, ok := f.synced[id]; ok && old == key {
			continue
		}
		f.synced[id] = key
		changed++
		if err != nil {
			f.machines[id] = &machine{raw: raw, err: err}
			problems = append(problems, fmt.Sprintf(`fleet_schemes: machine "%s": %s. Every call to it is refused until this is fixed.`, plain(id, 64), short(err)))
			continue
		}
		f.setLocked(id, s)
	}
	for id := range f.synced {
		if _, ok := schemes[id]; !ok {
			delete(f.synced, id)
			delete(f.machines, id)
			changed++
		}
	}
	set, err := decodeRules(rules)
	key := syncKey(Scheme{ToolRules: set}, err)
	if err != nil {
		key = rawKey(rules)
	}
	if key != f.syncedRules {
		f.syncedRules = key
		changed++
		f.rules.Load(set)
		f.rulesErr, f.rulesRaw = err, nil
		if err != nil {
			f.rulesRaw = rules
			problems = append(problems, fmt.Sprintf("fleet_rules: %s. No new machine can be given a scheme until this is fixed.", short(err)))
		}
	}
	slices.Sort(problems)
	return changed, problems
}

func (f *Fleet) setLocked(id string, s Scheme) {
	m := f.machines[id]
	if m == nil || m.b == nil {
		rules := NewRules()
		rules.SetPersist(func(map[string]string) { f.save() })
		b := &Broker{
			mu: new(sync.Mutex), modes: map[string]Mode{}, session: map[string]bool{}, known: knownSet(Categories),
			reg: newRegistry(), origin: "fleet:" + id, log: f.log, rules: rules, categorize: f.categorize,
			limit:   &askLimit{},
			locked:  func(string, string) bool { return true },
			persist: func(map[string]string, []string) { f.save() },
		}
		m = &machine{b: b}
		f.machines[id] = m
	}
	m.raw, m.err = nil, nil
	m.b.LoadModes(s.Permissions, Categories)
	m.b.rules.Load(s.ToolRules)
}

func (f *Fleet) Inherit(local Scheme) (Scheme, error) {
	f.mu.Lock()
	var err error
	switch {
	case f.rulesErr != nil:
		err = fmt.Errorf("fleet: the rules for new machines (fleet_rules) can't be read: %w", f.rulesErr)
	case f.defaultsErr != nil:
		err = f.defaultsUnreadable()
	}
	defaults := maps.Clone(f.defaults)
	f.mu.Unlock()
	if err != nil {
		return Scheme{}, err
	}
	s := Scheme{Permissions: make(map[string]string, len(Categories)), ToolRules: map[string]string{}}
	for c, mode := range MasterCopy(local) {
		s.Permissions[c] = cmp.Or(defaults[c], mode)
	}
	s.ToolRules, _ = NormalizeRules(local.ToolRules)
	return s.Overlay(f.rules.Snapshot()), nil
}

func (f *Fleet) Put(id string, s Scheme) error {
	if !machineID.MatchString(id) {
		return fmt.Errorf("fleet: %q is not a machine id", plain(id, 64))
	}
	s, err := s.normal()
	if err != nil {
		return fmt.Errorf("fleet: machine %s: %w", id, err)
	}
	f.mu.Lock()
	f.setLocked(id, s)
	f.mu.Unlock()
	f.save()
	return nil
}

func (f *Fleet) Delete(id string) bool {
	f.mu.Lock()
	_, had := f.machines[id]
	delete(f.machines, id)
	f.mu.Unlock()
	if had {
		f.save()
	}
	return had
}

func (f *Fleet) Child(id string) (*Broker, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch m := f.machines[id]; {
	case m == nil:
		return nil, fmt.Errorf("fleet: machine %s has no approval scheme", plain(id, 64))
	case m.b == nil:
		return nil, fmt.Errorf("fleet: machine %s: its approval scheme can't be read (%v)", plain(id, 64), m.err)
	default:
		return m.b, nil
	}
}

func (f *Fleet) Scheme(id string) (Scheme, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if m := f.machines[id]; m != nil && m.b != nil {
		return m.scheme(), nil
	}
	return Scheme{}, fmt.Errorf("fleet: machine %s has no approval scheme that can be read", plain(id, 64))
}

type Decider struct {
	f *Fleet
	o Origin
	m Machine
}

func (f *Fleet) For(o Origin, m Machine) Decider { return Decider{f, o, m} }

func (d Decider) Reach() error {
	_, err := d.reach()
	return err
}

func (d Decider) reach() (*Broker, error) {
	o, id := d.o, d.m.ID
	switch {
	case d.f == nil:
		return nil, errors.New("fleet: no fleet")
	case !machineID.MatchString(id):
		return nil, fmt.Errorf("fleet: %q is not a machine id", plain(id, 64))
	case !o.Open:
		return nil, fmt.Errorf("fleet: %s is not opened for the fleet", o.Name)
	case o.Machines != nil && !slices.Contains(o.Machines, id):
		return nil, fmt.Errorf("fleet: machine %s is not one this %s job may reach", id, o.Name)
	}
	return d.f.Child(id)
}

func (d Decider) Confirm(ctx context.Context, action, detail string) bool {
	if d.f == nil {
		return false
	}
	b, err := d.reach()
	switch {
	case err != nil:
	case !plainAction(action):
		err = errors.New("fleet: the action id is empty, too long or not plain text")
	case len(detail) > MaxDetail:
		err = fmt.Errorf("fleet: the request is %d bytes, over the %d a card may hold", len(detail), MaxDetail)
	}
	if err != nil {
		return d.refuse(ctx, action, detail, "fleet", err)
	}
	mustAsk := false
	if d.o.Verdict != nil {
		switch d.o.Verdict(action, detail) {
		case ModeAllow:
		case ModeAsk:
			mustAsk = true
		default:
			return d.refuse(ctx, action, detail, "origin", errors.New("the origin's own rules refuse it"))
		}
	}
	return d.view(b, mustAsk).Confirm(ctx, action, detail)
}

func plainAction(action string) bool {
	return action != "" && len(action) <= maxAction && utf8.ValidString(action) &&
		!strings.ContainsAny(action, "\n\t") && !strings.ContainsFunc(action, control.HiddenRune)
}

func (d Decider) refuse(ctx context.Context, action, detail, via string, why error) bool {
	if !plainAction(action) {
		action = plain(action, maxAction)
	}
	if len(detail) > MaxDetail {
		detail = strings.ToValidUTF8(detail[:512], "") + " [cut]"
	}
	m, cat := d.m.safe(), d.f.categorize(action)
	d.f.log.InfoContext(ctx, "approval refused for a fleet machine", "origin", d.o.Name, "host", m.ID, "category", cat, "action", action, "why", why)
	return verdict(withHost(ctx, &m), cat, action, m.label()+detail, d.o.Name, via, "denied_policy", control.DenyOnce)
}

func (d Decider) view(b *Broker, mustAsk bool) *Broker {
	m := d.m.safe()
	if mustAsk {
		m.why = plain(d.o.Why, maxWhyRunes)
	}
	b.mu.Lock()
	v := &Broker{
		mu: b.mu, modes: b.modes, session: b.session, known: b.known, persist: b.persist,
		rules: b.rules, limit: b.limit, categorize: b.categorize, log: b.log, reg: b.reg,
		origin: d.o.Name, machine: &m, mustAsk: mustAsk, once: mustAsk && d.o.Once,
	}
	b.mu.Unlock()
	if a := d.o.Asker; a != nil {
		a.mu.Lock()
		v.ask, v.requests, v.reg = a.ask, a.requests, a.reg
		a.mu.Unlock()
	}
	return v
}
