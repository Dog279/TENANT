package main

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"tenant/internal/approval"
	"tenant/internal/dashboard"
	"tenant/internal/fleet"
	"tenant/internal/secrets"
)

type dashFleet struct {
	ops fleetOps
	lc  *launchConfig
}

func newDashFleet(c *commonFlags, stg *settings, mu *sync.Mutex) dashFleet {
	lc := c.lc
	if lc == nil {
		lc = &launchConfig{}
	}
	return dashFleet{lc: lc, ops: liveFleetOps(c, stg, mu, surfaceDashboard)}
}

func (d dashFleet) Init(listen string, addresses []string, by string) error {
	if listen != "" {
		if _, _, err := net.SplitHostPort(listen); err != nil {
			return dashboard.PlainError("Nothing changed: the fleet port listens on a host:port address, like 0.0.0.0:9777.")
		}
	}
	if fleet.CheckAddresses(addresses) != nil {
		return dashboard.PlainError("Nothing changed: each address a machine dials is a host:port it can reach, like master.example:9777.")
	}
	if _, _, err := initFleet(d.ops, d.lc, listen, addresses, by); err != nil {
		return err
	}
	liveHolderLine(fleetInitWait)
	return nil
}

func dashTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return fleetTime(t)
}

func onMachine(can string) string {
	return strings.ReplaceAll(can, "on this computer", "on this machine")
}

func dashRuleRows(rules map[string]string) []dashboard.ToolRuleRow {
	out := make([]dashboard.ToolRuleRow, 0, len(rules))
	for _, p := range slices.Sorted(maps.Keys(rules)) {
		out = append(out, dashboard.ToolRuleRow{Pattern: p, Mode: rules[p]})
	}
	return out
}

func (d dashFleet) View() dashboard.FleetView {
	var v dashboard.FleetView
	if _, err := os.Lstat(fleet.MasterIdentityPath(d.ops.cfgDir)); err != nil {
		v.Listen = cmp.Or(d.lc.Fleet.Listen, defaultFleetListen)
		v.Dial = strings.Join(fleetDefaultAddresses(v.Listen), ", ")
		return v
	}
	v.Master, v.RemoteConfirm, v.ConfirmDigits = true, fleetRemoteConfirmOn(d.ops.cfgDir), fleetConfirmDigits(d.ops.cfgDir)
	v.OwnRelease = fleetOwnTag()
	if rec, _, err := d.ops.store.Recovery(); err == nil && rec == "" {
		v.NoRecovery = true
	}
	v.Holder, v.Here = fleetHolding()
	if ro := fleetRollouter(); ro != nil {
		if st, ok := ro.State(); ok {
			v.Rollout = dashRollout(st)
		}
	}
	machines, err := d.ops.store.Machines()
	if err != nil {
		v.Err = err
		return v
	}
	f, err := d.ops.schemes()
	if err != nil {
		v.Err = err
		return v
	}
	fleetRules := f.Rules().Snapshot()
	v.Rules = dashRuleRows(fleetRules)
	local, localErr := d.ops.local()
	if set, err := f.Defaults(); err != nil {
		v.DefaultsErr = err
	} else if localErr == nil {
		copied := approval.MasterCopy(local)
		for _, c := range approval.Categories {
			v.Defaults = append(v.Defaults, dashboard.FleetDefault{
				PermissionRow: dashboard.PermissionRow{Category: c, Mode: set[c], Title: approval.CategoryPlain[c].Title, Can: onMachine(approval.CategoryPlain[c].Can)},
				Inherited:     copied[c],
			})
		}
	}
	groups, groupsErr := f.Groups()
	v.GroupsErr = groupsErr
	if set, err := f.Defaults(); err == nil && localErr == nil && groupsErr == nil {
		b, _ := json.Marshal(struct {
			Local    approval.Scheme
			Defaults map[string]string
			Rules    map[string]string
			Groups   []approval.Group
		}{local, set, fleetRules, groups})
		sum := sha256.Sum256(b)
		v.LayersKey = hex.EncodeToString(sum[:8])
	}
	differs, applyUnknown := map[string]bool{}, false
	fresh := func(id string) *approval.Scheme {
		if localErr != nil {
			return nil
		}
		s, err := f.Fresh(id, local)
		if err != nil {
			return nil
		}
		return &s
	}
	v.NoFresh = fresh("") == nil
	links := fleetLinks()
	for _, m := range machines {
		var link *fleet.MachineStatus
		if links != nil {
			st := links[m.ID]
			link = &st
		}
		mv := dashMachine(m, link)
		for _, g := range groups {
			if _, in := slices.BinarySearch(g.Machines, m.ID); in {
				mv.Groups = append(mv.Groups, g.Name)
			}
		}
		mv.Memory, mv.MemoryDetail = memoryStateIn(d.ops.dataDir, m.ID)
		if u := fleetUpdater(); u != nil {
			if st, ok := u.State(m.ID); ok {
				mv.Update = dashUpdate(st, link)
			}
		}
		if m.State == fleet.StatePending {
			if _, p, err := d.ops.preview(m, nil); err == nil {
				mv.Start = dashStart(p)
			}
		}
		if b, err := f.Child(m.ID); err == nil {
			mv.HasScheme = true
			for _, p := range b.Permissions() {
				mv.Perms = append(mv.Perms, dashboard.PermissionRow{Category: p.Category, Mode: p.Mode, Title: p.Title, Can: onMachine(p.Can)})
			}
			for _, r := range b.Rules() {
				mv.Rules = append(mv.Rules, dashboard.ToolRuleRow{Pattern: r.Pattern, Mode: r.Mode, Kind: r.Kind})
			}
			if s, err := f.Scheme(m.ID); err == nil && m.State == fleet.StateConfirmed {
				if applied, err := f.Applied(m.ID); err != nil {
					applyUnknown = true
				} else {
					differs[m.ID] = len(s.Drift(applied)) > 0
				}
			}
			if s, err := f.Scheme(m.ID); err == nil && !v.NoFresh && m.State != fleet.StatePending && m.State != fleet.StateRevoked {
				want := fresh(m.ID)
				if want == nil {
					want = &s
				}
				for _, dr := range s.Drift(*want) {
					row := dashboard.FleetDrift{Rule: dr.Rule, Key: dr.Key, Have: dr.Have, Want: dr.Want}
					if dr.Rule {
						row.FleetRule = dr.Want != "" && fleetRules[dr.Key] == dr.Want
					} else {
						row.Title = approval.CategoryPlain[dr.Key].Title
					}
					mv.Drift = append(mv.Drift, row)
				}
			}
		}
		v.Machines = append(v.Machines, mv)
	}
	for _, g := range groups {
		row := dashboard.FleetGroup{Name: g.Name, Members: g.Machines, Rules: dashRuleRows(g.ToolRules)}
		for _, id := range g.Machines {
			if differs[id] {
				row.Differ++
			}
		}
		if applyUnknown {
			row.Differ = -1
		}
		v.Groups = append(v.Groups, row)
	}
	return v
}

func dashMachine(m fleet.Machine, link *fleet.MachineStatus) dashboard.FleetMachine {
	mv := dashboard.FleetMachine{
		ID: m.ID, Name: fleetName(m.Name), State: string(m.State),
		Certificate: m.Fingerprint, Enrolled: dashTime(m.EnrolledAt), Confirmed: dashTime(m.ConfirmedAt), Revoked: dashTime(m.RevokedAt), Wipe: m.Wipe,
		OS: fleetQuote(m.Reported.OS), User: fleetQuote(m.Reported.User), Version: fleetQuote(m.Reported.Version),
		Sandbox: fleetQuote(m.Reported.Sandbox), Ceiling: fleetQuote(m.Reported.Ceiling),
	}
	if link == nil {
		return mv
	}
	mv.Link, mv.Online = linkText(m, *link), link.Online && m.State == fleet.StateConfirmed
	if link.Online {
		mv.Remote, mv.LinkVersion, mv.Calls = fleetQuote(link.Remote), link.Link, link.InFlight
	}
	if link.LastError != "" {
		mv.LastEnded = fleetQuote(link.LastError)
	}
	return mv
}

func dashStart(p fleetPreview) *dashboard.FleetStart {
	out := &dashboard.FleetStart{Kept: p.Kept, Key: schemeShown(p.Scheme)}
	modes := approval.SavedModes(p.Scheme.Permissions)
	for _, c := range approval.Categories {
		mode := modes[c].String()
		out.Perms = append(out.Perms, dashboard.FleetStartPerm{
			PermissionRow: dashboard.PermissionRow{Category: c, Mode: mode, Title: approval.CategoryPlain[c].Title, Can: onMachine(approval.CategoryPlain[c].Can)},
			Note:          p.catNote(c, mode),
		})
	}
	for _, r := range dashRuleRows(p.Scheme.ToolRules) {
		out.Rules = append(out.Rules, dashboard.FleetStartRule{ToolRuleRow: r, Note: p.ruleNote(r.Pattern, r.Mode)})
	}
	return out
}

func (d dashFleet) machine(id string) (fleet.Machine, error) {
	m, err := d.ops.store.Machine(id)
	if errors.Is(err, fleet.ErrUnknown) {
		return m, dashboard.PlainError("That machine isn't part of this fleet. Nothing changed.")
	}
	return m, err
}

func (d dashFleet) Confirm(id, code string, pairs []string, by string) error {
	m, err := d.machine(id)
	if err != nil {
		return err
	}
	ops := d.ops
	if by != "" {
		if !fleetRemoteConfirmOn(ops.cfgDir) {
			return dashboard.PlainError("Nothing changed: confirming a machine from a browser that is not on the computer running Tenant is turned off. It is turned on in a terminal there: tenant fleet remote-confirm on")
		}
		ops.surface, ops.by = surfaceDashboardRemote, by
	}
	set, err := parseSet(pairs)
	if err != nil {
		return err
	}
	_, _, err = ops.confirmMachine(m.ID, code, set)
	switch {
	case errors.Is(err, fleet.ErrWrongCode):
		return dashboard.PlainError("Those aren't the six digits that machine shows. Nothing changed. If they never match, the machine waiting here is not the one in front of you: revoke it.")
	case err != nil && m.State != fleet.StatePending:
		return dashboard.PlainError("That machine isn't waiting to be confirmed. Nothing changed.")
	}
	return err
}

func (d dashFleet) Rename(id, name string) error {
	m, err := d.machine(id)
	if err != nil {
		return err
	}
	_, err = d.ops.rename(m.ID, name)
	return err
}

func (d dashFleet) Revoke(id string, deleteSettings bool) error {
	m, err := d.machine(id)
	if err != nil {
		return err
	}
	_, err = d.ops.revoke(m.ID, deleteSettings)
	return err
}

func (d dashFleet) Remove(id string) error {
	m, err := d.machine(id)
	if err != nil {
		return err
	}
	if m.State == fleet.StateRevoked {
		return dashboard.PlainError("Nothing changed: that machine is revoked already, and a revoked machine no longer connects, so it can't be told to wipe itself. Delete its record instead.")
	}
	_, _, err = d.ops.remove(m.ID)
	return err
}

func (d dashFleet) child(id string) (*approvalBroker, error) {
	m, err := d.machine(id)
	if err != nil {
		return nil, err
	}
	f, err := d.ops.schemes()
	if err != nil {
		return nil, err
	}
	return f.Child(m.ID)
}

func (d dashFleet) SetPermission(id, category, mode string) error {
	b, err := d.child(id)
	if err != nil {
		return err
	}
	known, err := b.SetPermissionFrom(surfaceDashboard, category, mode)
	if err == nil && !known {
		err = errors.New("no category " + fleetQuote(category))
	}
	return err
}

func (d dashFleet) SetRule(id, pattern, mode string) error {
	b, err := d.child(id)
	if err != nil {
		return err
	}
	return b.SetRule(pattern, mode)
}

func (d dashFleet) RemoveRule(id, pattern string) (bool, error) {
	b, err := d.child(id)
	if err != nil {
		return false, err
	}
	return b.RemoveRule(pattern)
}

func (d dashFleet) Recopy(id, from string) error {
	m, err := d.machine(id)
	if err != nil {
		return err
	}
	f, err := d.ops.schemes()
	if err != nil {
		return err
	}
	_, err = d.ops.recopy(f, m, from)
	return err
}

func (d dashFleet) Enroll(name, by string, groups []string) (dashboard.FleetEnrollment, error) {
	if _, err := fleetIdentity(d.ops.cfgDir); err != nil {
		return dashboard.FleetEnrollment{}, dashboard.PlainError("No code was made: this Tenant has no fleet yet. Set it up on this page first, or run tenant fleet init in a terminal on the computer running Tenant.")
	}
	if addrs, err := d.ops.store.Addresses(); err == nil && len(addrs) == 0 {
		return dashboard.FleetEnrollment{}, dashboard.PlainError("No code was made: the fleet has no address for a machine to dial. Add one in a terminal: tenant fleet address add HOST:PORT")
	}
	e, err := d.ops.issueCode(name, 0, "", by, groups...)
	if err != nil {
		return dashboard.FleetEnrollment{}, err
	}
	out := dashboard.FleetEnrollment{Name: fleetName(e.Name), Code: e.Code, Expires: dashTime(e.Expires),
		Addresses: e.Addresses, Warning: addressWarning(e.Addresses), Digits: e.Digits}
	lines, note := enrollPaste(e.Code)
	for _, l := range lines {
		out.Lines = append(out.Lines, dashboard.FleetPasteLine{For: l.For, Line: l.Line})
	}
	out.Note = note
	return out, nil
}

func dashUpdate(st fleetUpdateState, link *fleet.MachineStatus) *dashboard.FleetUpdate {
	out := &dashboard.FleetUpdate{From: st.From, To: st.To, Stage: st.Stage, Running: !st.Over(), Lines: st.Lines,
		Started: dashTime(st.Started), Finished: dashTime(st.Finished), Code: st.Code}
	out.Step, out.Percent = st.Progress()
	if st.Unheard && st.Over() && link != nil && !link.Online {
		out.Away = dashTime(st.Finished)
		if !link.Since.IsZero() {
			out.Away = dashTime(link.Since)
		}
	}
	return out
}

func (d dashFleet) Update(id, version, build string, allowOlder bool) error {
	m, err := d.machine(id)
	if err != nil {
		return err
	}
	mgr, upd := fleetManager(), fleetUpdater()
	if mgr == nil || upd == nil {
		if elsewhere := fleetHeldElsewhere(); elsewhere != "" {
			return dashboard.PlainError("Nothing was sent: " + strings.TrimPrefix(elsewhere, "fleet: ") + ", and a machine is updated from the process that holds the fleet.")
		}
		return dashboard.PlainError("Nothing was sent: no process holds the fleet right now, so no machine is online.")
	}
	o := fleetUpdateOpts{version: version, allowOlder: allowOlder, build: build}
	if err := upd.Start(mgr, m.ID, o); err != nil {
		return dashboard.PlainError("Nothing was sent: " + err.Error() + ".")
	}
	d.updateAsked(m, o, "")
	return nil
}

func (d dashFleet) updateAsked(m fleet.Machine, o fleetUpdateOpts, rollout string) {
	to := cmp.Or(o.aimed().version, "the latest release")
	if o.build != "" {
		to = "the build " + filepath.Base(o.build)
	}
	d.ops.audit(m, "update asked for", "to "+to+rollout)
}

func (d dashFleet) StartRollout(ids []string, version string, allowOlder bool, limit int) error {
	switch {
	case version != "" && !versionArg.MatchString(version):
		return dashboard.PlainError("Nothing was sent: " + fleetQuote(version) + " is not a version (vX.Y.Z).")
	case limit < 1 || limit > fleetRolloutLimit:
		return dashboard.PlainError("Nothing was sent: a rollout updates 1 to 8 machines at once.")
	}
	mgr, ro := fleetManager(), fleetRollouter()
	if mgr == nil || ro == nil {
		if elsewhere := fleetHeldElsewhere(); elsewhere != "" {
			return dashboard.PlainError("Nothing was sent: " + strings.TrimPrefix(elsewhere, "fleet: ") + ", and a machine is updated from the process that holds the fleet.")
		}
		return dashboard.PlainError("Nothing was sent: no process holds the fleet right now, so no machine is online.")
	}
	machines := make([]fleetRolloutMachine, 0, len(ids))
	for _, id := range ids {
		m, err := d.ops.store.Machine(id)
		switch {
		case errors.Is(err, fleet.ErrUnknown):
			m.Name = id
		case err != nil:
			return err
		}
		machines = append(machines, fleetRolloutMachine{ID: id, Name: m.Name})
	}
	o := fleetUpdateOpts{version: version, allowOlder: allowOlder}
	if err := ro.Start(mgr, machines, o, limit); err != nil {
		return dashboard.PlainError("Nothing was sent: " + err.Error() + ".")
	}
	for _, m := range machines {
		d.updateAsked(fleet.Machine{ID: m.ID, Name: m.Name}, o, fmt.Sprintf(", in a rollout of %d machines, %d at a time", len(machines), limit))
	}
	return nil
}

func (d dashFleet) StopRollout() bool {
	ro := fleetRollouter()
	return ro != nil && ro.Stop()
}

func dashRollout(st fleetRolloutState) *dashboard.FleetRollout {
	out := &dashboard.FleetRollout{Version: st.Version, Limit: st.Limit, Running: !st.Over(), Stopped: st.Stopped}
	for _, m := range st.Machines {
		out.Machines = append(out.Machines, dashboard.FleetRolloutMachine{ID: m.ID, Status: m.Status})
	}
	return out
}

func dashSaid(err error) error {
	if err == nil {
		return nil
	}
	return dashboard.PlainError("Nothing changed: " + strings.TrimSuffix(strings.TrimPrefix(err.Error(), "fleet: "), ".") + ".")
}

func (d dashFleet) SetDefault(category, mode string) error {
	if mode == "" {
		_, err := d.ops.unsetDefault(category)
		return dashSaid(err)
	}
	return dashSaid(d.ops.setDefault(category, mode))
}

func (d dashFleet) SetDefaultRule(pattern, mode string) error {
	return dashSaid(d.ops.setDefaultRule(pattern, mode))
}

func (d dashFleet) RemoveDefaultRule(pattern string) (bool, error) {
	removed, err := d.ops.removeDefaultRule(pattern)
	return removed, dashSaid(err)
}

func (d dashFleet) CreateGroup(name string) error {
	_, err := d.ops.createGroup(name)
	return dashSaid(err)
}

func (d dashFleet) DeleteGroup(group string) error {
	_, err := d.ops.deleteGroup(group)
	return dashSaid(err)
}

func (d dashFleet) AddMembers(group string, machines []string) error {
	for _, id := range machines {
		if !machineIDShape.MatchString(id) {
			return dashboard.PlainError("Nothing changed: a machine is named by its id.")
		}
	}
	_, err := d.ops.addToGroup(group, machines)
	return dashSaid(err)
}

func (d dashFleet) RemoveMembers(group string, machines []string) error {
	for _, id := range machines {
		if !machineIDShape.MatchString(id) {
			return dashboard.PlainError("Nothing changed: a machine is named by its id.")
		}
	}
	_, err := d.ops.removeFromGroup(group, machines)
	return dashSaid(err)
}

func (d dashFleet) SetGroupRule(group, pattern, mode string) error {
	return dashSaid(d.ops.setGroupRule(group, pattern, mode))
}

func (d dashFleet) RemoveGroupRule(group, pattern string) (bool, error) {
	removed, err := d.ops.removeGroupRule(group, pattern)
	return removed, dashSaid(err)
}

func (d dashFleet) Bulk(op dashboard.FleetBulkOp, ids []string) []dashboard.FleetBulkResult {
	var edit []string
	switch op.Action {
	case dashboard.FleetBulkPermission:
		edit = []string{"set", op.Category, op.Mode}
	case dashboard.FleetBulkRule:
		edit = []string{"add", op.Pattern, op.Mode}
	case dashboard.FleetBulkUnrule:
		edit = []string{"rm", op.Pattern}
	}
	ms := make([]fleet.Machine, len(ids))
	for i, id := range ids {
		m, err := d.ops.store.Machine(id)
		if err != nil {
			m = fleet.Machine{ID: id, Name: id}
		}
		ms[i] = m
	}
	rs, err := d.ops.bulk(ms, func(f *approval.Fleet, m fleet.Machine) (string, error) {
		switch op.Action {
		case dashboard.FleetBulkApply:
			return d.ops.recopy(f, m, "defaults")
		case dashboard.FleetBulkCopy:
			return d.ops.recopy(f, m, "master")
		case dashboard.FleetBulkPermission, dashboard.FleetBulkRule, dashboard.FleetBulkUnrule:
			return d.ops.editMachine(f, m, edit)
		}
		return "", errors.New("that is not a change this page makes")
	})
	out := make([]dashboard.FleetBulkResult, len(ids))
	for i, m := range ms {
		out[i] = dashboard.FleetBulkResult{ID: m.ID, Name: fleetName(m.Name)}
		switch {
		case err != nil:
			out[i].Said = "the fleet's approval settings can't be read right now"
		case i < len(rs):
			out[i].Done, out[i].Said = rs[i].OK, strings.TrimPrefix(rs[i].Said, "fleet: ")
		}
	}
	return out
}

var machineIDShape = regexp.MustCompile(`^m[0-9a-f]{16}$`)

func (d dashFleet) Recover(id, was string, identity []byte) (string, error) {
	buf, err := secrets.NewLockedBuffer(identity)
	if err != nil {
		clear(identity)
		return "", err
	}
	defer buf.Release()
	m, err := d.machine(id)
	if err != nil {
		return "", err
	}
	if was != "" && !machineIDShape.MatchString(was) {
		return "", dashboard.PlainError("Nothing changed: --was takes a machine id (m and 16 hex digits), as `tenant child status` on the machine shows it.")
	}
	if fleetManager() == nil {
		if elsewhere := fleetHeldElsewhere(); elsewhere != "" {
			return "", dashboard.PlainError("Nothing changed: " + strings.TrimPrefix(elsewhere, "fleet: ") + ", and a machine's memory is read there.")
		}
		return "", dashboard.PlainError("Nothing changed: no process holds the fleet right now, so no machine is online.")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	said, err := fleetRecover(ctx, m.ID, was, buf)
	if err != nil {
		return "", dashboard.PlainError("Nothing changed: " + err.Error() + ".")
	}
	d.ops.audit(m, "memory recovered", said)
	return said, nil
}
