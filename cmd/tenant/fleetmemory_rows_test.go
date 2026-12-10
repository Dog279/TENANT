package main

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"tenant/internal/fleet"
	"tenant/internal/fleet/shadow"
	"tenant/internal/secrets"
)

// The rest of "who wins" (fleetmemory_test.go has the harness), revoke,
// doctor and backup.

// A master with another fleet key: the machine is marked "needs recovery
// key" and nothing is overwritten or deleted on either side.
func TestFleetMemoryAMasterWithTheWrongKeyOverwritesNothing(t *testing.T) {
	for name, rebuilt := range map[string]bool{"its key file replaced": false, "rebuilt from nothing": true} {
		t.Run(name, func(t *testing.T) {
			l := newMemLab(t)
			dir := fleetShadowDir(l.data)
			l.note("web1 runs nginx")
			l.mint()
			l.note("web1's /var fills up")
			l.mint()
			l.compare(memoryInStep, "generation 2 on both sides")
			onChild := l.childFiles()
			var onMaster map[string][]byte
			l.reopen(func() {
				if err := os.Remove(fleet.KeyPath(l.cfg)); err != nil {
					t.Fatal(err)
				}
				if err := ensureFleetKey(l.cfg); err != nil {
					t.Fatal(err)
				}
				if rebuilt {
					if err := os.RemoveAll(dir); err != nil {
						t.Fatal(err)
					}
				}
				onMaster = treeBytes(t, dir)
			})
			l.await(memoryNeedsKey, "another fleet key")
			if rebuilt {
				// The new master writes and makes a generation of its own:
				// still nothing goes to the machine.
				l.note("noted by the new master")
				l.mint()
				onMaster = nil
			}
			l.compare(memoryNeedsKey, "another fleet key")
			if got := l.childFiles(); !sameFiles(got, onChild) {
				t.Fatalf("the machine's copies changed: %d files, were %d", len(got), len(onChild))
			}
			if onMaster != nil && !sameFiles(treeBytes(t, dir), onMaster) {
				t.Fatal("the master's own snapshots under the old key changed")
			}
			if told := strings.Join(l.told(), "\n"); !strings.Contains(told, "needs the recovery key") {
				t.Fatalf("the operator was not told:\n%s", told)
			}
		})
	}
}

// treeBytes is every snapshot file under dir, by path: what the shadow store
// keeps, without the states record and the lock.
func treeBytes(t *testing.T, dir string) map[string][]byte {
	t.Helper()
	out := map[string][]byte{}
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(path, ".snap") {
			out[path] = readRaw(t, path)
		}
		return nil
	})
	return out
}

func sameFiles(a, b map[string][]byte) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, ok := b[k]; !ok || !bytes.Equal(w, v) {
			return false
		}
	}
	return true
}

// The machine's newest copy is damaged: its next older one is used. A copy
// planted with a right-looking name and first line is passed over by the
// master. None verifies: the master pushes, its generation numbered past
// the planted one.
func TestFleetMemoryTheChildsNewestIsDamaged(t *testing.T) {
	l := newMemLab(t)
	dir := fleetShadowDir(l.data)
	l.note("one")
	c1 := l.mint()
	l.compare(memoryInStep, "generation 1")
	l.note("two")
	c2 := l.mint()
	l.compare(memoryInStep, "generation 2")
	damage := func(c shadow.Copy) {
		p := filepath.Join(l.ch.dir, "memory", childCopyName(t, l.copies, c.Gen))
		b := readRaw(t, p)
		b[len(b)-3] ^= 1
		if err := os.WriteFile(p, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// The master lost this machine's memory altogether, and the machine's
	// newest copy rotted.
	l.reopen(func() {
		if err := os.RemoveAll(filepath.Join(dir, l.ch.id)); err != nil {
			t.Fatal(err)
		}
		damage(c2)
	})
	l.await(memoryInStep, "generation 1 on both sides")
	if got, bare := l.facts(); got != "one" || bare != 0 {
		t.Fatalf("the next older copy was not the one used: %q (%d without a vector)", got, bare)
	}
	// A forged newest copy: the child cannot tell it from a real one.
	head := readRaw(t, filepath.Join(l.ch.dir, "memory", childCopyName(t, l.copies, c1.Gen)))
	forged := append(bytes.Clone(head[:bytes.IndexByte(head, '\n')-1]), "9\nnot something this master encrypted"...)
	if err := l.copies.Put(shadow.Copy{KeyID: c1.KeyID, Gen: 9, Hash: shadow.Hash(forged)}, forged); err != nil {
		t.Fatal(err)
	}
	// And none of the real ones verifies.
	damage(c1)
	l.note("three")
	l.mint()
	l.compare(memoryInStep, "generation 10 on both sides")
	if got, _ := l.facts(); got != "one | three" {
		t.Fatalf("the master's shadow: %q", got)
	}
	if got := l.gens(); !strings.HasPrefix(got, "10 9 ") {
		t.Fatalf("the machine keeps %q", got)
	}
}

// A shadow a call holds is not waited for: the comparison says so at once,
// and the next one takes the machine's copy.
func TestFleetMemoryNeverWaitsForAShadowInUse(t *testing.T) {
	l := newMemLab(t)
	l.note("one")
	l.mint()
	l.compare(memoryInStep, "generation 1")
	backup := t.TempDir()
	dir := fleetShadowDir(l.data)
	l.reopen(func() { copyTree(t, dir, backup) })
	l.note("two")
	l.mint()
	l.compare(memoryInStep, "generation 2")
	l.disconnect()
	l.reopen(func() { restoreTree(t, backup, dir) })
	held, err := l.mem().shadows.Acquire(context.Background(), l.ch.id)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	l.connect()
	l.await(memoryBehind, "in use")
	if waited := time.Since(start); waited > 10*time.Second {
		t.Fatalf("the comparison waited %s", waited)
	}
	held.Release()
	l.compare(memoryInStep, "generation 2 on both sides")
	if got, _ := l.facts(); got != "one | two" {
		t.Fatalf("after the wait the shadow holds %q", got)
	}
}

// Revoking a machine with delete deletes its memory: at once in the process
// that holds the fleet, and asked from another process, at the holder's
// next look. Keep keeps it.
func TestFleetRevokeDeletesTheMachinesMemory(t *testing.T) {
	l := newMemLab(t)
	l.note("one")
	l.mint()
	l.compare(memoryInStep, "generation 1")
	dir := filepath.Join(fleetShadowDir(l.data), l.ch.id)
	l.disconnect()
	if out := l.must("revoke", "web1", "--keep-scheme"); !strings.Contains(out, "kept") {
		t.Fatalf("revoke keep:\n%s", out)
	}
	if !hasFiles(dir) {
		t.Fatal("revoke keep deleted the machine's memory")
	}
	// Another process asks; this one holds the memory and deletes it.
	h := theFleet.Swap(nil)
	said, err := removeFleetMemory(l.cfg, l.data, l.ch.id, "")
	theFleet.Store(h)
	if err != nil || !strings.Contains(said, "holds the fleet") {
		t.Fatalf("removal from another process: %q %v", said, err)
	}
	eventually(t, "the holder deletes the machine's memory", func() bool {
		_, err := os.Lstat(dir)
		return errors.Is(err, fs.ErrNotExist)
	})
}

func TestFleetRevokeDeleteInTheHoldersProcess(t *testing.T) {
	l := newMemLab(t)
	l.note("one")
	l.mint()
	l.compare(memoryInStep, "generation 1")
	l.disconnect()
	out := l.must("revoke", "web1", "--delete-scheme")
	if !strings.Contains(out, "its memory is deleted") {
		t.Fatalf("revoke delete:\n%s", out)
	}
	// At once, or at the holder's next tick when a background call held the
	// memory at that instant (the removal is then left for the sweep).
	eventually(t, "the holder deletes the machine's memory", func() bool {
		_, err := os.Lstat(filepath.Join(fleetShadowDir(l.data), l.ch.id))
		return errors.Is(err, fs.ErrNotExist)
	})
}

// Doctor reports the fleet key's locked memory and whether the recovery key
// was proven, and changes nothing.
func TestDoctorChecksTheFleetKeys(t *testing.T) {
	l := newFleetLab(t)
	env := &doctorEnv{c: l.c}
	if r := checkFleetKeys(context.Background(), env); r.Status != statusSkip {
		t.Fatalf("not a master: %+v", r)
	}
	withOperator(t, func() (*recoveryTerminal, error) { return nil, errors.New("no terminal") })
	_ = notes(t)
	_, _ = l.run("init", "--listen", "127.0.0.1:0")
	r := checkFleetKeys(context.Background(), env)
	if r.Status != statusWarn || !strings.Contains(r.Detail, "no recovery key") || !strings.Contains(r.Detail, "locked memory") {
		t.Fatalf("no recovery key: %+v", r)
	}
	withOperator(t, operator(nil).open)
	l.must("init")
	key := readRaw(t, fleet.KeyPath(l.cfg))
	if r := checkFleetKeys(context.Background(), env); !strings.Contains(r.Detail, "recovery key was proven") {
		t.Fatalf("a proven recovery key: %+v", r)
	}
	if !bytes.Equal(key, readRaw(t, fleet.KeyPath(l.cfg))) {
		t.Fatal("doctor changed the key file")
	}
	if err := os.Remove(fleet.KeyPath(l.cfg)); err != nil {
		t.Fatal(err)
	}
	if r := checkFleetKeys(context.Background(), env); r.Status != statusWarn || !strings.Contains(r.Detail, "no fleet key") {
		t.Fatalf("no key: %+v", r)
	}
}

// A fleet master's plain backup warns; the fleet key is a managed secret,
// which the log scrubber never reads into a string.
func TestFleetBackupWarningAndTheKeyIsNeverText(t *testing.T) {
	l := newFleetLab(t)
	l.must("init", "--listen", "127.0.0.1:0")
	var out bytes.Buffer
	runBackup(t, func() error {
		return cmdBackupCreate(context.Background(), []string{"--config", l.cfg, "--data", l.data, "--out", t.TempDir()}, &out)
	})
	if !strings.Contains(out.String(), "fleet master") || !strings.Contains(out.String(), "--encrypt") {
		t.Fatalf("a plain backup of a fleet master:\n%s", out.String())
	}
	managed, _ := managedSecrets(l.cfg, l.data)
	if !slices.ContainsFunc(managed, func(m managedSecret) bool { return m.path == fleet.KeyPath(l.cfg) }) {
		t.Fatal("the fleet key is not a managed secret")
	}
	for name := range logSecretValues(l.cfg, l.data, nil, nil) {
		if strings.HasPrefix(name, "fleet-key") {
			t.Fatalf("the log scrubber read the fleet key: %s", name)
		}
	}
}

// A machine that holds a copy it calls a generation far past the master's,
// and that is not the master's, cannot make the master use up its
// generation numbers: the master does not number past it, says why, and
// changes nothing.
func TestFleetMemoryAMachineCannotUseUpTheNumbers(t *testing.T) {
	l := newMemLab(t)
	l.note("one")
	c1 := l.mint()
	l.compare(memoryInStep, "generation 1")
	head := readRaw(t, filepath.Join(l.ch.dir, "memory", childCopyName(t, l.copies, c1.Gen)))
	const huge = 1<<62 + 7
	forged := append(bytes.Clone(head[:bytes.IndexByte(head, '\n')-1]), "4611686018427387911\nnot the master's"...)
	if err := l.copies.Put(shadow.Copy{KeyID: c1.KeyID, Gen: huge, Hash: shadow.Hash(forged)}, forged); err != nil {
		t.Fatal(err)
	}
	l.note("two")
	l.mint()
	l.compare(memoryBehind, "far past the master's")
	if c, _, err := l.mem().shadows.Newest(l.ch.id); err != nil || c.Gen != 2 {
		t.Fatalf("the master's newest generation is %+v, %v; want 2", c, err)
	}
	if got, _ := l.facts(); got != "one | two" {
		t.Fatalf("the master's shadow: %q", got)
	}
}

// A machine whose child does not know the memory methods (an older Tenant)
// keeps its link and its calls; its memory is "not known", saying why, and
// nothing is sent to it. Offline, a machine behind the master says so.
func TestFleetMemoryAnOlderChild(t *testing.T) {
	l := newMemLab(t)
	l.note("one")
	l.mint()
	l.compare(memoryInStep, "generation 1")
	l.disconnect()
	l.note("two")
	l.mint()
	l.mem().kick(l.ch.id) // the machine is offline
	l.await(memoryBehind, "offline")
	l.copies = nil // the same machine, now running a child that keeps no copies
	l.connect()
	l.await(memoryUnknown, "keeps no copy of its memory")
	if state, detail := fleetMemoryState(l.ch.id); state != memoryUnknown || !strings.Contains(detail, "update it") {
		t.Fatalf("what the dashboard is told: %q %q", state, detail)
	}
	if !online(fleetManager(), l.ch.id) {
		t.Fatal("the link to the older child ended")
	}
	if res, err := fleetManager().Call(context.Background(), l.ch.id, fleet.Call{Tool: "os_exec",
		Confirm: func(context.Context, string, string) bool { return true }}); err != nil || res.Text != "Linux" {
		t.Fatalf("a call to the older child: %+v %v", res, err)
	}
}

// The operator brings the recovery identity (tenant fleet recover): a
// machine marked "needs recovery key" has its memory read from its copy
// under the old key, which becomes its memory here and goes to the machine
// as a generation under the new key; the old copies stay. Before that,
// another identity, or none, reads nothing and changes nothing.
func TestFleetRecoverWithTheRecoveryIdentity(t *testing.T) {
	for name, rebuilt := range map[string]bool{"its key file replaced": false, "rebuilt from nothing": true} {
		t.Run(name, func(t *testing.T) {
			op := operator(nil)
			withOperator(t, op.open)
			l := newMemLab(t)
			kept := identityOnScreen.FindString(op.shown())
			if kept == "" {
				t.Fatal("init showed no recovery identity")
			}
			l.note("web1 runs nginx")
			l.mint()
			l.compare(memoryInStep, "generation 1 on both sides")
			onChild := l.childFiles()
			l.reopen(func() {
				if err := os.Remove(fleet.KeyPath(l.cfg)); err != nil {
					t.Fatal(err)
				}
				if err := ensureFleetKey(l.cfg); err != nil {
					t.Fatal(err)
				}
				if rebuilt {
					if err := os.RemoveAll(fleetShadowDir(l.data)); err != nil {
						t.Fatal(err)
					}
				}
			})
			l.await(memoryNeedsKey, "another fleet key")
			ctx := context.Background()
			bring := func(identity, was string) (string, error) {
				buf, err := secrets.NewLockedBuffer([]byte(identity))
				if err != nil {
					t.Fatal(err)
				}
				defer buf.Release()
				return l.mem().recoverWith(ctx, l.ch.id, was, buf)
			}
			other, _, err := shadow.NewRecovery()
			if err != nil {
				t.Fatal(err)
			}
			var stranger string
			_ = other.With(func(p []byte) error { stranger = string(p); return nil })
			_ = other.Release()
			for what, try := range map[string][2]string{
				"another fleet's recovery identity": {stranger, ""},
				"not an identity":                   {"age1notanidentity", ""},
				"the right identity and another id": {kept, "m00000000000000cc"},
			} {
				if said, err := bring(try[0], try[1]); err == nil {
					t.Fatalf("%s was taken: %s", what, said)
				}
				if got := l.childFiles(); !sameFiles(got, onChild) {
					t.Fatalf("%s changed the machine's copies", what)
				}
				l.compare(memoryNeedsKey, "another fleet key")
			}
			said, err := bring(kept, "")
			if err != nil || !strings.Contains(said, "read with the recovery identity") || !strings.Contains(said, "on both sides") {
				t.Fatalf("recover: %q, %v", said, err)
			}
			l.await(memoryInStep, "on both sides")
			if facts, _ := l.facts(); facts != "web1 runs nginx" {
				t.Fatalf("the recovered memory holds %q", facts)
			}
			now := l.childFiles()
			for name := range onChild {
				if _, ok := now[name]; !ok {
					t.Errorf("the old key's copy %s is gone from the machine", name)
				}
			}
			if len(now) != len(onChild)+1 {
				t.Fatalf("the machine keeps %d copies, had %d", len(now), len(onChild))
			}
			// Once is enough: the machine's newest copy is this master's now.
			if _, err := bring(kept, ""); !errors.Is(err, errNothingToRecover) {
				t.Fatalf("a second recover: %v", err)
			}
		})
	}
}

// Removing a machine moves the master's copy of its memory to the archive,
// as it was written: nothing of it stays among the fleet's memory, and the
// folder says whose it is.
func TestFleetRemoveArchivesTheMachinesMemory(t *testing.T) {
	l := newMemLab(t)
	l.note("one")
	l.mint()
	l.compare(memoryInStep, "generation 1")
	dir := filepath.Join(fleetShadowDir(l.data), l.ch.id)
	l.disconnect()
	out := l.must("remove", "web1", "--yes")
	if !strings.Contains(out, "its memory is moved to "+fleetArchiveDir(l.data)) {
		t.Fatalf("remove does not say where the memory went:\n%s", out)
	}
	// At once when nothing holds the memory, and within seconds when a call
	// still does: a machine is offline a moment before its link's handler has
	// let go, and remove then says "within seconds, once no call holds it"
	// (on Linux CI it did). Either way it ends up out of the fleet's memory.
	eventually(t, "the removed machine's memory leaves the fleet's", func() bool {
		_, err := os.Lstat(dir)
		return errors.Is(err, fs.ErrNotExist)
	})
	archived, _ := filepath.Glob(filepath.Join(fleetArchiveDir(l.data), l.ch.id+"-*"))
	if len(archived) != 1 {
		t.Fatalf("the archive holds %v", archived)
	}
	note, err := os.ReadFile(filepath.Join(archived[0], memoryArchiveMark))
	if err != nil || !strings.Contains(string(note), "web1") || !strings.Contains(string(note), l.ch.id) {
		t.Errorf("the archived folder's note: %q %v", note, err)
	}
	if entries, _ := os.ReadDir(archived[0]); len(entries) < 2 {
		t.Errorf("the archived folder holds the note and nothing of the memory: %v", entries)
	}
	// The record is marked, not gone: its child has not been told yet.
	if m, err := fleet.Open(l.cfg).Machine(l.ch.id); err != nil || !m.Wipe || m.State != fleet.StateRevoked {
		t.Errorf("the removed machine's record = %+v, %v", m, err)
	}
	if list := l.must("list"); !regexp.MustCompile(`web1\s+removed`).MatchString(list) {
		t.Errorf("fleet list:\n%s", list)
	}
	// Its name is free, as a revoked machine's is; by its id it cannot be
	// removed twice, and its record can be deleted before it was told.
	if _, err := l.run("remove", "web1", "--yes"); err == nil || !strings.Contains(err.Error(), "no machine") {
		t.Errorf("a second remove by name = %v", err)
	}
	if _, err := l.run("remove", l.ch.id, "--yes"); err == nil || !strings.Contains(err.Error(), "revoked already") {
		t.Errorf("a second remove by id = %v", err)
	}
	l.must("revoke", l.ch.id, "--delete-scheme")
	if _, err := fleet.Open(l.cfg).Machine(l.ch.id); !errors.Is(err, fleet.ErrUnknown) {
		t.Errorf("the record of a removed machine was not deleted: %v", err)
	}
	if archived, _ := filepath.Glob(filepath.Join(fleetArchiveDir(l.data), l.ch.id+"-*")); len(archived) != 1 {
		t.Errorf("deleting the record touched the archive: %v", archived)
	}
}

// A call that still holds the machine's memory keeps it where it is: remove
// says so, and the memory is archived once the call lets go.
func TestFleetRemoveArchivesAHeldMemoryOnceItIsLetGo(t *testing.T) {
	l := newMemLab(t)
	l.note("one")
	l.mint()
	l.compare(memoryInStep, "generation 1")
	dir := filepath.Join(fleetShadowDir(l.data), l.ch.id)
	l.disconnect()
	held, err := l.mem().shadows.Acquire(context.Background(), l.ch.id)
	if err != nil {
		t.Fatal(err)
	}
	out := l.must("remove", "web1", "--yes")
	if _, err := os.Lstat(dir); err != nil || !strings.Contains(out, "within seconds, once no call holds it") {
		t.Fatalf("remove while a call holds the memory (%v):\n%s", err, out)
	}
	held.Release()
	eventually(t, "the memory is archived once no call holds it", func() bool {
		_, err := os.Lstat(dir)
		archived, _ := filepath.Glob(filepath.Join(fleetArchiveDir(l.data), l.ch.id+"-*"))
		return errors.Is(err, fs.ErrNotExist) && len(archived) == 1 && hasFiles(archived[0])
	})
}

// Asked from a process that does not hold the memory, the holder archives it
// at its next look.
func TestFleetRemoveArchiveAskedFromAnotherProcess(t *testing.T) {
	l := newMemLab(t)
	l.note("one")
	l.mint()
	l.compare(memoryInStep, "generation 1")
	dir := filepath.Join(fleetShadowDir(l.data), l.ch.id)
	l.disconnect()
	h := theFleet.Swap(nil)
	said, err := removeFleetMemory(l.cfg, l.data, l.ch.id, "web1")
	theFleet.Store(h)
	if err != nil || !strings.Contains(said, "moved to") || !strings.Contains(said, "holds the fleet") {
		t.Fatalf("archiving from another process: %q %v", said, err)
	}
	eventually(t, "the holder archives the machine's memory", func() bool {
		_, err := os.Lstat(dir)
		archived, _ := filepath.Glob(filepath.Join(fleetArchiveDir(l.data), l.ch.id+"-*"))
		return errors.Is(err, fs.ErrNotExist) && len(archived) == 1 && hasFiles(archived[0])
	})
}
