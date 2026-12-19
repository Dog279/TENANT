package peering

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

const invitePrefix = "tnt1_"

type Invite struct {
	Name        string `json:"n"`
	URL         string `json:"u"`
	Secret      string `json:"s"`
	InstanceID  string `json:"i"`
	Fingerprint string `json:"f,omitempty"`
	Expiry      int64  `json:"e"`
}

func base64URL(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func (iv Invite) Encode() (string, error) {
	b, err := json.Marshal(iv)
	if err != nil {
		return "", fmt.Errorf("peering: encode invite: %w", err)
	}
	return invitePrefix + base64URL(b), nil
}

func ParseInvite(code string) (*Invite, error) {
	code = strings.TrimSpace(code)
	if !strings.HasPrefix(code, invitePrefix) {
		return nil, fmt.Errorf("not a Tenant peer invite code (expected %q… prefix)", invitePrefix)
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(code, invitePrefix))
	if err != nil {
		return nil, fmt.Errorf("peering: invite code is corrupt: %w", err)
	}
	var iv Invite
	if err := json.Unmarshal(raw, &iv); err != nil {
		return nil, fmt.Errorf("peering: invite code is corrupt: %w", err)
	}
	if iv.Name == "" || iv.URL == "" || iv.Secret == "" || iv.InstanceID == "" {
		return nil, fmt.Errorf("peering: invite code is missing required fields")
	}
	if iv.Expiry != 0 && time.Now().Unix() > iv.Expiry {
		return nil, fmt.Errorf("peering: invite code expired %s ago — ask for a fresh one",
			time.Since(time.Unix(iv.Expiry, 0)).Round(time.Second))
	}
	return &iv, nil
}
