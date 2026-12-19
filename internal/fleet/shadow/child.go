package shadow

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"tenant/internal/fsperm"
)

var (
	ErrStale    = errors.New("shadow: the child keeps a newer generation")
	ErrConflict = errors.New("shadow: the child keeps this generation with different content")
	ErrNoCopy   = errors.New("shadow: no such copy")
)

const (
	keepCopies = 3
	maxKeys    = 8
	copyExt    = ".snap"
)

type Copy struct {
	KeyID string `json:"key"`
	Gen   uint64 `json:"gen"`
	Hash  string `json:"hash"`
	OK    bool   `json:"ok"`
}

func (c Copy) valid() bool {
	return validKeyID(c.KeyID) && c.Gen >= 1 && c.Gen <= maxGen && validHash(c.Hash)
}

func (c Copy) fileName() string {
	return c.KeyID + "." + strconv.FormatUint(c.Gen, 10) + "." + c.Hash + copyExt
}

func parseCopyName(name string) (Copy, bool) {
	base, ok := strings.CutSuffix(name, copyExt)
	if !ok {
		return Copy{}, false
	}
	parts := strings.Split(base, ".")
	if len(parts) != 3 {
		return Copy{}, false
	}
	gen, ok := parseGen(parts[1])
	c := Copy{KeyID: parts[0], Gen: gen, Hash: parts[2]}
	return c, ok && c.valid()
}

type ChildStore struct {
	dir string
	mu  sync.Mutex
}

func OpenChildStore(dir string) (*ChildStore, error) {
	if err := fsperm.MkdirAll(dir); err != nil {
		return nil, fmt.Errorf("shadow: child store: %w", err)
	}
	return &ChildStore{dir: dir}, nil
}

func (s *ChildStore) List() ([]Copy, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.list()
}

func (s *ChildStore) list() ([]Copy, error) {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return nil, fmt.Errorf("shadow: child store: %w", err)
	}
	var copies []Copy
	for _, e := range entries {
		c, ok := parseCopyName(e.Name())
		if !ok || !e.Type().IsRegular() {
			continue
		}
		c.OK = s.intact(c)
		copies = append(copies, c)
	}
	slices.SortFunc(copies, func(a, b Copy) int {
		return cmp.Or(cmp.Compare(b.Gen, a.Gen), cmp.Compare(a.KeyID, b.KeyID), cmp.Compare(a.Hash, b.Hash))
	})
	return copies, nil
}

func (s *ChildStore) open(c Copy) (*os.File, int64, error) {
	path := filepath.Join(s.dir, c.fileName())
	info, err := os.Lstat(path)
	if err != nil {
		return nil, 0, err
	}
	if !info.Mode().IsRegular() || info.Size() == 0 || info.Size() > MaxSnapshotBytes {
		return nil, 0, ErrDamaged
	}
	f, err := os.Open(path)
	return f, info.Size(), err
}

func (s *ChildStore) intact(c Copy) bool {
	f, size, err := s.open(c)
	if err != nil {
		return false
	}
	defer f.Close()
	h := sha256.New()
	r := io.TeeReader(io.LimitReader(f, size+1), h)
	head := make([]byte, maxHeaderLine+1)
	n, _ := io.ReadFull(r, head)
	keyID, gen, err := Peek(head[:n])
	if err != nil || keyID != c.KeyID || gen != c.Gen {
		return false
	}
	rest, err := io.Copy(io.Discard, r)
	return err == nil && int64(n)+rest == size && hex.EncodeToString(h.Sum(nil)) == c.Hash
}

func (s *ChildStore) read(c Copy) ([]byte, error) {
	f, size, err := s.open(c)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	blob, err := io.ReadAll(io.LimitReader(f, size+1))
	if err != nil {
		return nil, err
	}
	if int64(len(blob)) != size || Hash(blob) != c.Hash {
		return nil, ErrDamaged
	}
	if keyID, gen, err := Peek(blob); err != nil || keyID != c.KeyID || gen != c.Gen {
		return nil, ErrDamaged
	}
	return blob, nil
}

func (s *ChildStore) Get(c Copy) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !c.valid() {
		return nil, ErrNoCopy
	}
	blob, err := s.read(c)
	if err != nil {
		return nil, fmt.Errorf("%w: generation %d", ErrNoCopy, c.Gen)
	}
	return blob, nil
}

func (s *ChildStore) Put(c Copy, blob []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !c.valid() {
		return errors.New("shadow: child store: not a valid key id, generation or hash")
	}
	if len(blob) == 0 || len(blob) > MaxSnapshotBytes {
		return fmt.Errorf("shadow: child store: a snapshot of %d bytes is refused", len(blob))
	}
	if Hash(blob) != c.Hash {
		return fmt.Errorf("%w: the bytes do not match the stated hash", ErrDamaged)
	}
	if keyID, gen, err := Peek(blob); err != nil || keyID != c.KeyID || gen != c.Gen {
		return fmt.Errorf("%w: the snapshot is not the generation it is stated to be", ErrDamaged)
	}
	copies, err := s.list()
	if err != nil {
		return err
	}
	keys := map[string]bool{c.KeyID: true}
	var conflict bool
	var newer uint64
	for _, have := range copies {
		keys[have.KeyID] = true
		if have.KeyID != c.KeyID || !have.OK {
			continue
		}
		switch {
		case have.Gen == c.Gen && have.Hash == c.Hash:
			return nil
		case have.Gen == c.Gen:
			conflict = true
		case have.Gen > c.Gen:
			newer = max(newer, have.Gen)
		}
	}
	if conflict {
		return ErrConflict
	}
	if newer > 0 {
		return fmt.Errorf("%w (%d, and this is %d)", ErrStale, newer, c.Gen)
	}
	if len(keys) > maxKeys {
		return fmt.Errorf("shadow: child store: copies under %d other fleet keys are kept; the operator must remove some first", maxKeys)
	}
	if err := fsperm.Replace(filepath.Join(s.dir, c.fileName()), blob); err != nil {
		return fmt.Errorf("shadow: child store: %w", err)
	}
	c.OK = true
	mine := []Copy{c}
	for _, have := range copies {
		if have.KeyID == c.KeyID && have.fileName() != c.fileName() {
			mine = append(mine, have)
		}
	}
	slices.SortStableFunc(mine, func(a, b Copy) int {
		if a.OK != b.OK {
			if a.OK {
				return -1
			}
			return 1
		}
		return cmp.Compare(b.Gen, a.Gen)
	})
	for _, old := range mine[min(len(mine), keepCopies):] {
		if err := os.Remove(filepath.Join(s.dir, old.fileName())); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("shadow: child store: %w", err)
		}
	}
	return nil
}

func (s *ChildStore) Purge(keep Copy) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !keep.valid() {
		return ErrNoCopy
	}
	if _, err := s.read(keep); err != nil {
		return fmt.Errorf("%w: generation %d, so nothing is purged", ErrNoCopy, keep.Gen)
	}
	copies, err := s.list()
	if err != nil {
		return err
	}
	for _, have := range copies {
		if have.KeyID != keep.KeyID || (have.OK && have.Gen >= keep.Gen) {
			continue
		}
		if err := os.Remove(filepath.Join(s.dir, have.fileName())); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("shadow: child store: %w", err)
		}
	}
	return nil
}
