package fleet

import (
	"bufio"
	"bytes"
	"context"
	"crypto/mldsa"
	"crypto/rand"
	"crypto/sha512"
	"crypto/subtle"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
)

const (
	DefaultEnrollTTL = 15 * time.Minute
	maxEnrollTTL     = 24 * time.Hour
	enrollKeep       = 7 * 24 * time.Hour

	codePrefix       = "tntfleet2_"
	oldCodePrefix    = "tntfleet1_"
	peerInvitePrefix = "tnt1_"
	maxCodeLen       = 8 << 10
	seedLen          = 32

	enrollContext = "tenant fleet enroll 2"
	enrollLabel   = "EXPORTER-tenant-fleet-enroll"

	EnrollPath = "/fleet/enroll"

	maxEnrollBody    = 16 << 10
	enrollAttempts   = 5
	enrollWindow     = time.Minute
	maxEnrollSources = 4096
	enrollDialWait   = 10 * time.Second
	enrollAnswerWait = 30 * time.Second
)

var ErrWrongCode = errors.New("fleet: that is not the code the machine shows")

type enrollCode struct {
	Name        string   `json:"n"`
	Addresses   []string `json:"a"`
	Fingerprint string   `json:"f"`
	Seed        string   `json:"s"`
	Expires     int64    `json:"e"`
}

func (c enrollCode) encode() string {
	b, _ := json.Marshal(c)
	return codePrefix + base64.RawURLEncoding.EncodeToString(b)
}

func parseEnrollCode(code string) (enrollCode, error) {
	var c enrollCode
	code = strings.TrimSpace(code)
	switch {
	case strings.HasPrefix(code, codePrefix):
	case strings.HasPrefix(code, oldCodePrefix):
		return c, errors.New("fleet: this enrollment code is from a master that has not moved to ML-DSA-87 certificates: update the master's Tenant and ask it for a new code")
	case strings.HasPrefix(code, peerInvitePrefix):
		return c, errors.New("fleet: this is a peer invite, not a fleet enrollment code")
	default:
		return c, fmt.Errorf("fleet: not a fleet enrollment code: one starts with %q", codePrefix)
	}
	if len(code) > maxCodeLen {
		return c, errors.New("fleet: the enrollment code is too long")
	}
	raw, err := base64.RawURLEncoding.DecodeString(code[len(codePrefix):])
	if err == nil {
		err = decodeStrict(raw, &c)
	}
	if err != nil {
		return enrollCode{}, fmt.Errorf("fleet: the enrollment code is damaged: %w", err)
	}
	if _, err := parseFingerprint(c.Fingerprint); err != nil || !validName(c.Name) || c.key() == nil ||
		len(c.Addresses) == 0 || validAddresses(c.Addresses) != nil || c.Expires <= 0 {
		return enrollCode{}, errors.New("fleet: the enrollment code is damaged")
	}
	if now := time.Now().Unix(); now > c.Expires {
		return enrollCode{}, fmt.Errorf("fleet: the enrollment code expired %s ago; ask for a new one",
			(time.Duration(now-c.Expires) * time.Second).String())
	}
	return c, nil
}

func (c enrollCode) key() *mldsa.PrivateKey {
	seed, err := base64.RawURLEncoding.DecodeString(c.Seed)
	if err != nil || len(seed) != seedLen {
		return nil
	}
	key, err := mldsa.NewPrivateKey(mldsa.MLDSA87(), seed)
	if err != nil {
		return nil
	}
	return key
}

func newEnrollKey() (seed, keyHash string, err error) {
	b := make([]byte, seedLen)
	_, _ = rand.Read(b)
	key, err := mldsa.NewPrivateKey(mldsa.MLDSA87(), b)
	if err != nil {
		return "", "", fmt.Errorf("fleet: make the enrollment key: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), hashKey(key.PublicKey().Bytes()), nil
}

func hashKey(public []byte) string {
	sum := sha512.Sum384(public)
	return hex.EncodeToString(sum[:])
}

func enrollMessage(cs *tls.ConnectionState, childFingerprint string) ([]byte, error) {
	if cs == nil {
		return nil, ErrNoCertificate
	}
	binding, err := cs.ExportKeyingMaterial(enrollLabel, nil, sha512.Size384)
	if err != nil {
		return nil, fmt.Errorf("fleet: the connection has no secret to bind the enrollment to: %w", err)
	}
	return []byte(strings.Join([]string{enrollContext, hex.EncodeToString(binding), childFingerprint, ""}, "\n")), nil
}

func (d *fileData) enrollment(hash string) *enrollment {
	var found *enrollment
	for _, e := range d.Enrollments {
		if subtle.ConstantTimeCompare([]byte(e.Key), []byte(hash)) == 1 {
			found = e
		}
	}
	return found
}

func (d *fileData) reserved(name string, now time.Time) bool {
	return slices.ContainsFunc(d.Enrollments, func(e *enrollment) bool {
		return e.UsedBy == "" && e.Expires >= now.Unix() && strings.EqualFold(e.Name, name)
	})
}

func (d *fileData) prune(now time.Time) {
	cutoff := now.Add(-enrollKeep).Unix()
	d.Enrollments = slices.DeleteFunc(d.Enrollments, func(e *enrollment) bool { return e.Expires < cutoff })
}

func (d *fileData) newID() string {
	for {
		var b [8]byte
		_, _ = rand.Read(b[:])
		if id := "m" + hex.EncodeToString(b[:]); d.Machines[id] == nil {
			return id
		}
	}
}

func (s *Store) CreateEnrollment(masterFingerprint, name string, ttl time.Duration, adopt string) (string, error) {
	if _, err := parseFingerprint(masterFingerprint); err != nil {
		return "", fmt.Errorf("the master's fingerprint: %w", err)
	}
	if !validName(name) {
		return "", errInvalidName(name)
	}
	if adopt != "" && !validID(adopt) {
		return "", ErrUnknown
	}
	if ttl == 0 {
		ttl = DefaultEnrollTTL
	}
	if ttl < time.Second || ttl > maxEnrollTTL {
		return "", fmt.Errorf("fleet: an enrollment code lasts between a second and %s", maxEnrollTTL)
	}
	seed, keyHash, err := newEnrollKey()
	if err != nil {
		return "", err
	}
	code := enrollCode{Name: name, Fingerprint: masterFingerprint, Seed: seed}
	err = s.mutate(func(d *fileData) error {
		if len(d.Addresses) == 0 {
			return errors.New("fleet: the master has no address for a child to dial yet")
		}
		if d.named(name, "") != nil {
			return fmt.Errorf("fleet: the name %q is taken", name)
		}
		if adopt != "" {
			if old, ok := d.Machines[adopt]; !ok {
				return ErrUnknown
			} else if old.State != StateRevoked {
				return errors.New("fleet: only a revoked machine's id can be adopted")
			}
		}
		d.Enrollments = slices.DeleteFunc(d.Enrollments, func(e *enrollment) bool {
			return e.UsedBy == "" && strings.EqualFold(e.Name, name)
		})
		code.Addresses = slices.Clone(d.Addresses)
		code.Expires = s.now().Add(ttl).Unix()
		d.Enrollments = append(d.Enrollments, &enrollment{Name: name, Key: keyHash, Expires: code.Expires, Adopt: adopt})
		return nil
	})
	if err != nil {
		return "", err
	}
	return code.encode(), nil
}

func ConfirmCode(masterFingerprint, childFingerprint string) string {
	sum := sha512.Sum384([]byte("tenant fleet confirm 2\n" + masterFingerprint + "\n" + childFingerprint))
	return fmt.Sprintf("%06d", binary.BigEndian.Uint64(sum[:8])%1_000_000)
}

func (s *Store) Confirm(masterFingerprint, id, code string) (Machine, error) {
	if _, err := parseFingerprint(masterFingerprint); err != nil {
		return Machine{}, fmt.Errorf("the master's fingerprint: %w", err)
	}
	code = strings.Join(strings.Fields(code), "")
	var out Machine
	err := s.change(id, func(_ *fileData, m *Machine) error {
		if m.State != StatePending {
			return fmt.Errorf("fleet: the machine is %s, not waiting for confirmation", m.State)
		}
		if subtle.ConstantTimeCompare([]byte(ConfirmCode(masterFingerprint, m.Fingerprint)), []byte(code)) != 1 {
			return ErrWrongCode
		}
		m.State, m.ConfirmedAt = StateConfirmed, s.now().UTC().Truncate(time.Second)
		out = *m
		return nil
	})
	return out, err
}

type Reason string

const (
	RefusedRateLimit   Reason = "rate_limited"
	RefusedMethod      Reason = "bad_method"
	RefusedNoCert      Reason = "no_certificate"
	RefusedOff         Reason = "enrollment_off"
	RefusedUnavailable Reason = "store_unreadable"
	RefusedTooLarge    Reason = "body_too_large"
	RefusedBadRequest  Reason = "bad_request"
	RefusedUnknownCode Reason = "unknown_code"
	RefusedBadProof    Reason = "bad_proof"
	RefusedExpired     Reason = "expired_code"
	RefusedReplay      Reason = "replayed_code"
	RefusedConflict    Reason = "conflict"
)

type Refusal struct {
	Time        time.Time
	Source      string
	Reason      Reason
	Fingerprint string
	Name        string
	Machine     string
}

func (r *Refusal) Error() string { return "fleet: enrollment refused: " + string(r.Reason) }

func (s *Store) enroll(hash, fingerprint string, rep Reported) (Machine, error) {
	var out Machine
	err := s.mutate(func(d *fileData) error {
		now := s.now()
		e := d.enrollment(hash)
		switch {
		case d.EnrollOff:
			return &Refusal{Reason: RefusedOff}
		case e == nil:
			return &Refusal{Reason: RefusedUnknownCode}
		case e.UsedBy != "":
			return &Refusal{Reason: RefusedReplay, Name: e.Name, Machine: e.UsedBy}
		case now.Unix() > e.Expires:
			return &Refusal{Reason: RefusedExpired, Name: e.Name}
		}
		conflict := &Refusal{Reason: RefusedConflict, Name: e.Name}
		id := e.Adopt
		if old, ok := d.Machines[id]; id != "" && (!ok || old.State != StateRevoked) {
			return conflict
		}
		for other, m := range d.Machines {
			if other != id && m.Fingerprint == fingerprint {
				return conflict
			}
		}
		if d.named(e.Name, "") != nil {
			return conflict
		}
		if id == "" {
			id = d.newID()
		}
		m := &Machine{ID: id, Name: e.Name, Fingerprint: fingerprint, State: StatePending, Reported: rep,
			EnrolledAt: now.UTC().Truncate(time.Second)}
		d.Machines[id], e.UsedBy, out = m, id, *m
		return nil
	})
	return out, err
}

type enrollRequest struct {
	Key   []byte `json:"key"`
	Proof []byte `json:"proof"`
	Reported
}

type enrollResponse struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Confirmed bool   `json:"confirmed,omitempty"`
}

func parseEnrollRequest(b []byte) (enrollRequest, error) {
	var req enrollRequest
	dec := json.NewDecoder(bytes.NewReader(b))
	if err := dec.Decode(&req); err != nil {
		return enrollRequest{}, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return enrollRequest{}, errors.New("unexpected data after the request")
	}
	if len(req.Key) != mldsa.MLDSA87PublicKeySize || len(req.Proof) != mldsa.MLDSA87SignatureSize {
		return enrollRequest{}, errors.New("no enrollment key and proof")
	}
	if err := req.Reported.validate(); err != nil {
		return enrollRequest{}, err
	}
	return req, nil
}

type attemptLimiter struct {
	mu      sync.Mutex
	max     int
	window  time.Duration
	sources map[string]*attempts
	fullAt  time.Time
}

type attempts struct {
	n     int
	start time.Time
}

func (l *attemptLimiter) allow(key string, now time.Time) (ok, report bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	a := l.sources[key]
	if a != nil && now.Sub(a.start) >= l.window {
		a = nil
	}
	if a == nil {
		if len(l.sources) >= maxEnrollSources {
			for k, v := range l.sources {
				if now.Sub(v.start) >= l.window {
					delete(l.sources, k)
				}
			}
		}
		if len(l.sources) >= maxEnrollSources && l.sources[key] == nil {
			report = now.Sub(l.fullAt) >= l.window
			if report {
				l.fullAt = now
			}
			return false, report
		}
		if l.sources == nil {
			l.sources = map[string]*attempts{}
		}
		a = &attempts{start: now}
		l.sources[key] = a
	}
	a.n++
	return a.n <= l.max, a.n == l.max+1
}

func sourceKey(remoteAddr string) string {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		return remoteAddr
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return host
	}
	if addr = addr.Unmap().WithZone(""); addr.Is6() {
		if p, err := addr.Prefix(64); err == nil {
			return p.String()
		}
	}
	return addr.String()
}

type enrollHandler struct {
	store    *Store
	refused  func(Refusal)
	alert    func(Refusal)
	enrolled func(m Machine, remote string) bool
	limit    attemptLimiter
}

func NewEnrollHandler(s *Store, refused, alert func(Refusal)) http.Handler {
	return newEnrollHandler(s, refused, alert, nil)
}

func newEnrollHandler(s *Store, refused, alert func(Refusal), enrolled func(Machine, string) bool) http.Handler {
	return &enrollHandler{store: s, refused: refused, alert: alert, enrolled: enrolled,
		limit: attemptLimiter{max: enrollAttempts, window: enrollWindow}}
}

func (h *enrollHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ref := Refusal{Time: h.store.now(), Source: r.RemoteAddr}
	refuse := func(status int, reason Reason, answer string) {
		ref.Reason = reason
		if h.refused != nil {
			h.refused(ref)
		}
		if reason == RefusedReplay && h.alert != nil {
			h.alert(ref)
		}
		http.Error(w, answer, status)
	}
	body, bodyErr := io.ReadAll(http.MaxBytesReader(w, r.Body, maxEnrollBody))
	if ok, report := h.limit.allow(sourceKey(r.RemoteAddr), ref.Time); !ok {
		if report {
			refuse(http.StatusTooManyRequests, RefusedRateLimit, "too many enrollment attempts; try again in a minute")
		} else {
			http.Error(w, "too many enrollment attempts; try again in a minute", http.StatusTooManyRequests)
		}
		return
	}
	leaf, _, err := verified(r.TLS)
	if err != nil {
		refuse(http.StatusForbidden, RefusedNoCert, "a client certificate is required")
		return
	}
	ref.Fingerprint = fingerprintOf(leaf.Raw)
	if r.Method != http.MethodPost {
		refuse(http.StatusMethodNotAllowed, RefusedMethod, "POST only")
		return
	}
	if err := h.store.Err(); err != nil {
		refuse(http.StatusServiceUnavailable, RefusedUnavailable, "enrollment is not available")
		return
	}
	if !h.store.EnrollOpen() {
		refuse(http.StatusServiceUnavailable, RefusedOff, "enrollment is switched off on the master")
		return
	}
	if bodyErr != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(bodyErr, &tooLarge) {
			refuse(http.StatusRequestEntityTooLarge, RefusedTooLarge, "request body too large")
		} else {
			refuse(http.StatusBadRequest, RefusedBadRequest, "bad request")
		}
		return
	}
	req, err := parseEnrollRequest(body)
	if err != nil {
		refuse(http.StatusBadRequest, RefusedBadRequest, "bad request")
		return
	}
	hash := hashKey(req.Key)
	d, _, err := h.store.view()
	if err != nil {
		refuse(http.StatusServiceUnavailable, RefusedUnavailable, "enrollment is not available")
		return
	}
	e := d.enrollment(hash)
	if e == nil {
		refuse(http.StatusForbidden, RefusedUnknownCode, "enrollment refused")
		return
	}
	ref.Name = e.Name
	key, err := mldsa.NewPublicKey(mldsa.MLDSA87(), req.Key)
	var msg []byte
	if err == nil {
		msg, err = enrollMessage(r.TLS, ref.Fingerprint)
	}
	if err == nil {
		err = mldsa.Verify(key, msg, req.Proof, &mldsa.Options{Context: enrollContext})
	}
	if err != nil {
		refuse(http.StatusForbidden, RefusedBadProof, "enrollment refused")
		return
	}
	m, err := h.store.enroll(hash, ref.Fingerprint, req.Reported)
	if err != nil {
		var why *Refusal
		if !errors.As(err, &why) {
			refuse(http.StatusServiceUnavailable, RefusedUnavailable, "enrollment is not available")
			return
		}
		if why.Reason == RefusedOff {
			refuse(http.StatusServiceUnavailable, RefusedOff, "enrollment is switched off on the master")
			return
		}
		ref.Name, ref.Machine = why.Name, why.Machine
		refuse(http.StatusForbidden, why.Reason, "enrollment refused")
		return
	}
	Enrolled.Log(r.Context(), "name", m.Name, "machine", m.ID, "remote", r.RemoteAddr, "certificate", ref.Fingerprint)
	confirmed := h.enrolled != nil && h.enrolled(m, r.RemoteAddr)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(enrollResponse{ID: m.ID, Name: m.Name, Confirmed: confirmed})
}

func Enroll(ctx context.Context, code string, id Identity, self Reported) (Child, string, error) {
	fail := func(err error) (Child, string, error) { return Child{}, "", err }
	ec, err := parseEnrollCode(code)
	if err != nil {
		return fail(err)
	}
	if err := self.validate(); err != nil {
		return fail(err)
	}
	if !validSandbox(self.Sandbox) {
		return fail(errInvalidSandbox)
	}
	cfg, err := childTLS(id, ec.Fingerprint, enrollServerName)
	if err != nil {
		return fail(err)
	}
	key := ec.key()

	var (
		conn   net.Conn
		failed []error
	)
	for _, addr := range ec.Addresses {
		dctx, cancel := context.WithTimeout(ctx, enrollDialWait)
		c, err := (&tls.Dialer{Config: cfg}).DialContext(dctx, "tcp", addr)
		cancel()
		if err == nil {
			conn = c
			break
		}
		failed = append(failed, fmt.Errorf("%s: %w", addr, err))
	}
	if conn == nil {
		return fail(fmt.Errorf("fleet: could not reach the master: %w", errors.Join(failed...)))
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(ctx, enrollAnswerWait)
	defer cancel()
	defer context.AfterFunc(ctx, func() { _ = conn.Close() })()

	cs := conn.(*tls.Conn).ConnectionState()
	msg, err := enrollMessage(&cs, id.Fingerprint)
	if err != nil {
		return fail(err)
	}
	proof, err := key.Sign(nil, msg, &mldsa.Options{Context: enrollContext})
	if err != nil {
		return fail(fmt.Errorf("fleet: sign the enrollment: %w", err))
	}
	body, _ := json.Marshal(enrollRequest{Key: key.PublicKey().Bytes(), Proof: proof, Reported: self})

	req, _ := http.NewRequest(http.MethodPost, "https://"+enrollServerName+EnrollPath, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Close = true
	if err := req.Write(conn); err != nil {
		return fail(fmt.Errorf("fleet: send the enrollment: %w", err))
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), req)
	if err != nil {
		return fail(fmt.Errorf("fleet: the master closed the connection without answering (is enrollment switched off there?): %w", err))
	}
	defer resp.Body.Close()
	answer, err := io.ReadAll(io.LimitReader(resp.Body, maxEnrollBody))
	if err != nil {
		return fail(fmt.Errorf("fleet: read the master's answer: %w", err))
	}
	if resp.StatusCode != http.StatusOK {
		return fail(fmt.Errorf("fleet: the master answered %d: %s", resp.StatusCode, clip(string(answer))))
	}
	var out enrollResponse
	if err := json.Unmarshal(answer, &out); err != nil {
		return fail(fmt.Errorf("fleet: the master's answer: %w", err))
	}
	child := Child{ID: out.ID, Name: out.Name, MasterAddresses: ec.Addresses, MasterFingerprint: ec.Fingerprint,
		Sandbox: self.Sandbox, Ceiling: Ceiling(self.Ceiling)}
	if err := child.validate(); err != nil {
		return fail(fmt.Errorf("fleet: the master's answer: %w", err))
	}
	if out.Confirmed {
		return child, "", nil
	}
	return child, ConfirmCode(ec.Fingerprint, id.Fingerprint), nil
}

const clipMost = 400

func clip(s string) string {
	s = strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return ' '
		}
		return r
	}, strings.ToValidUTF8(s, "?"))
	if s = strings.TrimSpace(s); len(s) <= clipMost {
		return s
	}
	const mark = "…"
	s = strings.ToValidUTF8(s[:clipMost-len(mark)], "")
	if i := strings.LastIndexByte(s, ' '); i > 0 && i >= len(s)-40 {
		s = s[:i]
	}
	return strings.TrimRight(s, " ") + mark
}
