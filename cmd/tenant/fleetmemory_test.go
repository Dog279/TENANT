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
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"

	"tenant/internal/fleet"
	"tenant/internal/fleet/shadow"
	"tenant/internal/memory/semantic"
	"tenant/internal/secrets"
)

var shippedRecoveryTerminal = openRecoveryTerminal

func init() {
	openRecoveryTerminal = func() (*recoveryTerminal, error) { return operator(nil).open() }
}

var identityOnScreen = regexp.MustCompile(`AGE-SECRET-KEY-1[0-9A-Z]+`)

type fakeOperator struct {
	mu      sync.Mutex
	answers []string
	screen  bytes.Buffer
	opened  int
}

func operator(answers []string) *fakeOperator { return &fakeOperator{answers: answers} }

func (o *fakeOperator) open() (*recoveryTerminal, error) {
	o.mu.Lock()
	o.opened++
	o.mu.Unlock()
	return &recoveryTerminal{out: writerFunc(func(p []byte) (int, error) {
		o.mu.Lock()
		defer o.mu.Unlock()
		return o.screen.Write(p)
	}), read: func() (*secrets.LockedBuffer, error) {
		o.mu.Lock()
		defer o.mu.Unlock()
		typed := "saved"
		if len(o.answers) > 0 {
			typed, o.answers = o.answers[0], o.answers[1:]
		}
		if typed == "saved" {
			all := identityOnScreen.FindAllString(o.screen.String(), -1)
			typed = ""
			if len(all) > 0 {
				typed = all[len(all)-1]
			}
		}
		if typed == "" {
			return nil, nil
		}
		return secrets.NewLockedBuffer([]byte(typed))
	}}, nil
}

func (o *fakeOperator) shown() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.screen.String()
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

func withOperator(t *testing.T, open func() (*recoveryTerminal, error)) {
	prev := openRecoveryTerminal
	openRecoveryTerminal = open
	t.Cleanup(func() { openRecoveryTerminal = prev })
}

func notes(t *testing.T) *bytes.Buffer {
	var b bytes.Buffer
	prev := fleetNotes
	fleetNotes = &b
	t.Cleanup(func() { fleetNotes = prev })
	return &b
}

func TestFleetInitWithNoTerminal(t *testing.T) {
	l := newFleetLab(t)
	said := notes(t)
	withOperator(t, shippedRecoveryTerminal)
	out, err := l.run("init", "--listen", "127.0.0.1:0", "--address", "127.0.0.1:9")
	if !errors.Is(err, errRecoveryNotSetUp) {
		t.Fatalf("init with no terminal: %v, want errRecoveryNotSetUp\n%s", err, out)
	}
	if strings.Contains(out+said.String(), "AGE-SECRET-KEY") {
		t.Fatal("init with no terminal printed a recovery identity")
	}
	if !strings.Contains(said.String(), "not both a terminal") || !strings.Contains(out, "this Tenant is now a fleet master") {
		t.Fatalf("what init said:\n%s\n%s", out, said)
	}
	if _, err := os.Stat(fleet.KeyPath(l.cfg)); err != nil {
		t.Fatalf("the fleet key was not made: %v", err)
	}
	if rec, _, err := fleet.Open(l.cfg).Recovery(); err != nil || rec != "" {
		t.Fatalf("a recovery key was recorded: %q %v", rec, err)
	}
	l.stop = startFleetHub(context.Background(), l.c, "serve", newApprovalBroker(quietLog), l.tell, quietLog)
	if fleetManager() == nil {
		t.Fatalf("the hub did not take the fleet: %v", l.told())
	}
	if state, detail := fleetMemoryState("m0123456789abcdef"); state != memoryUnknown || !strings.Contains(detail, "no recovery key") {
		t.Fatalf("memory state: %q %q", state, detail)
	}
	code, err := l.run("enroll", "web1")
	if err != nil || !strings.HasPrefix(code, "tntfleet2_") || !strings.Contains(said.String(), "no recovery key yet") {
		t.Fatalf("enroll: %v\n%s\n%s", err, code, said)
	}
}

func TestFleetInitWrongRecoveryIdentity(t *testing.T) {
	other, _, err := shadow.NewRecovery()
	if err != nil {
		t.Fatal(err)
	}
	var stranger string
	_ = other.With(func(p []byte) error { stranger = string(p); return nil })
	_ = other.Release()
	for name, answers := range map[string][]string{
		"another recovery identity":            {stranger, stranger, stranger},
		"not an identity":                      {"AGE-SECRET-KEY-1NOTONE", "age1publichalf", "password"},
		"the identity cut short":               {"cut", "cut", "cut"},
		"Enter alone":                          {""},
		"wrong, then Enter alone":              {stranger, ""},
		"the identity in lower case, and more": {"lower", "lower", "lower"},
	} {
		t.Run(name, func(t *testing.T) {
			l := newFleetLab(t)
			said := notes(t)
			op := operator(answers)
			withOperator(t, func() (*recoveryTerminal, error) {
				term, err := op.open()
				read := term.read
				term.read = func() (*secrets.LockedBuffer, error) {
					op.mu.Lock()
					next := ""
					if len(op.answers) > 0 {
						next = op.answers[0]
					}
					shownID := identityOnScreen.FindString(op.screen.String())
					op.mu.Unlock()
					switch next {
					case "cut":
						op.mu.Lock()
						op.answers[0] = shownID[:len(shownID)-1]
						op.mu.Unlock()
					case "lower":
						op.mu.Lock()
						op.answers[0] = strings.ToLower(shownID) + "x"
						op.mu.Unlock()
					}
					return read()
				}
				return term, err
			})
			out, err := l.run("init", "--listen", "127.0.0.1:0")
			if !errors.Is(err, errRecoveryNotSetUp) {
				t.Fatalf("init: %v\n%s", err, out)
			}
			if rec, _, _ := fleet.Open(l.cfg).Recovery(); rec != "" {
				t.Fatalf("a recovery key was recorded: %q", rec)
			}
			if n := len(identityOnScreen.FindAllString(op.shown(), -1)); n != 1 {
				t.Fatalf("the identity was shown %d times", n)
			}
			if strings.Contains(out+said.String(), "AGE-SECRET-KEY") {
				t.Fatal("the identity reached standard output or the notes")
			}
			if !strings.Contains(said.String(), "is void") {
				t.Fatalf("the operator was not told: %s", said)
			}
		})
	}
}

func TestFleetInitMakesTheKeysOnce(t *testing.T) {
	l := newFleetLab(t)
	op := operator(nil)
	withOperator(t, op.open)
	before := time.Now().Add(-time.Second)
	out := l.must("init", "--listen", "127.0.0.1:0")
	rec, proven, err := fleet.Open(l.cfg).Recovery()
	if err != nil || !strings.HasPrefix(rec, "age1") || proven.Before(before) {
		t.Fatalf("recorded: %q %v %v", rec, proven, err)
	}
	if !strings.Contains(out, "recovery key   proven") || strings.Contains(out, "AGE-SECRET-KEY") {
		t.Fatalf("init said:\n%s", out)
	}
	if n := len(identityOnScreen.FindAllString(op.shown(), -1)); n != 1 {
		t.Fatalf("the identity was shown %d times", n)
	}
	shownID := identityOnScreen.FindString(op.shown())
	assertNowhere(t, shownID, l.cfg, l.data)
	key := readRaw(t, fleet.KeyPath(l.cfg))
	again := l.must("init")
	if op.opened != 1 || !bytes.Equal(key, readRaw(t, fleet.KeyPath(l.cfg))) || !strings.Contains(again, "recovery key   proven") {
		t.Fatalf("a second init opened the terminal %d times or replaced the key\n%s", op.opened, again)
	}
	if r2, _, _ := fleet.Open(l.cfg).Recovery(); r2 != rec {
		t.Fatal("a second init replaced the recovery key")
	}
}

func TestFleetRecoveryKeyNeverProven(t *testing.T) {
	l := newFleetLab(t)
	op := operator(nil)
	withOperator(t, op.open)
	l.must("init", "--listen", "127.0.0.1:0")
	kept := identityOnScreen.FindString(op.shown())
	store := fleet.Open(l.cfg)
	rec, _, err := store.Recovery()
	if err != nil || kept == "" {
		t.Fatal(err)
	}
	if err := store.SetRecovery(rec, time.Time{}); err != nil {
		t.Fatal(err)
	}
	e := &doctorEnv{c: l.c}
	r := checkFleetKeys(context.Background(), e)
	if r.Status != statusWarn || !strings.Contains(r.Detail, "the recovery key was never proven") ||
		r.Fix != "tenant fleet init, at a terminal: it asks for the recovery identity you kept and proves it" {
		t.Fatalf("doctor on an unproven recovery key: %s %q fix %q", r.Status.tag(), r.Detail, r.Fix)
	}
	other, _, err := shadow.NewRecovery()
	if err != nil {
		t.Fatal(err)
	}
	var stranger string
	_ = other.With(func(p []byte) error { stranger = string(p); return nil })
	_ = other.Release()
	said := notes(t)
	asked := operator([]string{stranger, stranger, stranger})
	withOperator(t, asked.open)
	if _, err := l.run("init"); !errors.Is(err, errRecoveryNotSetUp) || !strings.Contains(said.String(), "still not proven") {
		t.Fatalf("init given another identity: %v, %s", err, said)
	}
	if _, proven, _ := store.Recovery(); !proven.IsZero() {
		t.Fatal("another identity was taken as the proof")
	}
	asked = operator([]string{stranger, kept})
	withOperator(t, asked.open)
	key := readRaw(t, fleet.KeyPath(l.cfg))
	out := l.must("init")
	if r2, proven, _ := store.Recovery(); r2 != rec || proven.IsZero() || !strings.Contains(out, "recovery key   proven") {
		t.Fatalf("after the identity was given: %q %v\n%s", r2, proven, out)
	}
	if identityOnScreen.MatchString(asked.shown()) || !bytes.Equal(key, readRaw(t, fleet.KeyPath(l.cfg))) {
		t.Fatal("proving the recovery key showed an identity or made a new key")
	}
	if r := checkFleetKeys(context.Background(), e); r.Status == statusWarn && strings.Contains(r.Detail, "never proven") || !strings.Contains(r.Detail, "the recovery key was proven") {
		t.Fatalf("doctor after the proof: %s %q", r.Status.tag(), r.Detail)
	}
}

func TestFleetMadeBeforeMemory(t *testing.T) {
	l := newFleetLab(t)
	lc, err := loadLaunchConfig(l.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := persistLaunchConfig(l.cfg, lc, func(lc *launchConfig) { lc.Fleet.Listen = "127.0.0.1:0" }); err != nil {
		t.Fatal(err)
	}
	if _, err := fleet.MintIdentity(fleet.MasterIdentityPath(l.cfg)); err != nil {
		t.Fatal(err)
	}
	if err := fleet.Open(l.cfg).SetAddresses([]string{"127.0.0.1:9"}); err != nil {
		t.Fatal(err)
	}
	if out := l.must("list"); !strings.Contains(out, "no machines yet") {
		t.Fatalf("list on an old fleet:\n%s", out)
	}
	l.stop = startFleetHub(context.Background(), l.c, "serve", newApprovalBroker(quietLog), l.tell, quietLog)
	if fleetManager() == nil {
		t.Fatal("an old fleet was not taken")
	}
	if _, detail := fleetMemoryState("m0123456789abcdef"); !strings.Contains(detail, "unavailable") {
		t.Fatalf("an old fleet's memory: %q", detail)
	}
	l.must("init")
	if _, err := os.Stat(fleet.KeyPath(l.cfg)); err != nil {
		t.Fatal("init did not make the fleet key of an old fleet")
	}
	eventually(t, "the running master opens the memory once init made the keys", func() bool {
		_, detail := fleetMemoryState("m0123456789abcdef")
		return strings.Contains(detail, "not compared yet")
	})
}

type memLab struct {
	*fleetLab
	ch     labChild
	copies *shadow.ChildStore
	stop   func()
}

type countingEmbedder struct{}

func (countingEmbedder) Embed(_ context.Context, texts []string) ([][]float32, error) {
	out := make([][]float32, len(texts))
	for i := range texts {
		out[i] = []float32{1, 0.5, 0.25}
	}
	return out, nil
}

func newMemLab(t *testing.T) *memLab {
	t.Helper()
	prevEvery, prevOpt, prevEmb := fleetMemoryEvery, fleetShadowOptions, fleetEmbedder.Load()
	fleetMemoryEvery, fleetShadowOptions = time.Hour, shadow.Options{FlushAfter: 50 * time.Millisecond}
	setFleetEmbedder(countingEmbedder{})
	t.Cleanup(func() {
		fleetMemoryEvery, fleetShadowOptions = prevEvery, prevOpt
		fleetEmbedder.Store(prevEmb)
	})
	l := &memLab{fleetLab: newFleetLab(t)}
	l.master()
	l.ch = l.enroll("web1", fleet.Reported{})
	l.confirm("web1", l.ch)
	var err error
	if l.copies, err = shadow.OpenChildStore(filepath.Join(l.ch.dir, "memory")); err != nil {
		t.Fatal(err)
	}
	l.connect()
	eventually(t, "the inventory taken at confirmation is recorded", func() bool {
		_, err := os.Lstat(filepath.Join(fleetShadowDir(l.data), l.ch.id, inventoryMark))
		return errors.Is(err, fs.ErrNotExist)
	})
	return l
}

func (l *memLab) connect() {
	l.t.Helper()
	client, err := fleet.NewClient(fleet.ClientConfig{Dir: l.ch.dir, Tools: &labTools{}, Version: "1.2.3", User: "root", Memory: l.copies, Log: quietLog})
	if err != nil {
		l.t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		_ = client.Run(ctx)
		close(done)
	}()
	l.stop = func() {
		cancel()
		<-done
	}
	l.t.Cleanup(l.disconnect)
	eventually(l.t, "the machine is online", func() bool { return online(fleetManager(), l.ch.id) })
}

func (l *memLab) disconnect() {
	if l.stop != nil {
		l.stop()
		l.stop = nil
		eventually(l.t, "the machine is offline", func() bool { return !online(fleetManager(), l.ch.id) })
	}
}

func (l *memLab) mem() *fleetMemory {
	l.t.Helper()
	h := theFleet.Load()
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.mem == nil {
		l.t.Fatalf("the hub's memory is not open: %s", h.memProblem)
	}
	return h.mem
}

func (l *memLab) note(text string) {
	l.t.Helper()
	ctx := context.Background()
	p, err := l.mem().shadows.Acquire(ctx, l.ch.id)
	if err != nil {
		l.t.Fatal(err)
	}
	defer p.Release()
	long := time.Unix(1_600_000_000, 0)
	if _, err := p.Semantic.Insert(ctx, &semantic.Fact{AgentID: "main", Fact: text, FirstSeen: long, LastConfirmed: long,
		EmbedderID: "embedder", Embedding: []float32{1, 2, 3}}); err != nil {
		l.t.Fatal(err)
	}
}

func (l *memLab) facts() (string, int) {
	l.t.Helper()
	p, err := l.mem().shadows.Acquire(context.Background(), l.ch.id)
	if err != nil {
		l.t.Fatal(err)
	}
	defer p.Release()
	all, err := p.Semantic.List(context.Background(), semantic.ListFilter{})
	if err != nil {
		l.t.Fatal(err)
	}
	var out []string
	bare := 0
	for _, f := range all {
		if o, _, _ := p.Semantic.Origin(context.Background(), f.ID); strings.TrimPrefix(o.Job, shadow.RecoveredOrigin) == originInventory {
			continue
		}
		out = append(out, f.Fact)
		if len(f.Embedding) == 0 {
			bare++
		}
	}
	slices.Sort(out)
	return strings.Join(out, " | "), bare
}

func (l *memLab) mint() shadow.Copy {
	l.t.Helper()
	c, _, err := l.mem().shadows.Mint(context.Background(), l.ch.id)
	if err != nil {
		l.t.Fatal(err)
	}
	return c
}

func (l *memLab) compare(want, detail string) {
	l.t.Helper()
	l.mem().kick(l.ch.id)
	l.await(want, detail)
}

func (l *memLab) await(want, detail string) {
	l.t.Helper()
	var state, got string
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if state, got = fleetMemoryState(l.ch.id); state == want && strings.Contains(got, detail) {
			m := l.mem()
			m.mu.Lock()
			busy := m.syncing[l.ch.id]
			m.mu.Unlock()
			if !busy {
				return
			}
		}
		if time.Now().After(deadline) {
			l.t.Fatalf("the machine's memory is %q (%s), want %q with %q\n%v", state, got, want, detail, l.told())
		}
	}
}

func (l *memLab) reopen(mutate func()) {
	l.t.Helper()
	h := theFleet.Load()
	h.mu.Lock()
	mem := h.mem
	h.mem, h.memInputs, h.memProblem = nil, "", ""
	if mem != nil {
		mem.close()
	}
	if mutate != nil {
		mutate()
	}
	h.mu.Unlock()
	eventually(l.t, "the hub opens the memory again", func() bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		return h.mem != nil
	})
}

func (l *memLab) childFiles() map[string][]byte {
	l.t.Helper()
	out := map[string][]byte{}
	dir := filepath.Join(l.ch.dir, "memory")
	entries, err := os.ReadDir(dir)
	if err != nil {
		l.t.Fatal(err)
	}
	for _, e := range entries {
		out[e.Name()] = readRaw(l.t, filepath.Join(dir, e.Name()))
	}
	return out
}

func (l *memLab) gens() string {
	l.t.Helper()
	copies, err := l.copies.List()
	if err != nil {
		l.t.Fatal(err)
	}
	var out []string
	for _, c := range copies {
		s := strconv.FormatUint(c.Gen, 10)
		if !c.OK {
			s += "!"
		}
		out = append(out, s)
	}
	return strings.Join(out, " ")
}

func readRaw(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func assertNowhere(t *testing.T, text string, dirs ...string) {
	t.Helper()
	for _, dir := range dirs {
		_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			if b, err := os.ReadFile(path); err == nil && bytes.Contains(b, []byte(text)) {
				t.Errorf("%s holds %q", path, text)
			}
			return nil
		})
	}
}

func TestFleetMemoryEqualAndMasterNewer(t *testing.T) {
	l := newMemLab(t)
	l.compare(memoryInStep, "no memory of this machine is kept yet")
	l.note("web1 runs nginx")
	c1 := l.mint()
	l.compare(memoryInStep, "generation 1 on both sides")
	if got := l.gens(); got != "1" {
		t.Fatalf("the machine keeps %q", got)
	}
	if _, err := l.copies.Get(c1); err != nil {
		t.Fatalf("the machine's copy: %v", err)
	}
	before := l.childFiles()
	l.compare(memoryInStep, "generation 1 on both sides")
	if after := l.childFiles(); len(after) != len(before) {
		t.Fatal("an equal comparison changed the machine's copies")
	}
	l.disconnect()
	l.note("web1's /var fills up")
	l.mem().pass()
	l.await(memoryBehind, "generation 2")
	l.connect()
	l.await(memoryInStep, "generation 2 on both sides")
	if got := l.gens(); got != "2 1" {
		t.Fatalf("the machine keeps %q", got)
	}
	assertNowhere(t, "nginx", l.ch.dir, l.data)
}

func TestFleetMemoryTheChildsCopiesReturn(t *testing.T) {
	l := newMemLab(t)
	l.note("web1 runs nginx")
	l.mint()
	l.compare(memoryInStep, "generation 1 on both sides")
	for name := range l.childFiles() {
		if err := os.Remove(filepath.Join(l.ch.dir, "memory", name)); err != nil {
			t.Fatal(err)
		}
	}
	l.disconnect()
	l.connect()
	l.await(memoryInStep, "generation 1 on both sides")
	if got := l.gens(); got != "1" {
		t.Fatalf("after its copies were deleted the machine keeps %q", got)
	}
}

func TestFleetMemoryTheShadowIsRebuilt(t *testing.T) {
	for name, lose := range map[string]func(dir string){
		"deleted": func(dir string) { _ = os.Remove(filepath.Join(dir, "shadow.snap")) },
		"damaged": func(dir string) {
			p := filepath.Join(dir, "shadow.snap")
			b, _ := os.ReadFile(p)
			b[len(b)/2] ^= 1
			_ = os.WriteFile(p, b, 0o600)
		},
	} {
		t.Run(name, func(t *testing.T) {
			l := newMemLab(t)
			l.note("web1 runs nginx")
			l.note("web1's /var fills up")
			l.mint()
			l.compare(memoryInStep, "generation 1 on both sides")
			l.reopen(func() { lose(filepath.Join(fleetShadowDir(l.data), l.ch.id)) })
			if _, err := fleetShadow(context.Background(), l.ch.id); name == "damaged" && !errors.Is(err, shadow.ErrDamaged) {
				t.Fatalf("the damaged shadow: %v", err)
			}
			eventually(t, "the shadow is rebuilt", func() bool {
				p, err := fleetShadow(context.Background(), l.ch.id)
				if err == nil {
					p.Release()
				}
				return err == nil
			})
			l.await(memoryInStep, "generation 1 on both sides")
			if got, bare := l.facts(); got != "web1 runs nginx | web1's /var fills up" || bare != 0 {
				t.Fatalf("the rebuilt shadow holds %q, %d facts without a vector", got, bare)
			}
			if name == "damaged" && !hasFiles(filepath.Join(fleetShadowDir(l.data), l.ch.id, "aside")) {
				t.Fatal("the damaged snapshot was not kept aside")
			}
			l.reopen(nil)
			if _, bare := l.facts(); bare != 0 {
				t.Fatalf("after a reopen %d facts have no vector", bare)
			}
		})
	}
}

func TestFleetMemoryRestoreFromAnOlderBackup(t *testing.T) {
	l := newMemLab(t)
	dir := fleetShadowDir(l.data)
	l.note("one")
	l.mint()
	l.compare(memoryInStep, "generation 1")
	backup := t.TempDir()
	l.reopen(func() { copyTree(t, dir, backup) })
	l.note("two")
	l.mint()
	l.compare(memoryInStep, "generation 2")
	l.reopen(func() { restoreTree(t, backup, dir) })
	l.await(memoryInStep, "generation 2 on both sides")
	if got, _ := l.facts(); got != "one | two" {
		t.Fatalf("after the restore the shadow holds %q", got)
	}
	if aside := filepath.Join(dir, l.ch.id, "aside"); !hasFiles(aside) {
		var tree []string
		_ = filepath.WalkDir(dir, func(p string, _ fs.DirEntry, _ error) error { tree = append(tree, p); return nil })
		t.Fatalf("the shadow the restore had was not kept aside: %v", tree)
	}

	l.disconnect()
	l.reopen(func() { restoreTree(t, backup, dir) })
	l.note("written after the restore")
	if c := l.mint(); c.Gen != 2 {
		t.Fatalf("the restored master's next generation is %d", c.Gen)
	}
	l.connect()
	l.await(memoryInStep, "generation 2 on both sides")
	if got, _ := l.facts(); got != "one | two" {
		t.Fatalf("the machine's generation 2 did not stand: %q", got)
	}
	told := strings.Join(l.told(), "\n")
	if !strings.Contains(told, "the machine's copy stands") || !strings.Contains(told, "kept aside") {
		t.Fatalf("the operator was not told:\n%s", told)
	}
}

func copyTree(t *testing.T, from, to string) {
	t.Helper()
	if err := os.CopyFS(to, os.DirFS(from)); err != nil {
		t.Fatal(err)
	}
}

func restoreTree(t *testing.T, from, dir string) {
	t.Helper()
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	copyTree(t, from, dir)
	_ = os.Remove(filepath.Join(dir, ".shadows.lock"))
}

func hasFiles(dir string) bool {
	entries, _ := os.ReadDir(dir)
	return len(entries) > 0
}

func childCopyName(t *testing.T, s *shadow.ChildStore, gen uint64) string {
	t.Helper()
	copies, err := s.List()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range copies {
		if c.Gen == gen {
			return c.KeyID + "." + strconv.FormatUint(c.Gen, 10) + "." + c.Hash + ".snap"
		}
	}
	t.Fatalf("no copy of generation %d", gen)
	return ""
}

func FuzzRecordedMemoryState(f *testing.F) {
	for _, seed := range []string{
		`{"m0123456789abcdef":{"state":"in_step","detail":"generation 2 on both sides","at":"2026-11-19T10:00:00Z"}}`,
		`{"m0123456789abcdef":{"state":"\u001b[2Jowned","detail":"\u001b]0;title\u0007\nsecond line","at":"x"}}`,
		`{"m0123456789abcdef":null}`, `[]`, `null`, ``, `{`, strings.Repeat("A", 5<<20),
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		data := t.TempDir()
		if err := os.MkdirAll(fleetShadowDir(data), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fleetMemoryStatesPath(data), raw, 0o600); err != nil {
			t.Fatal(err)
		}
		state, detail := recordedMemoryState(data, "m0123456789abcdef")
		switch state {
		case memoryUnknown, memoryInStep, memoryBehind, memoryNeedsKey:
		default:
			t.Fatalf("an unknown state is shown: %q", state)
		}
		if strings.ContainsFunc(detail, func(r rune) bool { return !unicode.IsPrint(r) }) || !utf8.ValidString(detail) {
			t.Fatalf("the detail is not one line of printable text: %q", detail)
		}
	})
}
