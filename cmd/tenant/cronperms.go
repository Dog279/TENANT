package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"tenant/internal/approval"
	"tenant/internal/config"
	croneng "tenant/internal/cron"
	"tenant/internal/fleet"
	"tenant/internal/plugins/osys"
	"tenant/internal/tui"
)

const (
	cronPermExecute  = "execute"
	cronPermFleet    = "fleet"
	cronPermImprove  = "improve"
	cronPermData     = "data"
	cronPermCategory = "category."
	cronPermMay      = "agent."
	cronPermDefault  = "default"
	cronPermNone     = "none"
	cronPermStarts   = "starts"
	cronInside       = "inside"
	cronOutside      = "outside"

	maxCronPermValues = 64
	maxCronPermValue  = 128
)

var cronFirstModes = map[string]string{
	catExec: croneng.ModeAllow, catWrite: croneng.ModeAllow, catDestructive: croneng.ModeDeny,
	catWeb: croneng.ModeAllow, catSend: croneng.ModeAllow, catEgress: croneng.ModeAllow,
}

func cronApprover(cfgDir, dataDir string, writeRoots func() []string, modes map[string]string) offsiteConfirm {
	return func(ctx context.Context, action, detail string) bool {
		start, err := "", error(nil)
		if action == "os_exec_dangerous" {
			start, err = commandStart(ctx, cfgDir, dataDir)
		}
		allowed := err == nil && cronAllows(start, cfgDir, dataDir, writeRoots, modes)(action, detail)
		return approval.Verdict(ctx, categorize(action), action, detail, "cron", "cron", allowed)
	}
}

func cronAllows(start, cfgDir, dataDir string, writeRoots func() []string, modes map[string]string) func(action, detail string) bool {
	return func(action, detail string) bool {
		if defaultToolRules.Denies(action, detail) || strings.HasPrefix(action, "cron_") || action == actionAroundFleet {
			return false
		}
		cat := categorize(action)
		if _, settable := cronFirstModes[cat]; !settable && !croneng.JobOnly(cat) {
			return false
		}
		if modes[cat] != croneng.ModeAllow {
			return cat == catDestructive && cronExecDestructiveOverride(action)
		}
		switch cat {
		case catDestructive:
			return cronExecDestructiveOverride(action) ||
				(!approval.IsExplicit(action) && cronDestructiveAllowed(action, detail, start, cfgDir, dataDir, writeRoots))
		case catWrite:
			return cronWriteAllowed(action, detail, cfgDir, dataDir, writeRoots)
		case catEgress:
			return unattendedEgress(detail)
		}
		return true
	}
}

func cronDestructiveAllowed(action, detail, start, cfgDir, dataDir string, writeRoots func() []string) bool {
	switch action {
	case "os_exec_dangerous":
		if i := strings.LastIndex(detail, "  [DANGER: "); i >= 0 {
			detail = detail[:i]
		}
		return !osys.ControlsTenant(detail) && !mentionsDir(detail, cfgDir) && !mentionsDir(detail, dataDir) &&
			!commandHits(detail, start, cfgDir, dataDir, writeRoots)
	case "os_write_outside":
		detail, _, _ = strings.Cut(detail, " (outside the writable roots: ")
	}
	return cronWriteAllowed(action, detail, cfgDir, dataDir, writeRoots)
}

var (
	commandWord  = regexp.MustCompile(`(?:"[^"]*"|'[^']*'|\\.|[^\s;&|()<>\x60"'\\])+`)
	commandPlain = strings.NewReplacer(`"`, "", "'", "", "`", "", `\ `, " ")
	windowsVar   = regexp.MustCompile(`(?i)\$\{?env:(\w+)\}?|%(\w+)%`)
)

func commandHits(command, start, cfgDir, dataDir string, writeRoots func() []string) bool {
	home, _ := os.UserHomeDir()
	inside, program := osys.Roots{Deny: dedupeNonEmpty(cfgDir, dataDir)}, osys.Roots{Deny: dedupeNonEmpty(exeDir())}
	var open osys.Roots
	if writeRoots != nil {
		open.Write = dedupeNonEmpty(writeRoots()...)
	}
	kept := dedupeNonEmpty(cfgDir, dataDir, exeDir(), home)
	hit := func(target string) bool {
		if inside.Check(target, false) != nil || slices.ContainsFunc(kept, func(dir string) bool { return holdsDir(target, dir) }) {
			return true
		}
		return program.Check(target, false) != nil && (len(open.Write) == 0 || open.Check(target, true) != nil)
	}
	words := append(commandWord.FindAllString(command, -1), strings.Fields(command)...)
	for _, field := range strings.Fields(command) {
		words = append(words, strings.Trim(field, "\"'`()[]{},;"))
	}
	for _, word := range words {
		target := commandTarget(commandPlain.Replace(word), home, start)
		if target == "" || (target == `\` && filepath.Separator == '/') {
			continue
		}
		if strings.Trim(target, `./\*?`) == "" || slices.ContainsFunc(commandPaths(target, start), hit) {
			return true
		}
	}
	return false
}

func commandPaths(target, start string) []string {
	volume := filepath.VolumeName(target)
	rest := target[len(volume):]
	switch {
	case start == "" || filepath.IsAbs(target) || rest == "":
		return []string{target}
	case volume != "" && !strings.EqualFold(volume, filepath.VolumeName(start)):
		return []string{target}
	case os.IsPathSeparator(rest[0]):
		return []string{filepath.VolumeName(start) + rest}
	}
	out := []string{filepath.Join(start, rest)}
	if strings.ContainsAny(rest, "*?[") && !strings.ContainsAny(rest, `/\`) {
		entries, _ := os.ReadDir(start)
		for _, e := range entries {
			if ok, _ := filepath.Match(strings.ToLower(rest), strings.ToLower(e.Name())); ok {
				out = append(out, filepath.Join(start, e.Name()))
			}
		}
	}
	return out
}

func commandTarget(word, home, start string) string {
	target := os.Expand(windowsVar.ReplaceAllString(word, "$${$1$2}"), func(name string) string {
		switch {
		case name == "HOME":
			return home
		case name == "PWD" && start != "":
			return start
		}
		return os.Getenv(name)
	})
	if rest, ok := strings.CutPrefix(target, "~"); ok && (rest == "" || strings.ContainsAny(rest[:1], `/\*`)) {
		target = home + string(filepath.Separator) + rest
	}
	if glob := strings.IndexAny(target, "*?[{"); glob >= 0 {
		if sep := strings.LastIndexAny(target[:glob], `/\`); sep >= 0 {
			target = target[:sep+1]
		}
	}
	return target
}

func holdsDir(target, dir string) bool {
	in := osys.Roots{Deny: []string{target}}
	for {
		if in.Check(dir, false) != nil {
			return true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return false
		}
		dir = parent
	}
}

func cronWriteAllowed(action, detail, cfgDir, dataDir string, writeRoots func() []string) bool {
	if mentionsDir(detail, cfgDir) || mentionsDir(detail, dataDir) || touchesProtected(detail, cfgDir, dataDir) {
		return false
	}
	if action == "wiki_save" {
		return true
	}
	if writeRoots != nil && insideRoots(detail, writeRoots()) {
		return true
	}
	return !touchesProtected(detail, exeDir())
}

type cronModesKey struct{}

func withCronExec(ctx context.Context, cfgDir, dataDir string, writeRoots func() []string, modes map[string]string) context.Context {
	ctx = withOffsiteConfirm(ctx, cronApprover(cfgDir, dataDir, writeRoots, modes))
	return withCronModes(ctx, modes)
}

func withCronModes(ctx context.Context, modes map[string]string) context.Context {
	return context.WithValue(ctx, cronModesKey{}, modes)
}

func cronModesFrom(ctx context.Context) map[string]string {
	modes, _ := ctx.Value(cronModesKey{}).(map[string]string)
	return modes
}

func cronModesHereOnly(modes map[string]string) map[string]string {
	out := maps.Clone(modes)
	maps.DeleteFunc(out, func(kind, _ string) bool { return croneng.JobOnly(kind) })
	return out
}

func cronHeldTitles(held []string) string {
	titles := make([]string, len(held))
	for i, power := range held {
		titles[i] = cmp.Or(approval.CategoryPlain[power].Title, "Start outside the sandbox")
	}
	return strings.Join(titles, ", ")
}

func cronModesNote(job croneng.Job) string {
	if !job.Exec {
		return ""
	}
	var allowed, blocked []string
	differs := false
	for _, cat := range approval.Categories {
		first, settable := cronFirstModes[cat]
		if !settable && job.Modes[cat] != croneng.ModeAllow {
			continue
		}
		title := strings.ToLower(approval.CategoryPlain[cat].Title)
		allow := job.Modes[cat] == croneng.ModeAllow
		if allow {
			allowed = append(allowed, title)
		} else {
			blocked = append(blocked, title)
		}
		differs = differs || allow != (first == croneng.ModeAllow)
	}
	if !differs {
		return ""
	}
	return "\n\nThis job's own limits, set by the operator, replace the general ones above. Allowed: " + listOrNothing(allowed) +
		". Blocked: " + listOrNothing(blocked) +
		". A blocked action is refused: say so in your summary instead of trying another way."
}

func listOrNothing(items []string) string {
	if len(items) == 0 {
		return "nothing"
	}
	return strings.Join(items, ", ")
}

var cronMayCells = []string{"host", "host_exec", "fleet", "fleet_exec"}

var cronFirstMay = map[string]string{"host": "ask", "host_exec": "deny", "fleet": "deny", "fleet_exec": "deny"}

func cronCleanDefaults(d config.CronDefaults) config.CronDefaults {
	out := config.CronDefaults{Exec: d.Exec}
	if entries, err := croneng.FleetEntries(d.Fleet); err == nil {
		out.Fleet = entries
	}
	for cat := range cronFirstModes {
		saved, ok := d.Permissions[cat]
		if !ok {
			continue
		}
		mode := croneng.ModeDeny
		if m, known := approval.ParseMode(saved); known && m == approval.ModeAllow {
			mode = croneng.ModeAllow
		}
		if out.Permissions == nil {
			out.Permissions = map[string]string{}
		}
		out.Permissions[cat] = mode
	}
	return out
}

func cronCleanMay(saved map[string]string) map[string]string {
	var out map[string]string
	for _, cell := range cronMayCells {
		v, ok := saved[cell]
		if !ok {
			continue
		}
		m, known := approval.ParseMode(v)
		if !known {
			m = approval.ModeDeny
		}
		if out == nil {
			out = map[string]string{}
		}
		out[cell] = m.String()
	}
	return out
}

func cronEngineDefaults(d config.CronDefaults) croneng.Defaults {
	modes := maps.Clone(cronFirstModes)
	maps.Copy(modes, d.Permissions)
	return croneng.Defaults{Exec: d.Exec, Fleet: d.Fleet, Modes: modes}
}

func cronDefaultsFrom(lc *launchConfig) croneng.Defaults {
	if lc == nil {
		return cronEngineDefaults(config.CronDefaults{})
	}
	return cronEngineDefaults(cronCleanDefaults(lc.Cron.Defaults))
}

func (m *cronManager) usePerms(cfgDir string, lc *launchConfig) {
	m.permsMu.Lock()
	defer m.permsMu.Unlock()
	if lc == nil {
		m.defaults, m.agentMay = config.CronDefaults{}, nil
		m.savePerms = func(func(*config.Cron)) error { return nil }
		return
	}
	m.defaults, m.agentMay = cronCleanDefaults(lc.Cron.Defaults), cronCleanMay(lc.Cron.AgentMay)
	m.savePerms = func(edit func(*config.Cron)) error {
		defaults, agentMay := lc.Cron.Defaults, lc.Cron.AgentMay
		err := persistLaunchConfig(cfgDir, lc, func(lc *launchConfig) { edit(&lc.Cron) })
		if err != nil {
			lc.Cron.Defaults, lc.Cron.AgentMay = defaults, agentMay
		}
		return err
	}
}

func cronJobDefs(lc *launchConfig) []croneng.JobDef {
	if lc == nil {
		return nil
	}
	defs := make([]croneng.JobDef, 0, len(lc.Cron.Jobs)+len(lc.Cron.MachineJobs))
	for _, j := range slices.Concat(lc.Cron.Jobs, lc.Cron.MachineJobs) {
		defs = append(defs, croneng.JobDef(j))
	}
	return defs
}

func cronSaveJobs(cfgDir string, lc *launchConfig) func([]croneng.JobDef) error {
	return func(defs []croneng.JobDef) error {
		if lc == nil {
			return nil
		}
		var here, onMachines []cronJobConfig
		for _, d := range defs {
			if d.Machine != "" {
				onMachines = append(onMachines, cronJobConfig(d))
			} else {
				here = append(here, cronJobConfig(d))
			}
		}
		return persistLaunchConfig(cfgDir, lc, func(lc *launchConfig) {
			lc.Cron.Jobs, lc.Cron.MachineJobs = here, onMachines
		})
	}
}

func cronSaveExec(cfgDir string, lc *launchConfig) func(bool) error {
	return func(on bool) error {
		if lc == nil {
			return nil
		}
		return persistLaunchConfig(cfgDir, lc, func(lc *launchConfig) { lc.Cron.AllowExec = on })
	}
}

const cronGroupRef = "group:"

func cronReach(entries []string) (ids, gone []string) {
	for _, entry := range entries {
		name, isGroup := strings.CutPrefix(entry, cronGroupRef)
		if !isGroup {
			ids = append(ids, entry)
			continue
		}
		g, err := defaultFleet.Group(name)
		if err != nil {
			gone = append(gone, name)
			continue
		}
		ids = append(ids, g.Machines...)
	}
	slices.Sort(ids)
	slices.Sort(gone)
	return slices.Compact(ids), slices.Compact(gone)
}

func cronMachines(ctx context.Context, job croneng.Job, warn string) ([]string, string) {
	ids, gone := cronReach(job.Fleet)
	if len(gone) == 0 {
		return ids, warn
	}
	groups := strings.Join(gone, ", ")
	croneng.FleetGroupGone.Log(ctx, "job", job.Label(), "id", job.ID, "groups", groups)
	return ids, fmt.Sprintf("⚠️ Job %s may reach fleet group %s, which is not there\n\n", job.Label(), groups) + warn
}

func cronFleetNames(entries []string) []string {
	out := fleetNames(entries)
	for i, entry := range entries {
		name, isGroup := strings.CutPrefix(entry, cronGroupRef)
		if !isGroup {
			continue
		}
		if g, err := defaultFleet.Group(name); err == nil {
			out[i] = "group " + g.Name
		} else {
			out[i] = "group " + name + " (gone)"
		}
	}
	return out
}

func cronMachine(ref string, confirmed bool) (fleet.Machine, error) {
	st := fleetStore()
	if st == nil {
		return fleet.Machine{}, errNoFleetHere
	}
	m, err := (fleetOps{store: st}).machine(ref)
	switch {
	case err != nil:
		return fleet.Machine{}, err
	case m.State == fleet.StateRevoked:
		return fleet.Machine{}, fmt.Errorf("%s is revoked", fleetName(m.Name))
	case confirmed && m.State != fleet.StateConfirmed && m.State != fleet.StatePaused:
		return fleet.Machine{}, fmt.Errorf("%s waits for the operator to confirm it on the master", fleetName(m.Name))
	}
	return m, nil
}

var errNoFleetHere = errors.New("this Tenant has no fleet: tenant fleet init")

func cronFleetEntries(refs []string) ([]string, error) {
	if len(refs) == 1 && strings.EqualFold(refs[0], cronPermNone) {
		return nil, nil
	}
	entries := make([]string, 0, len(refs))
	for _, ref := range refs {
		entry, err := cronFleetEntry(ref)
		if err != nil {
			return nil, err
		}
		entries = append(entries, entry)
	}
	return croneng.FleetEntries(entries)
}

func cronFleetEntry(ref string) (string, error) {
	st := fleetStore()
	if st == nil {
		return "", errNoFleetHere
	}
	name, isGroup := strings.CutPrefix(ref, cronGroupRef)
	if !isGroup {
		if _, err := (fleetOps{store: st}).find(ref); !errors.Is(err, fleet.ErrUnknown) {
			m, err := cronMachine(ref, false)
			return m.ID, err
		}
	}
	if _, err := defaultFleet.Groups(); err != nil {
		return "", err
	}
	g, err := defaultFleet.Group(name)
	if err != nil {
		return "", fmt.Errorf("no machine or group %s in this fleet (tenant fleet list, tenant fleet group)", fleetQuote(ref))
	}
	return cronGroupRef + g.Name, nil
}

type cronFleetTarget struct {
	Entry, Name string
	Group, Gone bool
}

func cronFleetTargets(entries []string) []cronFleetTarget {
	st := fleetStore()
	out := make([]cronFleetTarget, len(entries))
	for i, entry := range entries {
		t := cronFleetTarget{Entry: entry, Name: entry, Gone: true}
		if name, isGroup := strings.CutPrefix(entry, cronGroupRef); isGroup {
			t.Name, t.Group = name, true
			if g, err := defaultFleet.Group(name); err == nil {
				t.Name, t.Gone = g.Name, false
			}
		} else if st != nil {
			if m, err := st.Machine(entry); err == nil {
				t.Name, t.Gone = fleetName(m.Name), m.State == fleet.StateRevoked
			}
		}
		out[i] = t
	}
	return out
}

type cronPermRow struct {
	Setting string
	Value   string
	Targets []cronFleetTarget
	Own     bool
	Fixed   bool
}

type cronPermsView struct {
	ID, Label string
	Shell     bool
	Improve   string
	Data      string
	Note      string
	Rows      []cronPermRow
	May       []cronPermRow
}

func (m *cronManager) job(id string) (croneng.Job, error) {
	jobs := m.engine.List()
	i := slices.IndexFunc(jobs, func(j croneng.Job) bool { return j.ID == id })
	if i < 0 {
		return croneng.Job{}, fmt.Errorf("no job with id %q", id)
	}
	return jobs[i], nil
}

func (m *cronManager) perms(id string) (cronPermsView, error) {
	if id == "" {
		d := m.engine.Defaults()
		v := cronPermsView{Rows: cronPermRows(d.Exec, d.Fleet, d.Modes)}
		m.permsMu.Lock()
		defer m.permsMu.Unlock()
		for _, cell := range cronMayCells {
			name := cronPermMay + cell
			v.May = append(v.May, cronPermRow{Setting: name, Value: cronDefaultValue(m.cronConfig(), name)})
		}
		return v, nil
	}
	j, err := m.job(id)
	if err != nil {
		return cronPermsView{}, err
	}
	v := cronJobPerms(j)
	v.Note = m.improveNote(j)
	return v, nil
}

func cronJobPerms(j croneng.Job) cronPermsView {
	v := cronPermsView{ID: j.ID, Label: j.Label(), Shell: j.KindOf() == croneng.KindShell, Improve: cmp.Or(j.Improve, croneng.ImproveOff), Data: cmp.Or(j.Data, croneng.DataInternal), Rows: cronPermRows(j.Exec, j.Fleet, j.Modes)}
	for i := range v.Rows {
		r := &v.Rows[i]
		switch r.Setting {
		case cronPermExecute:
			r.Own = !j.UsesDefault(croneng.SettingExec)
		case cronPermFleet:
			r.Own = !j.UsesDefault(croneng.SettingFleet)
		default:
			cat := strings.TrimPrefix(r.Setting, cronPermCategory)
			if croneng.JobOnly(cat) {
				r.Fixed = j.Refuses(cat) != nil
				r.Own = j.Modes[cat] == croneng.ModeAllow
				if r.Own {
					r.Value = croneng.ModeAllow
				}
				continue
			}
			_, own := j.Permissions[cat]
			r.Own = own && !r.Fixed
		}
	}
	if v.Shell {
		v.Rows = slices.DeleteFunc(v.Rows, func(r cronPermRow) bool {
			cat, isCategory := strings.CutPrefix(r.Setting, cronPermCategory)
			return !isCategory || cat != catExec && !croneng.JobOnly(cat)
		})
	}
	starts := cronPermRow{Setting: cronPermStarts, Value: cronInside, Own: j.Outside, Fixed: j.Refuses(croneng.StartOutside) != nil}
	if j.Outside {
		starts.Value = cronOutside
	}
	v.Rows = append(v.Rows, starts)
	return v
}

func cronPermRows(exec bool, entries []string, modes map[string]string) []cronPermRow {
	rows := []cronPermRow{
		{Setting: cronPermExecute, Value: onOff(exec)},
		{Setting: cronPermFleet, Value: cmp.Or(strings.Join(cronFleetNames(entries), ", "), cronPermNone), Targets: cronFleetTargets(entries)},
	}
	for _, cat := range approval.Categories {
		_, settable := cronFirstModes[cat]
		mode := croneng.ModeDeny
		if settable && modes[cat] == croneng.ModeAllow {
			mode = croneng.ModeAllow
		}
		rows = append(rows, cronPermRow{Setting: cronPermCategory + cat, Value: mode, Fixed: !settable})
	}
	return rows
}

func (m *cronManager) AgentMay(onFleet, exec bool) approval.Mode {
	cell := "host"
	if onFleet {
		cell = "fleet"
	}
	if exec {
		cell += "_exec"
	}
	m.permsMu.Lock()
	defer m.permsMu.Unlock()
	mode, ok := approval.ParseMode(cronDefaultValue(m.cronConfig(), cronPermMay+cell))
	if !ok {
		return approval.ModeDeny
	}
	return mode
}

func (m *cronManager) cronConfig() config.Cron {
	return config.Cron{Defaults: m.defaults, AgentMay: m.agentMay}
}

func (m *cronManager) inLoop(active func() bool) {
	m.permsMu.Lock()
	defer m.permsMu.Unlock()
	m.loop = active
}

func (m *cronManager) looping() bool {
	m.permsMu.Lock()
	active := m.loop
	m.permsMu.Unlock()
	return active != nil && active()
}

func cronInLoop(c tui.CronControl, active func() bool) {
	if t, ok := c.(tuiCron); ok {
		t.m.inLoop(active)
	}
}
