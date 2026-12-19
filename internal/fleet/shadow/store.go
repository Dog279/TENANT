package shadow

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"time"

	"filippo.io/age"

	"tenant/internal/datalock"
	"tenant/internal/fsperm"
	"tenant/internal/memory/episodic"
	"tenant/internal/memory/semantic"
)

var (
	ErrInUse  = errors.New("shadow: the machine's memory is in use")
	ErrClosed = errors.New("shadow: the store is closed")
)

const (
	shadowFile = "shadow.snap"
	childFile  = "child.snap"
	asideDir   = "aside"
	lockFile   = ".shadows.lock"
	asideKeep  = 30 * 24 * time.Hour
	busyWait   = 100 * time.Millisecond
	passLimit  = 2 * time.Minute
)

type Options struct {
	FlushAfter time.Duration
	IdleAfter  time.Duration
	OnError    func(host string, err error)
}

type Store struct {
	dir  string
	key  *Key
	to   []age.Recipient
	opt  Options
	lock *datalock.Lock

	mu      sync.Mutex
	hosts   map[string]*shadow
	damaged map[string]bool
	closed  bool
	stop    chan struct{}
	done    chan struct{}
}

type shadow struct {
	host string

	refs     int
	lastUsed time.Time

	mu       sync.Mutex
	episodic *memDB
	semantic *memDB
	pair     Pair
	fresh    bool
	gen      uint64
	minted   string
	seen     [2]int64
	disk     recorded
	content  string
}

type recorded struct {
	changes [2]int64
	gen     uint64
	minted  string
}

type Pair struct {
	Episodic *episodic.Store
	Semantic *semantic.Store

	release func()
}

func (p *Pair) Release() {
	if p.release != nil {
		p.release()
	}
}

func OpenStore(dir string, key *Key, recovery string, opt Options) (*Store, error) {
	rec, err := age.ParseX25519Recipient(recovery)
	if err != nil {
		return nil, fmt.Errorf("shadow: recovery recipient: %w", err)
	}
	if opt.FlushAfter <= 0 {
		opt.FlushAfter = 3 * time.Second
	}
	if opt.IdleAfter <= 0 {
		opt.IdleAfter = 10 * time.Minute
	}
	if err := fsperm.MkdirAll(dir); err != nil {
		return nil, fmt.Errorf("shadow: %w", err)
	}
	lock, err := datalock.ExclusiveFile(filepath.Join(dir, lockFile))
	if err != nil {
		return nil, fmt.Errorf("shadow: another process holds the fleet's memory: %w", err)
	}
	s := &Store{
		dir: dir, key: key, to: []age.Recipient{key.recipient(), rec}, opt: opt, lock: lock,
		hosts: map[string]*shadow{}, damaged: map[string]bool{},
		stop: make(chan struct{}), done: make(chan struct{}),
	}
	go s.run()
	return s, nil
}

func (s *Store) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	all := s.shadows()
	s.mu.Unlock()
	close(s.stop)
	<-s.done
	var errs []error
	for _, sh := range all {
		sh.mu.Lock()
		if sh.episodic != nil {
			ctx, cancel := context.WithTimeout(context.Background(), passLimit)
			errs = append(errs, s.settle(ctx, sh))
			cancel()
			sh.unload()
		}
		sh.mu.Unlock()
	}
	return errors.Join(append(errs, s.lock.Release())...)
}

func (s *Store) Acquire(ctx context.Context, host string) (*Pair, error) {
	sh, err := s.hold(host)
	if err != nil {
		return nil, err
	}
	sh.mu.Lock()
	defer sh.mu.Unlock()
	if err := s.ensure(ctx, sh); err != nil {
		s.letGo(sh)
		return nil, err
	}
	p := sh.pair
	p.release = sync.OnceFunc(func() { s.letGo(sh) })
	return &p, nil
}

func (s *Store) hold(host string) (*shadow, error) {
	if !validHost(host) {
		return nil, fmt.Errorf("shadow: %q is not a machine id", host)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, ErrClosed
	}
	sh := s.hosts[host]
	if sh == nil {
		sh = &shadow{host: host}
		s.hosts[host] = sh
	}
	sh.refs++
	return sh, nil
}

func (s *Store) letGo(sh *shadow) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sh.refs--
	sh.lastUsed = time.Now()
}

func (s *Store) exclusive(host string) (sh *shadow, done func(), err error) {
	if sh, err = s.hold(host); err != nil {
		return nil, nil, err
	}
	sh.mu.Lock()
	done = func() {
		sh.mu.Unlock()
		s.letGo(sh)
	}
	s.mu.Lock()
	busy, closed := sh.refs > 1, s.closed
	s.mu.Unlock()
	switch {
	case closed:
		done()
		return nil, nil, ErrClosed
	case busy:
		done()
		return nil, nil, ErrInUse
	}
	return sh, done, nil
}

func (s *Store) hostDir(host string) string { return filepath.Join(s.dir, host) }

func (s *Store) Loaded() []string {
	s.mu.Lock()
	all := s.shadows()
	s.mu.Unlock()
	var hosts []string
	for _, sh := range all {
		sh.mu.Lock()
		if sh.episodic != nil {
			hosts = append(hosts, sh.host)
		}
		sh.mu.Unlock()
	}
	slices.Sort(hosts)
	return hosts
}

func (s *Store) shadows() []*shadow {
	all := make([]*shadow, 0, len(s.hosts))
	for _, sh := range s.hosts {
		all = append(all, sh)
	}
	return all
}

func (s *Store) ensure(ctx context.Context, sh *shadow) error {
	if sh.episodic != nil {
		return nil
	}
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return ErrClosed
	}
	return s.load(ctx, sh)
}

func (s *Store) load(ctx context.Context, sh *shadow) error {
	dir := s.hostDir(sh.host)
	var ep, sem *memDB
	sh.gen, sh.minted, sh.fresh = 0, "", false
	f, err := os.Open(filepath.Join(dir, shadowFile))
	switch {
	case err == nil:
		snap, err := openSnapshot(ctx, f, s.key, sh.host)
		_ = f.Close()
		if err != nil {
			return s.unreadable(sh.host, err)
		}
		ep, sem = snap.episodic, snap.semantic
		sh.gen, sh.minted = snap.Gen, snap.Content
	case !errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("shadow: %s: %w", sh.host, err)
	case s.remains(sh.host):
		return s.unreadable(sh.host, fmt.Errorf("%w: the master's snapshot is gone", ErrDamaged))
	default:
		if ep, err = openMem(ctx, nil, false); err != nil {
			return err
		}
		if sem, err = openMem(ctx, nil, false); err != nil {
			_ = ep.Close()
			return err
		}
		sh.fresh = true
	}
	onDisk := recorded{gen: sh.gen, minted: sh.minted}
	if c, _, err := s.newest(sh.host); err == nil && c.Gen > sh.gen {
		sh.gen, sh.minted = c.Gen, ""
	}
	pair, err := openStores(ep, sem)
	if err != nil {
		return s.unreadable(sh.host, err)
	}
	if err := s.install(ctx, sh, ep, sem, pair); err != nil {
		return err
	}
	sh.disk.gen, sh.disk.minted = onDisk.gen, onDisk.minted
	return nil
}

func openStores(ep, sem *memDB) (Pair, error) {
	es, err := episodic.OpenDB(ep.DB)
	if err != nil {
		_ = sem.Close()
		return Pair{}, fmt.Errorf("%w: %v", ErrDamaged, err)
	}
	ss, err := semantic.OpenDB(sem.DB)
	if err != nil {
		_ = ep.Close()
		return Pair{}, fmt.Errorf("%w: %v", ErrDamaged, err)
	}
	return Pair{Episodic: es, Semantic: ss}, nil
}

func (s *Store) install(ctx context.Context, sh *shadow, ep, sem *memDB, pair Pair) (err error) {
	sh.episodic, sh.semantic, sh.pair = ep, sem, pair
	if sh.seen, err = sh.changes(ctx); err != nil {
		sh.unload()
		return fmt.Errorf("shadow: %s: %w", sh.host, err)
	}
	sh.disk, sh.content = recorded{sh.seen, sh.gen, sh.minted}, ""
	s.mu.Lock()
	delete(s.damaged, sh.host)
	s.mu.Unlock()
	return nil
}

func (s *Store) unreadable(host string, err error) error {
	if errors.Is(err, ErrDamaged) || errors.Is(err, ErrForeignKey) {
		s.mu.Lock()
		s.damaged[host] = true
		s.mu.Unlock()
	}
	return fmt.Errorf("shadow: %s: %w", host, err)
}

func (s *Store) remains(host string) bool {
	if _, err := os.Lstat(filepath.Join(s.hostDir(host), childFile)); err == nil {
		return true
	}
	entries, _ := os.ReadDir(filepath.Join(s.hostDir(host), asideDir))
	return len(entries) > 0
}

func (sh *shadow) unload() {
	_ = sh.episodic.Close()
	_ = sh.semantic.Close()
	sh.episodic, sh.semantic, sh.pair = nil, nil, Pair{}
}

func (sh *shadow) changes(ctx context.Context) (n [2]int64, err error) {
	if n[0], err = sh.episodic.changes(ctx); err == nil {
		n[1], err = sh.semantic.changes(ctx)
	}
	return n, err
}

func (s *Store) flush(ctx context.Context, sh *shadow) error {
	content, err := contentHash(ctx, sh.episodic.DB, sh.semantic.DB)
	if err != nil {
		return err
	}
	ep, n0, err := sh.episodic.serialize(ctx)
	if err != nil {
		return err
	}
	sem, n1, err := sh.semantic.serialize(ctx)
	if err != nil {
		return err
	}
	blob, err := seal(meta{Host: sh.host, KeyID: s.key.id, Gen: sh.gen, Content: sh.minted, Embeddings: true}, ep, sem, s.to, s.key)
	if err != nil {
		return err
	}
	if err := s.write(sh.host, shadowFile, blob); err != nil {
		return err
	}
	sh.disk, sh.content, sh.fresh = recorded{[2]int64{n0, n1}, sh.gen, sh.minted}, content, false
	return nil
}

func (s *Store) write(host, name string, data []byte) error {
	if err := fsperm.MkdirAll(s.hostDir(host)); err != nil {
		return err
	}
	var err error
	for try := range 5 {
		time.Sleep(time.Duration(try) * 20 * time.Millisecond)
		if err = replaceFile(filepath.Join(s.hostDir(host), name), data); !errors.Is(err, fs.ErrPermission) {
			break
		}
	}
	return err
}

var replaceFile = fsperm.Replace

func (s *Store) Flush(ctx context.Context, host string) error {
	sh, err := s.hold(host)
	if err != nil {
		return err
	}
	defer s.letGo(sh)
	sh.mu.Lock()
	defer sh.mu.Unlock()
	if sh.episodic == nil {
		return nil
	}
	return s.flushIfChanged(ctx, sh)
}

func (s *Store) flushIfChanged(ctx context.Context, sh *shadow) error {
	n, err := sh.changes(ctx)
	if err != nil || (recorded{n, sh.gen, sh.minted}) == sh.disk {
		return err
	}
	return s.flush(ctx, sh)
}

func (s *Store) Mint(ctx context.Context, host string) (Copy, bool, error) {
	sh, err := s.hold(host)
	if err != nil {
		return Copy{}, false, err
	}
	defer s.letGo(sh)
	sh.mu.Lock()
	defer sh.mu.Unlock()
	if sh.episodic == nil {
		c, _, _ := s.newest(host)
		return c, false, nil
	}
	return s.mint(ctx, sh)
}

func (s *Store) mint(ctx context.Context, sh *shadow) (Copy, bool, error) {
	content, err := contentHash(ctx, sh.episodic.DB, sh.semantic.DB)
	if err != nil {
		return Copy{}, false, err
	}
	if sh.gen > 0 && content == sh.minted {
		if c, _, err := s.newest(sh.host); err == nil && c.Gen == sh.gen {
			return c, false, s.flushIfChanged(ctx, sh)
		}
	}
	if n, err := sh.changes(ctx); err != nil {
		return Copy{}, false, err
	} else if sh.fresh && n == sh.disk.changes {
		return Copy{}, false, nil
	}
	if sh.gen >= maxGen {
		return Copy{}, false, errors.New("shadow: out of generation numbers")
	}
	ep, _, err := sh.episodic.serialize(ctx)
	if err != nil {
		return Copy{}, false, err
	}
	sem, _, err := sh.semantic.serialize(ctx)
	if err != nil {
		return Copy{}, false, err
	}
	if ep, err = withoutEmbeddings(ctx, ep); err != nil {
		return Copy{}, false, err
	}
	if sem, err = withoutEmbeddings(ctx, sem); err != nil {
		return Copy{}, false, err
	}
	gen := sh.gen + 1
	blob, err := seal(meta{Host: sh.host, KeyID: s.key.id, Gen: gen, Content: content}, ep, sem, s.to, s.key)
	if err != nil {
		return Copy{}, false, err
	}
	if _, err := os.Lstat(filepath.Join(s.hostDir(sh.host), childFile)); err == nil {
		if _, _, err := s.newest(sh.host); err != nil {
			if _, err := s.setAside(sh.host, childFile); err != nil {
				return Copy{}, false, err
			}
		}
	}
	if err := s.write(sh.host, childFile, blob); err != nil {
		return Copy{}, false, err
	}
	sh.gen, sh.minted = gen, content
	return Copy{KeyID: s.key.id, Gen: gen, Hash: Hash(blob), OK: true}, true, s.flush(ctx, sh)
}

func (s *Store) Newest(host string) (Copy, []byte, error) {
	sh, err := s.hold(host)
	if err != nil {
		return Copy{}, nil, err
	}
	defer s.letGo(sh)
	sh.mu.Lock()
	defer sh.mu.Unlock()
	return s.newest(host)
}

func (s *Store) Skip(ctx context.Context, host string, past uint64) (Copy, error) {
	sh, err := s.hold(host)
	if err != nil {
		return Copy{}, err
	}
	defer s.letGo(sh)
	sh.mu.Lock()
	defer sh.mu.Unlock()
	if err := s.ensure(ctx, sh); err != nil {
		return Copy{}, err
	}
	if past >= maxGen {
		return Copy{}, errors.New("shadow: out of generation numbers")
	}
	sh.gen, sh.minted, sh.fresh = max(sh.gen, past), "", false
	c, _, err := s.mint(ctx, sh)
	return c, err
}

func (s *Store) newest(host string) (Copy, []byte, error) {
	blob, err := readBounded(filepath.Join(s.hostDir(host), childFile))
	if errors.Is(err, fs.ErrNotExist) {
		return Copy{}, nil, ErrNoCopy
	}
	if err != nil {
		return Copy{}, nil, fmt.Errorf("shadow: %s: %w", host, err)
	}
	keyID, gen, err := Peek(blob)
	if err != nil || keyID != s.key.id || gen == 0 {
		return Copy{}, nil, ErrNoCopy
	}
	return Copy{KeyID: keyID, Gen: gen, Hash: Hash(blob), OK: true}, blob, nil
}

func readBounded(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	blob, err := io.ReadAll(io.LimitReader(f, MaxSnapshotBytes+1))
	if err == nil && len(blob) > MaxSnapshotBytes {
		err = fmt.Errorf("%w: over the size limit", ErrDamaged)
	}
	return blob, err
}

func (s *Store) State(host string) (Master, error) {
	sh, err := s.hold(host)
	if err != nil {
		return Master{}, err
	}
	defer s.letGo(sh)
	sh.mu.Lock()
	defer sh.mu.Unlock()
	m := Master{KeyID: s.key.id}
	if c, _, err := s.newest(host); err == nil {
		m.Gen, m.Hash = c.Gen, c.Hash
	}
	if sh.episodic != nil {
		m.ShadowOK = true
		return m, nil
	}
	s.mu.Lock()
	damaged := s.damaged[host]
	s.mu.Unlock()
	keyOf := func(name string) (keyID string, err error) {
		f, err := os.Open(filepath.Join(s.hostDir(host), name))
		if err != nil {
			return "", err
		}
		defer f.Close()
		head := make([]byte, maxHeaderLine+1)
		n, _ := io.ReadFull(f, head)
		keyID, _, err = Peek(head[:n])
		return keyID, err
	}
	keyID, err := keyOf(shadowFile)
	switch {
	case err == nil:
		m.ShadowOK = keyID == s.key.id && !damaged
		m.ShadowForeign = keyID != s.key.id
	case errors.Is(err, fs.ErrNotExist):
		m.ShadowOK = !damaged && !s.remains(host)
	case errors.Is(err, ErrDamaged):
	default:
		return Master{}, fmt.Errorf("shadow: %s: %w", host, err)
	}
	if keyID, err := keyOf(childFile); err == nil && keyID != s.key.id {
		m.ShadowForeign = true
	}
	return m, nil
}

type Adopted struct {
	Gen       uint64
	Aside     string
	Reembed   bool
	Recovered bool
}

const RecoveredOrigin = "recovered:"

func markRecovered(ctx context.Context, db *sql.DB) error {
	_, err := db.ExecContext(ctx, `UPDATE fact_origin SET job = ? || job WHERE substr(job, 1, ?) <> ?`,
		RecoveredOrigin, len(RecoveredOrigin), RecoveredOrigin)
	return err
}

func (s *Store) Adopt(ctx context.Context, host string, c Copy, blob []byte, with *Key) (Adopted, error) {
	return s.AdoptAs(ctx, host, host, c, blob, with)
}

func (s *Store) AdoptAs(ctx context.Context, host, was string, c Copy, blob []byte, with *Key) (Adopted, error) {
	if was != host && (with == nil || !with.recovery) {
		return Adopted{}, fmt.Errorf("%w: only the recovery identity reads a copy made as another machine", ErrDamaged)
	}
	if !validHost(host) {
		return Adopted{}, fmt.Errorf("shadow: %q is not a machine id", host)
	}
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return Adopted{}, ErrClosed
	}
	if len(blob) > MaxSnapshotBytes || Hash(blob) != c.Hash {
		return Adopted{}, fmt.Errorf("%w: the bytes do not match the stated hash", ErrDamaged)
	}
	k := s.key
	if with != nil {
		k = with
	}
	snap, err := readSnapshot(ctx, bytes.NewReader(blob), k, s.key, was)
	if err != nil {
		return Adopted{}, fmt.Errorf("shadow: %s: %w", host, err)
	}
	if snap.KeyID != c.KeyID || snap.Gen != c.Gen {
		snap.close()
		return Adopted{}, fmt.Errorf("%w: the snapshot is not the generation it is stated to be", ErrDamaged)
	}
	pair, err := openStores(snap.episodic, snap.semantic)
	if err != nil {
		return Adopted{}, fmt.Errorf("shadow: %s: %w", host, err)
	}
	var out Adopted
	if !snap.authentic {
		if err := markRecovered(ctx, pair.Semantic.DB()); err != nil {
			snap.close()
			return Adopted{}, fmt.Errorf("shadow: %s: %w", host, err)
		}
		out.Recovered = true
	}
	sh, done, err := s.exclusive(host)
	if err != nil {
		snap.close()
		return Adopted{}, err
	}
	defer done()
	if sh.episodic != nil {
		if err := s.flushIfChanged(ctx, sh); err != nil {
			snap.close()
			return Adopted{}, err
		}
		sh.unload()
	}
	if out.Aside, err = s.setAside(host, shadowFile); err != nil {
		snap.close()
		return Adopted{}, err
	}
	sh.gen, sh.minted, sh.fresh = snap.Gen, snap.Content, false
	if err := s.install(ctx, sh, snap.episodic, snap.semantic, pair); err != nil {
		return Adopted{}, err
	}
	sh.disk = recorded{changes: [2]int64{-1, -1}}
	out.Reembed = !snap.Embeddings
	if snap.KeyID == s.key.id && !snap.Embeddings {
		if err := s.write(host, childFile, blob); err != nil {
			return out, err
		}
		err = s.flush(ctx, sh)
	} else {
		sh.minted = ""
		_, _, err = s.mint(ctx, sh)
	}
	out.Gen = sh.gen
	s.sweepAside(host)
	return out, err
}

func (s *Store) setAside(host, name string) (string, error) {
	from := filepath.Join(s.hostDir(host), name)
	if _, err := os.Lstat(from); errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	dir := filepath.Join(s.hostDir(host), asideDir)
	if err := fsperm.MkdirAll(dir); err != nil {
		return "", err
	}
	now := time.Now()
	to := filepath.Join(dir, strconv.FormatInt(now.UnixNano(), 10)+"-"+name)
	if err := os.Rename(from, to); err != nil {
		return "", err
	}
	_ = os.Chtimes(to, now, now)
	return to, nil
}

func (s *Store) sweepAside(host string) {
	dir := filepath.Join(s.hostDir(host), asideDir)
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if info, err := e.Info(); err == nil && info.Mode().IsRegular() && time.Since(info.ModTime()) > asideKeep {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}

func (s *Store) RemoveAside(host string) error {
	if !validHost(host) {
		return fmt.Errorf("shadow: %q is not a machine id", host)
	}
	return os.RemoveAll(filepath.Join(s.hostDir(host), asideDir))
}

func (s *Store) Remove(host string) error {
	sh, done, err := s.exclusive(host)
	if err != nil {
		return err
	}
	defer done()
	if sh.episodic != nil {
		sh.unload()
	}
	s.mu.Lock()
	delete(s.damaged, host)
	s.mu.Unlock()
	return os.RemoveAll(s.hostDir(host))
}

func (s *Store) Archive(ctx context.Context, host, to string) error {
	sh, done, err := s.exclusive(host)
	if err != nil {
		return err
	}
	defer done()
	if sh.episodic != nil {
		if err := s.flushIfChanged(ctx, sh); err != nil {
			return err
		}
		sh.unload()
	}
	s.mu.Lock()
	delete(s.damaged, host)
	s.mu.Unlock()
	if err := os.Rename(s.hostDir(host), to); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func (s *Store) run() {
	defer close(s.done)
	t := time.NewTicker(s.opt.FlushAfter)
	defer t.Stop()
	for {
		select {
		case <-s.stop:
			return
		case <-t.C:
			s.pass()
		}
	}
}

func (s *Store) pass() {
	s.mu.Lock()
	all := s.shadows()
	s.mu.Unlock()
	for _, sh := range all {
		if err := s.look(sh); err != nil && s.opt.OnError != nil {
			s.opt.OnError(sh.host, err)
		}
	}
}

func (s *Store) look(sh *shadow) error {
	sh.mu.Lock()
	defer sh.mu.Unlock()
	s.mu.Lock()
	idle := sh.refs == 0 && time.Since(sh.lastUsed) >= s.opt.IdleAfter
	if idle && sh.episodic == nil {
		delete(s.hosts, sh.host)
	}
	s.mu.Unlock()
	if sh.episodic == nil {
		return nil
	}
	probe, cancel := context.WithTimeout(context.Background(), busyWait)
	n, err := sh.changes(probe)
	cancel()
	switch {
	case errors.Is(err, errMemLost):
		sh.unload()
		return err
	case errors.Is(err, context.DeadlineExceeded):
		return nil
	case err != nil:
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), passLimit)
	defer cancel()
	if idle {
		s.mu.Lock()
		idle = sh.refs == 0
		s.mu.Unlock()
	}
	if idle {
		if err := s.settle(ctx, sh); err != nil {
			return err
		}
		sh.unload()
		return nil
	}
	if n == sh.seen {
		return nil
	}
	content, err := contentHash(ctx, sh.episodic.DB, sh.semantic.DB)
	if err != nil {
		return err
	}
	if content != sh.content {
		if err := s.flush(ctx, sh); err != nil {
			return err
		}
	}
	sh.seen = n
	return nil
}

func (s *Store) settle(ctx context.Context, sh *shadow) error {
	if _, _, err := s.mint(ctx, sh); err != nil {
		return err
	}
	return s.flushIfChanged(ctx, sh)
}
