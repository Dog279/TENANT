package peering

import (
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"tenant/internal/secrets"
)

type SharePolicy struct {
	Wiki   bool `json:"wiki"`
	Memory bool `json:"memory"`
	Skills bool `json:"skills"`
	Exec   bool `json:"exec"`
	LLM    bool `json:"llm"`
}

type Peer struct {
	Name         string      `json:"name"`
	InstanceID   string      `json:"instance_id"`
	URL          string      `json:"url,omitempty"`
	Dial         bool        `json:"dial"`
	Token        string      `json:"token,omitempty"`
	PendingToken string      `json:"pending_token,omitempty"`
	Fingerprint  string      `json:"fingerprint,omitempty"`
	Share        SharePolicy `json:"share"`
	InviteExpiry int64       `json:"invite_expiry,omitempty"`
	CreatedAt    string      `json:"created_at,omitempty"`
}

type Store struct {
	mu      sync.Mutex
	path    string
	peers   map[string]*Peer
	modTime time.Time
	modSize int64
}

func PeersPath(cfgDir string) string { return filepath.Join(cfgDir, "peers.json") }

func LoadStore(cfgDir string) (*Store, error) {
	s := &Store{path: PeersPath(cfgDir), peers: map[string]*Peer{}}
	b, err := secrets.ReadFile(s.path)
	if os.IsNotExist(err) {
		return s, nil
	}
	if err != nil {
		return nil, fmt.Errorf("peering: read peers.json: %w", err)
	}
	if err := s.unmarshal(b); err != nil {
		return nil, err
	}
	if fi, err := os.Stat(s.path); err == nil {
		s.modTime, s.modSize = fi.ModTime(), fi.Size()
	}
	return s, nil
}

func (s *Store) unmarshal(b []byte) error {
	var list []*Peer
	if err := json.Unmarshal(b, &list); err != nil {
		return fmt.Errorf("peering: parse peers.json: %w", err)
	}
	m := make(map[string]*Peer, len(list))
	for _, p := range list {
		if p != nil && p.Name != "" {
			m[p.Name] = p
		}
	}
	s.peers = m
	return nil
}

func (s *Store) ReloadIfChanged() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	fi, err := os.Stat(s.path)
	if os.IsNotExist(err) {
		if len(s.peers) != 0 {
			s.peers = map[string]*Peer{}
			s.modTime = time.Time{}
		}
		return nil
	}
	if err != nil {
		return err
	}
	if fi.ModTime().Equal(s.modTime) && fi.Size() == s.modSize {
		return nil
	}
	b, err := secrets.ReadFile(s.path)
	if err != nil {
		return err
	}
	if err := s.unmarshal(b); err != nil {
		return err
	}
	s.modTime, s.modSize = fi.ModTime(), fi.Size()
	return nil
}

func (s *Store) save() error {
	list := make([]*Peer, 0, len(s.peers))
	for _, p := range s.peers {
		list = append(list, p)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
	b, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return fmt.Errorf("peering: marshal peers.json: %w", err)
	}
	if err := secrets.WriteFile(s.path, b); err != nil {
		return err
	}
	if fi, err := os.Stat(s.path); err == nil {
		s.modTime, s.modSize = fi.ModTime(), fi.Size()
	}
	return nil
}

func (s *Store) Get(name string) (*Peer, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.peers[name]
	if !ok {
		return nil, false
	}
	cp := *p
	return &cp, true
}

func (s *Store) List() []*Peer {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*Peer, 0, len(s.peers))
	for _, p := range s.peers {
		cp := *p
		out = append(out, &cp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (s *Store) Put(p *Peer) error {
	s.mu.Lock()
	cp := *p
	s.peers[p.Name] = &cp
	err := s.save()
	s.mu.Unlock()
	if err == nil {
		paired(p.Name, p.InstanceID, p.Dial)
	}
	return err
}

func (s *Store) Remove(name string) error {
	s.mu.Lock()
	if _, ok := s.peers[name]; !ok {
		s.mu.Unlock()
		return nil
	}
	delete(s.peers, name)
	err := s.save()
	s.mu.Unlock()
	if err == nil {
		unpaired(name, "remove")
	}
	return err
}

func (s *Store) VerifyToken(token string) (peer *Peer, matchedPending bool, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if token == "" {
		return nil, false, false
	}
	now := time.Now().Unix()
	for _, p := range s.peers {
		if p.InviteExpiry != 0 && p.InviteExpiry < now {
			continue
		}
		if p.Token != "" && subtle.ConstantTimeCompare([]byte(token), []byte(p.Token)) == 1 {
			cp := *p
			return &cp, false, true
		}
		if p.PendingToken != "" && subtle.ConstantTimeCompare([]byte(token), []byte(p.PendingToken)) == 1 {
			cp := *p
			return &cp, true, true
		}
	}
	return nil, false, false
}
