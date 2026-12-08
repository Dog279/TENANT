package fleet

import (
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// removals is what a manager told its Removed hook.
type removals chan bool

func (c removals) hook(m *Manager) { m.cfg.Removed = func(_ Machine, told bool) { c <- told } }

// ended waits for the kid's Run to return, and leaves its answer for stop.
func (k *kid) ended(what string) error {
	k.t.Helper()
	err := soon(k.t, k.done, what)
	k.done <- err
	return err
}

// A machine the operator removes while its link is up is not told "revoked",
// which would stop it with its files: its link closes, it dials again at
// once and is told "removed". Its record is gone then.
func TestLinkRemovedWhileOnline(t *testing.T) {
	told := make(removals, 1)
	r := newRig(t, told.hook)
	k := r.up(t, "box")
	id := k.mach.ID
	if err := r.store.Wipe(id); err != nil {
		t.Fatal(err)
	}
	if err := k.ended("the removed child's Run"); !errors.Is(err, ErrRemoved) {
		t.Fatalf("Run returned %v, want ErrRemoved", err)
	}
	if !soon(t, told, "the manager's word that the machine was told") {
		t.Error("a child that knows the answer was not told to wipe itself")
	}
	if _, err := r.store.Machine(id); !errors.Is(err, ErrUnknown) {
		t.Errorf("the record of a machine that was told is still there: %v", err)
	}
	// And nothing lets it back: its certificate is not pinned any more.
	k.client()
	k.start()
	k.await(LinkRejected)
}

// One removed while it is off is let through the handshake, for that one
// answer: no call reaches it meanwhile.
func TestLinkRemovedWhileOffline(t *testing.T) {
	told := make(removals, 1)
	r := newRig(t, told.hook)
	k := r.kid(t, "box", StateConfirmed)
	id := k.mach.ID
	if err := r.store.Wipe(id); err != nil {
		t.Fatal(err)
	}
	if m, err := r.store.Machine(id); err != nil || m.State != StateRevoked || !m.Wipe {
		t.Fatalf("a removed machine's record = %+v, %v", m, err)
	}
	if _, err := r.call(t, id, "echo", `1`); !errors.Is(err, ErrRevoked) {
		t.Errorf("call to a removed machine = %v", err)
	}
	if err := r.store.Wipe(id); err == nil {
		t.Error("a machine was removed twice")
	}
	k.start()
	if err := k.ended("the removed child's Run"); !errors.Is(err, ErrRemoved) {
		t.Fatalf("Run returned %v, want ErrRemoved", err)
	}
	if !soon(t, told, "the manager's word") {
		t.Error("the child was not told to wipe itself")
	}
	if _, err := r.store.Machine(id); !errors.Is(err, ErrUnknown) {
		t.Errorf("the record is still there: %v", err)
	}
}

// A child whose Tenant is older than the answer is told "revoked", so that
// it stops, and its record stays as a revoked machine's.
func TestLinkRemovedOldTenant(t *testing.T) {
	told := make(removals, 1)
	r := newRig(t, told.hook)
	k := r.kid(t, "box", StateConfirmed)
	k.c.noWipe = true
	if err := r.store.Wipe(k.mach.ID); err != nil {
		t.Fatal(err)
	}
	k.start()
	if err := k.ended("the old child's Run"); !errors.Is(err, ErrRevoked) {
		t.Fatalf("Run returned %v, want ErrRevoked", err)
	}
	if soon(t, told, "the manager's word") {
		t.Error("an old child counts as told")
	}
	if m, err := r.store.Machine(k.mach.ID); err != nil || m.State != StateRevoked || m.Wipe {
		t.Errorf("the record of a machine that could not be told = %+v, %v", m, err)
	}
	if _, err := os.Stat(ChildPath(k.dir)); err != nil {
		t.Errorf("the old child's files: %v", err)
	}
}

// A revoked machine has stopped dialing and cannot be told; a record marked
// to wipe that is not revoked is not a fleet.json this Tenant wrote.
func TestStoreWipe(t *testing.T) {
	m := newMaster(t)
	gone, _ := m.add(t, "gone", StateRevoked)
	if err := m.store.Wipe(gone.ID); err == nil || !strings.Contains(err.Error(), "revoked") {
		t.Errorf("Wipe of a revoked machine = %v", err)
	}
	if err := m.store.Wiped(gone.ID, true); err != nil {
		t.Errorf("Wiped of a machine that is not marked = %v", err)
	}
	if _, err := m.store.Machine(gone.ID); err != nil {
		t.Errorf("Wiped deleted a record that was not marked: %v", err)
	}
	for _, state := range []State{StatePending, StateConfirmed, StatePaused} {
		box, _ := m.add(t, "box-"+string(state), state)
		if err := m.store.Wipe(box.ID); err != nil {
			t.Fatalf("Wipe of a %s machine: %v", state, err)
		}
		if got, _ := m.store.Machine(box.ID); got.State != StateRevoked || !got.Wipe || got.RevokedAt.IsZero() {
			t.Errorf("a removed %s machine = %+v", state, got)
		}
		// Its name is free at once, as a revoked machine's is.
		if _, err := m.store.CreateEnrollment(m.id.Fingerprint, box.Name, time.Minute, ""); err != nil {
			t.Errorf("the name of a removed machine is taken: %v", err)
		}
	}
	raw, err := os.ReadFile(StorePath(m.dir))
	if err != nil {
		t.Fatal(err)
	}
	bad := strings.Replace(string(raw), `"state": "revoked"`, `"state": "confirmed"`, -1)
	if _, err := parseStore([]byte(bad)); err == nil || !strings.Contains(err.Error(), "wipe") {
		t.Errorf("a confirmed machine marked to wipe parsed: %v", err)
	}
}

// The groups a code names stay with it until the machine it enrolled asks.
func TestStoreEnrollmentGroups(t *testing.T) {
	m := newMaster(t)
	if err := m.store.SetEnrollmentGroups("web1", []string{"web"}); !errors.Is(err, ErrUnknown) {
		t.Errorf("groups for a name with no code = %v", err)
	}
	code, err := m.store.CreateEnrollment(m.id.Fingerprint, "web1", 0, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.store.SetEnrollmentGroups("WEB1", []string{"web", "eu"}); err != nil {
		t.Fatal(err)
	}
	if err := m.store.SetEnrollmentGroups("web1", make([]string, maxEnrollGroups+1)); err == nil {
		t.Error("more groups than a code may name were kept")
	}
	mach, err := m.store.enroll(keyHashOf(t, code), newIdentity(t).Fingerprint, linuxBox)
	if err != nil {
		t.Fatal(err)
	}
	if got := m.store.EnrollmentGroups(mach.ID); !slices.Equal(got, []string{"web", "eu"}) {
		t.Errorf("the groups of the code that enrolled it = %v", got)
	}
	other, _ := m.add(t, "plain", StateConfirmed)
	if got := m.store.EnrollmentGroups(other.ID); got != nil {
		t.Errorf("a machine whose code named no group = %v", got)
	}
	// A reopened store reads them back: the file holds them, until they are
	// taken, once.
	if got := Open(m.dir).EnrollmentGroups(mach.ID); !slices.Equal(got, []string{"web", "eu"}) {
		t.Errorf("read back = %v", got)
	}
	if got, err := m.store.TakeEnrollmentGroups(mach.ID); err != nil || !slices.Equal(got, []string{"web", "eu"}) {
		t.Errorf("taken = %v, %v", got, err)
	}
	if got, err := m.store.TakeEnrollmentGroups(mach.ID); err != nil || got != nil {
		t.Errorf("taken twice = %v, %v", got, err)
	}
	if raw, _ := os.ReadFile(StorePath(m.dir)); strings.Contains(string(raw), `"groups"`) {
		t.Errorf("the file still names the groups that were taken:\n%s", raw)
	}
}
