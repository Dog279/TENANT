package selfupdate

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
	"strings"
)

const (
	SignatureAsset = "checksums.txt.sig"
	MaxKeys        = 3
	MaxChecksums   = 1 << 20
	MaxSignature   = sigTextLen + 1

	keyTextLen = 44
	sigTextLen = 88
)

func ParseKeys(s string) ([]ed25519.PublicKey, error) {
	if s == "" {
		return nil, nil
	}
	if len(s) > MaxKeys*(keyTextLen+1) {
		return nil, fmt.Errorf("project keys: %d characters, more than %d keys take", len(s), MaxKeys)
	}
	parts := strings.Split(s, ",")
	if len(parts) > MaxKeys {
		return nil, fmt.Errorf("project keys: %d of them, at most %d", len(parts), MaxKeys)
	}
	keys := make([]ed25519.PublicKey, 0, len(parts))
	for i, p := range parts {
		b, err := decodeExact(p, ed25519.PublicKeySize)
		if err != nil {
			return nil, fmt.Errorf("project key %d of %d: %w", i+1, len(parts), err)
		}
		k := ed25519.PublicKey(b)
		if slices.ContainsFunc(keys, func(o ed25519.PublicKey) bool { return o.Equal(k) }) {
			return nil, fmt.Errorf("project key %d of %d: the same key twice", i+1, len(parts))
		}
		keys = append(keys, k)
	}
	return keys, nil
}

func decodeExact(s string, n int) ([]byte, error) {
	enc := base64.StdEncoding
	if len(s) != enc.EncodedLen(n) {
		return nil, fmt.Errorf("%d characters, not the %d of %d bytes in standard base64", len(s), enc.EncodedLen(n), n)
	}
	b, err := enc.Strict().DecodeString(s)
	if err != nil || len(b) != n || enc.EncodeToString(b) != s {
		return nil, fmt.Errorf("not standard base64 of %d bytes", n)
	}
	return b, nil
}

func parseSignature(text []byte) ([]byte, error) {
	if len(text) > MaxSignature {
		return nil, fmt.Errorf("%d bytes, more than a signature's %d", len(text), MaxSignature)
	}
	s := strings.TrimSuffix(string(text), "\n")
	return decodeExact(s, ed25519.SignatureSize)
}

func VerifyProject(checksums, sig []byte, keys []ed25519.PublicKey) (int, error) {
	if len(keys) == 0 {
		return -1, errors.New("this build carries no project key to verify a project signature with")
	}
	if len(checksums) > MaxChecksums {
		return -1, fmt.Errorf("checksums.txt is larger than %d bytes", MaxChecksums)
	}
	s, err := parseSignature(sig)
	if err != nil {
		return -1, fmt.Errorf("the project signature (%s) is malformed: %w", SignatureAsset, err)
	}
	for i, k := range keys {
		if len(k) == ed25519.PublicKeySize && ed25519.Verify(k, checksums, s) {
			return i, nil
		}
	}
	return -1, fmt.Errorf("the project signature (%s) does not verify over checksums.txt with the project key this build carries", SignatureAsset)
}
