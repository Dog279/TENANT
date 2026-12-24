package approval

import (
	"fmt"
	"log/slog"
	"regexp"
	"sort"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"tenant/internal/control"
	"tenant/internal/logs"
)

type Rules struct {
	mu      sync.RWMutex
	rules   map[string]string
	persist func(map[string]string)
	log     *slog.Logger
}

func NewRules() *Rules {
	return &Rules{rules: map[string]string{}, log: logs.For("approvals")}
}

var DefaultRules = NewRules()

func (r *Rules) SetPersist(persist func(rules map[string]string)) {
	r.mu.Lock()
	r.persist = persist
	r.mu.Unlock()
}

func ruleKind(pattern string) string {
	switch {
	case isCommandRule(pattern):
		return "command"
	case strings.ContainsAny(pattern, "*?"):
		return "glob"
	case strings.Contains(pattern, ":"):
		return "exact"
	}
	return "name"
}

const cmdRuleOpen = "os_exec("

func isCommandRule(pattern string) bool { _, ok := commandRuleBody(pattern); return ok }

func commandRuleBody(pattern string) (string, bool) {
	if !strings.HasPrefix(pattern, cmdRuleOpen) || !strings.HasSuffix(pattern, ")") || len(pattern) < len(cmdRuleOpen)+1 {
		return "", false
	}
	return strings.Join(strings.Fields(pattern[len(cmdRuleOpen):len(pattern)-1]), " "), true
}

func validRulePattern(p string) error {
	if p == "" {
		return fmt.Errorf("pattern required (a tool name, an action id, a glob like delete_*, or a command rule like os_exec(brew install *))")
	}
	if len(p) > 200 {
		return fmt.Errorf("pattern too long")
	}
	if !utf8.ValidString(p) {
		return fmt.Errorf("pattern must be valid UTF-8 text")
	}
	if body, ok := commandRuleBody(p); ok {
		switch {
		case body == "" || body == "*":
			return fmt.Errorf("a command rule names a command: os_exec(<prefix> *) or os_exec(<command>); for all of exec use /permissions set exec")
		case strings.Contains(body, "?") || strings.Count(body, "*") > 1 || (strings.Contains(body, "*") && !strings.HasSuffix(body, " *")):
			return fmt.Errorf("a command rule ends with ` *` for a prefix, or has no wildcard for one exact command")
		}
		for _, r := range body {
			if !unicode.IsPrint(r) {
				return fmt.Errorf("a command rule must be printable text")
			}
		}
		return nil
	}
	for _, r := range p {
		if unicode.IsSpace(r) || !unicode.IsPrint(r) {
			return fmt.Errorf("pattern must be one word with no spaces (a command rule is os_exec(<prefix> *))")
		}
	}
	if strings.Trim(p, "*?") == "" {
		return fmt.Errorf("a pattern that matches everything is not allowed — use /permissions set <category> instead")
	}
	return nil
}

var cmdSegments = regexp.MustCompile("&&|\\|\\||[;&|\n\r`(]|\\$\\(")

func segmentsOf(command string) []string {
	var out []string
	for _, seg := range cmdSegments.Split(command, -1) {
		if s := strings.Join(strings.Fields(strings.TrimRight(seg, ")")), " "); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func (r *Rules) commandRuleLocked(seg string) (mode, pattern string, ok bool) {
	best := -1
	for p, m := range r.rules {
		body, isCmd := commandRuleBody(p)
		if !isCmd || len(body) <= best {
			continue
		}
		if pre, wild := strings.CutSuffix(body, " *"); wild {
			if seg != pre && !strings.HasPrefix(seg, pre+" ") {
				continue
			}
		} else if seg != body {
			continue
		}
		best, mode, pattern, ok = len(body), m, p, true
	}
	return mode, pattern, ok
}

func (r *Rules) LookupCommand(command string) (mode, pattern string, ok bool) {
	segs := segmentsOf(command)
	if len(segs) == 0 {
		return "", "", false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	var deny, ask, allow string
	matched := 0
	for _, seg := range segs {
		m, p, hit := r.commandRuleLocked(seg)
		if !hit {
			continue
		}
		matched++
		switch m {
		case "deny":
			deny = p
		case "ask":
			ask = p
		default:
			allow = p
		}
	}
	switch {
	case deny != "":
		return "deny", deny, true
	case ask != "":
		return "ask", ask, true
	case matched == len(segs):
		return "allow", allow, true
	}
	return "", "", false
}

var cmdWord = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]*$`)

func CommandPrefix(command string) string {
	segs := segmentsOf(command)
	if len(segs) == 0 {
		return ""
	}
	f := strings.Fields(segs[0])
	for len(f) > 0 && strings.Contains(f[0], "=") {
		f = f[1:]
	}
	if len(f) == 0 {
		return ""
	}
	words := f[:1]
	if len(f) > 1 && cmdWord.MatchString(f[1]) {
		words = f[:2]
	}
	return cmdRuleOpen + strings.Join(words, " ") + " *)"
}

func matchRank(pattern, action string) (int, bool) {
	switch ruleKind(pattern) {
	case "command":
		return 0, false
	case "glob":
		if globMatch(pattern, action) || (!strings.Contains(pattern, ":") && globMatch("*:"+pattern, action)) {
			return 2, true
		}
		return 0, false
	case "exact":
		if pattern == action {
			return 0, true
		}
		return 0, false
	}
	if pattern == action {
		return 0, true
	}
	if strings.HasSuffix(action, ":"+pattern) {
		return 1, true
	}
	return 0, false
}

func (r *Rules) Lookup(action string) (mode, pattern string, ok bool) {
	mode, pattern, ok = r.lookup(action)
	if action != "os_python" && action != "skill_script" && action != "os_exec_around_fleet" {
		return mode, pattern, ok
	}
	emode, epattern, eok := r.lookup("os_exec")
	denied := eok && emode == "deny"
	if (denied && action != "os_python") || (!ok && action != "os_exec_around_fleet") {
		return emode, epattern, eok
	}
	return mode, pattern, ok
}

func (r *Rules) Denies(action, detail string) bool {
	if r == nil {
		return false
	}
	if mode, _, ok := r.Lookup(action); ok && mode == "deny" {
		return true
	}
	if cmd, ok := execCommand(action, detail); ok {
		if mode, _, ok := r.LookupCommand(cmd); ok && mode == "deny" {
			return true
		}
	}
	return false
}

func (r *Rules) lookup(action string) (mode, pattern string, ok bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	bestRank, bestLen := 99, -1
	for p, m := range r.rules {
		rank, hit := matchRank(p, action)
		if !hit {
			continue
		}
		lit := len(strings.ReplaceAll(strings.ReplaceAll(p, "*", ""), "?", ""))
		if rank < bestRank || (rank == bestRank && (lit > bestLen || (lit == bestLen && p < pattern))) {
			bestRank, bestLen, mode, pattern, ok = rank, lit, m, p, true
		}
	}
	return mode, pattern, ok
}

func (r *Rules) Mode(action string) string {
	m, _, ok := r.Lookup(action)
	if !ok {
		return ""
	}
	return m
}

func (r *Rules) Set(pattern, mode string) error {
	pattern = strings.TrimSpace(pattern)
	if err := validRulePattern(pattern); err != nil {
		return err
	}
	pm, ok := ParseMode(mode)
	if !ok {
		return fmt.Errorf("mode must be ask|allow|deny")
	}
	r.mu.Lock()
	r.rules[pattern] = pm.String()
	snap := r.snapshotLocked()
	persist := r.persist
	r.mu.Unlock()
	r.log.Info("approval rule set", "rule", pattern, "mode", pm.String(), "kind", ruleKind(pattern))
	if persist != nil {
		persist(snap)
	}
	return nil
}

func (r *Rules) Remove(pattern string) bool {
	pattern = strings.TrimSpace(pattern)
	r.mu.Lock()
	_, had := r.rules[pattern]
	delete(r.rules, pattern)
	snap := r.snapshotLocked()
	persist := r.persist
	r.mu.Unlock()
	if !had {
		return false
	}
	r.log.Info("approval rule removed", "rule", pattern)
	if persist != nil {
		persist(snap)
	}
	return true
}

func NormalizeRules(rules map[string]string) (map[string]string, int) {
	next := map[string]string{}
	skipped := 0
	for p, m := range rules {
		pm, ok := ParseMode(m)
		if validRulePattern(strings.TrimSpace(p)) != nil || !ok {
			skipped++
			continue
		}
		next[strings.TrimSpace(p)] = pm.String()
	}
	return next, skipped
}

func (r *Rules) Load(rules map[string]string) (loaded, skipped int) {
	next, skipped := NormalizeRules(rules)
	r.mu.Lock()
	r.rules = next
	r.mu.Unlock()
	return len(next), skipped
}

func (r *Rules) snapshotLocked() map[string]string {
	out := make(map[string]string, len(r.rules))
	for p, m := range r.rules {
		out[p] = m
	}
	return out
}

func (r *Rules) Snapshot() map[string]string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.snapshotLocked()
}

func (r *Rules) Rules() []control.ToolRuleInfo {
	snap := r.Snapshot()
	out := make([]control.ToolRuleInfo, 0, len(snap))
	for p, m := range snap {
		out = append(out, control.ToolRuleInfo{Pattern: p, Mode: m, Kind: ruleKind(p)})
	}
	rank := map[string]int{"exact": 0, "name": 1, "glob": 2, "command": 3}
	sort.Slice(out, func(i, j int) bool {
		if rank[out[i].Kind] != rank[out[j].Kind] {
			return rank[out[i].Kind] < rank[out[j].Kind]
		}
		li, lj := len(strings.Trim(out[i].Pattern, "*?")), len(strings.Trim(out[j].Pattern, "*?"))
		if li != lj {
			return li > lj
		}
		return out[i].Pattern < out[j].Pattern
	})
	return out
}
