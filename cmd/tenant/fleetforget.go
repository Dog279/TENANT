package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"tenant/internal/fleet"
	"tenant/internal/fleet/shadow"
	"tenant/internal/fsperm"
	"tenant/internal/improve"
	"tenant/internal/memory/distill"
	"tenant/internal/memory/episodic"
	"tenant/internal/privacy"
)

const (
	fleetForgetsFile  = "forgets.age"
	fleetForgetPrefix = "forget-"
	fleetForgetsMax   = 8 << 20
	inventoryMark     = "inventory"

	fleetForgetListMax = 10000
	fleetForgetTextMax = 4096
)

var fleetMachineID = regexp.MustCompile(`^m[0-9a-f]{16}$`)

type fleetForget struct {
	At       time.Time            `json:"at"`
	Sessions []string             `json:"sessions,omitempty"`
	Runs     []string             `json:"runs,omitempty"`
	Match    string               `json:"match,omitempty"`
	Before   time.Time            `json:"before,omitzero"`
	Agent    string               `json:"agent,omitempty"`
	Machines map[string]*forgetOn `json:"machines,omitempty"`
}

type forgetOn struct {
	Applied bool   `json:"applied,omitempty"`
	Gen     uint64 `json:"gen,omitempty"`
	Purged  bool   `json:"purged,omitempty"`
	Foreign bool   `json:"foreign,omitempty"`
}

func (f *fleetForget) selector() privacy.Selector {
	return privacy.Selector{Sessions: f.Sessions, Runs: f.Runs, Match: f.Match, Before: f.Before, Agent: f.Agent}
}

func parseFleetForgets(data []byte) ([]*fleetForget, error) {
	var all []*fleetForget
	if err := json.Unmarshal(data, &all); err != nil {
		return nil, fmt.Errorf("fleet: the record of forgets: %w", err)
	}
	short := func(list []string) bool {
		if len(list) > fleetForgetListMax {
			return false
		}
		for _, s := range list {
			if s == "" || len(s) > 256 {
				return false
			}
		}
		return true
	}
	for i, f := range all {
		switch {
		case f == nil:
			return nil, fmt.Errorf("fleet: the record of forgets: entry %d is empty", i)
		case !short(f.Sessions) || !short(f.Runs) || len(f.Match) > fleetForgetTextMax || len(f.Agent) > 256:
			return nil, fmt.Errorf("fleet: the record of forgets: entry %d is too large", i)
		case f.selector().Empty():
			return nil, fmt.Errorf("fleet: the record of forgets: entry %d selects nothing", i)
		}
		for id, on := range f.Machines {
			if !fleetMachineID.MatchString(id) || on == nil {
				return nil, fmt.Errorf("fleet: the record of forgets: entry %d names %q, which is not a machine id", i, id)
			}
		}
	}
	return all, nil
}

func fleetForgetSelector(d privacy.Data, sel privacy.Selector) (privacy.Selector, error) {
	out := privacy.Selector{Sessions: sel.Sessions, Runs: slices.Clone(sel.Runs), Match: sel.Match, Before: sel.Before, Agent: sel.Agent}
	if len(sel.Episodes) == 0 {
		return out, nil
	}
	st, err := episodic.OpenExisting(filepath.Join(d.DataDir, "episodes.db"))
	if errors.Is(err, fs.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	defer st.Close()
	for _, id := range sel.Episodes {
		ep, err := st.Get(context.Background(), id)
		if errors.Is(err, episodic.ErrNotFound) {
			continue
		}
		if err != nil {
			return out, err
		}
		if ep.SourceRunID != "" && !slices.Contains(out.Runs, ep.SourceRunID) {
			out.Runs = append(out.Runs, ep.SourceRunID)
		}
	}
	return out, nil
}

func recordFleetForget(cfgDir, dataDir string, sel privacy.Selector) (string, error) {
	if sel.Empty() {
		return "", nil
	}
	if _, err := os.Lstat(fleet.MasterIdentityPath(cfgDir)); err != nil {
		return "", nil
	}
	recipient, _, err := fleet.Open(cfgDir).Recovery()
	if err != nil {
		return "", err
	}
	key, err := shadow.OpenKey(fleet.KeyPath(cfgDir))
	if recipient == "" || errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("the fleet key cannot be opened, so the forget was not passed to the machines' memory: %w", err)
	}
	defer key.Close()
	raw, err := json.Marshal([]*fleetForget{{At: time.Now().UTC(), Sessions: sel.Sessions, Runs: sel.Runs, Match: sel.Match, Before: sel.Before, Agent: sel.Agent}})
	if err != nil {
		return "", err
	}
	blob, err := key.Seal(raw, recipient)
	if err != nil {
		return "", err
	}
	dir := fleetShadowDir(dataDir)
	if err := fsperm.MkdirAll(dir); err != nil {
		return "", err
	}
	name := fleetForgetPrefix + strconv.FormatInt(time.Now().UnixNano(), 10) + ".age"
	if err := fsperm.Replace(filepath.Join(dir, name), blob); err != nil {
		return "", err
	}
	return "The same is forgotten from every fleet machine's memory by the Tenant process that holds the fleet (at once while one runs, else when one next starts): " +
		"its shadow on this master, then a new copy on the machine, which is told to delete its older copies; a machine that is offline is told when it is back. " +
		"Copies a machine keeps under an earlier fleet key cannot be deleted from here: the operator deletes them on that machine. " +
		"The request, which names what is forgotten, is kept, sealed, until every machine has dropped its older copies, then deleted.", nil
}

func (m *fleetMemory) forgetsPath() string {
	return filepath.Join(fleetShadowDir(m.dataDir), fleetForgetsFile)
}

func (m *fleetMemory) loadForgets() {
	blob, err := os.ReadFile(m.forgetsPath())
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	var all []*fleetForget
	if err == nil {
		var data []byte
		if data, err = m.key.Unseal(blob, fleetForgetsMax); err == nil {
			all, err = parseFleetForgets(data)
		}
	}
	if err != nil {
		aside := m.forgetsPath() + ".unreadable-" + strconv.FormatInt(time.Now().UnixNano(), 10)
		_ = os.Rename(m.forgetsPath(), aside)
		fleet.ForgetsUnreadable.Log(context.Background(), "file", aside, "err", err)
		m.tell("fleet: the record of past forgets cannot be read (" + printableDetail(err.Error()) + "); it was moved aside to " + aside +
			". A machine's memory rebuilt from an old copy will not have those forgets applied again: forget the same again with tenant privacy forget.")
		return
	}
	m.fgMu.Lock()
	m.forgets = all
	m.fgMu.Unlock()
}

func (m *fleetMemory) saveForgets() error {
	if len(m.forgets) == 0 {
		if err := os.Remove(m.forgetsPath()); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	raw, err := json.Marshal(m.forgets)
	if err != nil {
		return err
	}
	blob, err := m.key.Seal(raw, m.recovery)
	if err != nil {
		return err
	}
	return fsperm.Replace(m.forgetsPath(), blob)
}

func (m *fleetMemory) takeForgetRequests() {
	dir := fleetShadowDir(m.dataDir)
	entries, _ := os.ReadDir(dir)
	var ids []string
	for _, e := range entries {
		name := e.Name()
		if !e.Type().IsRegular() || !strings.HasPrefix(name, fleetForgetPrefix) || !strings.HasSuffix(name, ".age") {
			continue
		}
		path := filepath.Join(dir, name)
		blob, err := os.ReadFile(path)
		var got []*fleetForget
		if err == nil {
			var data []byte
			if data, err = m.key.Unseal(blob, fleetForgetsMax); err == nil {
				got, err = parseFleetForgets(data)
			}
		}
		if err != nil {
			_ = os.Rename(path, path+".unreadable")
			fleet.ForgetUnreadable.Log(context.Background(), "file", path+".unreadable", "err", err)
			m.tell("fleet: a forget left for the machines' memory cannot be read (" + printableDetail(err.Error()) + "); run it again with tenant privacy forget")
			continue
		}
		if ids == nil {
			ids = m.everyMachine()
		}
		m.fgMu.Lock()
		for _, f := range got {
			f.Machines = map[string]*forgetOn{}
			for _, id := range ids {
				f.Machines[id] = &forgetOn{}
			}
			m.forgets = append(m.forgets, f)
		}
		err = m.saveForgets()
		m.fgMu.Unlock()
		if err != nil {
			fleet.ForgetNotRecorded.Log(context.Background(), "err", err)
			m.fgMu.Lock()
			m.forgets = m.forgets[:len(m.forgets)-len(got)]
			m.fgMu.Unlock()
			continue
		}
		_ = os.Remove(path)
	}
}

func (m *fleetMemory) everyMachine() []string {
	var ids []string
	if all, err := m.mgr.Machines(); err == nil {
		for _, st := range all {
			if st.State != fleet.StateRevoked {
				ids = append(ids, st.ID)
			}
		}
	}
	entries, _ := os.ReadDir(fleetShadowDir(m.dataDir))
	for _, e := range entries {
		if e.IsDir() && fleetMachineID.MatchString(e.Name()) && !slices.Contains(ids, e.Name()) {
			ids = append(ids, e.Name())
		}
	}
	return ids
}

func (m *fleetMemory) applyForgets(ctx context.Context) {
	m.fgMu.Lock()
	defer m.fgMu.Unlock()
	changed := false
	for _, f := range m.forgets {
		for id, on := range f.Machines {
			if on.Applied {
				continue
			}
			if err := m.applyForget(ctx, id, f, on, true); err != nil {
				m.log.Debug("fleet: a forget waits for a machine's memory", "machine", id, "err", err)
				continue
			}
			changed = true
		}
	}
	if m.dropFinished() || changed {
		if err := m.saveForgets(); err != nil {
			fleet.ForgetNotRecorded.Log(context.Background(), "err", err)
		}
	}
}

func (m *fleetMemory) applyForget(ctx context.Context, id string, f *fleetForget, on *forgetOn, aside bool) error {
	p, err := m.shadows.Acquire(ctx, id)
	if err != nil {
		return err
	}
	res, err := privacy.ForgetOpen(ctx, p.Episodic.DB(), p.Semantic.DB(), f.selector(), time.Now())
	p.Release()
	if err != nil {
		return err
	}
	if aside {
		if err := m.shadows.RemoveAside(id); err != nil {
			return err
		}
	}
	c, _, err := m.shadows.Mint(ctx, id)
	if err != nil {
		return err
	}
	removed := 0
	for _, it := range res.Items {
		if it.Action == "delete" {
			removed += it.Count
		}
	}
	*on = forgetOn{Applied: true, Gen: c.Gen}
	fleet.ForgetApplied.Log(context.Background(), "machine", id, "removed", removed, "generation", c.Gen)
	m.kick(id)
	return nil
}

func (m *fleetMemory) reapplyForgets(ctx context.Context, id string, gen uint64) {
	m.fgMu.Lock()
	defer m.fgMu.Unlock()
	changed := false
	for _, f := range m.forgets {
		on := f.Machines[id]
		if on == nil || !on.Applied || (on.Gen != 0 && gen > on.Gen) {
			continue
		}
		if err := m.applyForget(ctx, id, f, on, false); err != nil {
			on.Applied = false
			fleet.ForgetNotReapplied.Log(context.Background(), "machine", id, "err", err)
		} else {
			fleet.ForgetReapplied.Log(context.Background(), "machine", id, "from", gen)
		}
		changed = true
	}
	if changed {
		if err := m.saveForgets(); err != nil {
			fleet.ForgetNotRecorded.Log(context.Background(), "err", err)
		}
	}
}

func (m *fleetMemory) purgeIfOwed(ctx context.Context, id string, copies []shadow.Copy) {
	keep, _, err := m.shadows.Newest(id)
	switch {
	case errors.Is(err, shadow.ErrNoCopy):
		keep, err = shadow.Copy{KeyID: m.key.ID()}, nil
	case err != nil:
		return
	}
	foreign := false
	for _, c := range copies {
		foreign = foreign || c.KeyID != keep.KeyID
	}
	m.fgMu.Lock()
	owed, open := false, false
	for _, f := range m.forgets {
		if on := f.Machines[id]; on != nil && on.Applied && on.Gen <= keep.Gen {
			open = true
			owed = owed || !on.Purged
		}
	}
	m.fgMu.Unlock()
	if !open {
		return
	}
	if owed && keep.Gen > 0 {
		if err := m.mgr.MemoryPurge(ctx, id, keep); err != nil {
			fleet.NotToldToDrop.Log(context.Background(), "machine", id, "err", err)
			return
		}
		fleet.CopiesDropped.Log(context.Background(), "machine", id, "kept", keep.Gen)
	}
	m.fgMu.Lock()
	told, changed := false, false
	for _, f := range m.forgets {
		if on := f.Machines[id]; on != nil && on.Applied && on.Gen <= keep.Gen && (!on.Purged || on.Foreign != foreign) {
			told = told || (foreign && !on.Foreign)
			on.Purged, on.Foreign, changed = true, foreign, true
		}
	}
	if m.dropFinished() || changed {
		err = m.saveForgets()
	}
	m.fgMu.Unlock()
	if err != nil {
		fleet.ForgetNotRecorded.Log(context.Background(), "err", err)
	}
	if told {
		m.tell(fmt.Sprintf("fleet: machine %s keeps copies of its memory made under another fleet key. A forget cannot delete them from the master: delete them on the machine (the memory folder in its child directory) if they may hold what was forgotten. Until they are gone the forget is kept, to be applied again.", id))
	}
}

func (m *fleetMemory) dropFinished() bool {
	kept := m.forgets[:0:0]
	for _, f := range m.forgets {
		done := true
		for id, on := range f.Machines {
			if on.Applied && on.Purged && !on.Foreign {
				continue
			}
			mach, err := m.store.Machine(id)
			switch {
			case errors.Is(err, fleet.ErrUnknown), err == nil && mach.State == fleet.StateRevoked:
				continue
			}
			done = false
			break
		}
		if !done {
			kept = append(kept, f)
		}
	}
	dropped := len(m.forgets) - len(kept)
	if dropped > 0 {
		m.forgets = kept
		fleet.ForgetsDropped.Log(context.Background(), "dropped", dropped, "left", len(kept))
	}
	return dropped > 0
}

func markInventory(dataDir, id string) error {
	dir := filepath.Join(fleetShadowDir(dataDir), id)
	if err := fsperm.MkdirAll(dir); err != nil {
		return err
	}
	return fsperm.Replace(filepath.Join(dir, inventoryMark), nil)
}

func (m *fleetMemory) takeInventory(ctx context.Context, id string) {
	mark := filepath.Join(fleetShadowDir(m.dataDir), id, inventoryMark)
	mach, err := m.store.Machine(id)
	if err != nil || mach.State == fleet.StateRevoked || mach.State == fleet.StatePending {
		_ = os.Remove(mark)
		return
	}
	if err := m.writeFacts(ctx, id, originInventory, fleetInventoryFacts(mach, time.Now())); err != nil {
		m.log.Debug("fleet: a machine's inventory waits", "machine", id, "err", err)
		return
	}
	_ = os.Remove(mark)
	fleet.InventoryRecorded.Log(context.Background(), "machine", id)
}

var fleetDistillBound = 2 * time.Minute

type fleetDistillJob struct{ d *distill.Distiller }

func (fleetDistillJob) Name() string { return "fleet-distill" }

func (j fleetDistillJob) Run(ctx context.Context) (improve.JobResult, error) {
	mem, err := fleetMem()
	if err != nil {
		return improve.JobResult{Summary: "no machine's memory is open in this process"}, nil
	}
	out := improve.JobResult{Details: map[string]any{}}
	var errs []error
	facts := 0
	for _, id := range mem.shadows.Loaded() {
		res, err := mem.distill(ctx, id, j.d)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", id, err))
			continue
		}
		if res != nil {
			facts += res.FactsInserted + res.FactsReaffirmed
			out.SourceRuns = append(out.SourceRuns, res.SourceRunIDs...)
			out.Details[id] = res.EpisodesProcessed
		}
	}
	out.Changed = facts > 0
	out.Summary = fmt.Sprintf("%d machines' memory distilled, %d facts", len(out.Details), facts)
	return out, errors.Join(errs...)
}

func (m *fleetMemory) distill(ctx context.Context, id string, base *distill.Distiller) (*distill.RunResult, error) {
	ctx, cancel := context.WithTimeout(ctx, fleetDistillBound)
	defer cancel()
	p, err := m.shadows.Acquire(ctx, id)
	if err != nil {
		return nil, err
	}
	defer p.Release()
	db := p.Episodic.DB()
	if _, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS distill_cursor (agent TEXT PRIMARY KEY, last INTEGER NOT NULL)`); err != nil {
		return nil, err
	}
	var cursor int64
	_ = db.QueryRowContext(ctx, `SELECT last FROM distill_cursor WHERE agent = ?`, base.AgentID).Scan(&cursor)
	d := *base
	d.Episodic, d.Semantic = p.Episodic, p.Semantic
	res, err := d.Run(ctx, cursor)
	if res != nil && res.LastEpisodeID > cursor {
		if _, werr := db.ExecContext(context.WithoutCancel(ctx), `INSERT INTO distill_cursor (agent, last) VALUES (?, ?) ON CONFLICT(agent) DO UPDATE SET last = excluded.last`,
			base.AgentID, res.LastEpisodeID); werr != nil {
			err = errors.Join(err, werr)
		}
	}
	return res, err
}
