package fleet

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"tenant/internal/fleet/shadow"
	"tenant/internal/secrets"
)

func TestOpenWithoutAFleetLeavesNothingBehind(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "config")
	s := Open(dir)
	if err := s.Err(); err != nil {
		t.Fatal(err)
	}
	if list, err := s.Machines(); err != nil || len(list) != 0 {
		t.Errorf("Machines = %v, %v", list, err)
	}
	if _, err := s.Machine("m0000000000000000"); !errors.Is(err, ErrUnknown) {
		t.Errorf("Machine = %v", err)
	}
	if err := s.Check("m0000000000000000"); !errors.Is(err, ErrUnknown) {
		t.Errorf("Check = %v", err)
	}
	s.states(true)
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("looking at a fleet that does not exist created %s", dir)
	}
}

func TestStoreKeepsNoToken(t *testing.T) {
	m := newMaster(t)
	m.add(t, "box", StateConfirmed)
	code := must(m.store.CreateEnrollment(m.id.Fingerprint, "next", 0, ""))(t)
	b := must(os.ReadFile(StorePath(m.dir)))(t)
	var raw map[string]any
	if err := json.Unmarshal(b, &raw); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(bytes.ToLower(b), []byte("token")) {
		t.Errorf("fleet.json has a token field:\n%s", b)
	}
	if seed := must(parseEnrollCode(code))(t).Seed; bytes.Contains(b, []byte(seed)) {
		t.Error("fleet.json holds the seed of an enrollment code")
	}
	if report := secrets.Probe(StorePath(m.dir)); !report.Protected {
		t.Errorf("fleet.json is not owner-only: %+v", report)
	}
}

func TestMachineLifecycle(t *testing.T) {
	m := newMaster(t)
	s := m.store
	box, boxID := m.add(t, "box", StatePending)
	if box.State != StatePending || box.Fingerprint != boxID.Fingerprint || box.Reported != linuxBox || box.EnrolledAt.IsZero() || !validID(box.ID) {
		t.Fatalf("enrolled machine = %+v", box)
	}

	if err := s.Pause(box.ID); err == nil {
		t.Error("paused a pending machine")
	}
	if err := s.Resume(box.ID); err == nil {
		t.Error("resumed a pending machine, which would confirm it without its code")
	}
	if err := s.Remove(box.ID); err == nil {
		t.Error("removed a machine that is not revoked")
	}
	if got := must(s.Machine(box.ID))(t); got.State != StatePending {
		t.Fatalf("state = %s after refused changes", got.State)
	}

	right := ConfirmCode(m.id.Fingerprint, boxID.Fingerprint)
	if _, err := s.Confirm(m.id.Fingerprint, box.ID, right); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Confirm(m.id.Fingerprint, box.ID, right); err == nil {
		t.Error("confirmed a machine twice")
	}
	if err := s.Check(box.ID); err != nil {
		t.Errorf("Check of a confirmed machine = %v", err)
	}

	if err := s.Pause(box.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Pause(box.ID); err != nil {
		t.Errorf("pausing twice = %v", err)
	}
	if err := s.Check(box.ID); !errors.Is(err, ErrPaused) {
		t.Errorf("Check of a paused machine = %v", err)
	}
	if err := s.Resume(box.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Check(box.ID); err != nil {
		t.Errorf("Check after resume = %v", err)
	}

	next := Reported{OS: "linux", User: "root", Version: "1.2.4", Sandbox: "host", Ceiling: "no-exec"}
	if err := s.SetReported(box.ID, next); err != nil {
		t.Fatal(err)
	}
	if got := must(s.Machine(box.ID))(t); got.Reported != next {
		t.Errorf("Reported = %+v", got.Reported)
	}
	for _, bad := range []Reported{
		{OS: "plan9", Ceiling: "full"},
		{OS: "linux", Ceiling: "everything"},
		{OS: "linux", Ceiling: "full", User: "root\x1b[2J"},
		{OS: "linux", Ceiling: "full", User: "a\u202eb"},
		{OS: "linux", Ceiling: "full", Version: strings.Repeat("9", maxReportedLen+1)},
		{OS: "linux", Ceiling: "full", Sandbox: "\xff"},
	} {
		if err := s.SetReported(box.ID, bad); err == nil {
			t.Errorf("SetReported(%+v) accepted", bad)
		}
	}

	if err := s.Revoke(box.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Revoke(box.ID); err != nil {
		t.Errorf("revoking twice = %v", err)
	}
	got := must(s.Machine(box.ID))(t)
	if got.State != StateRevoked || got.RevokedAt.IsZero() {
		t.Errorf("revoked machine = %+v", got)
	}
	if err := s.Check(box.ID); !errors.Is(err, ErrRevoked) {
		t.Errorf("Check of a revoked machine = %v", err)
	}
	for name, err := range map[string]error{
		"Resume":      s.Resume(box.ID),
		"Pause":       s.Pause(box.ID),
		"Rename":      s.Rename(box.ID, "again"),
		"SetReported": s.SetReported(box.ID, linuxBox),
	} {
		if err == nil {
			t.Errorf("%s worked on a revoked machine", name)
		}
	}
	if _, err := s.Confirm(m.id.Fingerprint, box.ID, right); err == nil {
		t.Error("confirmed a revoked machine")
	}
	if got := must(s.Machine(box.ID))(t); got.State != StateRevoked {
		t.Fatalf("state = %s", got.State)
	}

	if err := s.Remove(box.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Machine(box.ID); !errors.Is(err, ErrUnknown) {
		t.Errorf("a removed machine: %v", err)
	}
	for name, err := range map[string]error{"Revoke": s.Revoke(box.ID), "Remove": s.Remove(box.ID), "Pause": s.Pause(box.ID), "Rename": s.Rename(box.ID, "x")} {
		if !errors.Is(err, ErrUnknown) {
			t.Errorf("%s of an unknown machine = %v", name, err)
		}
	}
}

func TestNames(t *testing.T) {
	for _, good := range []string{"a", "box", "DISPATCH-01", "a.b_c-d", "9lives", strings.Repeat("a", maxNameLen)} {
		if !validName(good) {
			t.Errorf("validName(%q) = false", good)
		}
	}
	for _, bad := range []string{"", "-a", ".a", "_a", "a b", "a/b", `a\b`, "a\n", "é", "..", strings.Repeat("a", maxNameLen+1),
		"m0123456789abcdef"} {
		if validName(bad) {
			t.Errorf("validName(%q) = true", bad)
		}
	}

	if !validName("m0123456789abcdeg") || validID("m0123456789abcdeg") || validID("n0123456789abcdef") || !validID("m0123456789abcdef") {
		t.Error("validID does not accept exactly m and sixteen lowercase hex digits")
	}

	m := newMaster(t)
	s := m.store
	one, _ := m.add(t, "one", StateConfirmed)
	two, _ := m.add(t, "two", StatePending)
	if err := s.Rename(one.ID, "Two"); err == nil {
		t.Error("renamed a machine to another's name, differing only in case")
	}
	if err := s.Rename(one.ID, "not a name"); err == nil {
		t.Error("an invalid name was accepted")
	}
	if err := s.Rename(one.ID, "ONE"); err != nil {
		t.Errorf("changing only the case of a name: %v", err)
	}
	if err := s.Rename(one.ID, "first"); err != nil {
		t.Fatal(err)
	}
	if got := must(s.ByName("FIRST"))(t); got.ID != one.ID {
		t.Errorf("ByName found %s, want %s: the id does not change with the name", got.ID, one.ID)
	}
	if _, err := s.ByName("one"); !errors.Is(err, ErrUnknown) {
		t.Errorf("the old name still resolves: %v", err)
	}

	must(s.CreateEnrollment(m.id.Fingerprint, "three", 0, ""))(t)
	if err := s.Rename(one.ID, "three"); err == nil {
		t.Error("renamed a machine to a name an enrollment code holds")
	}
	if _, err := s.CreateEnrollment(m.id.Fingerprint, "two", 0, ""); err == nil {
		t.Error("made a code for a name a pending machine has")
	}

	if err := s.Revoke(two.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ByName("two"); !errors.Is(err, ErrUnknown) {
		t.Errorf("a revoked machine still answers to its name: %v", err)
	}
	if err := s.Rename(one.ID, "two"); err != nil {
		t.Errorf("a revoked machine's name could not be reused: %v", err)
	}
	list := must(s.Machines())(t)
	if len(list) != 2 {
		t.Errorf("Machines lists %d, want both the live and the revoked one", len(list))
	}
}

func TestAddresses(t *testing.T) {
	for _, good := range []string{"10.0.0.1:7443", "master.lan:7443", "[::1]:7443", "[fe80::1%eth0]:1", "a_b:65535"} {
		if !validAddress(good) {
			t.Errorf("validAddress(%q) = false", good)
		}
	}
	for _, bad := range []string{"", "host", "host:", ":7443", "host:0", "host:65536", "host:+80", "host:80 ", "host:999999",
		"http://host:80", "user@host:80", "host/path:80", "ho st:80", "host:80/x", strings.Repeat("a", maxAddressLen) + ":80"} {
		if validAddress(bad) {
			t.Errorf("validAddress(%q) = true", bad)
		}
	}
	m := newMaster(t)
	want := []string{"10.0.0.1:7443", "master.lan:7443"}
	if err := m.store.SetAddresses(want); err != nil {
		t.Fatal(err)
	}
	got := must(m.store.Addresses())(t)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("Addresses = %v", got)
	}
	got[0] = "changed"
	if again := must(m.store.Addresses())(t); again[0] != want[0] {
		t.Error("the caller's copy of the addresses is the store's own")
	}
	if err := m.store.SetAddresses([]string{"no port"}); err == nil {
		t.Error("an address without a port was accepted")
	}
	if err := m.store.SetAddresses(make([]string, maxAddresses+1)); err == nil {
		t.Error("too many addresses were accepted")
	}
}

func TestUnreadableStoreFailsClosed(t *testing.T) {
	m := newMaster(t)
	box, boxID := m.add(t, "box", StateConfirmed)
	path := StorePath(m.dir)
	good := must(os.ReadFile(path))(t)
	link := must(MasterLinkTLS(m.id, m.store))(t)
	client := must(ChildTLS(boxID, m.id.Fingerprint))(t)

	twoPins := strings.Replace(string(good), `"machines": {`, `"machines": {
    "m00000000000000aa": {"name": "twin", "fingerprint": "`+boxID.Fingerprint+`", "state": "confirmed", "reported": {"os": "linux", "ceiling": "full"}, "enrolled_at": "2026-01-01T00:00:00Z"},`, 1)
	if twoPins == string(good) {
		t.Fatal("the test did not change the file")
	}
	for name, bad := range map[string]string{
		"empty":                "",
		"zeros":                strings.Repeat("\x00", 512),
		"garbage":              "not json at all",
		"half written":         string(good[:len(good)/2]),
		"two values":           string(good) + string(good),
		"newer version":        strings.Replace(string(good), `"version": 1`, `"version": 2`, 1),
		"unknown key":          strings.Replace(string(good), `"version": 1`, `"version": 1, "token": "x"`, 1),
		"unknown state":        strings.Replace(string(good), `"state": "confirmed"`, `"state": "trusted"`, 1),
		"bad fingerprint":      strings.Replace(string(good), boxID.Fingerprint, strings.ToUpper(boxID.Fingerprint), 1),
		"one pin two machines": twoPins,
		"a machine id twice": strings.Replace(string(good), `"machines": {`, `"machines": {
    "`+box.ID+`": {"name": "other", "fingerprint": "`+strings.Repeat("ab", 48)+`", "state": "revoked", "reported": {"os": "linux", "ceiling": "full"}, "enrolled_at": "2026-01-01T00:00:00Z"},`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			writeRaw(t, path, []byte(bad))
			defer func() {
				writeRaw(t, path, good)
				if err := m.store.Check(box.ID); err != nil {
					t.Errorf("the store did not recover once the file was readable: %v", err)
				}
			}()

			if err := m.store.Err(); !errors.Is(err, ErrUnreadable) {
				t.Fatalf("Err = %v, want ErrUnreadable", err)
			}
			if _, err := m.store.Machines(); !errors.Is(err, ErrUnreadable) {
				t.Errorf("Machines = %v", err)
			}
			if _, err := m.store.Machine(box.ID); !errors.Is(err, ErrUnreadable) {
				t.Errorf("Machine = %v", err)
			}
			if _, err := m.store.ByName("box"); !errors.Is(err, ErrUnreadable) {
				t.Errorf("ByName = %v", err)
			}
			if err := m.store.Check(box.ID); !errors.Is(err, ErrUnreadable) {
				t.Errorf("Check = %v: a machine was allowed from memory", err)
			}
			if _, err := m.store.Addresses(); !errors.Is(err, ErrUnreadable) {
				t.Errorf("Addresses = %v", err)
			}
			if m.store.EnrollOpen() {
				t.Error("enrollment is open on a fleet that cannot be read")
			}
			if state, serverErr, _ := handshake(t, link, client); state != nil || !errors.Is(serverErr, ErrUnreadable) {
				t.Errorf("handshake: connected %v, err %v", state != nil, serverErr)
			}
			if m.store.states(true) != nil {
				t.Error("the watcher was given states")
			}

			for op, err := range map[string]error{
				"Revoke":        m.store.Revoke(box.ID),
				"Pause":         m.store.Pause(box.ID),
				"SetAddresses":  m.store.SetAddresses([]string{"10.0.0.9:1"}),
				"SetEnrollOpen": m.store.SetEnrollOpen(false),
			} {
				if !errors.Is(err, ErrUnreadable) {
					t.Errorf("%s = %v, want ErrUnreadable", op, err)
				}
			}
			if _, err := m.store.CreateEnrollment(m.id.Fingerprint, "new", 0, ""); !errors.Is(err, ErrUnreadable) {
				t.Errorf("CreateEnrollment = %v", err)
			}
			if _, err := m.store.enroll(strings.Repeat("ab", 48), boxID.Fingerprint, linuxBox); !errors.Is(err, ErrUnreadable) {
				t.Errorf("enroll = %v", err)
			}
			if now := must(os.ReadFile(path))(t); string(now) != bad {
				t.Error("a file that could not be read was written over")
			}
			if err := Open(m.dir).Check(box.ID); !errors.Is(err, ErrUnreadable) {
				t.Errorf("a fresh store: Check = %v", err)
			}
		})
	}
}

func TestStoreRefusesToOutgrowItsLimit(t *testing.T) {
	path := StorePath(t.TempDir())
	if err := os.WriteFile(path, bytes.Repeat([]byte(" "), maxStoreBytes+1), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Open(filepath.Dir(path)).Err(); !errors.Is(err, ErrUnreadable) {
		t.Errorf("Err = %v", err)
	}
	if _, err := parseStore(bytes.Repeat([]byte(" "), maxStoreBytes+1)); err == nil {
		t.Error("parseStore read past its limit")
	}

	m := newMaster(t)
	box, _ := m.add(t, "box", StateConfirmed)
	var d fileData
	if err := json.Unmarshal(must(os.ReadFile(StorePath(m.dir)))(t), &d); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Hour).Unix()
	record := func(i int) *enrollment {
		return &enrollment{Name: fmt.Sprintf("filler-%07d", i), Key: fmt.Sprintf("%096x", i), Expires: later}
	}
	size := func() int { return len(must(json.MarshalIndent(&d, "", "  "))(t)) }
	empty := size()
	d.Enrollments = append(d.Enrollments, record(0))
	each := size() - empty
	for i := 1; i < (maxStoreBytes-empty)/each-2; i++ {
		d.Enrollments = append(d.Enrollments, record(i))
	}
	full := must(json.MarshalIndent(&d, "", "  "))(t)
	writeRaw(t, StorePath(m.dir), full)
	if err := m.store.Err(); err != nil {
		t.Fatalf("a fleet under the limit: %v", err)
	}
	var err error
	for i := 0; i < 8 && err == nil; i++ {
		_, err = m.store.CreateEnrollment(m.id.Fingerprint, fmt.Sprint("one-more-", i), 0, "")
	}
	if err == nil || !strings.Contains(err.Error(), "grow past") {
		t.Fatalf("growing past the limit: %v", err)
	}
	if now := must(os.Stat(StorePath(m.dir)))(t); now.Size() > maxStoreBytes {
		t.Errorf("fleet.json is %d bytes, past the limit", now.Size())
	}
	if err := m.store.Revoke(box.ID); err != nil {
		t.Errorf("a revoke on a full fleet.json: %v", err)
	}
	if err := Open(m.dir).Check(box.ID); !errors.Is(err, ErrRevoked) {
		t.Errorf("Check = %v", err)
	}
}

func TestNoChangeNoWrite(t *testing.T) {
	m := newMaster(t)
	box, _ := m.add(t, "box", StateConfirmed)
	before := must(os.Stat(StorePath(m.dir)))(t)
	for name, err := range map[string]error{
		"SetAddresses":  m.store.SetAddresses([]string{"127.0.0.1:1"}),
		"SetEnrollOpen": m.store.SetEnrollOpen(true),
		"Rename":        m.store.Rename(box.ID, "box"),
		"SetReported":   m.store.SetReported(box.ID, linuxBox),
		"Resume":        m.store.Resume(box.ID),
	} {
		if err != nil {
			t.Errorf("%s to what already is: %v", name, err)
		}
	}
	if after := must(os.Stat(StorePath(m.dir)))(t); !after.ModTime().Equal(before.ModTime()) || after.Size() != before.Size() {
		t.Error("fleet.json was written with nothing to change")
	}
}

func TestAnotherProcessesChangeIsSeen(t *testing.T) {
	m := newMaster(t)
	running := m.store
	running.watchEvery = 10 * time.Millisecond
	cli := Open(m.dir)

	a, aID := m.add(t, "a", StateConfirmed)
	b, _ := m.add(t, "b", StateConfirmed)

	type event struct {
		id    string
		state State
	}
	events := make(chan event, 16)
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		running.Watch(ctx, nil, func(id string, state State) { events <- event{id, state} })
	}()
	next := func(want event) {
		t.Helper()
		select {
		case got := <-events:
			if got != want {
				t.Fatalf("Watch reported %+v, want %+v", got, want)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("Watch never reported %+v", want)
		}
	}
	first := map[event]bool{}
	for range 2 {
		select {
		case got := <-events:
			first[got] = true
		case <-time.After(10 * time.Second):
			t.Fatal("Watch did not report the machines it started with")
		}
	}
	if !first[event{a.ID, StateConfirmed}] || !first[event{b.ID, StateConfirmed}] {
		t.Fatalf("Watch started with %v", first)
	}

	link := must(MasterLinkTLS(m.id, running))(t)
	client := must(ChildTLS(aID, m.id.Fingerprint))(t)
	if state, _, _ := handshake(t, link, client); state == nil {
		t.Fatal("a confirmed machine could not connect")
	}

	if err := cli.Revoke(a.ID); err != nil {
		t.Fatal(err)
	}
	if err := running.Check(a.ID); !errors.Is(err, ErrRevoked) {
		t.Errorf("Check right after another process revoked = %v", err)
	}
	if state, serverErr, _ := handshake(t, link, client); state != nil || !errors.Is(serverErr, ErrRevoked) {
		t.Errorf("handshake right after another process revoked: connected %v, err %v", state != nil, serverErr)
	}
	next(event{a.ID, StateRevoked})

	if err := cli.Pause(b.ID); err != nil {
		t.Fatal(err)
	}
	next(event{b.ID, StatePaused})
	if err := cli.Resume(b.ID); err != nil {
		t.Fatal(err)
	}
	next(event{b.ID, StateConfirmed})

	c, cID := m.add(t, "c", StatePending)
	next(event{c.ID, StatePending})
	must(cli.Confirm(m.id.Fingerprint, c.ID, ConfirmCode(m.id.Fingerprint, cID.Fingerprint)))(t)
	next(event{c.ID, StateConfirmed})

	if err := cli.Remove(a.ID); err != nil {
		t.Fatal(err)
	}
	raw := must(os.ReadFile(StorePath(m.dir)))(t)
	var d fileData
	if err := json.Unmarshal(raw, &d); err != nil {
		t.Fatal(err)
	}
	delete(d.Machines, c.ID)
	writeRaw(t, StorePath(m.dir), must(json.Marshal(d))(t))
	next(event{c.ID, StateRevoked})

	cancel()
	select {
	case <-stopped:
	case <-time.After(10 * time.Second):
		t.Fatal("Watch did not stop with its context")
	}
	select {
	case got := <-events:
		t.Errorf("an event nobody caused: %+v", got)
	default:
	}
}

func TestWatchReportsAHeldMachineWithNoRecord(t *testing.T) {
	m := newMaster(t)
	m.store.watchEvery = 5 * time.Millisecond
	kept, _ := m.add(t, "kept", StateConfirmed)
	gone, _ := m.add(t, "gone", StateConfirmed)
	const ghost = "m00000000000000ff"

	type event struct {
		id    string
		state State
	}
	var (
		mu      sync.Mutex
		holding []string
		asked   int
	)
	hold := func(ids ...string) {
		mu.Lock()
		holding = ids
		mu.Unlock()
	}
	events := make(chan event, 16)
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		m.store.Watch(ctx, func() []string {
			mu.Lock()
			defer mu.Unlock()
			asked++
			return holding
		}, func(id string, state State) { events <- event{id, state} })
	}()
	t.Cleanup(func() {
		cancel()
		<-stopped
	})
	read := func() {
		t.Helper()
		mu.Lock()
		from := asked
		mu.Unlock()
		for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(time.Millisecond) {
			mu.Lock()
			n := asked - from
			mu.Unlock()
			if n >= 3 {
				return
			}
			if time.Now().After(deadline) {
				t.Fatal("Watch stopped reading fleet.json")
			}
		}
	}
	reported := func() []event {
		t.Helper()
		read()
		var got []event
		for len(events) > 0 {
			got = append(got, <-events)
		}
		return got
	}
	same := func(got []event, want ...event) bool {
		seen := map[event]int{}
		for _, e := range got {
			seen[e]++
		}
		for _, e := range want {
			seen[e]--
		}
		for _, n := range seen {
			if n != 0 {
				return false
			}
		}
		return true
	}
	if got := reported(); !same(got, event{kept.ID, StateConfirmed}, event{gone.ID, StateConfirmed}) {
		t.Fatalf("Watch started with %v", got)
	}

	hold(ghost, kept.ID)
	if got := reported(); !same(got, event{ghost, StateRevoked}) {
		t.Fatalf("a held machine with no record: Watch reported %v", got)
	}
	if got := reported(); len(got) != 0 {
		t.Fatalf("the same machine, still held: Watch reported %v", got)
	}
	hold()
	if got := reported(); len(got) != 0 {
		t.Fatalf("nothing held: Watch reported %v", got)
	}
	hold(ghost)
	if got := reported(); !same(got, event{ghost, StateRevoked}) {
		t.Fatalf("held again: Watch reported %v", got)
	}

	hold(gone.ID, kept.ID)
	raw := must(os.ReadFile(StorePath(m.dir)))(t)
	var d fileData
	if err := json.Unmarshal(raw, &d); err != nil {
		t.Fatal(err)
	}
	delete(d.Machines, gone.ID)
	writeRaw(t, StorePath(m.dir), must(json.Marshal(d))(t))
	if got := reported(); !same(got, event{gone.ID, StateRevoked}) {
		t.Fatalf("a held machine whose record went: Watch reported %v", got)
	}
	if got := reported(); len(got) != 0 {
		t.Fatalf("the same machine, still held: Watch reported %v", got)
	}
	if err := m.store.Revoke(kept.ID); err != nil {
		t.Fatal(err)
	}
	if got := reported(); !same(got, event{kept.ID, StateRevoked}) {
		t.Fatalf("a held machine that was revoked: Watch reported %v", got)
	}
	if err := m.store.Remove(kept.ID); err != nil {
		t.Fatal(err)
	}
	if got := reported(); len(got) != 0 {
		t.Fatalf("a revoked machine's record removed: Watch reported %v", got)
	}

	quiet, _ := m.add(t, "quiet", StateConfirmed)
	reported()
	hold(quiet.ID)
	if got := reported(); len(got) != 0 {
		t.Fatalf("a held machine that is confirmed: Watch reported %v", got)
	}
	if err := m.store.Pause(quiet.ID); err != nil {
		t.Fatal(err)
	}
	for read := 1; read <= 2; read++ {
		got := reported()
		if len(got) == 0 || slices.ContainsFunc(got, func(e event) bool { return e != event{quiet.ID, StatePaused} }) {
			t.Fatalf("a held machine that is paused, at read %d: Watch reported %v", read, got)
		}
	}
	hold()
	reported()
	if got := reported(); len(got) != 0 {
		t.Fatalf("a paused machine that is no longer held: Watch reported %v", got)
	}
}

func TestWatchReportsARecordThatWentOnceThoughItsSocketIsNamedLate(t *testing.T) {
	m := newMaster(t)
	m.store.watchEvery = 5 * time.Millisecond
	gone, _ := m.add(t, "gone", StateConfirmed)
	var d fileData
	if err := json.Unmarshal(must(os.ReadFile(StorePath(m.dir)))(t), &d); err != nil {
		t.Fatal(err)
	}
	delete(d.Machines, gone.ID)
	without := must(json.Marshal(d))(t)

	var asked atomic.Int32
	revoked, wrote := make(chan struct{}, 8), make(chan error, 1)
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		m.store.Watch(ctx, func() []string {
			switch n := asked.Add(1); {
			case n < 3:
				return nil
			case n == 3:
				wrote <- os.WriteFile(StorePath(m.dir), without, 0o600)
				return nil
			}
			return []string{gone.ID}
		}, func(id string, state State) {
			if id == gone.ID && state == StateRevoked {
				revoked <- struct{}{}
			}
		})
	}()
	t.Cleanup(func() {
		cancel()
		<-stopped
	})
	if err := soon(t, wrote, "Watch to ask a third time"); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Second); asked.Load() < 8; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("Watch stopped reading fleet.json")
		}
	}
	if n := len(revoked); n != 1 {
		t.Errorf("a machine whose record went was reported revoked %d times, want once", n)
	}
}

func TestWatchNamesTheHeldMachinesBeforeItReads(t *testing.T) {
	m := newMaster(t)
	m.store.watchEvery = time.Hour
	before := must(os.ReadFile(StorePath(m.dir)))(t)
	late, _ := m.add(t, "late", StateConfirmed)
	with := must(os.ReadFile(StorePath(m.dir)))(t)
	writeRaw(t, StorePath(m.dir), before)

	type event struct {
		id    string
		state State
	}
	events, wrote := make(chan event, 4), make(chan error, 1)
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		var once sync.Once
		m.store.Watch(ctx, func() []string {
			once.Do(func() { wrote <- os.WriteFile(StorePath(m.dir), with, 0o600) })
			return []string{late.ID}
		}, func(id string, state State) { events <- event{id, state} })
	}()
	t.Cleanup(func() {
		cancel()
		<-stopped
	})
	if err := soon(t, wrote, "Watch to ask what is held"); err != nil {
		t.Fatal(err)
	}
	if got := soon(t, events, "Watch's report"); got != (event{late.ID, StateConfirmed}) {
		t.Errorf("a machine that was enrolled and linked as Watch looked: reported %+v, want it confirmed", got)
	}
}

func TestAStoreFileThatGoesMissingIsUnreadable(t *testing.T) {
	m := newMaster(t)
	a, _ := m.add(t, "a", StateConfirmed)
	path := StorePath(m.dir)
	if err := os.Rename(path, path+".away"); err != nil {
		t.Fatal(err)
	}
	if err := m.store.Check(a.ID); !errors.Is(err, ErrUnreadable) {
		t.Errorf("Check with fleet.json gone = %v, want ErrUnreadable", err)
	}
	if err := m.store.Err(); !errors.Is(err, ErrUnreadable) {
		t.Errorf("Err with fleet.json gone = %v", err)
	}
	if now := m.store.states(true); now != nil {
		t.Errorf("the watch would be told %v", now)
	}
	if err := m.store.SetAddresses([]string{"10.0.0.1:1"}); !errors.Is(err, ErrUnreadable) {
		t.Errorf("SetAddresses with fleet.json gone = %v", err)
	}
	if fileExists(path) {
		t.Fatal("a new fleet.json was written where the fleet's own had been")
	}
	if list, err := Open(m.dir).Machines(); err != nil || len(list) != 0 {
		t.Errorf("a store opened with no fleet.json: %v, %v", list, err)
	}
	if err := os.Rename(path+".away", path); err != nil {
		t.Fatal(err)
	}
	if err := m.store.Check(a.ID); err != nil {
		t.Errorf("Check with fleet.json back = %v", err)
	}
	if err := m.store.SetAddresses([]string{"10.0.0.1:1"}); err != nil {
		t.Errorf("SetAddresses with fleet.json back = %v", err)
	}
}

func TestAGoneStoreFileDoesNotStallTheStore(t *testing.T) {
	m := newMaster(t)
	a, _ := m.add(t, "a", StateConfirmed)
	path := StorePath(m.dir)
	if err := os.Rename(path, path+".away"); err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	var worst atomic.Int64
	timed := func(call func()) {
		for {
			select {
			case <-stop:
				return
			default:
			}
			start := time.Now()
			call()
			for took := int64(time.Since(start)); ; {
				if old := worst.Load(); took <= old || worst.CompareAndSwap(old, took) {
					break
				}
			}
		}
	}
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() { timed(func() { _ = m.store.Check(a.ID) }) })
	}
	wg.Go(func() { timed(func() { _ = m.store.SetAddresses([]string{"10.0.0.1:1"}) }) })
	time.Sleep(500 * time.Millisecond)
	close(stop)
	wg.Wait()
	if took := time.Duration(worst.Load()); took > 3*time.Second {
		t.Errorf("a call on the store took %v", took)
	}
}

func TestAStoreForgetsAFileThatIsMeantToBeGone(t *testing.T) {
	m := newMaster(t)
	m.add(t, "a", StateConfirmed)
	if err := os.Remove(StorePath(m.dir)); err != nil {
		t.Fatal(err)
	}
	if err := m.store.Err(); !errors.Is(err, ErrUnreadable) {
		t.Fatalf("Err with fleet.json gone = %v", err)
	}
	m.store.Forget()
	if list, err := m.store.Machines(); err != nil || len(list) != 0 {
		t.Errorf("after Forget: %v, %v, want an empty fleet", list, err)
	}
	if err := m.store.SetAddresses([]string{"10.0.0.1:1"}); err != nil {
		t.Errorf("SetAddresses after Forget = %v", err)
	}
	if err := os.Remove(StorePath(m.dir)); err != nil {
		t.Fatal(err)
	}
	if err := m.store.Err(); !errors.Is(err, ErrUnreadable) {
		t.Errorf("Err with the new fleet.json gone = %v", err)
	}
}

func TestADirectoryInPlaceOfTheStore(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(StorePath(dir), 0o700); err != nil {
		t.Fatal(err)
	}
	s := Open(dir)
	if err := s.Err(); !errors.Is(err, ErrUnreadable) {
		t.Errorf("Err = %v", err)
	}
	if err := s.SetAddresses([]string{"10.0.0.1:1"}); !errors.Is(err, ErrUnreadable) {
		t.Errorf("SetAddresses = %v", err)
	}
	if fi := must(os.Stat(StorePath(dir)))(t); !fi.IsDir() {
		t.Error("the directory was replaced")
	}
}

func TestWatchReadSeesAChangeAStatMisses(t *testing.T) {
	m := newMaster(t)
	box, _ := m.add(t, "box", StateConfirmed)
	path := StorePath(m.dir)
	if err := m.store.Check(box.ID); err != nil {
		t.Fatal(err)
	}

	before := must(os.Stat(path))(t)
	raw := must(os.ReadFile(path))(t)
	changed := strings.Replace(string(raw), `"state": "confirmed"`, `"state": "revoked"  `, 1)
	if len(changed) != len(raw) || changed == string(raw) {
		t.Fatal("the rewrite is not the same size")
	}
	if err := os.WriteFile(path, []byte(changed), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, before.ModTime(), before.ModTime()); err != nil {
		t.Fatal(err)
	}
	if state := m.store.states(true)[box.ID]; state != StateRevoked {
		t.Fatalf("the watcher's read gave %q, want revoked", state)
	}
	if err := m.store.Check(box.ID); !errors.Is(err, ErrRevoked) {
		t.Errorf("Check = %v", err)
	}
}

func TestEverySaveMovesTheFileTimeOn(t *testing.T) {
	m := newMaster(t)
	box, _ := m.add(t, "box", StateConfirmed)
	path := StorePath(m.dir)
	last := must(os.Stat(path))(t).ModTime()
	for i := range 50 {
		if err := m.store.Rename(box.ID, []string{"aaa", "bbb"}[i%2]); err != nil {
			t.Fatal(err)
		}
		now := must(os.Stat(path))(t).ModTime()
		if !now.After(last) {
			t.Fatalf("save %d left the file's time at %s, not after %s", i, now, last)
		}
		last = now
	}
	ahead := time.Now().Add(time.Hour).Truncate(time.Second)
	if err := os.Chtimes(path, time.Time{}, ahead); err != nil {
		t.Fatal(err)
	}
	if err := m.store.Rename(box.ID, "ccc"); err != nil {
		t.Fatal(err)
	}
	if now := must(os.Stat(path))(t).ModTime(); !now.After(ahead) {
		t.Errorf("a save with the clock set back dated the file %s, not after %s", now, ahead)
	}
	if got := must(Open(m.dir).Machine(box.ID))(t); got.Name != "ccc" {
		t.Errorf("name = %q", got.Name)
	}
}

func writeRaw(t *testing.T, path string, b []byte) {
	t.Helper()
	prev, statErr := os.Stat(path)
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if statErr == nil && !must(os.Stat(path))(t).ModTime().After(prev.ModTime()) {
		if err := os.Chtimes(path, time.Time{}, prev.ModTime().Add(time.Second)); err != nil {
			t.Fatal(err)
		}
	}
}

func writeRawAside(t *testing.T, path string, b []byte) {
	prev, err := os.Stat(path)
	if err == nil {
		err = os.WriteFile(path, b, 0o600)
	}
	if err == nil {
		err = os.Chtimes(path, time.Time{}, prev.ModTime().Add(time.Second))
	}
	if err != nil {
		t.Error(err)
	}
}

func TestParseStoreRejects(t *testing.T) {
	fp := strings.Repeat("ab", 48)
	machine := func(extra string) string {
		return `{"version":1,"machines":{"m0123456789abcdef":{"name":"box","fingerprint":"` + fp +
			`","state":"confirmed","reported":{"os":"linux","ceiling":"full"},"enrolled_at":"2026-01-01T00:00:00Z"` + extra + `}}}`
	}
	if _, err := parseStore([]byte(machine(""))); err != nil {
		t.Fatalf("the valid file: %v", err)
	}
	if _, err := parseStore([]byte(`{"version":1,"machines":null}`)); err != nil {
		t.Errorf("an empty fleet: %v", err)
	}
	enrollment := func(e string) string { return `{"version":1,"machines":{},"enrollments":[` + e + `]}` }
	if _, err := parseStore([]byte(enrollment(`{"name":"a","key_sha384":"` + fp + `","expires":1}`))); err != nil {
		t.Fatalf("the valid enrollment: %v", err)
	}
	if d, err := parseStore([]byte(enrollment(`{"name":"a","secret_sha256":"` + fp[:64] + `","expires":1}`))); err != nil || len(d.Enrollments) != 0 {
		t.Fatalf("an enrollment record from before the profile: %+v, %v", d, err)
	}
	for name, bad := range map[string]string{
		"token field":        machine(`,"token":"abc"`),
		"bad id":             strings.Replace(machine(""), "m0123456789abcdef", "../../etc", 1),
		"null machine":       `{"version":1,"machines":{"m0123456789abcdef":null}}`,
		"bad name":           strings.Replace(machine(""), `"box"`, `"b ox"`, 1),
		"bad os":             strings.Replace(machine(""), `"linux"`, `"beos"`, 1),
		"control in user":    strings.Replace(machine(""), `"os":"linux"`, `"os":"linux","user":"a\u0007"`, 1),
		"no version":         `{"machines":{}}`,
		"bad address":        `{"version":1,"addresses":["nope"],"machines":{}}`,
		"null enrollment":    enrollment(`null`),
		"enrollment name":    enrollment(`{"name":"","key_sha384":"` + fp + `","expires":1}`),
		"enrollment secret":  enrollment(`{"name":"a","key_sha384":"plain-secret","expires":1}`),
		"enrollment key 256": enrollment(`{"name":"a","key_sha384":"` + fp[:64] + `","expires":1}`),
		"a key and a secret": enrollment(`{"name":"a","key_sha384":"` + fp + `","secret_sha256":"` + fp[:64] + `","expires":1}`),
		"no key at all":      enrollment(`{"name":"a","expires":1}`),
		"enrollment expiry":  enrollment(`{"name":"a","key_sha384":"` + fp + `","expires":0}`),
		"enrollment adopt":   enrollment(`{"name":"a","key_sha384":"` + fp + `","expires":1,"adopt":"x"}`),
		"enrollment used_by": enrollment(`{"name":"a","key_sha384":"` + fp + `","expires":1,"used_by":"x"}`),
		"same name twice": `{"version":1,"machines":{` +
			`"m0000000000000001":{"name":"box","fingerprint":"` + fp + `","state":"confirmed","reported":{"os":"linux","ceiling":"full"},"enrolled_at":"2026-01-01T00:00:00Z"},` +
			`"m0000000000000002":{"name":"BOX","fingerprint":"` + strings.Repeat("cd", 48) + `","state":"pending","reported":{"os":"linux","ceiling":"full"},"enrolled_at":"2026-01-01T00:00:00Z"}}}`,
	} {
		if _, err := parseStore([]byte(bad)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func testRecipient(t testing.TB) string {
	t.Helper()
	identity, recipient, err := shadow.NewRecovery()
	if err != nil {
		t.Fatal(err)
	}
	_ = identity.Release()
	return recipient
}

func TestRecoveryInTheStore(t *testing.T) {
	m := newMaster(t)
	if rec, proven, err := m.store.Recovery(); err != nil || rec != "" || !proven.IsZero() {
		t.Fatalf("a fleet made before the recovery key: %q %v %v", rec, proven, err)
	}
	recipient := testRecipient(t)
	at := time.Date(2026, 11, 19, 10, 0, 0, 0, time.UTC)
	for name, tc := range map[string]struct {
		rec    string
		proven time.Time
	}{
		"not a recipient":       {"age1notarecipient", at},
		"in capitals":           {strings.ToUpper(recipient), at},
		"an identity":           {"AGE-SECRET-KEY-1" + strings.Repeat("Q", 58), at},
		"a proof of no key":     {"", at},
		"a recipient with a nl": {recipient + "\n", at},
	} {
		if err := m.store.SetRecovery(tc.rec, tc.proven); err == nil {
			t.Errorf("%s: recorded", name)
		}
	}
	if rec, _, _ := m.store.Recovery(); rec != "" {
		t.Fatalf("a refused change was recorded: %q", rec)
	}
	if err := m.store.SetRecovery(recipient, at); err != nil {
		t.Fatal(err)
	}
	reopened := Open(m.dir)
	if rec, proven, err := reopened.Recovery(); err != nil || rec != recipient || !proven.Equal(at) {
		t.Fatalf("read back: %q %v %v", rec, proven, err)
	}
	fp := strings.Repeat("ab", 48)
	file := func(extra string) string {
		return `{"version":1,"machines":{"m0123456789abcdef":{"name":"box","fingerprint":"` + fp +
			`","state":"confirmed","reported":{"os":"linux","ceiling":"full"},"enrolled_at":"2026-01-01T00:00:00Z"}}` + extra + `}`
	}
	if _, err := parseStore([]byte(file(`,"recovery":"` + recipient + `","recovery_proven":"2026-11-19T10:00:00Z"`))); err != nil {
		t.Fatalf("the valid file: %v", err)
	}
	if _, err := parseStore([]byte(file(`,"recovery":"` + recipient + `"`))); err != nil {
		t.Fatalf("a recovery key never proven: %v", err)
	}
	for name, bad := range map[string]string{
		"the identity itself":    file(`,"recovery":"` + recipient + `","recovery_identity":"AGE-SECRET-KEY-1"`),
		"the recovery key twice": file(`,"recovery":"` + recipient + `","Recovery":"` + recipient + `"`),
		"a proof of no key":      file(`,"recovery_proven":"2026-11-19T10:00:00Z"`),
		"not a recipient":        file(`,"recovery":"age1xyz"`),
		"a number":               file(`,"recovery":7`),
		"a proof that is text":   file(`,"recovery":"` + recipient + `","recovery_proven":"yesterday"`),
	} {
		if _, err := parseStore([]byte(bad)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if err := os.WriteFile(StorePath(m.dir), []byte(file(`,"recovery":"`+recipient+`","fleet_key":"x"`)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Open(m.dir).Recovery(); !errors.Is(err, ErrUnreadable) {
		t.Fatalf("an unknown key: %v, want ErrUnreadable", err)
	}
}
