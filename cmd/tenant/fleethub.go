package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"tenant/internal/approval"
	"tenant/internal/fleet"
	"tenant/internal/lifecycle"
	"tenant/internal/logs/catalog"
	"tenant/internal/logs/event"
)

const defaultFleetListen = "0.0.0.0:9777"

var fleetWatchInterval = settingsWatchInterval

var fleetListenGuard func(addr string) error

func wireFleetTools() {
	fleetDeps = &fleetToolDeps{manager: fleetManager, store: fleetStore, origin: fleetOrigin, schemes: defaultFleet, heldBy: fleetHeldElsewhere, sshGoes: sshGoes}
}

func fleetRelayRoster(surface string) string {
	if h := theFleet.Load(); h == nil || !h.relayOpen(surface) {
		return ""
	}
	return fleetRoster()
}

var theFleet atomic.Pointer[fleetHub]

var fleetRelays sync.Map

func fleetRelayBroker(surface string, b *approvalBroker) { fleetRelays.Store(surface, b) }

func fleetLockPaths(cfgDir string) []string { return fleet.LockPaths(cfgDir) }

func fleetManager() *fleet.Manager {
	h := theFleet.Load()
	if h == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.mgr
}

func fleetStore() *fleet.Store {
	h := theFleet.Load()
	if h == nil {
		return nil
	}
	if _, err := os.Lstat(fleet.MasterIdentityPath(h.cfgDir)); err != nil {
		return nil
	}
	return h.store
}

func fleetHeldElsewhere() string {
	h := theFleet.Load()
	if h == nil {
		return ""
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.mgr != nil || !h.held {
		return ""
	}
	return (&fleet.HeldError{Holder: h.holder}).Error()
}

func fleetUpdater() *fleetUpdates {
	if h := theFleet.Load(); h != nil {
		return h.updates
	}
	return nil
}

func fleetRollouter() *fleetRollout {
	if h := theFleet.Load(); h != nil {
		return h.rollout
	}
	return nil
}

type fleetMachinesKey struct{}

func withFleetMachines(ctx context.Context, ids []string) context.Context {
	return context.WithValue(ctx, fleetMachinesKey{}, ids)
}

func fleetOrigin(ctx context.Context) approval.Origin {
	surface := execSurfaceFrom(ctx)
	closed := approval.Origin{Name: surface}
	h := theFleet.Load()
	if h == nil {
		return closed
	}
	ids, unattended := ctx.Value(fleetMachinesKey{}).([]string)
	if unattended || surface == surfaceCronExec || surface == surfaceCronShell {
		var allows func(action, detail string) bool
		if modes := cronModesFrom(ctx); offsiteConfirmFrom(ctx) != nil && modes != nil {
			home, _ := os.UserHomeDir()
			allows = cronAllows(home, h.cfgDir, h.dataDir, nil, cronModesHereOnly(modes))
		}
		return approval.CronOrigin(ids, allows)
	}
	switch surface {
	case surfaceLocal:
		return approval.LocalOrigin(h.local)
	case surfaceDiscord, surfaceIMessage:
		b, _ := fleetRelays.Load(surface)
		relay, _ := b.(*approvalBroker)
		if relay == nil {
			return closed
		}
		return approval.RelayOrigin(relay, h.relayOpen(surface))
	}
	return closed
}

type fleetHub struct {
	cfgDir, dataDir string
	agent           string
	role            string
	local           *approvalBroker
	tell            func(string)
	log             *slog.Logger
	store           *fleet.Store
	comp            *lifecycle.Comp
	act             *event.Activity
	updates         *fleetUpdates
	rollout         *fleetRollout

	mu      sync.Mutex
	mgr     *fleet.Manager
	run     fleetRun
	held    bool
	holder  fleet.Holder
	problem string
	said    string
	listen  string
	relays  map[string]bool
	cfgSeen [2]int64

	mem        *fleetMemory
	memProblem string
	memInputs  string
}

type fleetRun struct {
	identity int64
	listen   string
}

func startFleetHub(ctx context.Context, c *commonFlags, role string, local *approvalBroker, tell func(string), log *slog.Logger) (stop func()) {
	if tell == nil {
		tell = func(string) {}
	}
	h := &fleetHub{cfgDir: c.cfgDir, dataDir: c.dataDir, agent: c.agent, role: role, local: local, tell: tell, log: log,
		store: fleet.Open(c.cfgDir), listen: defaultFleetListen, relays: map[string]bool{}, updates: newFleetUpdates(c.dataDir)}
	h.rollout = newFleetRollout(h.updates)
	theFleet.Store(h)
	ctx, cancel := context.WithCancel(ctx)
	h.tick(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		t := time.NewTicker(fleetWatchInterval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				h.tick(ctx)
			}
		}
	}()
	return func() {
		cancel()
		<-done
		h.close()
		theFleet.CompareAndSwap(h, nil)
	}
}

func (h *fleetHub) relayOpen(surface string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.relays[surface]
}

func (h *fleetHub) readConfig() {
	var seen [2]int64
	if fi, err := os.Stat(launchConfigPath(h.cfgDir)); err == nil {
		seen = [2]int64{fi.ModTime().UnixNano(), fi.Size()}
	}
	h.mu.Lock()
	same, listen := seen == h.cfgSeen && seen != [2]int64{}, h.listen
	h.mu.Unlock()
	if same {
		return
	}
	relays := map[string]bool{}
	if lc, err := loadLaunchConfig(h.cfgDir); err == nil {
		listen = defaultFleetListen
		if lc.Fleet.Listen != "" {
			listen = lc.Fleet.Listen
		}
		relays[surfaceDiscord], relays[surfaceIMessage] = lc.Relay.AllowFleet, lc.IMessage.AllowFleet
	}
	h.mu.Lock()
	h.cfgSeen, h.listen, h.relays = seen, listen, relays
	h.mu.Unlock()
}

func (h *fleetHub) tick(ctx context.Context) {
	defer h.memoryTick()
	path := fleet.MasterIdentityPath(h.cfgDir)
	fi, err := os.Lstat(path)
	h.readConfig()
	h.mu.Lock()
	mgr, was, listen := h.mgr, h.run, h.listen
	h.mu.Unlock()
	if err != nil {
		if mgr != nil {
			h.close()
		}
		h.state(false, fleet.Holder{}, "", "")
		return
	}
	want := fleetRun{identity: fi.ModTime().UnixNano(), listen: listen}
	if mgr != nil && was == want {
		return
	}
	if mgr != nil {
		h.close()
	}
	id, err := fleet.LoadMasterIdentity(h.cfgDir)
	if err == nil && fleetListenGuard != nil {
		err = fleetListenGuard(listen)
	}
	if err != nil {
		h.failed(ctx, err)
		return
	}
	mgr, err = fleet.StartManager(fleet.ManagerConfig{Store: h.store, Identity: id, Addr: listen, Role: h.role,
		Refused: h.refused, Alert: h.alert, Enrolled: h.enrolled, Connected: h.connected, Removed: h.removed})
	var held *fleet.HeldError
	switch {
	case errors.As(err, &held):
		who := strings.TrimPrefix(held.Error(), "fleet: ")
		if h.state(true, held.Holder, "", who+". Its machines are called from there; /fleet here lists them.") {
			fleet.HeldElsewhere.Log(ctx, "holder", who)
		}
		return
	case err != nil:
		h.failed(ctx, err)
		return
	}
	h.restore()
	h.mu.Lock()
	h.mgr, h.run = mgr, want
	h.mu.Unlock()
	h.updates.heardAll(mgr)
	h.comp = lifecycle.Track(ctx, "fleet listener", lifecycle.Server, "fleet", lifecycle.Running, nil)
	_, h.act = event.Start(ctx, fleet.Listening, "addr", mgr.Addr().String(), "role", h.role)
	say := "listening on " + mgr.Addr().String()
	if h.role != "serve" {
		say += ". Machines are connected only while this app is open: a master with a fleet should run `tenant serve` as its service (tenant service install)."
	}
	h.state(false, fleet.Holder{}, "", say)
}

func (h *fleetHub) failed(ctx context.Context, err error) {
	h.mu.Lock()
	fresh, listen := h.problem != err.Error(), h.listen
	h.mu.Unlock()
	if fresh {
		sysUnavailable.Log(ctx, "component", "the fleet listener", "effect", "no fleet machine can connect", "err", err)
		fleet.ListenerNotStarted.Log(ctx, "addr", listen, "err", err)
	}
	h.state(false, fleet.Holder{}, err.Error(), "listener not started: "+err.Error())
}

func (h *fleetHub) state(held bool, holder fleet.Holder, problem, say string) (fresh bool) {
	h.mu.Lock()
	h.held, h.holder, h.problem = held, holder, problem
	fresh = say != h.said
	h.said = say
	h.mu.Unlock()
	if fresh && say != "" {
		h.tell("fleet: " + say)
	}
	return fresh
}

func (h *fleetHub) close() {
	h.mu.Lock()
	mgr, mem := h.mgr, h.mem
	h.mgr, h.run = nil, fleetRun{}
	h.mem, h.memProblem, h.memInputs = nil, "", ""
	h.mu.Unlock()
	if mem != nil {
		mem.close()
	}
	if mgr == nil {
		return
	}
	_ = mgr.Close()
	if h.comp != nil {
		h.comp.Set(lifecycle.Stopped, nil)
	}
	if h.act != nil {
		h.act.End(nil)
		h.act = nil
	}
}

func (h *fleetHub) memoryTick() {
	h.mu.Lock()
	mgr, mem, tried := h.mgr, h.mem, h.memInputs
	h.mu.Unlock()
	if mgr == nil {
		return
	}
	if mem != nil {
		mem.sweep()
		return
	}
	inputs := "none"
	if fi, err := os.Stat(fleet.KeyPath(h.cfgDir)); err == nil {
		inputs = fmt.Sprint(fi.ModTime().UnixNano(), fi.Size())
	}
	rec, _, err := h.store.Recovery()
	inputs += " " + rec + fmt.Sprint(err != nil)
	if inputs == tried {
		return
	}
	mem, problem := openFleetMemory(h.cfgDir, h.dataDir, h.store, mgr, h.log, h.tell)
	if problem == errMemoryHeld.Error() {
		inputs = ""
	}
	h.mu.Lock()
	if h.mgr != mgr {
		h.mu.Unlock()
		if mem != nil {
			mem.close()
		}
		return
	}
	said := h.memProblem
	h.mem, h.memProblem, h.memInputs = mem, problem, inputs
	h.mu.Unlock()
	if mem == nil {
		if problem != said {
			h.tell("fleet: the machines' memory is unavailable: " + problem)
			fleet.MemoryUnavailable.Log(context.Background(), "why", problem)
		}
		return
	}
	all, err := mgr.Machines()
	fleet.MemoryReady.Log(context.Background(), "machines", len(all))
	if err == nil {
		for _, st := range all {
			if st.Online {
				mem.kick(st.ID)
			}
		}
	}
}

func (h *fleetHub) connected(id string) {
	h.mu.Lock()
	mem, mgr := h.mem, h.mgr
	h.mu.Unlock()
	if mem != nil {
		mem.kick(id)
	}
	if mgr != nil {
		h.updates.heard(mgr, id)
	}
}

func (h *fleetHub) restore() {
	ro, at, err := h.updates.restore()
	if err != nil {
		sysUnavailable.Log(context.Background(), "component", "the record of fleet updates", "effect", "the last rollout and each machine's last update are not shown", "err", err)
		return
	}
	if ro == nil {
		return
	}
	if h.rollout.restore(*ro, at) {
		st, _ := h.rollout.State()
		h.tell("fleet: " + rolloutCutWords(st) + ".")
		ended, never, mid := rolloutCutCounts(st)
		fleet.RolloutCut.Log(context.Background(), "started", fleetTime(st.Started), "version", cmp.Or(st.Version, "the latest release"),
			"machines", len(st.Machines), "ended", ended, "interrupted", strings.Join(mid, ", "), "not_started", never)
	}
}

func (h *fleetHub) refused(r fleet.Refusal) {
	if r.Reason == fleet.RefusedReplay {
		return
	}
	_ = catalog.FleetEnrollRefused.Audit(context.Background(), "reason", string(r.Reason), "remote", r.Source,
		"name", r.Name, "machine", r.Machine, "certificate", r.Fingerprint)
	fleet.EnrollRefused.Log(context.Background(), "reason", string(r.Reason), "remote", r.Source, "name", r.Name, "machine", r.Machine)
}

func (h *fleetHub) removed(m fleet.Machine, told bool) {
	if told {
		h.tell(fmt.Sprintf("fleet: %s (%s), which you removed, connected and was told to wipe itself: its child deletes its key, its files and its service. Its record is gone.",
			fleetQuote(m.Name), m.ID))
		return
	}
	h.tell(fmt.Sprintf("fleet: %s (%s), which you removed, runs a Tenant too old to wipe itself. It was told it is revoked and has stopped connecting, with its files still on it: "+
		"run `tenant child uninstall` there, then `tenant fleet revoke %s --delete-scheme` here to delete its record.", fleetQuote(m.Name), m.ID, m.ID))
}

func (h *fleetHub) enrolled(m fleet.Machine, remote string) bool {
	o := fleetOps{cfgDir: h.cfgDir, dataDir: h.dataDir, store: h.store, surface: surfaceEnrollCode,
		by:      "the machine itself, with its one-time enrollment code, from " + remote,
		schemes: func() (*approval.Fleet, error) { return defaultFleet, nil },
		local: func() (approval.Scheme, error) {
			stg, err := loadSettings(h.cfgDir, h.agent)
			return approval.Scheme{Permissions: stg.Permissions, ToolRules: stg.ToolRules}, err
		}}
	if _, gone := o.joinEnrollGroups(m); len(gone) > 0 {
		h.tell(fmt.Sprintf("fleet: %s enrolled, but could not join group(s) %s (deleted since its code was made, or the groups can't be read). Add it by hand: tenant fleet group add <group> %s",
			fleetQuote(m.Name), strings.Join(gone, ", "), m.Name))
	}
	if fleetConfirmDigits(h.cfgDir) {
		return false
	}
	id, err := fleetIdentity(h.cfgDir)
	if err == nil {
		_, _, err = o.confirmMachine(m.ID, fleet.ConfirmCode(id.Fingerprint, m.Fingerprint), nil)
	}
	if err != nil {
		h.tell(fmt.Sprintf("fleet: %s enrolled from %s but could not be confirmed by its code alone (%v). It waits: `tenant fleet confirm %s` with the six digits it shows.",
			fleetQuote(m.Name), fleetQuote(remote), err, m.Name))
		return false
	}
	said := ""
	for _, s := range []struct{ what, text string }{{"system", m.Reported.OS}, {"account", m.Reported.User}, {"Tenant", m.Reported.Version}} {
		if s.text != "" {
			said += ", " + s.what + " " + fleetQuote(s.text)
		}
	}
	h.tell(fmt.Sprintf("fleet: %s (%s) joined with its enrollment code, from %s, and is confirmed. It reports%s. Not your machine? `tenant fleet revoke %s`.",
		fleetQuote(m.Name), m.ID, fleetQuote(remote), cmp.Or(strings.TrimPrefix(said, ","), " nothing about itself"), m.Name))
	return true
}

func (h *fleetHub) alert(r fleet.Refusal) {
	_ = catalog.FleetCodeReplayed.Audit(context.Background(), "name", r.Name, "machine", r.Machine, "remote", r.Source, "certificate", r.Fingerprint)
	fleet.CodeReplayed.Log(context.Background(), "name", r.Name, "machine", r.Machine, "remote", r.Source)
	if !fleetConfirmDigits(h.cfgDir) && r.Machine != "" {
		paused := "It could not be paused: revoke it if it is not yours."
		if m, err := h.store.Machine(r.Machine); err == nil && m.State == fleet.StatePaused {
			paused = "It is paused already."
		} else if err := h.store.Pause(r.Machine); err == nil {
			paused = "It is PAUSED: no call goes to it."
			o := fleetOps{surface: surfaceEnrollCode}
			o.audit(m, "paused", "its enrollment code was presented a second time, from "+r.Source)
		}
		h.tell(fmt.Sprintf("fleet: ALERT: the enrollment code for %s was presented a second time, from %s, and refused. "+
			"Someone other than the machine it enrolled (%s) has that code, or had it first. %s Check that machine is yours, then `tenant fleet resume %s`; if it is not, `tenant fleet revoke %s` and enroll yours again.",
			fleetQuote(r.Name), fleetQuote(r.Source), r.Machine, paused, r.Machine, r.Machine))
		return
	}
	h.tell(fmt.Sprintf("fleet: ALERT: the enrollment code for %s was presented a second time, from %s, and refused. "+
		"Someone other than the machine it enrolled (%s) has that code, or had it first: compare the six digits on the machine's own screen before you confirm it, or `tenant fleet revoke %s` and enroll it again.",
		fleetQuote(r.Name), fleetQuote(r.Source), r.Machine, r.Machine))
}

func fleetIdentity(cfgDir string) (fleet.Identity, error) {
	id, err := fleet.LoadMasterIdentity(cfgDir)
	if errors.Is(err, fs.ErrNotExist) {
		return fleet.Identity{}, errors.New("this Tenant has no fleet yet: run `tenant fleet init`")
	}
	return id, err
}
