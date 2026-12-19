package main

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
	fleetReleaseAPI = ""
	fleetUpdateWait = fleet.UpdateHold
	fleetUpdatePoll = 500 * time.Millisecond
	fleetPieceWait  = 30 * time.Second
)

const (
	fleetUpdFetching   = "fetching"
	fleetUpdSending    = "sending"
	fleetUpdApplying   = "applying"
	fleetUpdDone       = "done"
	fleetUpdRolledBack = "rolled_back"
	fleetUpdFailed     = "failed"
	fleetUpdRefused    = "refused"
)

const (
	updErrNoSource   = 10
	updErrLookup     = 11
	updErrFetch      = 12
	updErrArch       = 13
	updErrOlder      = 14
	updErrBuild      = 15
	updErrOffline    = 20
	updErrRefused    = 21
	updErrTransfer   = 22
	updErrRolledBack = 30
	updErrNoWord     = 31
	updErrVersion    = 32
	updErrStopped    = 33
)

const (
	updStepDownloading = "downloading"
	updStepConnecting  = "connecting"
	updStepFinalizing  = "finalizing"
)

type fleetUpdateOpts struct {
	version    string
	allowOlder bool
	build      string
}

func fleetOwnTag() string {
	if devBuild() || !releaseShape.MatchString(version.Version) {
		return ""
	}
	return "v" + version.Version
}

func (o fleetUpdateOpts) aimed() fleetUpdateOpts {
	if o.version == "" && o.build == "" {
		o.version = fleetOwnTag()
	}
	return o
}

const buildNamed = "tenant_<version>_<system>_<processor>.tar.gz, or .zip for Windows, as `go run ./scripts/devbuild` writes it"

var versionArg = regexp.MustCompile(`^v?[0-9]{1,9}(\.[0-9]{1,9}){1,3}(-[0-9A-Za-z.]{1,32})?$`)

type fleetUpdateState struct {
	Machine    string    `json:"machine"`
	From       string    `json:"from,omitempty"`
	To         string    `json:"to,omitempty"`
	Stage      string    `json:"stage"`
	Lines      []string  `json:"lines,omitempty"`
	Started    time.Time `json:"started"`
	Finished   time.Time `json:"finished,omitzero"`
	Unheard    bool      `json:"unheard,omitempty"`
	Cut        bool      `json:"cut,omitempty"`
	Earlier    time.Time `json:"earlier_word,omitzero"`
	Code       int       `json:"code,omitempty"`
	step       string
	sent, size int64
}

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

func wordOn(to string, earlier time.Time, r *fleet.UpdateReport) bool {
	return r != nil && r.To == to && (earlier.IsZero() || r.At.After(earlier))
}

func (u *fleetUpdates) aim(s *fleetUpdateState, st fleet.MachineStatus, to string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	s.To = to
	if st.Update != nil && st.Update.To == to {
		s.Earlier = st.Update.At
	}
}

func (s fleetUpdateState) Over() bool { return !s.Finished.IsZero() }

type fleetUpdates struct {
	dataDir string
	fetch   sync.Mutex
	fetched map[string]string

	mu      sync.Mutex
	runs    map[string]*fleetUpdateState
	rollout *fleetRolloutState
	unsaved bool
}

const (
	fleetSavedName = "fleet-updates.json"
	fleetSavedMax  = 8 << 20
	fleetUpdLines  = 32
)

type fleetSaved struct {
	Saved    time.Time                    `json:"saved"`
	Machines map[string]*fleetUpdateState `json:"machines,omitempty"`
	Rollout  *fleetRolloutState           `json:"rollout,omitempty"`
}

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

func (u *fleetUpdates) keepRollout(st fleetRolloutState) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.rollout = &st
	u.save()
}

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
	var cut []*fleetUpdateState
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.rollout == nil {
		u.rollout = doc.Rollout
	}
	for id, s := range doc.Machines {
		if s == nil {
			continue
		}
		if cur := u.runs[id]; cur != nil && (!cur.Over() || !s.Started.After(cur.Started)) {
			continue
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

func (u *fleetUpdates) silent(s *fleetUpdateState, line string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	s.Unheard, s.Code = true, updErrNoWord
	u.said(s, fleetUpdFailed, line)
}

func (u *fleetUpdates) heard(mgr *fleet.Manager, machine string) {
	u.mu.Lock()
	s := u.runs[machine]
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
		return
	case st.Reported.Version == to:
		stage, line = fleetUpdDone, "back on the new version "+to
	default:
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.runs[machine] != s || !s.Unheard && !s.Cut {
		return
	}
	s.Unheard, s.Cut, s.Finished, s.Code = false, false, time.Now(), 0
	if stage == fleetUpdRolledBack {
		s.Code = updErrRolledBack
	}
	u.said(s, stage, "the machine linked again: "+line)
}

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

func (u *fleetUpdates) end(s *fleetUpdateState, stage string, code int, line string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	s.Code = code
	u.said(s, stage, line)
}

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

func (u *fleetUpdates) said(s *fleetUpdateState, stage, line string) {
	if stage != "" {
		s.Stage = stage
	}
	if line != "" && len(s.Lines) < fleetUpdLines {
		s.Lines = append(s.Lines, line)
	}
	if line != "" {
		step := fleet.UpdateStep
		switch s.Stage {
		case fleetUpdRolledBack, fleetUpdFailed, fleetUpdRefused:
			step = fleet.UpdateNotDone
		}
		step.Log(context.Background(), "name", fleetNames([]string{s.Machine})[0], "machine", s.Machine, "stage", s.Stage, "line", line, "from", s.From, "to", s.To)
	}
	switch s.Stage {
	case fleetUpdDone, fleetUpdRolledBack, fleetUpdFailed, fleetUpdRefused:
		if s.Finished.IsZero() {
			s.Finished = time.Now()
		}
	}
	if u.runs[s.Machine] == s {
		u.save()
	}
}

func (u *fleetUpdates) Start(mgr *fleet.Manager, machine string, o fleetUpdateOpts) error {
	o = o.aimed()
	if o.version != "" && !versionArg.MatchString(o.version) {
		return fmt.Errorf("%s is not a version (vX.Y.Z)", fleetQuote(o.version))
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
		fail(fleetUpdRefused, updErrArch, "the machine does not say which processor it has, so no archive can be chosen for it: update it on the machine itself (`tenant update`)")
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
	checksums, signature, err := releaseMaterial(filepath.Dir(archive))
	if err != nil {
		fail(fleetUpdFailed, updErrFetch, err.Error()+". Nothing was sent")
		return
	}
	u.send(ctx, mgr, st, s, archive, fleet.Update{Version: newV, SHA256: sum, Size: size,
		Asset: filepath.Base(archive), Checksums: checksums, Signature: signature}, "")
}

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
		u.say(s, fleetUpdApplying, fmt.Sprintf("sent %s%s; %s with the last piece, so the machine may be applying it", fleetMB(size), resumed, lostAnswer(err)))
	case errors.Is(err, fleet.ErrOffline), errors.Is(err, fleet.ErrOutcomeUnknown):
		stoppedTransfer(fail, err, sent, size)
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

func (u *fleetUpdates) fetchFor(ctx context.Context, client *http.Client, repo, gh string, rel selfupdate.Release, goos, arch string) (archive, sum, said string, err error) {
	u.fetch.Lock()
	defer u.fetch.Unlock()
	dir := filepath.Join(u.dataDir, "fleet-updates", rel.Tag, goos+"_"+arch)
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
	archive, said, _, err = fetchRelease(ctx, client, gh, rel, goos, arch, dir)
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

func releaseMaterial(dir string) (checksums, signature []byte, err error) {
	if checksums, err = readReleaseFile(dir, "checksums.txt", fleet.MaxReleaseChecksums, true); err != nil {
		return nil, nil, err
	}
	signature, err = readReleaseFile(dir, selfupdate.SignatureAsset, fleet.MaxReleaseSignature, false)
	return checksums, signature, err
}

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

func ruleWords(rule, verified string) string {
	switch rule {
	case string(fleet.UpdatesRelease):
		switch verified {
		case fleet.VerifiedProjectKey:
			return "the machine verified the release's signature itself, with the project key its own Tenant carries, and takes the archive only if it hashes to what that release lists"
		case fleet.VerifiedPublished:
			return "the machine can check no signature (its Tenant carries no project key), so it fetched the release's checksums itself from the repository its own Tenant was built from, and takes the archive only if it hashes to what they list"
		}
		return "the machine verified the release itself, against the release its own Tenant was built from, and takes the archive only if it hashes to what that release lists"
	case string(fleet.UpdatesMaster):
		return "the machine is set to trust this master's hash (`updates master` on the machine): it checks the archive against the SHA-256 sent with it, not against a signature"
	}
	return "the machine did not say which rule it applied to the update"
}

func sendUpdate(ctx context.Context, mgr *fleet.Manager, id, path string, u fleet.Update, progress func(got int64)) (sent, from int64, opening fleet.UpdateAck, err error) {
	sent, err = sendPieces(ctx, mgr, id, path, u, &from, &opening, progress)
	return
}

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
	ack, err := piece(u)
	if err != nil {
		return 0, updateRefused(err)
	}
	*opening = ack
	u.Asset, u.Checksums, u.Signature = "", nil, nil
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

func lostAnswer(err error) string {
	if errors.Is(err, fleet.ErrAnswerUnread) {
		return "this Tenant could not read fleet.json when the machine answered"
	}
	return "the link dropped"
}

func stoppedTransfer(fail func(stage string, code int, line string), err error, sent, size int64) {
	code, how := updErrOffline, "the machine went offline during the transfer"
	if errors.Is(err, fleet.ErrAnswerUnread) {
		code, how = updErrTransfer, "this Tenant could not read fleet.json when the machine answered"
	}
	fail(fleetUpdFailed, code, fmt.Sprintf("%s, after %s of %s. Nothing changed there: a machine applies an update only once all of it has arrived and checked", how, fleetMB(sent), fleetMB(size)))
}

func updateRefused(err error) error {
	switch {
	case errors.Is(err, fleet.ErrOffline), errors.Is(err, fleet.ErrOutcomeUnknown):
		return err
	case errors.Is(err, context.DeadlineExceeded):
		return errors.New("the machine stopped answering during the transfer: stopped. Nothing changed there unless all of the archive had arrived")
	}
	return machineRefused{errors.New("the machine refused the update: " + fleetSaid(err.Error()))}
}

type machineRefused struct{ error }

func fleetMB(n int64) string { return fmt.Sprintf("%.1f MB", float64(n)/(1<<20)) }

func fleetUpdateCmd(args []string) error {
	fs := flag.NewFlagSet("fleet update", flag.ContinueOnError)
	all := fs.Bool("all", false, "every confirmed machine, one after the other")
	group := fs.String("group", "", "every member of this group, one after the other")
	ver := fs.String("version", "", "install this release (vX.Y.Z) instead of the one this Tenant runs")
	older := fs.Bool("allow-older", false, "send a version older than the machine runs")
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
		return errors.New("usage: tenant fleet update <name> | --all | --group <group> [--version vX.Y.Z | --build ARCHIVE] [--allow-older] [--hub ADDR]")
	}
	o := fleetUpdateOpts{version: *ver, allowOlder: *older}
	if *build != "" {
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

type fleetHubClient struct {
	base, token string
	http        *http.Client
}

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

func (h fleetHubClient) updateOne(ctx context.Context, out io.Writer, m fleet.Machine, o fleetUpdateOpts) (ok bool, err error) {
	name := fleetName(m.Name)
	form := url.Values{"machine": {m.ID}, "version": {o.version}, "build": {o.build}, "confirm": {"yes"}}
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
