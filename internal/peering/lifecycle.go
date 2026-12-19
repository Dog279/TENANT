package peering

import (
	"fmt"
	"strings"
	"time"
)

var nowRFC3339 = func() string { return time.Now().UTC().Format(time.RFC3339) }
var nowUnix = func() int64 { return time.Now().Unix() }

func (s *Store) CreateInvite(selfName, selfInstanceID, selfURL, fingerprint string, ttl time.Duration, peerName string) (string, error) {
	if peerName = strings.TrimSpace(peerName); peerName == "" {
		return "", fmt.Errorf("peering: a peer name is required")
	}
	secret, err := newSecret()
	if err != nil {
		return "", err
	}
	exp := nowUnix() + int64(ttl.Seconds())

	s.mu.Lock()
	p := s.peers[peerName]
	if p == nil {
		p = &Peer{Name: peerName, CreatedAt: nowRFC3339()}
	}
	p.Dial = false
	p.URL = ""
	p.Token = secret
	p.PendingToken = ""
	p.InviteExpiry = exp
	s.peers[peerName] = p
	err = s.save()
	s.mu.Unlock()
	if err != nil {
		return "", err
	}
	paired(peerName, "", false)

	return Invite{
		Name:        selfName,
		URL:         selfURL,
		Secret:      secret,
		InstanceID:  selfInstanceID,
		Fingerprint: fingerprint,
		Expiry:      exp,
	}.Encode()
}

func (s *Store) AcceptInvite(code, localName string) (*Peer, error) {
	iv, err := ParseInvite(code)
	if err != nil {
		return nil, err
	}
	name := strings.TrimSpace(localName)
	if name == "" {
		name = iv.Name
	}
	p := &Peer{
		Name:        name,
		InstanceID:  iv.InstanceID,
		URL:         iv.URL,
		Dial:        true,
		Token:       iv.Secret,
		Fingerprint: iv.Fingerprint,
		CreatedAt:   nowRFC3339(),
	}
	if err := s.Put(p); err != nil {
		return nil, err
	}
	cp := *p
	return &cp, nil
}

func (s *Store) MarkAuthenticated(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.peers[name]
	if !ok || p.InviteExpiry == 0 {
		return nil
	}
	p.InviteExpiry = 0
	return s.save()
}

func (s *Store) Revoke(name string) (bool, error) {
	s.mu.Lock()
	p, ok := s.peers[name]
	if !ok {
		s.mu.Unlock()
		return false, nil
	}
	p.Token = ""
	p.PendingToken = ""
	err := s.save()
	s.mu.Unlock()
	if err == nil {
		unpaired(name, "revoke")
	}
	return true, err
}

func (s *Store) Rotate(name string) (newSecretValue string, err error) {
	secret, err := newSecret()
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.peers[name]
	if !ok {
		return "", fmt.Errorf("peering: no peer named %q", name)
	}
	if p.Token == "" {
		return "", fmt.Errorf("peering: peer %q has no active token to rotate (revoked?)", name)
	}
	if p.PendingToken != "" {
		return "", fmt.Errorf("peering: a rotation is already staged for %q — wait for the peer to adopt it, or `tenant peer revoke %s` to cancel", name, name)
	}
	p.PendingToken = secret
	if err := s.save(); err != nil {
		return "", err
	}
	return secret, nil
}

func (s *Store) ConfirmRotation(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.peers[name]
	if !ok || p.PendingToken == "" {
		return nil
	}
	p.Token = p.PendingToken
	p.PendingToken = ""
	return s.save()
}

func (s *Store) AdoptRotatedToken(name, secret string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.peers[name]
	if !ok {
		return nil
	}
	p.Token = secret
	return s.save()
}

func (s *Store) Rename(old, newName string) error {
	newName = strings.TrimSpace(newName)
	if newName == "" {
		return fmt.Errorf("peering: new name is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.peers[old]
	if !ok {
		return fmt.Errorf("peering: no peer named %q", old)
	}
	if old == newName {
		return nil
	}
	if _, exists := s.peers[newName]; exists {
		return fmt.Errorf("peering: a peer named %q already exists", newName)
	}
	delete(s.peers, old)
	p.Name = newName
	s.peers[newName] = p
	return s.save()
}

func (s *Store) SetShare(name, key string, on bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.peers[name]
	if !ok {
		return fmt.Errorf("peering: no peer named %q", name)
	}
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "wiki":
		p.Share.Wiki = on
	case "memory":
		p.Share.Memory = on
	case "skills":
		p.Share.Skills = on
	case "exec":
		p.Share.Exec = on
	case "llm":
		p.Share.LLM = on
	default:
		return fmt.Errorf("peering: unknown share capability %q (want wiki|memory|skills|exec|llm)", key)
	}
	return s.save()
}
