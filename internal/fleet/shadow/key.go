package shadow

import (
	"bytes"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"

	"filippo.io/age"
	"golang.org/x/crypto/chacha20poly1305"

	"tenant/internal/secrets"
)

var (
	ErrKeyExists   = errors.New("shadow: a fleet key already exists")
	ErrKeyFile     = errors.New("shadow: the fleet key file is not valid")
	ErrNotRecovery = errors.New("shadow: not the recovery identity")
)

const (
	keySize      = 32
	keyIDBytes   = 16
	recipientHRP = "age"
	identityHRP  = "age-secret-key-"
	x25519Label  = "age-encryption.org/v1/X25519"
	fileKeySize  = 16

	keyFileSealed = "tenant-fleet-key/1 sealed\n"
	keyFilePlain  = "tenant-fleet-key/1 plain\n"
	maxKeyFile    = 4096
)

type Key struct {
	buf      *secrets.LockedBuffer
	pub      [keySize]byte
	id       string
	to       *age.X25519Recipient
	recovery bool
}

func newKey(buf *secrets.LockedBuffer, recovery bool) (*Key, error) {
	k := &Key{buf: buf, recovery: recovery}
	if err := buf.With(func(p []byte) error {
		if len(p) != keySize {
			return ErrKeyFile
		}
		x25519Base(&k.pub, p)
		return nil
	}); err != nil {
		_ = buf.Release()
		return nil, err
	}
	sum := sha256.Sum256(append([]byte("tenant fleet key id v1\x00"), k.pub[:]...))
	k.id = hex.EncodeToString(sum[:keyIDBytes])
	text := make([]byte, bech32Len(recipientHRP, keySize))
	bech32Encode(text, recipientHRP, k.pub[:])
	to, err := age.ParseX25519Recipient(string(text))
	if err != nil {
		_ = buf.Release()
		return nil, err
	}
	k.to = to
	return k, nil
}

func (k *Key) ID() string { return k.id }

func (k *Key) recipient() *age.X25519Recipient { return k.to }

func (k *Key) Seal(data []byte, recovery string) ([]byte, error) {
	rec, err := age.ParseX25519Recipient(recovery)
	if err != nil {
		return nil, fmt.Errorf("shadow: recovery recipient: %w", err)
	}
	var b bytes.Buffer
	w, err := age.Encrypt(&b, k.to, rec)
	if err != nil {
		return nil, err
	}
	if _, err := w.Write(data); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

func (k *Key) Unseal(blob []byte, limit int64) ([]byte, error) {
	r, err := age.Decrypt(bytes.NewReader(blob), k)
	if err != nil {
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err == nil && int64(len(data)) > limit {
		err = fmt.Errorf("shadow: more than %d bytes", limit)
	}
	return data, err
}

const macLabel = "tenant fleet snapshot authenticator v1"

const macSize = sha256.Size

var errNoMAC = errors.New("shadow: a recovery identity makes no authenticator")

func (k *Key) mac() (h hash.Hash, done func(), err error) {
	if k.recovery {
		return nil, nil, errNoMAC
	}
	var key []byte
	if err := k.buf.With(func(p []byte) error {
		var err error
		key, err = hkdf.Key(sha256.New, p, nil, macLabel, sha256.Size)
		return err
	}); err != nil {
		return nil, nil, err
	}
	return hmac.New(sha256.New, key), func() { clear(key) }, nil
}

func (k *Key) authentic(r io.ReadSeeker, size int64) bool {
	if size <= macSize {
		return false
	}
	h, done, err := k.mac()
	if err != nil {
		return false
	}
	defer done()
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return false
	}
	if _, err := io.CopyN(h, r, size-macSize); err != nil {
		return false
	}
	var tag [macSize]byte
	if _, err := io.ReadFull(r, tag[:]); err != nil {
		return false
	}
	return hmac.Equal(h.Sum(nil), tag[:])
}

func (k *Key) Locked() (bool, string) { return k.buf.Locked() }

func (k *Key) Close() error { return k.buf.Release() }

func (k *Key) Unwrap(stanzas []*age.Stanza) ([]byte, error) {
	for _, s := range stanzas {
		fileKey, err := k.unwrap(s)
		if errors.Is(err, age.ErrIncorrectIdentity) {
			continue
		}
		return fileKey, err
	}
	return nil, age.ErrIncorrectIdentity
}

func (k *Key) unwrap(s *age.Stanza) ([]byte, error) {
	if s.Type != "X25519" {
		return nil, age.ErrIncorrectIdentity
	}
	if len(s.Args) != 1 {
		return nil, errors.New("invalid X25519 recipient block")
	}
	var theirs [keySize]byte
	if len(s.Args[0]) != base64.RawStdEncoding.EncodedLen(keySize) {
		return nil, errors.New("invalid X25519 recipient block")
	}
	if n, err := base64.RawStdEncoding.Strict().Decode(theirs[:], []byte(s.Args[0])); err != nil || n != keySize {
		return nil, errors.New("invalid X25519 recipient block")
	}
	var shared [keySize]byte
	defer clear(shared[:])
	var ok bool
	if err := k.buf.With(func(p []byte) error {
		ok = x25519(&shared, p, &theirs)
		return nil
	}); err != nil {
		return nil, err
	}
	if !ok {
		return nil, errors.New("invalid X25519 recipient")
	}
	salt := append(theirs[:len(theirs):len(theirs)], k.pub[:]...)
	wrap, err := hkdf.Key(sha256.New, shared[:], salt, x25519Label, chacha20poly1305.KeySize)
	if err != nil {
		return nil, err
	}
	defer clear(wrap)
	aead, err := chacha20poly1305.New(wrap)
	if err != nil {
		return nil, err
	}
	if len(s.Body) != fileKeySize+aead.Overhead() {
		return nil, errors.New("invalid X25519 recipient block: incorrect file key size")
	}
	fileKey, err := aead.Open(nil, make([]byte, chacha20poly1305.NonceSize), s.Body, nil)
	if err != nil {
		return nil, age.ErrIncorrectIdentity
	}
	return fileKey, nil
}

func CreateKey(path string) (*Key, error) {
	buf, err := secrets.NewLockedBuffer(make([]byte, keySize))
	if err != nil {
		return nil, err
	}
	if err := buf.With(func(p []byte) error {
		_, err := rand.Read(p)
		return err
	}); err != nil {
		_ = buf.Release()
		return nil, err
	}
	k, err := newKey(buf, false)
	if err != nil {
		return nil, err
	}
	if err := k.store(path); err != nil {
		_ = k.Close()
		return nil, err
	}
	return k, nil
}

var protector = secrets.NewUserProtector

func (k *Key) store(path string) error {
	p, err := protector()
	if err != nil && !errors.Is(err, secrets.ErrProtectorUnavailable) {
		return err
	}
	size := len(keyFilePlain) + hex.EncodedLen(keySize) + 1
	file, err := secrets.NewLockedBuffer(make([]byte, size))
	if err != nil {
		return err
	}
	defer file.Release()
	var created bool
	err = file.With(func(f []byte) error {
		return k.buf.With(func(scalar []byte) error {
			if p != nil {
				sealed, err := p.Protect(scalar)
				if err != nil {
					return fmt.Errorf("shadow: seal the fleet key: %w", err)
				}
				text := append([]byte(keyFileSealed), base64.StdEncoding.AppendEncode(nil, sealed)...)
				created, err = secrets.CreateExclusive(path, append(text, '\n'))
				return err
			}
			n := copy(f, keyFilePlain)
			hex.Encode(f[n:], scalar)
			f[len(f)-1] = '\n'
			created, err = secrets.CreateExclusive(path, f)
			return err
		})
	})
	if err != nil {
		return err
	}
	if !created {
		return ErrKeyExists
	}
	return nil
}

func OpenKey(path string) (*Key, error) {
	if err := secrets.Harden(path); err != nil {
		return nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	file, err := secrets.NewLockedBuffer(make([]byte, maxKeyFile))
	if err != nil {
		return nil, err
	}
	defer file.Release()
	var buf *secrets.LockedBuffer
	err = file.With(func(p []byte) error {
		n, err := io.ReadFull(f, p)
		if err == nil {
			return ErrKeyFile
		}
		if err != io.ErrUnexpectedEOF && err != io.EOF {
			return err
		}
		buf, err = parseKeyFile(p[:n])
		return err
	})
	if err != nil {
		return nil, err
	}
	return newKey(buf, false)
}

func parseKeyFile(p []byte) (*secrets.LockedBuffer, error) {
	if body, ok := bytes.CutPrefix(p, []byte(keyFilePlain)); ok {
		body = bytes.TrimSuffix(bytes.TrimSuffix(body, []byte("\n")), []byte("\r"))
		if len(body) != hex.EncodedLen(keySize) {
			return nil, ErrKeyFile
		}
		buf, err := secrets.NewLockedBuffer(make([]byte, keySize))
		if err != nil {
			return nil, err
		}
		if err := buf.With(func(scalar []byte) error {
			if _, err := hex.Decode(scalar, body); err != nil {
				return ErrKeyFile
			}
			return nil
		}); err != nil {
			_ = buf.Release()
			return nil, err
		}
		return buf, nil
	}
	body, ok := bytes.CutPrefix(p, []byte(keyFileSealed))
	if !ok {
		return nil, ErrKeyFile
	}
	sealed, err := base64.StdEncoding.AppendDecode(nil, bytes.TrimSpace(body))
	if err != nil {
		return nil, ErrKeyFile
	}
	prot, err := protector()
	if err != nil {
		return nil, fmt.Errorf("shadow: the fleet key was sealed on a system with a secret protector: %w", err)
	}
	scalar, err := prot.Unprotect(sealed)
	if err != nil {
		return nil, fmt.Errorf("shadow: unseal the fleet key: %w", err)
	}
	if len(scalar) != keySize {
		clear(scalar)
		return nil, ErrKeyFile
	}
	return secrets.NewLockedBuffer(scalar)
}

func NewRecovery() (identity *secrets.LockedBuffer, recipient string, err error) {
	scalar, err := secrets.NewLockedBuffer(make([]byte, keySize))
	if err != nil {
		return nil, "", err
	}
	if err := scalar.With(func(p []byte) error {
		_, err := rand.Read(p)
		return err
	}); err != nil {
		_ = scalar.Release()
		return nil, "", err
	}
	identity, err = secrets.NewLockedBuffer(make([]byte, bech32Len(identityHRP, keySize)))
	if err != nil {
		_ = scalar.Release()
		return nil, "", err
	}
	_ = identity.With(func(text []byte) error {
		return scalar.With(func(p []byte) error {
			bech32Encode(text, identityHRP, p)
			for i, c := range text {
				if 'a' <= c && c <= 'z' {
					text[i] = c - 'a' + 'A'
				}
			}
			return nil
		})
	})
	k, err := newKey(scalar, true)
	if err != nil {
		_ = identity.Release()
		return nil, "", err
	}
	defer k.Close()
	return identity, k.to.String(), nil
}

func ParseRecovery(text *secrets.LockedBuffer) (*Key, error) {
	scalar, err := secrets.NewLockedBuffer(make([]byte, keySize))
	if err != nil {
		return nil, err
	}
	if err := text.With(func(t []byte) error {
		t = bytes.TrimSpace(t)
		return scalar.With(func(p []byte) error {
			if !bech32Decode(p, identityHRP, t) {
				return ErrNotRecovery
			}
			return nil
		})
	}); err != nil {
		_ = scalar.Release()
		return nil, err
	}
	return newKey(scalar, true)
}

func ProveRecovery(text *secrets.LockedBuffer, recipient string) error {
	to, err := age.ParseX25519Recipient(recipient)
	if err != nil {
		return fmt.Errorf("shadow: recovery recipient: %w", err)
	}
	k, err := ParseRecovery(text)
	if err != nil {
		return err
	}
	defer k.Close()
	probe := make([]byte, 32)
	_, _ = rand.Read(probe)
	var sealed bytes.Buffer
	w, err := age.Encrypt(&sealed, to)
	if err != nil {
		return err
	}
	if _, err := w.Write(probe); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	r, err := age.Decrypt(&sealed, k)
	if err != nil {
		return ErrNotRecovery
	}
	got, err := io.ReadAll(r)
	if err != nil || !bytes.Equal(got, probe) {
		return ErrNotRecovery
	}
	return nil
}
