package main

// fleetupdate.go (TEN-533; docs/plans/gap6-fleet-plan.md, section 8): `tenant
// fleet update`, the master's half. Updating a machine is an operation on its
// link, not a command run there, and it is allowed whatever link version the
// machine speaks (fleet/update never changes shape).
//
// It runs in the process that holds the fleet, since only that process has
// the links: the dashboard's POST /fleet/update starts it there (the command
// line posts to it, then reads the progress from GET /api/fleet). For one
// machine:
//
//  1. Refuse what cannot go: a machine that is not confirmed or not online
//     (nothing is queued), one whose processor is not known, an older
//     version than it runs unless asked.
//  2. Fetch the release's archive for the machine's OS and processor and
//     verify it exactly as `tenant update` verifies its own (fetchRelease):
//     the checksum always, the signature when it can.
//  3. Send it in pieces with its SHA-256 (fleet.Manager.Update), from where
//     the machine says it got to.
//  4. Wait for the machine to say, in a hello on a new link, that the new
//     version reached the master (done), or that it put the old one back
//     (rolled back, and why). The child does the rest (childupdate.go).

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"tenant/internal/fleet"
	"tenant/internal/selfupdate"
	"tenant/internal/version"
)

var (
	// fleetReleaseAPI is where releases are looked up: "" is GitHub's API.
	// Tests point it at a server of their own.
	fleetReleaseAPI = ""
	// fleetUpdateWait is how long the master waits, once the machine is
	// applying, for it to say how the update went: the time the child gives
	// its running calls, twice its own limit on each of its two starts, and
	// room for the restarts. Calls to the machine are kept back as long.
	fleetUpdateWait = fleet.UpdateHold
	// fleetUpdatePoll is how often the master looks while it waits.
	fleetUpdatePoll = 500 * time.Millisecond
	// fleetPieceWait is the longest a machine is waited on for its answer
	// to one piece: a machine that stalls is given up on, not waited out.
	fleetPieceWait = 30 * time.Second
)

// The stages of one machine's update, as the page and the command line show
// them. The last four are where it ends.
const (
	fleetUpdFetching   = "fetching"
	fleetUpdSending    = "sending"
	fleetUpdApplying   = "applying"
	fleetUpdDone       = "done"
	fleetUpdRolledBack = "rolled_back"
	fleetUpdFailed     = "failed"
	fleetUpdRefused    = "refused"
)

// The codes an update that did not go through is filed under. The Fleet page
// shows the code ("ERROR 21") in place of the sentence; the machine's own page,
// `tenant fleet show` and the fleet log keep the sentence. They are listed in
// docs/fleet-runbook.md, "Update status codes", and a code keeps its meaning:
// a new cause gets a new number.
const (
	updErrNoSource   = 10 // this Tenant names no repository to take releases from
	updErrLookup     = 11 // the release could not be looked up
	updErrFetch      = 12 // the release could not be fetched and verified on this Tenant
	updErrArch       = 13 // the machine does not say which processor it has
	updErrOlder      = 14 // the version is older than the machine's, and that was not allowed
	updErrBuild      = 15 // the build handed over is not one for this machine, or cannot be read
	updErrOffline    = 20 // the machine went offline during the transfer
	updErrRefused    = 21 // the machine refused the update
	updErrTransfer   = 22 // the transfer stopped for another reason
	updErrRolledBack = 30 // the new version did not come up, and the machine rolled back
	updErrNoWord     = 31 // the machine has not said how the update went
	updErrVersion    = 32 // the machine says the update is done, and reports another version
	updErrStopped    = 33 // this Tenant stopped while the update was under way
)

// Where a running update is within its stage, for the page's bar.
const (
	updStepDownloading = "downloading" // fetching: the release is being fetched here
	updStepConnecting  = "connecting"  // applying: the machine has left its link to start the new version
	updStepFinalizing  = "finalizing"  // applying: the new version reached this Tenant in its trial run
)

// fleetUpdateOpts is what the operator asked for.
type fleetUpdateOpts struct {
	version    string // vX.Y.Z; "" is what aimed makes of it
	allowOlder bool   // send a version older than the machine runs (or one that cannot be compared)
	arch       string // amd64 | arm64, for a machine too old to say
	// build is an archive on this computer to send in place of a release
	// (--build; TEN-552): a development build, named as a release's archive is
	// (scripts/devbuild writes them). Its name says its version, system and
	// processor. No release vouches for it, so only a machine set to trust
	// its master's hash takes it.
	build string
}

// fleetOwnTag is the release an update with no version aims at: the one this
// master runs. Machines follow their master, as a new machine does
// (installScripts): never GitHub's latest, which skips prereleases and can be
// older or newer than the master. "" for a master that runs no release (a
// development build, a build of its own with a "+..." mark): then an update
// with no version takes the latest release, as it always did.
func fleetOwnTag() string {
	if devBuild() || !releaseShape.MatchString(version.Version) {
		return ""
	}
	return "v" + version.Version
}

// aimed is o with the version an update with no version aims at filled in
// (fleetOwnTag), so that what is recorded and shown names it.
func (o fleetUpdateOpts) aimed() fleetUpdateOpts {
	if o.version == "" && o.build == "" {
		o.version = fleetOwnTag()
	}
	return o
}

// buildNamed is what the name of a build's archive has to be.
const buildNamed = "tenant_<version>_<system>_<processor>.tar.gz, or .zip for Windows, as `go run ./scripts/devbuild` writes it"

// versionArg is the form --version takes.
var versionArg = regexp.MustCompile(`^v?[0-9]{1,9}(\.[0-9]{1,9}){1,3}(-[0-9A-Za-z.]{1,32})?$`)

// fleetUpdateState is one machine's update, as far as it has got. Lines are
// what the operator is told, in order. Unheard: it ended with nobody having
// the machine's word on how it went (the machine went quiet, or this Tenant
// stopped while the machine was applying it); what the machine says on a
// later link settles it (heard). Cut: this Tenant stopped while the archive
// was on its way; most likely nothing changed on the machine, and if it had
// all of it after all, its later word corrects the record the same way.
// Earlier: the time, by the machine's own clock, on the word it already had
// about this version when the update started (an earlier try at it); only a
// word after that one is about this update (wordOn). The names are the saved
// file's.
type fleetUpdateState struct {
	Machine  string    `json:"machine"`
	From     string    `json:"from,omitempty"`
	To       string    `json:"to,omitempty"`
	Stage    string    `json:"stage"`
	Lines    []string  `json:"lines,omitempty"`
	Started  time.Time `json:"started"`
	Finished time.Time `json:"finished,omitzero"`
	Unheard  bool      `json:"unheard,omitempty"`
	Cut      bool      `json:"cut,omitempty"`
	Earlier  time.Time `json:"earlier_word,omitzero"`
	// Code is why it did not go through (updErr...); 0 for one that runs or
	// is done, and for a record from before there were codes.
	Code int `json:"code,omitempty"`
	// Where a running update is, for the page's bar; not saved, since a
	// Tenant that stops ends the update's record (restore).
	step       string
	sent, size int64
}

// Progress is where a running update is, as the page says it: a word, and how
// far along its bar is. Only the sending step measures anything (the bytes the
// machine holds); the others are marks on the way.
func (s fleetUpdateState) Progress() (step string, percent int) {
	switch s.Stage {
	case fleetUpdFetching:
		if s.step == updStepDownloading {
			return "Downloading", 10
		}
		return "Starting", 3
	case fleetUpdSending:
		if s.size > 0 {
			return "Sending", 20 + int(50*min(s.sent, s.size)/s.size)
		}
		return "Sending", 20
	case fleetUpdApplying:
		switch s.step {
		case updStepConnecting:
			return "Establishing connection", 85
		case updStepFinalizing:
			return "Finalizing", 95
		}
		return "Updating", 75
	}
	return "", 100
}

// wordOn reports whether r is a machine's word on the update that sends it
// version to. A machine keeps its word about the last update until the next
// one starts its trial run, which is after it has taken the archive and let
// its running calls finish: until then a link it makes says what became of
// the update before. When that one was to the same version (a second try),
// only the time on the word tells them apart. Both times are the machine's
// own, so no two computers' clocks are compared; a machine whose clock was
// set back past its earlier word in between has its new word taken for the
// old one, and is then known by the version it runs.
func wordOn(to string, earlier time.Time, r *fleet.UpdateReport) bool {
	return r != nil && r.To == to && (earlier.IsZero() || r.At.After(earlier))
}

// aim records the version an update sends, and the time on the word the
// machine already has about that version, if it has one (wordOn).
func (u *fleetUpdates) aim(s *fleetUpdateState, st fleet.MachineStatus, to string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	s.To = to
	if st.Update != nil && st.Update.To == to {
		s.Earlier = st.Update.At
	}
}

// Over reports whether the update has ended, one way or another.
func (s fleetUpdateState) Over() bool { return !s.Finished.IsZero() }

// fleetUpdates are the updates this process has run, one per machine: the
// last one, kept until the next. They are saved in the data dir with the
// rollout (save), so a Tenant started later on that dir still has them
// (restore).
type fleetUpdates struct {
	dataDir string
	fetch   sync.Mutex        // one download at a time: machines of one kind share it
	fetched map[string]string // archive path -> the SHA-256 the release listed for it, as verified when it was fetched

	mu      sync.Mutex
	runs    map[string]*fleetUpdateState
	rollout *fleetRolloutState // the rollout as fleetRollout last gave it (keepRollout), saved with runs
	unsaved bool               // the last save failed, and that was said
}

// fleetSavedName is the file in the data dir that holds each machine's last
// update and the last rollout. fleetSavedMax is the most of it that is read,
// far more than a fleet's records come to, and fleetUpdLines the most lines
// one update keeps: the file is this Tenant's own, but what is read back from
// a disk is held to the bounds of what is written there.
const (
	fleetSavedName = "fleet-updates.json"
	fleetSavedMax  = 8 << 20
	fleetUpdLines  = 32
)

// fleetSaved is fleet-updates.json. Saved is when it was written: the last
// moment the Tenant that wrote it is known to have been running.
type fleetSaved struct {
	Saved    time.Time                    `json:"saved"`
	Machines map[string]*fleetUpdateState `json:"machines,omitempty"`
	Rollout  *fleetRolloutState           `json:"rollout,omitempty"`
}

// save writes the updates and the rollout as they stand, whole and
// atomically, after each change; u.mu is held. A save that fails is said once
// and costs only what a restart would have remembered.
//
// ponytail: the whole file at every change, under the lock. A fleet's worth
// of machines is a few hundred KB a few times per update; a journal if a
// fleet ever makes that slow.
func (u *fleetUpdates) save() {
	if u.dataDir == "" {
		return
	}
	b, err := json.Marshal(fleetSaved{Saved: time.Now(), Machines: u.runs, Rollout: u.rollout})
	if err == nil {
		err = os.MkdirAll(u.dataDir, 0o700)
	}
	if err == nil {
		err = atomicWrite(filepath.Join(u.dataDir, fleetSavedName), b)
	}
	if failed := err != nil; failed != u.unsaved {
		if u.unsaved = failed; failed {
			sysUnavailable.Log(context.Background(), "component", "the record of fleet updates", "effect", "a restart of Tenant forgets the rollout and each machine's last update", "err", err)
		}
	}
}

// keepRollout takes the rollout as it now stands (fleetRollout calls it after
// each change) and saves it with the updates.
func (u *fleetUpdates) keepRollout(st fleetRolloutState) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.rollout = &st
	u.save()
}

// restore reads what an earlier Tenant on this data dir saved, before this
// process runs an update of its own, and returns the rollout it held (nil for
// none) and when it was last saved. A file that is not there is no record; one
// that does not read is the error, and is treated as no record: the master
// starts all the same, and the next change replaces the file.
//
// An update that was under way has no process waiting on it any more, and is
// not sent again from here. Its record is ended with what is known:
//
//   - fetching: nothing was sent, and nothing changed on the machine.
//   - sending: most likely nothing changed, since a machine applies an update
//     only once all of it has arrived and checked. But "applying" is written
//     here after the machine's answer to the last piece, and before that
//     answer the machine hashes the archive, unpacks it and runs the new
//     binary once: for those seconds the record says "sending" for a machine
//     that goes on to update. So the record is Cut, and the machine's word on
//     a later link corrects it (heard).
//   - applying: the machine had all of it. How that went is the machine's to
//     say, on its next link (heard); until then the record is Unheard.
//
// It may run again when this process takes the fleet a second time: a record
// read then replaces this process's own only where the saved one started
// later and this process's has ended (another Tenant held the fleet in
// between and updated the machine).
func (u *fleetUpdates) restore() (*fleetRolloutState, time.Time, error) {
	if u.dataDir == "" {
		return nil, time.Time{}, nil
	}
	f, err := os.Open(filepath.Join(u.dataDir, fleetSavedName))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, time.Time{}, nil
	}
	var doc fleetSaved
	if err == nil {
		var b []byte
		b, err = io.ReadAll(io.LimitReader(f, fleetSavedMax+1))
		_ = f.Close()
		if err == nil && len(b) > fleetSavedMax {
			err = fmt.Errorf("it is larger than the %d MB that is read", fleetSavedMax>>20)
		}
		if err == nil {
			err = json.Unmarshal(b, &doc)
		}
	}
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("%s does not read: %w", fleetSavedName, err)
	}
	// Under one lock from the first record to the last line: nothing sees a
	// record between being read and being ended, and no save in between
	// writes the file without what it held.
	var cut []*fleetUpdateState
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.rollout == nil {
		u.rollout = doc.Rollout // fleetRollout.restore replaces it; until then a save keeps it
	}
	for id, s := range doc.Machines {
		if s == nil {
			continue
		}
		if cur := u.runs[id]; cur != nil && (!cur.Over() || !s.Started.After(cur.Started)) {
			continue // this process's own is running, or is this one, or is newer
		}
		s.Machine = id
		if len(s.Lines) > fleetUpdLines {
			s.Lines = s.Lines[:fleetUpdLines]
		}
		u.runs[id] = s
		if !s.Over() {
			s.Finished = doc.Saved
			cut = append(cut, s)
		}
	}
	for _, s := range cut {
		line := "this Tenant stopped before anything was sent to the machine: nothing changed there"
		switch s.Stage {
		case fleetUpdApplying:
			s.Unheard = true
			line = "this Tenant stopped while the machine was applying the update: how it went is recorded when the machine links again"
		case fleetUpdSending:
			s.Cut = true
			line = "this Tenant stopped while the archive was on its way to the machine: most likely nothing changed there, and an update sent again goes on from what arrived. Had the machine all of it, how it went is recorded when it links again"
		}
		s.Code = updErrStopped
		u.said(s, fleetUpdFailed, line)
	}
	return doc.Rollout, doc.Saved, nil
}

// silent ends an update the machine took whole and then said nothing of: its
// word on a later link settles it (heard).
func (u *fleetUpdates) silent(s *fleetUpdateState, line string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	s.Unheard, s.Code = true, updErrNoWord
	u.said(s, fleetUpdFailed, line)
}

// heard is told that machine has a link. Where its last update ended with
// nobody having its word (Unheard, or Cut), what it says now is that word: it
// runs the version it was sent, or it says it rolled back and why. A machine
// that is linked on what it had and has no word of this update may yet be
// finishing its calls before it applies it, and the record waits on: what it
// says then is its word on the update before, which is not taken for this
// one's (wordOn).
func (u *fleetUpdates) heard(mgr *fleet.Manager, machine string) {
	u.mu.Lock()
	s := u.runs[machine]
	// A record that names no version (a saved file that was cut or edited) is
	// never settled: a machine that reports no version would match it.
	open := s != nil && s.To != "" && (s.Unheard || s.Cut) && s.Over()
	var to string
	var earlier time.Time
	if open {
		to, earlier = s.To, s.Earlier
	}
	u.mu.Unlock()
	if !open {
		return
	}
	st, ok := machineStatus(mgr, machine)
	if !ok || !st.Online {
		return
	}
	var stage, line string
	switch r := st.Update; {
	case wordOn(to, earlier, r) && r.State == fleet.UpdateRolledBack:
		stage, line = fleetUpdRolledBack, "rolled back to "+fleetQuote(firstNonEmpty(st.Reported.Version, r.From))+": "+fleetSaid(r.Reason)
	case wordOn(to, earlier, r) && r.State == fleet.UpdateTrial:
		return // its trial run: the link after it says
	case st.Reported.Version == to:
		stage, line = fleetUpdDone, "back on the new version "+to
	default:
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.runs[machine] != s || !s.Unheard && !s.Cut { // a new update, or another link got here first
		return
	}
	// In one step. Were the lock let go between the flags and the line, the
	// record would read as running there: Start would refuse the machine, and
	// a save for another machine would write it down unfinished.
	s.Unheard, s.Cut, s.Finished, s.Code = false, false, time.Now(), 0
	if stage == fleetUpdRolledBack {
		s.Code = updErrRolledBack
	}
	u.said(s, stage, "the machine linked again: "+line)
}

// heardAll is heard for every machine that has a link now: those that linked
// before anything could be told of it.
func (u *fleetUpdates) heardAll(mgr *fleet.Manager) {
	all, err := mgr.Machines()
	if err != nil {
		return
	}
	for _, st := range all {
		if st.Online {
			u.heard(mgr, st.ID)
		}
	}
}

func newFleetUpdates(dataDir string) *fleetUpdates {
	return &fleetUpdates{dataDir: dataDir, runs: map[string]*fleetUpdateState{}, fetched: map[string]string{}}
}

// State is a copy of a machine's last update; ok is false when there was none.
func (u *fleetUpdates) State(machine string) (fleetUpdateState, bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	s, ok := u.runs[machine]
	if !ok {
		return fleetUpdateState{}, false
	}
	out := *s
	out.Lines = slices.Clone(s.Lines)
	return out, true
}

func (u *fleetUpdates) say(s *fleetUpdateState, stage, line string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.said(s, stage, line)
}

// end is say for where an update ends: code is why it did not go through, 0
// for one that is done.
func (u *fleetUpdates) end(s *fleetUpdateState, stage string, code int, line string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	s.Code = code
	u.said(s, stage, line)
}

// at notes the step a running update is on, and took how much of the archive
// the machine holds.
func (u *fleetUpdates) at(s *fleetUpdateState, step string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	s.step = step
}

func (u *fleetUpdates) took(s *fleetUpdateState, got, size int64) {
	u.mu.Lock()
	defer u.mu.Unlock()
	s.sent, s.size = got, size
}

// said is say with u.mu held: what changes with the stage and the line
// changes in the same step.
func (u *fleetUpdates) said(s *fleetUpdateState, stage, line string) {
	if stage != "" {
		s.Stage = stage
	}
	if line != "" && len(s.Lines) < fleetUpdLines {
		s.Lines = append(s.Lines, line)
	}
	if line != "" { // the fleet log keeps every step, past what the page shows
		step := fleet.UpdateStep
		switch s.Stage {
		case fleetUpdRolledBack, fleetUpdFailed, fleetUpdRefused:
			step = fleet.UpdateNotDone
		}
		step.Log(context.Background(), "name", fleetNames([]string{s.Machine})[0], "machine", s.Machine, "stage", s.Stage, "line", line, "from", s.From, "to", s.To)
	}
	switch s.Stage {
	case fleetUpdDone, fleetUpdRolledBack, fleetUpdFailed, fleetUpdRefused:
		if s.Finished.IsZero() { // restore gives an update that was cut short the time it was last known of
			s.Finished = time.Now()
		}
	}
	if u.runs[s.Machine] == s {
		u.save()
	}
}

// Start begins updating machine, or says at once why it will not: the
// refusals that need no network. The rest is reported in the machine's state.
func (u *fleetUpdates) Start(mgr *fleet.Manager, machine string, o fleetUpdateOpts) error {
	o = o.aimed()
	if o.version != "" && !versionArg.MatchString(o.version) {
		return fmt.Errorf("%s is not a version (vX.Y.Z)", fleetQuote(o.version))
	}
	if o.arch != "" && o.arch != "amd64" && o.arch != "arm64" {
		return fmt.Errorf("--arch is amd64 or arm64, not %s", fleetQuote(o.arch))
	}
	if o.build != "" {
		switch _, _, _, named := selfupdate.ParseAssetName(filepath.Base(o.build)); {
		case o.version != "":
			return errors.New("a build is sent as it is: --build and --version do not go together")
		case !filepath.IsAbs(o.build):
			return fmt.Errorf("the build %s is not a full path on this computer", fleetQuote(o.build))
		case !named:
			return fmt.Errorf("%s is not a build's archive by its name, which says what it is: %s", fleetQuote(filepath.Base(o.build)), buildNamed)
		}
		if fi, err := os.Stat(o.build); err != nil || !fi.Mode().IsRegular() {
			return fmt.Errorf("the build %s is not a file this Tenant can read", fleetQuote(o.build))
		}
	}
	all, err := mgr.Machines()
	if err != nil {
		return err
	}
	i := slices.IndexFunc(all, func(st fleet.MachineStatus) bool { return st.ID == machine })
	if i < 0 {
		return fleet.ErrUnknown
	}
	st := all[i]
	switch {
	case st.State != fleet.StateConfirmed:
		return fmt.Errorf("%s is %s: only a confirmed machine is updated", fleetName(st.Name), st.State)
	case !st.Online:
		since := "it has not connected since this master started"
		if !st.Since.IsZero() {
			since = "offline since " + fleetTime(st.Since)
		}
		return fmt.Errorf("%s is offline (%s). Nothing is queued: run the update again once it is back", fleetName(st.Name), since)
	}
	u.mu.Lock()
	if cur := u.runs[machine]; cur != nil && !cur.Over() {
		u.mu.Unlock()
		return fmt.Errorf("%s is being updated already", fleetName(st.Name))
	}
	s := &fleetUpdateState{Machine: machine, From: st.Reported.Version, Stage: fleetUpdFetching, Started: time.Now()}
	u.runs[machine] = s
	u.save()
	u.mu.Unlock()
	go u.run(mgr, st, o, s)
	return nil
}

// run is one machine's update, after Start. It ends in one of the last four
// stages, with a line that says why.
func (u *fleetUpdates) run(mgr *fleet.Manager, st fleet.MachineStatus, o fleetUpdateOpts, s *fleetUpdateState) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute+fleetUpdateWait)
	defer cancel()
	fail := func(stage string, code int, line string) { u.end(s, stage, code, line) }
	if o.build != "" {
		u.runBuild(ctx, mgr, st, o, s)
		return
	}
	repo := updateRepo()
	if repo == "" {
		fail(fleetUpdRefused, updErrNoSource, "no release source: this build names no repository (TENANT_UPDATE_REPO=owner/name sets one)")
		return
	}
	arch := st.Arch
	if arch == "" {
		arch = o.arch
	}
	if arch == "" {
		fail(fleetUpdRefused, updErrArch, "the machine does not say which processor it has (it runs a Tenant from before it did): give one with --arch amd64 or --arch arm64")
		return
	}
	goos := st.Reported.OS
	client := &http.Client{Timeout: 10 * time.Minute}
	gh := os.Getenv("GITHUB_TOKEN")
	var rel selfupdate.Release
	var err error
	if o.version != "" {
		tag := o.version
		if tag[0] != 'v' {
			tag = "v" + tag
		}
		rel, err = selfupdate.ByTag(ctx, client, fleetReleaseAPI, repo, tag, gh)
	} else {
		rel, err = selfupdate.Latest(ctx, client, fleetReleaseAPI, repo, gh)
	}
	if err == nil && !versionArg.MatchString(rel.Tag) {
		err = fmt.Errorf("the release's tag %s is not a version", fleetQuote(rel.Tag))
	}
	if err != nil {
		fail(fleetUpdFailed, updErrLookup, "the release could not be looked up: "+err.Error())
		return
	}
	newV := selfupdate.VersionOf(rel.Tag)
	u.aim(s, st, newV)
	switch c, ok := selfupdate.Compare(newV, st.Reported.Version); {
	case ok && c == 0:
		fail(fleetUpdDone, 0, "already runs "+newV+", by its own account: nothing was sent")
		return
	case (!ok || c < 0) && !o.allowOlder:
		what := "older than the " + fleetQuote(st.Reported.Version) + " it runs"
		if !ok {
			what = "not comparable with the " + fleetQuote(st.Reported.Version) + " it says it runs"
		}
		fail(fleetUpdRefused, updErrOlder, newV+" is "+what+": nothing was sent. To send it anyway, ask again with --allow-older")
		return
	}
	u.at(s, updStepDownloading)
	u.say(s, "", fmt.Sprintf("fetching %s for %s/%s", rel.Tag, goos, arch))
	archive, sum, said, err := u.fetchFor(ctx, client, repo, gh, rel, goos, arch)
	if err != nil {
		fail(fleetUpdFailed, updErrFetch, "the release could not be fetched and verified: "+err.Error()+". Nothing was sent")
		return
	}
	var size int64
	if fi, serr := os.Stat(archive); serr == nil {
		size = fi.Size()
	} else {
		err = serr
	}
	if err != nil {
		fail(fleetUpdFailed, updErrFetch, "the fetched archive cannot be read: "+err.Error())
		return
	}
	u.say(s, fleetUpdSending, fmt.Sprintf("fetched %s (%s): %s", filepath.Base(archive), fleetMB(size), said))
	// The release's own material goes with it (decision A71): a machine on
	// the default rule verifies the release itself, and refuses on the first
	// piece, before the archive is sent, if it cannot.
	checksums, bundle, signature, err := releaseMaterial(filepath.Dir(archive))
	if err != nil {
		fail(fleetUpdFailed, updErrFetch, err.Error()+". Nothing was sent")
		return
	}
	u.send(ctx, mgr, st, s, archive, fleet.Update{Version: newV, SHA256: sum, Size: size,
		Asset: filepath.Base(archive), Checksums: checksums, Bundle: bundle, Signature: signature}, "")
}

// runBuild is run for a build handed to this master (--build) in place of a
// release: nothing is fetched and nothing is verified here, since nothing
// vouches for a build but the operator who sends it. Its name says what it
// is; a build for another system or processor than the machine's is refused
// before anything is sent, and the machine itself checks that the binary runs
// there and says the version it was sent as.
func (u *fleetUpdates) runBuild(ctx context.Context, mgr *fleet.Manager, st fleet.MachineStatus, o fleetUpdateOpts, s *fleetUpdateState) {
	fail := func(stage string, code int, line string) { u.end(s, stage, code, line) }
	name := filepath.Base(o.build)
	newV, goos, arch, ok := selfupdate.ParseAssetName(name)
	if !ok {
		fail(fleetUpdRefused, updErrBuild, fleetQuote(name)+" is not a build's archive by its name: "+buildNamed+". Nothing was sent")
		return
	}
	u.aim(s, st, newV)
	switch has := st.Arch; {
	case goos != st.Reported.OS || has != "" && arch != has:
		if has == "" {
			has = "a processor it does not say"
		}
		fail(fleetUpdRefused, updErrBuild, fmt.Sprintf("%s is a build for %s/%s, and the machine is %s/%s: nothing was sent", name, goos, arch, fleetQuote(st.Reported.OS), has))
		return
	case newV == st.Reported.Version:
		fail(fleetUpdDone, 0, "already runs "+newV+", by its own account: nothing was sent")
		return
	}
	fi, err := os.Stat(o.build)
	var sum string
	if err == nil && fi.Size() == 0 {
		err = errors.New("it is empty")
	}
	if err == nil {
		sum, err = selfupdate.SHA256(o.build)
	}
	if err != nil {
		fail(fleetUpdFailed, updErrBuild, "the build cannot be read: "+err.Error()+". Nothing was sent")
		return
	}
	u.say(s, fleetUpdSending, fmt.Sprintf("sending %s (%s): a build this Tenant was handed, which no release vouches for", name, fleetMB(fi.Size())))
	u.send(ctx, mgr, st, s, o.build, fleet.Update{Version: newV, SHA256: sum, Size: fi.Size()},
		"A machine takes a build of your own only when it is set to trust its master's hash: `tenant child updates master`, run on that machine")
}

// send is the second half of a machine's update, a release's or a build's:
// the archive goes over the link in pieces, and the machine is waited on to
// say how the update went. unverified, when there is one, is said besides when
// the machine refuses the archive on its first piece: what a machine that
// verifies releases needs to be told about one that is not a release.
func (u *fleetUpdates) send(ctx context.Context, mgr *fleet.Manager, st fleet.MachineStatus, s *fleetUpdateState, archive string, upd fleet.Update, unverified string) {
	fail := func(stage string, code int, line string) { u.end(s, stage, code, line) }
	newV, size := upd.Version, upd.Size
	u.took(s, 0, size)
	sent, from, opening, err := sendUpdate(ctx, mgr, st.ID, archive, upd, func(got int64) { u.took(s, got, size) })
	if opening.Rule != "" || err == nil {
		u.say(s, "", ruleWords(opening.Rule, opening.Verified))
	}
	resumed := ""
	if from > 0 {
		resumed = fmt.Sprintf(" (the machine had %s of it from an earlier try)", fleetMB(from))
	}
	applied := time.Now()
	switch {
	case errors.Is(err, fleet.ErrOutcomeUnknown) && sent == size:
		// The link went with the last piece's answer: the machine may well
		// be applying it. Its next hello says.
		u.say(s, fleetUpdApplying, fmt.Sprintf("sent %s%s; the link dropped with the last piece, so the machine may be applying it", fleetMB(size), resumed))
	case errors.Is(err, fleet.ErrOffline), errors.Is(err, fleet.ErrOutcomeUnknown):
		fail(fleetUpdFailed, updErrOffline, fmt.Sprintf("the machine went offline during the transfer, after %s of %s. Nothing changed there: a machine applies an update only once all of it has arrived and checked", fleetMB(sent), fleetMB(size)))
		return
	case err != nil:
		line, code := err.Error(), updErrTransfer
		if errors.As(err, new(machineRefused)) {
			code = updErrRefused
		}
		if unverified != "" && opening.Rule == "" && sent == 0 {
			line += ". " + unverified
		}
		fail(fleetUpdFailed, code, line)
		return
	default:
		u.say(s, fleetUpdApplying, fmt.Sprintf("sent %s%s; the machine checked its SHA-256 and is applying it. The calls it is running finish first, and new ones wait until it is back. Its background commands end at the restart", fleetMB(size), resumed))
	}

	// quiet ends the wait with the machine's word still owed, and looks once
	// more: a machine that linked since the last look was told of (heard) while
	// the record was still running, and a link lasts, so nothing would look
	// again.
	quiet := func(line string) {
		u.silent(s, line)
		u.heard(mgr, st.ID)
	}
	trial := false
	for deadline := time.Now().Add(fleetUpdateWait); ; {
		select {
		case <-ctx.Done():
			quiet("gave up waiting: " + ctx.Err().Error())
			return
		case <-time.After(fleetUpdatePoll):
		}
		now, ok := machineStatus(mgr, st.ID)
		if ok && !now.Online && !trial {
			u.at(s, updStepConnecting)
		}
		// Only a hello on a link made after the archive was taken speaks of
		// this update, and of those only one whose word is not the one the
		// machine already had: it may link again while its running calls
		// finish, before it has a word of this update (wordOn).
		if ok && now.Online && now.Since.After(applied) && wordOn(newV, s.Earlier, now.Update) {
			r := now.Update
			switch r.State {
			case fleet.UpdateTrial:
				if !trial {
					trial = true
					u.at(s, updStepFinalizing)
					u.say(s, "", "the new version reached the master in its trial run; the machine is putting it in place")
				}
			case fleet.UpdateDone:
				if now.Reported.Version != newV {
					fail(fleetUpdFailed, updErrVersion, "the machine says the update to "+newV+" is done, but reports version "+fleetQuote(now.Reported.Version)+": what it runs is not known")
					return
				}
				u.mu.Lock()
				s.From = firstNonEmpty(r.From, s.From)
				u.mu.Unlock()
				fail(fleetUpdDone, 0, "back on the new version "+newV)
				return
			case fleet.UpdateRolledBack:
				fail(fleetUpdRolledBack, updErrRolledBack, "rolled back to "+fleetQuote(firstNonEmpty(now.Reported.Version, r.From))+": "+fleetSaid(r.Reason))
				return
			}
		}
		if time.Now().After(deadline) {
			quiet(fmt.Sprintf("the machine has not said within %s whether it runs %s or rolled back; `tenant fleet show %s` shows where it stands", fleetUpdateWait, newV, st.Name))
			return
		}
	}
}

func machineStatus(mgr *fleet.Manager, id string) (fleet.MachineStatus, bool) {
	all, err := mgr.Machines()
	if err != nil {
		return fleet.MachineStatus{}, false
	}
	for _, st := range all {
		if st.ID == id {
			return st, true
		}
	}
	return fleet.MachineStatus{}, false
}

// fetchFor is the release's archive for one target, verified, in the data
// dir, and the SHA-256 the release lists for it: the hash the machine is
// sent and checks what arrives against, so a file changed on this disk after
// it was verified is refused there. A second machine of the same kind takes
// the archive already fetched while it still hashes to that.
func (u *fleetUpdates) fetchFor(ctx context.Context, client *http.Client, repo, gh string, rel selfupdate.Release, goos, arch string) (archive, sum, said string, err error) {
	u.fetch.Lock()
	defer u.fetch.Unlock()
	dir := filepath.Join(u.dataDir, "fleet-updates", rel.Tag, goos+"_"+arch) // the tag matched versionArg
	archive = filepath.Join(dir, selfupdate.AssetName(selfupdate.VersionOf(rel.Tag), goos, arch))
	if want := u.fetched[archive]; want != "" {
		if got, err := selfupdate.SHA256(archive); err == nil && got == want {
			return archive, want, "fetched and verified for another machine; it still hashes to what the release lists", nil
		}
		delete(u.fetched, archive)
	}
	if err := os.RemoveAll(dir); err != nil {
		return "", "", "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", "", "", err
	}
	archive, said, err = fetchRelease(ctx, client, repo, gh, rel, goos, arch, dir)
	if err == nil {
		var f *os.File
		if f, err = os.Open(filepath.Join(dir, "checksums.txt")); err == nil {
			sum = selfupdate.ParseChecksums(io.LimitReader(f, 1<<20))[filepath.Base(archive)]
			_ = f.Close()
		}
	}
	if err == nil && sum == "" {
		err = errors.New("the release's checksums list no hash for " + filepath.Base(archive))
	}
	if err != nil {
		_ = os.RemoveAll(dir)
		return "", "", "", err
	}
	u.fetched[archive] = sum
	return archive, sum, said, nil
}

// releaseMaterial is the release's checksums.txt and, when the release has
// them, its signature bundle and its project signature (TEN-542), as
// fetchRelease left them in dir, within the bounds a machine takes.
func releaseMaterial(dir string) (checksums, bundle, signature []byte, err error) {
	if checksums, err = readReleaseFile(dir, "checksums.txt", fleet.MaxReleaseChecksums, true); err != nil {
		return nil, nil, nil, err
	}
	if bundle, err = readReleaseFile(dir, "checksums.txt.sigstore.json", fleet.MaxReleaseBundle, false); err != nil {
		return nil, nil, nil, err
	}
	signature, err = readReleaseFile(dir, selfupdate.SignatureAsset, fleet.MaxReleaseSignature, false)
	return checksums, bundle, signature, err
}

// readReleaseFile is one file fetchRelease left in dir, refused when it is
// over limit bytes; a file that is not there is nil unless need.
func readReleaseFile(dir, name string, limit int, need bool) ([]byte, error) {
	f, err := os.Open(filepath.Join(dir, name))
	if errors.Is(err, fs.ErrNotExist) && !need {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err == nil && len(b) > limit {
		err = fmt.Errorf("the release's %s is larger than Tenant takes (%d bytes at most)", name, limit)
	}
	return b, err
}

// ruleWords says which rule a machine applied to an update, and on the
// default rule which check passed (its ack to the opening piece). A word
// the machine sends that is not one of ours is not repeated.
func ruleWords(rule, verified string) string {
	switch rule {
	case string(fleet.UpdatesRelease):
		switch verified {
		case fleet.VerifiedProjectKey:
			return "the machine verified the release's signature itself, with the project key its own Tenant carries, and takes the archive only if it hashes to what that release lists"
		case fleet.VerifiedCosign:
			return "the machine verified the release's signature itself, the release workflow's signature, against the release its own Tenant was built from, and takes the archive only if it hashes to what that release lists"
		case fleet.VerifiedPublished:
			return "the machine can check no signature (it has no cosign, and its Tenant carries no project key), so it fetched the release's checksums itself from the repository its own Tenant was built from, and takes the archive only if it hashes to what they list"
		}
		return "the machine verified the release's signature itself, against the release its own Tenant was built from, and takes the archive only if it hashes to what that release lists"
	case string(fleet.UpdatesMaster):
		return "the machine is set to trust this master's hash (`updates master` on the machine): it checks the archive against the SHA-256 sent with it, not against a signature"
	}
	return "the machine runs a Tenant from before machines verified releases: it trusts this master's hash"
}

// sendUpdate sends the archive to the machine in pieces, from where the
// machine says it has got to (from), and returns how much it holds. It ends when
// the machine says it is applying, and fails when the machine stops taking
// pieces or answers what is not about this archive: a machine may stall or
// lie, and is never waited on for longer than a request's limit.
//
// The return is bare on purpose. Written `return sent, from, opening, err`,
// go1.26 on arm64 (seen with 1.26.4 and 1.26.9, on Apple Silicon) stops
// keeping opening alive across the call once this function is inlined into
// its caller: the garbage collector freed the strings of the machine's
// opening answer during the transfer, and the master read other memory in
// their place and reported the wrong rule. What it takes is two results
// whose address is taken, one of them a struct too large for registers,
// returned by name; amd64 is not affected. TestFleetUpdateRealProcesses
// fails on a Mac if this comes back.
func sendUpdate(ctx context.Context, mgr *fleet.Manager, id, path string, u fleet.Update, progress func(got int64)) (sent, from int64, opening fleet.UpdateAck, err error) {
	sent, err = sendPieces(ctx, mgr, id, path, u, &from, &opening, progress)
	return
}

// sendPieces tells progress how much of the archive the machine holds, after
// each of its answers.
func sendPieces(ctx context.Context, mgr *fleet.Manager, id, path string, u fleet.Update, from *int64, opening *fleet.UpdateAck, progress func(got int64)) (int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	piece := func(p fleet.Update) (fleet.UpdateAck, error) {
		ctx, cancel := context.WithTimeout(ctx, fleetPieceWait)
		defer cancel()
		return mgr.Update(ctx, id, p)
	}
	ack, err := piece(u) // no data, and the release's material: how far it has got
	if err != nil {
		return 0, updateRefused(err)
	}
	*opening = ack
	// The material went once; the archive's pieces carry only themselves.
	u.Asset, u.Checksums, u.Bundle, u.Signature = "", nil, nil, nil
	if ack.Received > 0 && ack.Received < u.Size && !ack.Applying {
		*from = ack.Received
	}
	buf := make([]byte, fleet.MaxUpdateChunk)
	got, stuck, sent := int64(0), 0, false
	for budget := 2*(u.Size/fleet.MaxUpdateChunk) + 8; ; budget-- {
		switch {
		case ack.Received < 0 || ack.Received > u.Size:
			return got, fmt.Errorf("the machine's answer is not about this archive (it says it holds %d of %d bytes): stopped", ack.Received, u.Size)
		case ack.Applying && ack.Received == u.Size:
			return u.Size, nil
		case ack.Applying:
			return got, errors.New("the machine says it is applying an archive it does not hold all of: stopped")
		case ack.Received == u.Size:
			return u.Size, errors.New("the machine holds the whole archive and did not start applying it")
		case sent && ack.Received <= got:
			if stuck++; stuck > 3 {
				return got, fmt.Errorf("the machine stopped taking the archive at %s of %s", fleetMB(ack.Received), fleetMB(u.Size))
			}
		case budget <= 0:
			return got, errors.New("the machine asked for the archive's pieces more often than it has pieces: stopped")
		}
		got = ack.Received
		progress(got)
		n, err := f.ReadAt(buf[:min(int64(len(buf)), u.Size-got)], got)
		if err != nil && !errors.Is(err, io.EOF) {
			return got, err
		}
		next := u
		next.Offset, next.Data, sent = got, buf[:n], true
		if ack, err = piece(next); err != nil {
			if errors.Is(err, fleet.ErrOutcomeUnknown) && got+int64(n) == u.Size {
				return u.Size, err
			}
			return got, updateRefused(err)
		}
	}
}

// updateRefused is a failed fleet/update in the operator's words. What the
// machine said is its own text.
func updateRefused(err error) error {
	switch {
	case errors.Is(err, fleet.ErrOffline), errors.Is(err, fleet.ErrOutcomeUnknown):
		return err
	case errors.Is(err, context.DeadlineExceeded):
		return errors.New("the machine stopped answering during the transfer: stopped. Nothing changed there unless all of the archive had arrived")
	}
	return machineRefused{errors.New("the machine refused the update: " + fleetSaid(err.Error()))}
}

// machineRefused is a fleet/update the machine answered with a refusal, as
// against one that never got an answer.
type machineRefused struct{ error }

func fleetMB(n int64) string { return fmt.Sprintf("%.1f MB", float64(n)/(1<<20)) }

// --- the command line ---

// fleetUpdateCmd is `tenant fleet update <name|--all>`. The links are held by
// the running Tenant, so this asks it, as the dashboard's Fleet page does
// (POST /fleet/update with the dashboard's token), and prints each machine's
// progress as GET /api/fleet reports it. Machines are updated one after the
// other; one that fails is reported and the next one goes on.
func fleetUpdateCmd(args []string) error {
	fs := flag.NewFlagSet("fleet update", flag.ContinueOnError)
	all := fs.Bool("all", false, "every confirmed machine, one after the other")
	group := fs.String("group", "", "every member of this group, one after the other")
	ver := fs.String("version", "", "install this release (vX.Y.Z) instead of the one this Tenant runs")
	older := fs.Bool("allow-older", false, "send a version older than the machine runs")
	arch := fs.String("arch", "", "the machine's processor, amd64 or arm64, for a machine too old to say")
	build := fs.String("build", "", "send this archive, a build of your own (go run ./scripts/devbuild), in place of a release")
	hub := fs.String("hub", "", "the running Tenant's dashboard address, when it is not where config.json says")
	cli, err := openFleetCLI(fs, args)
	if err != nil {
		return err
	}
	if _, err := fleetIdentity(cli.c.cfgDir); err != nil {
		return err
	}
	var machines []fleet.Machine
	switch {
	case *all && *group == "" && len(cli.pos) == 0:
		every, err := cli.store.Machines()
		if err != nil {
			return err
		}
		for _, m := range every {
			if m.State == fleet.StateConfirmed {
				machines = append(machines, m)
			}
		}
		if len(machines) == 0 {
			return errors.New("no confirmed machine to update")
		}
	case *group != "" && !*all && len(cli.pos) == 0:
		// Its members by name, each asked of the hub in turn: one that is not
		// confirmed is refused there and counted as not updated.
		if machines, err = cli.ops.targets(fleetSelection{Group: *group}); err != nil {
			return err
		}
		if len(machines) == 0 {
			return fmt.Errorf("group %s has no machine to update", fleetQuote(*group))
		}
	case !*all && *group == "" && len(cli.pos) == 1:
		m, err := cli.ops.machine(cli.pos[0])
		if err != nil {
			return err
		}
		machines = []fleet.Machine{m}
	default:
		return errors.New("usage: tenant fleet update <name> | --all | --group <group> [--version vX.Y.Z | --build ARCHIVE] [--allow-older] [--arch amd64|arm64] [--hub ADDR]")
	}
	o := fleetUpdateOpts{version: *ver, allowOlder: *older, arch: *arch}
	if *build != "" {
		// The running Tenant reads the archive itself, from where it runs: it
		// is told the whole path. What is wrong with it that can be seen from
		// here is said before anything is asked.
		abs, err := filepath.Abs(*build)
		if err != nil {
			return err
		}
		switch _, _, _, named := selfupdate.ParseAssetName(filepath.Base(abs)); {
		case *ver != "":
			return errors.New("a build is sent as it is: --build and --version do not go together")
		case !named:
			return fmt.Errorf("%s is not a build's archive by its name, which says what it is: %s", fleetQuote(filepath.Base(abs)), buildNamed)
		}
		if fi, err := os.Stat(abs); err != nil || !fi.Mode().IsRegular() {
			return fmt.Errorf("there is no build at %s", abs)
		}
		o.build = abs
	}
	token, _ := dashboardClientToken(cli.c.cfgDir, cli.c.lc, true)
	h := fleetHubClient{base: attachBaseURL(*hub, cli.c.lc), token: token, http: &http.Client{Timeout: 30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	return h.update(context.Background(), os.Stdout, machines, o)
}

// fleetHubClient is the running Tenant's dashboard, as a command asks it.
type fleetHubClient struct {
	base, token string
	http        *http.Client
}

// update updates each machine in turn and prints what happens. It fails when
// any machine was not updated.
func (h fleetHubClient) update(ctx context.Context, out io.Writer, machines []fleet.Machine, o fleetUpdateOpts) error {
	failed := 0
	for _, m := range machines {
		ok, err := h.updateOne(ctx, out, m, o)
		switch {
		case err != nil:
			return fmt.Errorf("%s: %w", fleetName(m.Name), err)
		case !ok:
			failed++
		}
	}
	switch {
	case failed == 0:
		return nil
	case len(machines) == 1:
		return exitError{code: 1}
	}
	return exitError{1, fmt.Sprintf("%d of %d machines were not updated", failed, len(machines))}
}

// updateOne starts one machine's update on the hub and follows it to its
// end. ok is whether the machine runs the new version (or ran it already);
// err is that the hub could not be asked at all.
func (h fleetHubClient) updateOne(ctx context.Context, out io.Writer, m fleet.Machine, o fleetUpdateOpts) (ok bool, err error) {
	name := fleetName(m.Name)
	form := url.Values{"machine": {m.ID}, "version": {o.version}, "arch": {o.arch}, "build": {o.build}, "confirm": {"yes"}}
	if o.allowOlder {
		form.Set("allow_older", "yes")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.base+"/fleet/update", strings.NewReader(form.Encode()))
	if err != nil {
		return false, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Authorization", "Bearer "+h.token)
	resp, err := h.http.Do(req)
	if err != nil {
		return false, fmt.Errorf("no running Tenant answers at %s, and only the Tenant that holds the fleet (tenant serve) can update a machine: nothing was sent (%v)", h.base, err)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		return false, fmt.Errorf("the running Tenant at %s answered %s: nothing was sent", h.base, resp.Status)
	}
	if loc, err := url.Parse(resp.Header.Get("Location")); err == nil && loc.Query().Get("err") != "" {
		fmt.Fprintf(out, "%s: refused: %s\n", name, loc.Query().Get("err"))
		return false, nil
	}
	said := 0
	for {
		u, err := h.progress(ctx, m.ID)
		if err != nil {
			return false, err
		}
		if u == nil {
			return false, errors.New("the running Tenant took the update and then lost it")
		}
		for ; said < len(u.Lines); said++ {
			fmt.Fprintf(out, "%s: %s\n", name, u.Lines[said])
		}
		if !u.Running {
			if u.Stage != fleetUpdDone {
				fmt.Fprintf(out, "%s: %s\n", name, strings.ReplaceAll(u.Stage, "_", " "))
			}
			return u.Stage == fleetUpdDone, nil
		}
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(fleetUpdatePoll):
		}
	}
}

// hubUpdate is a machine's update as GET /api/fleet shows it.
type hubUpdate struct {
	Stage   string   `json:"stage"`
	Running bool     `json:"running"`
	Lines   []string `json:"lines"`
}

func (h fleetHubClient) progress(ctx context.Context, id string) (*hubUpdate, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, h.base+"/api/fleet", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+h.token)
	resp, err := h.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("the running Tenant stopped answering (%v); the update may go on there: tenant fleet show", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the running Tenant answered %s", resp.Status)
	}
	var body struct {
		Machines []struct {
			ID     string     `json:"id"`
			Update *hubUpdate `json:"update"`
		} `json:"machines"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&body); err != nil {
		return nil, err
	}
	for _, m := range body.Machines {
		if m.ID == id {
			return m.Update, nil
		}
	}
	return nil, nil
}
