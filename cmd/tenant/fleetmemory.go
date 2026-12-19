package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"tenant/internal/datalock"
	"tenant/internal/fleet"
	"tenant/internal/fleet/shadow"
	"tenant/internal/fsperm"
	"tenant/internal/memory/episodic"
	"tenant/internal/memory/semantic"
	"tenant/internal/model"
	"tenant/internal/secrets"
)

const (
	memoryUnknown  = ""
	memoryInStep   = "in_step"
	memoryBehind   = "behind"
	memoryNeedsKey = "needs_recovery_key"
)

var (
	fleetMemoryEvery   = 5 * time.Minute
	fleetShadowOptions shadow.Options
	fleetEmbedder      atomic.Pointer[model.Embedder]
)

func setFleetEmbedder(emb model.Embedder) {
	if emb != nil {
		fleetEmbedder.Store(&emb)
	}
}

func fleetShadowDir(dataDir string) string { return filepath.Join(dataDir, "fleet") }

func fleetMemoryStatesPath(dataDir string) string {
	return filepath.Join(fleetShadowDir(dataDir), "states.json")
}

const memoryRemoveMark = "remove"

const memoryArchiveMark = "removed.txt"

func fleetArchiveDir(dataDir string) string { return filepath.Join(dataDir, "fleet-removed") }

func archiveShadow(shadows *shadow.Store, dataDir, id string) (string, error) {
	if err := fsperm.MkdirAll(fleetArchiveDir(dataDir)); err != nil {
		return "", err
	}
	to := filepath.Join(fleetArchiveDir(dataDir), id+"-"+time.Now().UTC().Format("20060102T150405Z"))
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := shadows.Archive(ctx, id, to); err != nil {
		return "", err
	}
	if _, err := os.Lstat(to); err != nil {
		return "", nil
	}
	fleet.RemovedMemoryArchived.Log(context.Background(), "machine", id, "dir", to)
	return to, nil
}

type memoryState struct {
	State  string    `json:"state"`
	Detail string    `json:"detail,omitempty"`
	At     time.Time `json:"at"`
}

type fleetMemory struct {
	dataDir  string
	mgr      *fleet.Manager
	store    *fleet.Store
	key      *shadow.Key
	recovery string
	shadows  *shadow.Store
	log      *slog.Logger
	tell     func(string)

	fgMu    sync.Mutex
	forgets []*fleetForget
	sweepMu sync.Mutex

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu       sync.Mutex
	closed   bool
	states   map[string]memoryState
	syncing  map[string]bool
	again    map[string]bool
	childGen map[string]uint64
	reembed  map[string]bool

	fileMu sync.Mutex
}

var errMemoryHeld = errors.New("another Tenant process holds the fleet's memory")

func openFleetMemory(cfgDir, dataDir string, store *fleet.Store, mgr *fleet.Manager, log *slog.Logger, tell func(string)) (*fleetMemory, string) {
	recipient, _, err := store.Recovery()
	switch {
	case err != nil:
		return nil, "fleet.json cannot be read: " + err.Error()
	case recipient == "":
		return nil, "the fleet has no recovery key yet: run `tenant fleet init` at a terminal"
	}
	key, err := shadow.OpenKey(fleet.KeyPath(cfgDir))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, "the fleet has no fleet key yet: run `tenant fleet init`"
	case err != nil:
		return nil, "the fleet key cannot be opened: " + err.Error()
	}
	shadows, err := shadow.OpenStore(fleetShadowDir(dataDir), key, recipient, withShadowErrors(fleetShadowOptions, log))
	if err != nil {
		_ = key.Close()
		if errors.Is(err, datalock.ErrBusy) {
			return nil, errMemoryHeld.Error()
		}
		return nil, "the machines' memory cannot be opened: " + err.Error()
	}
	ctx, cancel := context.WithCancel(context.Background())
	m := &fleetMemory{dataDir: dataDir, mgr: mgr, store: store, key: key, recovery: recipient, shadows: shadows, log: log, tell: tell, ctx: ctx, cancel: cancel,
		states: map[string]memoryState{}, syncing: map[string]bool{}, again: map[string]bool{}, childGen: map[string]uint64{}, reembed: map[string]bool{}}
	if locked, why := key.Locked(); !locked {
		fleet.KeyNotLocked.Log(context.Background(), "why", why)
	}
	m.loadForgets()
	m.sweep()
	m.wg.Add(1)
	go m.run()
	return m, ""
}

func withShadowErrors(opt shadow.Options, log *slog.Logger) shadow.Options {
	if opt.OnError == nil {
		opt.OnError = func(host string, err error) {
			fleet.MemoryNotWritten.Log(context.Background(), "machine", host, "err", err)
		}
	}
	return opt
}

func (m *fleetMemory) close() {
	m.mu.Lock()
	m.closed = true
	m.mu.Unlock()
	m.cancel()
	m.wg.Wait()
	if err := m.shadows.Close(); err != nil {
		fleet.MemoryNotClosed.Log(context.Background(), "err", err)
	}
	_ = m.key.Close()
}

func (m *fleetMemory) run() {
	defer m.wg.Done()
	t := time.NewTicker(fleetMemoryEvery)
	defer t.Stop()
	for {
		select {
		case <-m.ctx.Done():
			return
		case <-t.C:
		}
		m.pass()
	}
}

func (m *fleetMemory) pass() {
	for _, id := range m.shadows.Loaded() {
		c, made, err := m.shadows.Mint(m.ctx, id)
		if err != nil {
			fleet.NoNewGeneration.Log(context.Background(), "machine", id, "err", err)
			continue
		}
		if made {
			m.minted(id, c)
		}
	}
	machines, err := m.mgr.Machines()
	if err != nil {
		return
	}
	for _, st := range machines {
		if st.Online && st.State == fleet.StateConfirmed {
			m.kick(st.ID)
		}
	}
}

func (m *fleetMemory) minted(id string, c shadow.Copy) {
	m.mu.Lock()
	have, now := m.childGen[id], m.states[id].State
	m.mu.Unlock()
	if have < c.Gen && now != memoryNeedsKey {
		m.set(id, memoryBehind, fmt.Sprintf("the master made generation %d; the machine has %s", c.Gen, genText(have)))
	}
}

func genText(gen uint64) string {
	if gen == 0 {
		return "none yet"
	}
	return fmt.Sprintf("generation %d", gen)
}

func (m *fleetMemory) kick(id string) {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	if m.syncing[id] {
		m.again[id] = true
		m.mu.Unlock()
		return
	}
	m.syncing[id] = true
	m.wg.Add(1)
	m.mu.Unlock()
	go func() {
		defer m.wg.Done()
		for {
			m.sync(id)
			m.mu.Lock()
			if !m.again[id] || m.closed {
				delete(m.syncing, id)
				delete(m.again, id)
				m.mu.Unlock()
				return
			}
			delete(m.again, id)
			m.mu.Unlock()
		}
	}()
}

const syncRounds = 12

func (m *fleetMemory) sync(id string) {
	ctx, cancel := context.WithTimeout(m.ctx, 30*time.Minute)
	defer cancel()
	refused := map[shadow.Copy]bool{}
	for range syncRounds {
		if ctx.Err() != nil {
			return
		}
		st, err := m.shadows.State(id)
		if err != nil {
			m.set(id, memoryUnknown, "the master's memory of this machine cannot be read: "+err.Error())
			return
		}
		copies, err := m.mgr.MemoryList(ctx, id)
		if err != nil {
			m.unreachable(id, st, err)
			return
		}
		m.sawChild(id, st.KeyID, copies)
		for i := range copies {
			if refused[name(copies[i])] {
				copies[i].OK = false
			}
		}
		d := shadow.Decide(st, copies)
		switch d.Action {
		case shadow.Nothing:
			m.inStep(id, st)
			m.reembedIfOwed(ctx, id)
			m.purgeIfOwed(ctx, id, copies)
			return
		case shadow.Lost:
			m.set(id, memoryUnknown, "the master's memory of this machine is damaged and no copy of it is left on either side; nothing was changed")
			return
		case shadow.NeedsRecoveryKey:
			m.needsKey(id)
			return
		case shadow.Push:
			if !m.push(ctx, id, st, refused) {
				return
			}
		case shadow.Pull, shadow.Rebuild:
			switch m.take(ctx, id, d) {
			case takeRefused:
				refused[name(d.Copy)] = true
			case takeStop:
				return
			}
		}
	}
	m.set(id, memoryUnknown, fmt.Sprintf("the comparison with the machine did not settle in %d rounds; it is tried again in five minutes", syncRounds))
}

func name(c shadow.Copy) shadow.Copy {
	c.OK = true
	return c
}

func (m *fleetMemory) sawChild(id, key string, copies []shadow.Copy) {
	var newest uint64
	for _, c := range copies {
		if c.KeyID == key && c.OK {
			newest = max(newest, c.Gen)
		}
	}
	m.mu.Lock()
	m.childGen[id] = newest
	m.mu.Unlock()
}

func (m *fleetMemory) unreachable(id string, st shadow.Master, err error) {
	switch {
	case errors.Is(err, fleet.ErrNoMemory):
		m.set(id, memoryUnknown, "this machine's Tenant keeps no copy of its memory yet (it is older than the master's); update it")
		return
	case errors.Is(err, fleet.ErrOffline):
		m.mu.Lock()
		have := m.childGen[id]
		m.mu.Unlock()
		if st.Gen > have {
			m.set(id, memoryBehind, fmt.Sprintf("the master has generation %d; the machine, offline, had %s when last seen", st.Gen, genText(have)))
		}
		return
	}
	m.set(id, memoryBehind, "the machine could not be asked for its copies: "+err.Error())
}

func (m *fleetMemory) inStep(id string, st shadow.Master) {
	m.mu.Lock()
	m.childGen[id] = st.Gen
	m.mu.Unlock()
	if st.Gen == 0 {
		m.set(id, memoryInStep, "no memory of this machine is kept yet")
		return
	}
	m.set(id, memoryInStep, fmt.Sprintf("generation %d on both sides", st.Gen))
}

func (m *fleetMemory) needsKey(id string) {
	const detail = "its memory, on the machine or in the master's own snapshot, was made under another fleet key; nothing is sent, fetched or overwritten until the recovery identity is brought"
	m.mu.Lock()
	was := m.states[id].State
	m.mu.Unlock()
	m.set(id, memoryNeedsKey, detail)
	if was != memoryNeedsKey {
		fleet.NeedsRecoveryKey.Log(context.Background(), "machine", id)
		m.tell(fmt.Sprintf("fleet: the memory of machine %s needs the recovery key: %s", id, detail))
	}
}

const maxSkip = 1 << 20

func (m *fleetMemory) push(ctx context.Context, id string, st shadow.Master, refused map[shadow.Copy]bool) bool {
	c, blob, err := m.shadows.Newest(id)
	if err != nil {
		m.set(id, memoryBehind, "the master's newest generation cannot be read: "+err.Error())
		return false
	}
	err = m.mgr.MemoryPut(ctx, id, c, blob)
	if errors.Is(err, shadow.ErrStale) {
		var past uint64
		for have := range refused {
			if have.KeyID == st.KeyID {
				past = max(past, have.Gen)
			}
		}
		switch {
		case past == 0:
			err = fmt.Errorf("%w, and none of the copies it listed was found not to be the master's", err)
		case past > st.Gen+maxSkip:
			err = fmt.Errorf("%w: it holds a copy it calls generation %d, which is not the master's, far past the master's %d; delete the machine's copies (%s)", err, past, st.Gen, "the memory folder in its child directory")
		default:
			if _, err = m.shadows.Skip(ctx, id, past); err == nil {
				return true
			}
		}
	}
	if err != nil {
		m.set(id, memoryBehind, fmt.Sprintf("generation %d is not on the machine yet: %v", c.Gen, err))
		return false
	}
	return true
}

type takeResult int

const (
	takeAgain takeResult = iota
	takeRefused
	takeStop
)

func (m *fleetMemory) take(ctx context.Context, id string, d shadow.Decision) takeResult {
	c, blob, err := d.Copy, []byte(nil), error(nil)
	if d.Own {
		c, blob, err = m.shadows.Newest(id)
	} else {
		blob, err = m.mgr.MemoryGet(ctx, id, c)
	}
	switch {
	case err == nil:
	case !d.Own && !errors.Is(err, fleet.ErrOffline) && !errors.Is(err, fleet.ErrOutcomeUnknown) && ctx.Err() == nil:
		fleet.CopyNotWhole.Log(context.Background(), "machine", id, "generation", c.Gen, "err", err)
		return takeRefused
	default:
		m.set(id, memoryBehind, fmt.Sprintf("the machine's generation %d could not be fetched: %v", c.Gen, err))
		return takeStop
	}
	got, err := m.shadows.Adopt(ctx, id, c, blob, nil)
	switch {
	case err == nil:
	case errors.Is(err, shadow.ErrInUse):
		m.set(id, memoryBehind, fmt.Sprintf("the machine's generation %d waits: the machine's memory is in use; it is tried again in five minutes", c.Gen))
		return takeStop
	case !d.Own && (errors.Is(err, shadow.ErrDamaged) || errors.Is(err, shadow.ErrForeignKey)):
		fleet.CopyNotVerified.Log(context.Background(), "machine", id, "generation", c.Gen, "err", err)
		return takeRefused
	default:
		m.set(id, memoryUnknown, fmt.Sprintf("the machine's memory could not be rebuilt from generation %d: %v", c.Gen, err))
		return takeStop
	}
	what := "rebuilt from"
	if d.Action == shadow.Pull {
		what = "replaced by the machine's"
	}
	fleet.MemoryCopy.Log(context.Background(), "machine", id, "what", what, "generation", got.Gen, "aside", got.Aside)
	if d.Diverged {
		m.tell(fmt.Sprintf("fleet: machine %s held generation %d with other content than this master's: the machine's copy stands, and this master's was kept aside for thirty days in %s", id, c.Gen, got.Aside))
		fleet.Diverged.Log(context.Background(), "machine", id, "generation", c.Gen, "aside", got.Aside)
	}
	m.reapplyForgets(ctx, id, got.Gen)
	if got.Reembed {
		m.mu.Lock()
		m.reembed[id] = true
		m.mu.Unlock()
		m.reembedIfOwed(ctx, id)
	}
	return takeAgain
}

var errNothingToRecover = errors.New("the machine holds no copy of its memory made under another fleet key: there is nothing for the recovery identity to read")

func (m *fleetMemory) recoverWith(ctx context.Context, id, was string, identity *secrets.LockedBuffer) (string, error) {
	k, err := shadow.ParseRecovery(identity)
	if err != nil {
		return "", errors.New("that is not a recovery identity (it starts AGE-SECRET-KEY-1)")
	}
	defer k.Close()
	if was == "" {
		was = id
	}
	st, err := m.shadows.State(id)
	if err != nil {
		return "", err
	}
	copies, err := m.mgr.MemoryList(ctx, id)
	if err != nil {
		return "", err
	}
	var pick *shadow.Copy
	for i := range copies {
		c := &copies[i]
		if c.OK && (pick == nil || c.Gen > pick.Gen || c.Gen == pick.Gen && c.KeyID != st.KeyID) {
			pick = c
		}
	}
	if pick == nil || pick.KeyID == st.KeyID {
		return "", errNothingToRecover
	}
	blob, err := m.mgr.MemoryGet(ctx, id, *pick)
	if err != nil {
		return "", fmt.Errorf("the machine's generation %d could not be fetched: %w", pick.Gen, err)
	}
	got, err := m.shadows.AdoptAs(ctx, id, was, *pick, blob, k)
	switch {
	case errors.Is(err, shadow.ErrNotRecovery):
		return "", errors.New("that recovery identity does not open the machine's copy: it was made under another fleet, whose recovery identity is the one to bring")
	case errors.Is(err, shadow.ErrDamaged) && was == id:
		return "", fmt.Errorf("%w (a machine re-homed to this master had another id under its old one: `tenant child status` on it, and --was ID)", err)
	case err != nil:
		return "", err
	}
	if got.Reembed {
		m.mu.Lock()
		m.reembed[id] = true
		m.mu.Unlock()
	}
	recovered := ""
	if got.Recovered {
		recovered = "; the inventory and notes in it were not made by this master and are recalled as the machine's own words, and a new inventory is taken"
		if err := markInventory(m.dataDir, id); err != nil {
			recovered += " (not yet: " + err.Error() + ")"
		}
	}
	c, nb, err := m.shadows.Newest(id)
	if err == nil {
		err = m.mgr.MemoryPut(ctx, id, c, nb)
	}
	m.kick(id)
	done := fmt.Sprintf("its generation %d, made under another fleet key, was read with the recovery identity and is generation %d under this master's key", pick.Gen, got.Gen)
	done += recovered
	if err != nil {
		return done + "; it is not on the machine yet (" + err.Error() + "), and goes there at the next comparison", nil
	}
	return done + ", on both sides", nil
}

func fleetRecover(ctx context.Context, id, was string, identity *secrets.LockedBuffer) (string, error) {
	mem, err := fleetMem()
	if err != nil {
		return "", err
	}
	return mem.recoverWith(ctx, id, was, identity)
}

func (m *fleetMemory) reembedIfOwed(ctx context.Context, id string) {
	m.mu.Lock()
	owed := m.reembed[id]
	m.mu.Unlock()
	emb := fleetEmbedder.Load()
	if !owed || emb == nil {
		return
	}
	if err := reembedShadow(ctx, m.shadows, id, *emb); err != nil {
		fleet.NotReembedded.Log(context.Background(), "machine", id, "err", err)
		return
	}
	m.mu.Lock()
	delete(m.reembed, id)
	m.mu.Unlock()
}

func reembedShadow(ctx context.Context, shadows *shadow.Store, id string, emb model.Embedder) error {
	probe, err := emb.Embed(ctx, []string{"dim probe"})
	if err != nil || len(probe) != 1 {
		return fmt.Errorf("probe the embedder: %w", err)
	}
	p, err := shadows.Acquire(ctx, id)
	if err != nil {
		return err
	}
	err = func() error {
		defer p.Release()
		eps, err := p.Episodic.List(ctx, episodic.ListFilter{IncludeTombstoned: true})
		if err != nil {
			return err
		}
		if _, _, err := reembedEpisodes(ctx, emb, p.Episodic, eps, len(probe[0]), string(model.RoleEmbedder)); err != nil {
			return err
		}
		facts, err := p.Semantic.List(ctx, semantic.ListFilter{})
		if err != nil {
			return err
		}
		_, _, err = reembedFacts(ctx, emb, p.Semantic, facts, len(probe[0]), string(model.RoleEmbedder))
		return err
	}()
	if err != nil {
		return err
	}
	return shadows.Flush(ctx, id)
}

func (m *fleetMemory) set(id, state, detail string) {
	detail = printableDetail(detail)
	m.mu.Lock()
	old := m.states[id]
	changed := old.State != state || old.Detail != detail
	if changed {
		m.states[id] = memoryState{State: state, Detail: detail, At: time.Now().UTC().Truncate(time.Second)}
	}
	all := make(map[string]memoryState, len(m.states))
	for k, v := range m.states {
		all[k] = v
	}
	m.mu.Unlock()
	if changed {
		m.writeStates(all)
		switch state {
		case memoryNeedsKey:
		case memoryUnknown:
			fleet.MemoryUnknown.Log(context.Background(), "machine", id, "detail", detail)
		default:
			fleet.MemoryState.Log(context.Background(), "machine", id, "state", state, "detail", detail)
		}
	}
}

func (m *fleetMemory) writeStates(all map[string]memoryState) {
	m.fileMu.Lock()
	defer m.fileMu.Unlock()
	b, err := json.MarshalIndent(all, "", "  ")
	if err == nil {
		err = fsperm.Replace(fleetMemoryStatesPath(m.dataDir), append(b, '\n'))
	}
	if err != nil {
		m.log.Debug("fleet: the memory states were not recorded for other processes", "err", err)
	}
}

func (m *fleetMemory) state(id string) (string, string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	st, ok := m.states[id]
	if !ok {
		return memoryUnknown, "not compared yet: the machine has not connected since this master took the fleet"
	}
	return st.State, st.Detail
}

func (m *fleetMemory) sweep() {
	m.sweepMu.Lock()
	defer m.sweepMu.Unlock()
	ctx, cancel := context.WithTimeout(m.ctx, time.Minute)
	defer cancel()
	entries, _ := os.ReadDir(fleetShadowDir(m.dataDir))
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if _, err := os.Lstat(filepath.Join(fleetShadowDir(m.dataDir), e.Name(), memoryRemoveMark)); err == nil {
			if err := m.shadows.Remove(e.Name()); err == nil {
				m.forget(e.Name())
				fleet.RevokedMemoryDeleted.Log(context.Background(), "machine", e.Name())
			}
			continue
		}
		if _, err := os.Lstat(filepath.Join(fleetShadowDir(m.dataDir), e.Name(), memoryArchiveMark)); err == nil {
			if _, err := archiveShadow(m.shadows, m.dataDir, e.Name()); err == nil {
				m.forget(e.Name())
			}
			continue
		}
		if _, err := os.Lstat(filepath.Join(fleetShadowDir(m.dataDir), e.Name(), inventoryMark)); err == nil {
			m.takeInventory(ctx, e.Name())
		}
	}
	m.takeForgetRequests()
	m.applyForgets(ctx)
}

func (m *fleetMemory) forget(id string) {
	m.mu.Lock()
	delete(m.states, id)
	delete(m.childGen, id)
	delete(m.reembed, id)
	m.mu.Unlock()
}

var errNoFleetMemory = errors.New("fleet: the machines' memory is not open in this process")

func fleetShadow(ctx context.Context, id string) (*shadow.Pair, error) {
	mem, err := fleetMem()
	if err != nil {
		return nil, err
	}
	p, err := mem.shadows.Acquire(ctx, id)
	if errors.Is(err, shadow.ErrDamaged) || errors.Is(err, shadow.ErrForeignKey) {
		mem.kick(id)
	}
	return p, err
}

func fleetMemoryState(id string) (state, detail string) { return memoryStateIn("", id) }

func memoryStateIn(dataDir, id string) (state, detail string) {
	h := theFleet.Load()
	if h == nil {
		if dataDir == "" {
			return memoryUnknown, "known to the process that holds the fleet"
		}
		return recordedMemoryState(dataDir, id)
	}
	h.mu.Lock()
	mem, problem, holds, data := h.mem, h.memProblem, h.mgr != nil, h.dataDir
	h.mu.Unlock()
	switch {
	case mem != nil:
		return mem.state(id)
	case holds:
		return memoryUnknown, "unavailable: " + problem
	}
	return recordedMemoryState(data, id)
}

func recordedMemoryState(dataDir, id string) (string, string) {
	b, err := os.ReadFile(fleetMemoryStatesPath(dataDir))
	if err != nil || len(b) > 4<<20 {
		return memoryUnknown, "known to the process that holds the fleet"
	}
	var all map[string]memoryState
	if json.Unmarshal(b, &all) != nil {
		return memoryUnknown, "known to the process that holds the fleet"
	}
	st, ok := all[id]
	if !ok {
		return memoryUnknown, "not compared yet"
	}
	switch st.State {
	case memoryInStep, memoryBehind, memoryNeedsKey:
	default:
		st.State = memoryUnknown
	}
	return st.State, printableDetail(st.Detail) + " (as the process that holds the fleet recorded it at " + st.At.Local().Format(time.DateTime) + ")"
}

func printableDetail(s string) string {
	s = strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return ' '
		}
		return r
	}, strings.ToValidUTF8(s, "?"))
	if len(s) > 1024 {
		s = strings.ToValidUTF8(s[:1024], "") + "..."
	}
	return s
}

func memoryWords(state string) string {
	switch state {
	case memoryInStep:
		return "in step"
	case memoryBehind:
		return "behind"
	case memoryNeedsKey:
		return "needs recovery key"
	}
	return "unknown"
}

func memoryLine(dataDir, id string) string {
	state, detail := memoryStateIn(dataDir, id)
	line := "  memory      " + memoryWords(state)
	if detail != "" {
		line += ": " + detail
	}
	return line
}

func memoryGoneWords(dataDir, id string) string {
	if _, err := os.Lstat(filepath.Join(fleetShadowDir(dataDir), id)); errors.Is(err, fs.ErrNotExist) {
		return "its memory is deleted"
	}
	return "its memory is deleted by the Tenant process that holds the fleet (at once while one runs, else when one next starts)"
}

func removeFleetMemory(cfgDir, dataDir, id, archiveAs string) (string, error) {
	gone, later, mark, note := "its memory is deleted", "its memory is deleted", memoryRemoveMark, []byte(nil)
	dispose := func(shadows *shadow.Store) error { return shadows.Remove(id) }
	if archiveAs != "" {
		later, mark = "its memory is moved to "+fleetArchiveDir(dataDir), memoryArchiveMark
		note = []byte(fmt.Sprintf("The memory of fleet machine %s (%s), removed %s.\nIts snapshot is encrypted to the fleet key and the recovery key, as it was while the machine was in the fleet.\n",
			archiveAs, id, time.Now().UTC().Format(time.RFC3339)))
		dispose = func(shadows *shadow.Store) error {
			to, err := archiveShadow(shadows, dataDir, id)
			if gone = "its memory is moved to " + to; to == "" {
				gone = "it kept no memory"
			}
			return err
		}
	}
	dir := filepath.Join(fleetShadowDir(dataDir), id)
	_, statErr := os.Lstat(dir)
	onDisk := !errors.Is(statErr, fs.ErrNotExist)
	if onDisk {
		if err := fsperm.Replace(filepath.Join(dir, mark), note); err != nil {
			return "", fmt.Errorf("its memory could not be marked: %w", err)
		}
	}
	if h := theFleet.Load(); h != nil {
		h.mu.Lock()
		mem := h.mem
		h.mu.Unlock()
		if mem != nil {
			err := dispose(mem.shadows)
			if err == nil {
				mem.forget(id)
				return gone, nil
			}
			if !errors.Is(err, shadow.ErrInUse) {
				return "", err
			}
			if !onDisk {
				_ = fsperm.Replace(filepath.Join(dir, mark), note)
			}
			return later + " within seconds, once no call holds it", nil
		}
	}
	if !onDisk {
		return "it kept no memory", nil
	}
	recipient, _, err := fleet.Open(cfgDir).Recovery()
	if err != nil || recipient == "" {
		return later + " by the next Tenant process that holds the fleet", nil
	}
	key, err := shadow.OpenKey(fleet.KeyPath(cfgDir))
	if err != nil {
		return later + " by the next Tenant process that holds the fleet", nil
	}
	defer key.Close()
	shadows, err := shadow.OpenStore(fleetShadowDir(dataDir), key, recipient, shadow.Options{})
	if errors.Is(err, datalock.ErrBusy) {
		return later + " within seconds by the Tenant process that holds the fleet", nil
	}
	if err != nil {
		return later + " by the next Tenant process that holds the fleet", nil
	}
	defer shadows.Close()
	if err := dispose(shadows); err != nil {
		return "", err
	}
	return gone, nil
}

func checkFleetKeys(_ context.Context, e *doctorEnv) checkResult {
	cfg := e.c.cfgDir
	if _, err := os.Lstat(fleet.MasterIdentityPath(cfg)); err != nil {
		return checkResult{Status: statusSkip, Detail: "this Tenant is not a fleet master"}
	}
	status, notes, fix := statusOK, []string{}, ""
	worse := func(s checkStatus, note, todo string) {
		if s > status {
			status = s
		}
		notes = append(notes, note)
		if fix == "" {
			fix = todo
		}
	}
	path := fleet.KeyPath(cfg)
	switch report := secrets.Probe(path); {
	case !report.Exists:
		worse(statusWarn, "no fleet key, so no machine's memory is kept", "tenant fleet init")
	case !report.Protected:
		worse(statusFail, "the fleet key file is not owner-only: "+report.Detail, "")
	default:
		key, err := shadow.OpenKey(path)
		if err != nil {
			worse(statusFail, "the fleet key does not open: "+err.Error(), "")
			break
		}
		locked, why := key.Locked()
		_ = key.Close()
		if locked {
			notes = append(notes, "the fleet key is held in locked memory, kept out of the swap file")
		} else {
			worse(statusWarn, "the fleet key cannot be held in locked memory here ("+why+"); Tenant runs all the same", "")
		}
	}
	switch rec, proven, err := fleet.Open(cfg).Recovery(); {
	case err != nil:
		worse(statusFail, err.Error(), "")
	case rec == "":
		worse(statusWarn, "no recovery key: if the fleet key is lost, every machine's memory is lost with it", "tenant fleet init, at a terminal")
	case proven.IsZero():
		worse(statusWarn, "the recovery key was never proven: nothing shows its identity was saved", "tenant fleet init, at a terminal: it asks for the recovery identity you kept and proves it")
	default:
		notes = append(notes, "the recovery key was proven "+fleetTime(proven))
	}
	return checkResult{Status: status, Detail: strings.Join(notes, "; "), Fix: fix}
}
