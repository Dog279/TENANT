package shadow

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"

	"filippo.io/age"
)

var (
	ErrDamaged    = errors.New("shadow: the snapshot is damaged")
	ErrForeignKey = errors.New("shadow: the snapshot was made under another fleet key")
)

const (
	snapMagic        = "tenant-fleet-snapshot/2"
	MaxSnapshotBytes = 1 << 30
	maxHeaderLine    = len(snapMagic) + 1 + 2*keyIDBytes + 1 + 19
	maxMetaLine      = 1024
	maxGen           = math.MaxInt64
)

func Hash(blob []byte) string {
	sum := sha256.Sum256(blob)
	return hex.EncodeToString(sum[:])
}

func Peek(blob []byte) (keyID string, gen uint64, err error) {
	line, _, found := bytes.Cut(blob[:min(len(blob), maxHeaderLine+1)], []byte("\n"))
	if found {
		if keyID, gen, ok := parseHeader(line); ok {
			return keyID, gen, nil
		}
	}
	return "", 0, fmt.Errorf("%w: not a fleet snapshot", ErrDamaged)
}

func appendHeader(dst []byte, keyID string, gen uint64) []byte {
	dst = append(dst, snapMagic+" "+keyID+" "...)
	return append(strconv.AppendUint(dst, gen, 10), '\n')
}

func parseHeader(line []byte) (keyID string, gen uint64, ok bool) {
	rest, ok := bytes.CutPrefix(line, []byte(snapMagic+" "))
	if !ok || len(rest) < 2*keyIDBytes+2 || rest[2*keyIDBytes] != ' ' {
		return "", 0, false
	}
	keyID = string(rest[:2*keyIDBytes])
	gen, ok = parseGen(string(rest[2*keyIDBytes+1:]))
	return keyID, gen, ok && validKeyID(keyID)
}

func parseGen(s string) (uint64, bool) {
	if s == "" || len(s) > 19 || (s[0] == '0' && len(s) > 1) {
		return 0, false
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	gen, err := strconv.ParseUint(s, 10, 64)
	return gen, err == nil && gen <= maxGen
}

func validKeyID(s string) bool { return len(s) == 2*keyIDBytes && lowerHex(s) }
func validHash(s string) bool  { return len(s) == 2*sha256.Size && lowerHex(s) }

func lowerHex(s string) bool {
	for i := range len(s) {
		if c := s[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func validHost(id string) bool {
	if id == "" || len(id) > 64 || id[0] == '-' || id[0] == '_' {
		return false
	}
	for i := range len(id) {
		if c := id[i]; (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' && c != '_' {
			return false
		}
	}
	switch id {
	case "con", "prn", "aux", "nul":
		return false
	}
	if len(id) == 4 && (id[:3] == "com" || id[:3] == "lpt") && id[3] >= '0' && id[3] <= '9' {
		return false
	}
	return true
}

type meta struct {
	Host       string `json:"host"`
	KeyID      string `json:"key"`
	Gen        uint64 `json:"gen"`
	Content    string `json:"content,omitempty"`
	Embeddings bool   `json:"embeddings"`
	Episodic   int64  `json:"episodic"`
	Semantic   int64  `json:"semantic"`
}

func parseMeta(line []byte) (meta, error) {
	var m meta
	dec := json.NewDecoder(bytes.NewReader(line))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return meta{}, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return meta{}, errors.New("something follows the value")
	}
	if err := m.validate(); err != nil {
		return meta{}, err
	}
	return m, nil
}

func (m meta) validate() error {
	switch {
	case !validHost(m.Host):
		return errors.New("invalid machine id")
	case !validKeyID(m.KeyID):
		return errors.New("invalid key id")
	case m.Gen > maxGen:
		return errors.New("generation out of range")
	case m.Content != "" && !validHash(m.Content):
		return errors.New("invalid content hash")
	case m.Episodic <= 0 || m.Episodic > MaxSnapshotBytes || m.Semantic <= 0 || m.Semantic > MaxSnapshotBytes:
		return errors.New("database size out of range")
	}
	return nil
}

func seal(m meta, episodic, semantic []byte, to []age.Recipient, by *Key) ([]byte, error) {
	m.Episodic, m.Semantic = int64(len(episodic)), int64(len(semantic))
	if err := m.validate(); err != nil {
		return nil, fmt.Errorf("shadow: snapshot: %w", err)
	}
	if by == nil || by.id != m.KeyID {
		return nil, errors.New("shadow: snapshot: it is authenticated by the key it names")
	}
	mac, done, err := by.mac()
	if err != nil {
		return nil, err
	}
	defer done()
	line, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	out := bytes.NewBuffer(make([]byte, 0, len(episodic)+len(semantic)+4096))
	out.Write(appendHeader(nil, m.KeyID, m.Gen))
	enc, err := age.Encrypt(out, to...)
	if err != nil {
		return nil, fmt.Errorf("shadow: encrypt: %w", err)
	}
	level := gzip.DefaultCompression
	if m.Embeddings {
		level = gzip.NoCompression
	}
	gz, err := gzip.NewWriterLevel(enc, level)
	if err != nil {
		return nil, err
	}
	for _, part := range [][]byte{line, {'\n'}, episodic, semantic} {
		if _, err := gz.Write(part); err != nil {
			return nil, fmt.Errorf("shadow: encrypt: %w", err)
		}
	}
	if err := gz.Close(); err != nil {
		return nil, fmt.Errorf("shadow: encrypt: %w", err)
	}
	if err := enc.Close(); err != nil {
		return nil, fmt.Errorf("shadow: encrypt: %w", err)
	}
	mac.Write(out.Bytes())
	out.Write(mac.Sum(nil))
	if out.Len() > MaxSnapshotBytes {
		return nil, fmt.Errorf("shadow: the snapshot is %d bytes, over the %d limit", out.Len(), MaxSnapshotBytes)
	}
	return out.Bytes(), nil
}

type snapshot struct {
	meta
	episodic, semantic *memDB
	authentic          bool
}

func (s *snapshot) close() {
	_ = s.episodic.Close()
	_ = s.semantic.Close()
}

func openSnapshot(ctx context.Context, r io.ReadSeeker, k *Key, host string) (*snapshot, error) {
	return readSnapshot(ctx, r, k, k, host)
}

func readSnapshot(ctx context.Context, r io.ReadSeeker, k, own *Key, host string) (_ *snapshot, err error) {
	size, err := r.Seek(0, io.SeekEnd)
	if err != nil || size <= macSize || size > MaxSnapshotBytes {
		return nil, fmt.Errorf("%w: not a fleet snapshot", ErrDamaged)
	}
	authentic := own.authentic(r, size)
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDamaged, err)
	}
	br := bufio.NewReaderSize(io.LimitReader(r, size-macSize), 64<<10)
	line, err := readLine(br, maxHeaderLine)
	if err != nil {
		return nil, fmt.Errorf("%w: not a fleet snapshot", ErrDamaged)
	}
	keyID, gen, ok := parseHeader(line)
	switch {
	case !ok:
		return nil, fmt.Errorf("%w: not a fleet snapshot", ErrDamaged)
	case authentic && keyID != own.id:
		return nil, fmt.Errorf("%w: it names another key than the one that made it", ErrDamaged)
	case !authentic && keyID == own.id:
		return nil, fmt.Errorf("%w: its authenticator does not hold: this master did not make it", ErrDamaged)
	case !k.recovery && keyID != k.id:
		return nil, fmt.Errorf("%w (key %s)", ErrForeignKey, keyID)
	}
	damaged := func(err error) error { return fmt.Errorf("%w: %v", ErrDamaged, err) }
	dec, err := age.Decrypt(br, k)
	if err != nil {
		var none *age.NoIdentityMatchError
		if k.recovery && errors.As(err, &none) {
			return nil, ErrNotRecovery
		}
		return nil, damaged(err)
	}
	tail := bufio.NewReader(dec)
	gz, err := gzip.NewReader(tail)
	if err != nil {
		return nil, damaged(err)
	}
	gz.Multistream(false)
	zr := bufio.NewReader(gz)
	line, err = readLine(zr, maxMetaLine)
	if err != nil {
		return nil, damaged(err)
	}
	m, err := parseMeta(line)
	if err != nil {
		return nil, damaged(err)
	}
	if m.KeyID != keyID || m.Gen != gen {
		return nil, damaged(errors.New("its first line was changed"))
	}
	if m.Host != host {
		return nil, damaged(fmt.Errorf("it belongs to machine %s", m.Host))
	}
	s := &snapshot{meta: m, authentic: authentic}
	defer func() {
		if err != nil {
			for _, db := range []*memDB{s.episodic, s.semantic} {
				if db != nil {
					_ = db.Close()
				}
			}
		}
	}()
	image := bytes.NewBuffer(make([]byte, 0, min(max(m.Episodic, m.Semantic), 64<<20)+bytes.MinRead))
	for _, part := range []struct {
		size int64
		db   **memDB
	}{{m.Episodic, &s.episodic}, {m.Semantic, &s.semantic}} {
		image.Reset()
		if _, err := io.CopyN(image, zr, part.size); err != nil {
			return nil, damaged(err)
		}
		if *part.db, err = openMem(ctx, image.Bytes(), true); err != nil {
			if errors.Is(err, ErrDamaged) {
				return nil, err
			}
			return nil, damaged(err)
		}
	}
	if _, err := zr.ReadByte(); err != io.EOF {
		return nil, damaged(errors.New("data after the databases"))
	}
	if _, err := tail.ReadByte(); err != io.EOF {
		return nil, damaged(errors.New("data after the compressed stream"))
	}
	return s, nil
}

func readLine(r *bufio.Reader, max int) ([]byte, error) {
	var line []byte
	for len(line) <= max {
		c, err := r.ReadByte()
		if err != nil {
			return nil, err
		}
		if c == '\n' {
			return line, nil
		}
		line = append(line, c)
	}
	return nil, errors.New("line too long")
}

func withoutEmbeddings(ctx context.Context, image []byte) ([]byte, error) {
	db, err := openMem(ctx, image, false)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	for table, column := range embeddingColumn {
		var n int
		if err := db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, table).Scan(&n); err != nil {
			return nil, err
		}
		if n == 0 {
			continue
		}
		if _, err := db.ExecContext(ctx, "UPDATE "+quoteIdents([]string{table})+" SET "+quoteIdents([]string{column})+" = x''"); err != nil {
			return nil, err
		}
	}
	if _, err := db.ExecContext(ctx, "VACUUM"); err != nil {
		return nil, err
	}
	out, _, err := db.serialize(ctx)
	return out, err
}
