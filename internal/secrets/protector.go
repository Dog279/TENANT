package secrets

import "errors"

var ErrProtectorUnavailable = errors.New("per-user secret protector unavailable")

type Protector interface {
	Protect(plaintext []byte) ([]byte, error)
	Unprotect(ciphertext []byte) ([]byte, error)
	Name() string
}

func NewUserProtector() (Protector, error) { return newUserProtector() }
