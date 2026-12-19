package peering

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"tenant/internal/cnsa"
	"tenant/internal/logs/event"
)

const pairPath = "/pair"

const maxPairBody = 4 << 10

type PairRequest struct {
	Name       string `json:"name"`
	InstanceID string `json:"instance_id"`
	PIN        string `json:"pin"`
}

type PairResponse struct {
	Name        string `json:"name"`
	InstanceID  string `json:"instance_id"`
	Fingerprint string `json:"fingerprint"`
	Token       string `json:"token"`
}

func GeneratePIN() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1000000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%06d", n.Int64()), nil
}

func FormatPIN(pin string) string {
	if len(pin) == 6 {
		return pin[:3] + " " + pin[3:]
	}
	return pin
}

type pairLimiter struct {
	mu     sync.Mutex
	max    int
	total  int
	perKey map[string]bool
}

func (p *pairLimiter) acquire(key string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.total >= p.max || p.perKey[key] {
		return false
	}
	if p.perKey == nil {
		p.perKey = map[string]bool{}
	}
	p.perKey[key] = true
	p.total++
	return true
}

func (p *pairLimiter) release(key string) {
	p.mu.Lock()
	if p.perKey[key] {
		delete(p.perKey, key)
		p.total--
	}
	p.mu.Unlock()
}

func (l *Listener) handlePair(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	if l.pairApprover == nil {
		http.Error(w, "pairing not accepting requests", http.StatusServiceUnavailable)
		return
	}
	srcKey := r.RemoteAddr
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		srcKey = host
	}
	if !l.pairLimiter.acquire(srcKey) {
		PairThrottled.Log(r.Context(), "remote", r.RemoteAddr)
		http.Error(w, "too many pending pairing requests — try again shortly", http.StatusTooManyRequests)
		return
	}
	defer l.pairLimiter.release(srcKey)

	var req PairRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || req.InstanceID == "" || !isSixDigits(req.PIN) {
		http.Error(w, "missing name/instance_id, or PIN is not 6 digits", http.StatusBadRequest)
		return
	}

	prompt := fmt.Sprintf("peer %q (%s) wants to pair — PIN %s.\nApprove ONLY if that PIN matches what their screen shows.",
		req.Name, r.RemoteAddr, FormatPIN(req.PIN))

	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	if !l.pairApprover(ctx, prompt) {
		PairDenied.Log(ctx, "name", req.Name, "instance", req.InstanceID, "remote", r.RemoteAddr)
		http.Error(w, "pairing denied", http.StatusForbidden)
		return
	}

	secret, err := newSecret()
	if err != nil {
		PairFailed.Log(ctx, "name", req.Name, "remote", r.RemoteAddr, "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	name := uniqueAcceptName(l.store, req.Name, req.InstanceID)
	if err := l.store.Put(&Peer{
		Name:       name,
		InstanceID: req.InstanceID,
		Dial:       false,
		Token:      secret,
		CreatedAt:  nowRFC3339(),
	}); err != nil {
		PairFailed.Log(ctx, "name", req.Name, "remote", r.RemoteAddr, "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	Paired.Log(ctx, "name", req.Name, "instance", req.InstanceID, "remote", r.RemoteAddr, "peer", name)

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(PairResponse{
		Name:        l.selfName,
		InstanceID:  l.selfID,
		Fingerprint: l.selfFinger,
		Token:       secret,
	})
}

func uniqueAcceptName(s *Store, name, instanceID string) string {
	existing, ok := s.Get(name)
	if !ok || existing.InstanceID == instanceID {
		return name
	}
	for i := 2; i < 1000; i++ {
		cand := fmt.Sprintf("%s-%d", name, i)
		if e, ok := s.Get(cand); !ok || e.InstanceID == instanceID {
			return cand
		}
	}
	return name + "-" + instanceID[:min(8, len(instanceID))]
}

func isSixDigits(s string) bool {
	if len(s) != 6 {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

func RequestPair(ctx context.Context, baseURL string, req PairRequest, overlay bool) (_ *PairResponse, err error) {
	ctx, act := event.Start(ctx, PairInvite, "url", baseURL)
	defer act.End(&err)
	var capturedFP string
	tr := &http.Transport{}
	if !overlay && strings.HasPrefix(strings.ToLower(baseURL), "https://") {
		tr.TLSClientConfig = &tls.Config{
			InsecureSkipVerify: true,
			VerifyConnection: func(cs tls.ConnectionState) (err error) {
				capturedFP, err = checkServer(cs)
				return err
			},
		}
		cnsa.Apply(tr.TLSClientConfig)
	}
	client := &http.Client{
		Transport:     tr,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	body, _ := json.Marshal(req)
	url := strings.TrimRight(baseURL, "/") + pairPath
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("could not reach peer at %s: %w", baseURL, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusForbidden {
		return nil, fmt.Errorf("the peer DENIED the pairing request")
	}
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("peer returned %s: %s", resp.Status, strings.TrimSpace(string(b)))
	}
	var pr PairResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxPairBody)).Decode(&pr); err != nil {
		return nil, fmt.Errorf("could not parse peer response: %w", err)
	}
	if pr.Token == "" {
		return nil, fmt.Errorf("peer approved but returned no token")
	}
	if !overlay && capturedFP != "" {
		if pr.Fingerprint == "" {
			return nil, fmt.Errorf("peer served TLS but reported no cert fingerprint to pin")
		}
		if capturedFP != pr.Fingerprint {
			return nil, fmt.Errorf("peer cert fingerprint mismatch (served %s, claimed %s) — possible MITM", capturedFP, pr.Fingerprint)
		}
	}
	return &pr, nil
}
