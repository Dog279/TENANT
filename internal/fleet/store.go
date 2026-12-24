package fleet

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"filippo.io/age"

	"tenant/internal/datalock"
	"tenant/internal/secrets"
)

const (
	storeFileName = "fleet.json"
	storeVersion  = 1
	maxStoreBytes = 4 << 20
	storeReserve  = 64 << 10

	maxNameLen      = 63
	maxEnrollGroups = 16
	maxAddresses    = 16
	maxAddressLen   = 255
	maxReportedLen  = 128
)

const WaitingForConfirmation = "waiting for confirmation"

var (
	ErrUnreadable = errors.New("fleet: fleet.json cannot be read")
	ErrUnknown    = errors.New("fleet: unknown machine")
	ErrPending    = errors.New("fleet: " + WaitingForConfirmation)
	ErrPaused     = errors.New("fleet: the machine is paused")
	ErrRevoked    = errors.New("fleet: the machine is revoked")
)

type State string

const (
	StatePending   State = "pending"
	StateConfirmed State = "confirmed"
	StatePaused    State = "paused"
	StateRevoked   State = "revoked"
)

func (s State) valid() bool {
	switch s {
	case StatePending, StateConfirmed, StatePaused, StateRevoked:
		return true
	}
	return false
}

type Reported struct {
	OS      string `json:"os"`
	User    string `json:"user,omitempty"`
	Version string `json:"version,omitempty"`
	Sandbox string `json:"sandbox,omitempty"`
	Ceiling string `json:"ceiling"`
}

func (r Reported) validate() error {
	switch r.OS {
	case "windows", "linux", "darwin":
	default:
		return errors.New("fleet: the reported OS is not windows, linux or darwin")
	}
	if !Ceiling(r.Ceiling).valid() {
		return errors.New("fleet: the reported ceiling is not full, no-exec or read-only")
	}
	for _, text := range []string{r.User, r.Version, r.Sandbox} {
		if len(text) > maxReportedLen || !printable(text) {
			return fmt.Errorf("fleet: a reported value is longer than %d bytes or is not printable text", maxReportedLen)
		}
	}
	return nil
}

func printable(s string) bool {
	return utf8.ValidString(s) && strings.IndexFunc(s, func(r rune) bool { return !unicode.IsPrint(r) }) < 0
}

type Machine struct {
	ID          string   `json:"-"`
	Name        string   `json:"name"`
	Fingerprint string   `json:"fingerprint"`
	Next        string   `json:"next_fingerprint,omitempty"`
	State       State    `json:"state"`
	Reported    Reported `json:"reported"`

	EnrolledAt  time.Time `json:"enrolled_at"`
	ConfirmedAt time.Time `json:"confirmed_at,omitzero"`
	RevokedAt   time.Time `json:"revoked_at,omitzero"`
	Wipe        bool      `json:"wipe,omitempty"`
}

type fileData struct {
	Version        int                 `json:"version"`
	Addresses      []string            `json:"addresses,omitempty"`
	EnrollOff      bool                `json:"enroll_off,omitempty"`
	Machines       map[string]*Machine `json:"machines"`
	Enrollments    []*enrollment       `json:"enrollments,omitempty"`
	Recovery       string              `json:"recovery,omitempty"`
	RecoveryProven time.Time           `json:"recovery_proven,omitzero"`
}

type enrollment struct {
	Name    string   `json:"name"`
	Key     string   `json:"key_sha384,omitempty"`
	Secret  string   `json:"secret_sha256,omitempty"`
	Expires int64    `json:"expires"`
	Adopt   string   `json:"adopt,omitempty"`
	UsedBy  string   `json:"used_by,omitempty"`
	Groups  []string `json:"groups,omitempty"`
}

func emptyData() *fileData {
	return &fileData{Version: storeVersion, Machines: map[string]*Machine{}}
}

func decodeStrict(b []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("unexpected data after the JSON value")
	}
	return uniqueKeys(json.NewDecoder(bytes.NewReader(b)))
}

func uniqueKeys(dec *json.Decoder) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	open, _ := tok.(json.Delim)
	if open != '{' && open != '[' {
		return nil
	}
	seen := map[string]bool{}
	for dec.More() {
		if open == '{' {
			tok, err := dec.Token()
			if err != nil {
				return err
			}
			key := strings.ToLower(tok.(string))
			if seen[key] {
				return fmt.Errorf("the key %q is there twice", tok)
			}
			seen[key] = true
		}
		if err := uniqueKeys(dec); err != nil {
			return err
		}
	}
	_, err = dec.Token()
	return err
}

func parseStore(b []byte) (*fileData, error) {
	if len(b) > maxStoreBytes {
		return nil, fmt.Errorf("fleet.json is larger than %d bytes", maxStoreBytes)
	}
	d := &fileData{}
	if err := decodeStrict(b, d); err != nil {
		return nil, err
	}
	if d.Version != storeVersion {
		return nil, fmt.Errorf("fleet.json is version %d and this Tenant reads version %d", d.Version, storeVersion)
	}
	if err := validAddresses(d.Addresses); err != nil {
		return nil, err
	}
	if err := validRecovery(d.Recovery, d.RecoveryProven); err != nil {
		return nil, err
	}
	if d.Machines == nil {
		d.Machines = map[string]*Machine{}
	}
	prints, names := map[string]bool{}, map[string]bool{}
	for id, m := range d.Machines {
		if !validID(id) || m == nil {
			return nil, fmt.Errorf("machine id %q is not valid", id)
		}
		m.ID = id
		if !validName(m.Name) {
			return nil, fmt.Errorf("machine %s has an invalid name", id)
		}
		_, perr := parseFingerprint(m.Fingerprint)
		if oldPin := len(m.Fingerprint) == oldPinLen; oldPin || m.Next != "" {
			if m.State != StateRevoked {
				return nil, fmt.Errorf("machine %s (%s) is still pinned by the certificate it had before the ML-DSA-87 profile, and this Tenant links no machine by one. "+
					"The Tenant that ran here before (0.4.0-beta.3 or older) can still update it, and it then moves by itself. "+
					"Or revoke it there, or take its entry out of fleet.json, and enroll the machine again", id, m.Name)
			}
			m.Next = ""
			if oldPin {
				_, perr = parseDigest(m.Fingerprint, oldPinLen/2)
			}
		}
		if perr != nil {
			return nil, fmt.Errorf("machine %s: %w", id, perr)
		}
		if !m.State.valid() {
			return nil, fmt.Errorf("machine %s has an unknown state", id)
		}
		if err := m.Reported.validate(); err != nil {
			return nil, fmt.Errorf("machine %s: %w", id, err)
		}
		if prints[m.Fingerprint] {
			return nil, fmt.Errorf("machine %s has the certificate of another machine", id)
		}
		prints[m.Fingerprint] = true
		if m.Wipe && m.State != StateRevoked {
			return nil, fmt.Errorf("machine %s is to wipe itself and is not revoked", id)
		}
		if m.State == StateRevoked {
			continue
		}
		if key := strings.ToLower(m.Name); names[key] {
			return nil, fmt.Errorf("two machines are named %q", m.Name)
		} else {
			names[key] = true
		}
	}
	d.Enrollments = slices.DeleteFunc(d.Enrollments, func(e *enrollment) bool { return e != nil && e.Key == "" && e.Secret != "" })
	for _, e := range d.Enrollments {
		if e == nil || !validName(e.Name) || e.Expires <= 0 || len(e.Groups) > maxEnrollGroups ||
			(e.Adopt != "" && !validID(e.Adopt)) || (e.UsedBy != "" && !validID(e.UsedBy)) ||
			slices.ContainsFunc(e.Groups, func(g string) bool { return g == "" || len(g) > maxNameLen || !printable(g) }) {
			return nil, errors.New("an enrollment record is not valid")
		}
		if _, err := parseFingerprint(e.Key); err != nil || e.Secret != "" {
			return nil, errors.New("an enrollment record is not valid")
		}
	}
	return d, nil
}

func validID(s string) bool {
	if len(s) != 17 || s[0] != 'm' {
		return false
	}
	for i := 1; i < len(s); i++ {
		if c := s[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func validName(s string) bool {
	if len(s) == 0 || len(s) > maxNameLen || validID(s) {
		return false
	}
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case i > 0 && (c == '.' || c == '-' || c == '_'):
		default:
			return false
		}
	}
	return true
}

func CheckAddresses(list []string) error { return validAddresses(list) }

func validAddresses(list []string) error {
	if len(list) > maxAddresses {
		return fmt.Errorf("fleet: more than %d master addresses", maxAddresses)
	}
	for _, a := range list {
		if !validAddress(a) {
			return fmt.Errorf("fleet: %q is not a host:port address", a)
		}
	}
	return nil
}

func validAddress(a string) bool {
	if len(a) > maxAddressLen {
		return false
	}
	host, port, err := net.SplitHostPort(a)
	if err != nil || host == "" || len(port) == 0 || len(port) > 5 {
		return false
	}
	n := 0
	for i := 0; i < len(port); i++ {
		if port[i] < '0' || port[i] > '9' {
			return false
		}
		n = n*10 + int(port[i]-'0')
	}
	if n < 1 || n > 65535 {
		return false
	}
	for i := 0; i < len(host); i++ {
		switch c := host[i]; {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case c == '.' || c == '-' || c == '_' || c == ':' || c == '%':
		default:
			return false
		}
	}
	return true
}

const oldPinLen = 2 * sha256.Size

type pin struct {
	sum     []byte
	machine *Machine
}

type Store struct {
	path       string
	now        func() time.Time
	watchEvery time.Duration

	wmu sync.Mutex

	mu    sync.Mutex
	data  *fileData
	pins  []pin
	stamp stamp
	err   error

	had atomic.Bool
}

var errGone = errors.New("fleet.json was here and is gone: put it back (to start the fleet over, move the master's identity away too and run fleet init)")

type stamp struct {
	mod    time.Time
	size   int64
	exists bool
}

func (a stamp) same(b stamp) bool {
	return a.exists == b.exists && a.size == b.size && a.mod.Equal(b.mod)
}

func StorePath(dir string) string { return filepath.Join(dir, storeFileName) }

func Open(dir string) *Store {
	s := &Store{path: StorePath(dir), now: time.Now, watchEvery: time.Second, data: emptyData()}
	s.mu.Lock()
	s.refreshLocked(false)
	s.mu.Unlock()
	return s
}

func readStore(path string, lock bool) (*fileData, stamp, error) {
	if lock {
		l, err := datalock.FileIfThere(path, false)
		switch {
		case err == nil:
			defer l.Release()
		case !errors.Is(err, fs.ErrNotExist):
			return nil, stamp{}, err
		}
	}
	fi, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return emptyData(), stamp{}, nil
	}
	if err != nil {
		return nil, stamp{}, err
	}
	st := stamp{mod: fi.ModTime(), size: fi.Size(), exists: true}
	if fi.Size() > maxStoreBytes {
		return nil, st, fmt.Errorf("fleet.json is larger than %d bytes", maxStoreBytes)
	}
	var b []byte
	err = retry(func() (err error) {
		b, err = secrets.ReadFile(path)
		return err
	}, sharedForAnInstant)
	if err != nil {
		return nil, stamp{}, err
	}
	d, err := parseStore(b)
	return d, st, err
}

func (s *Store) refreshLocked(force bool) {
	if !force {
		fi, err := os.Lstat(s.path)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			if !s.stamp.exists && (s.err == nil || s.err == errGone) {
				return
			}
		case err == nil:
			if s.stamp.same(stamp{mod: fi.ModTime(), size: fi.Size(), exists: true}) {
				return
			}
		}
	}
	d, st, err := readStore(s.path, true)
	if err == nil && !st.exists && s.had.Load() {
		err = errGone
	}
	if err != nil {
		s.data, s.pins, s.stamp, s.err = emptyData(), nil, st, err
		return
	}
	if st.exists {
		s.had.Store(true)
	}
	pins := make([]pin, 0, len(d.Machines))
	for _, m := range d.Machines {
		sum, _ := hex.DecodeString(m.Fingerprint)
		pins = append(pins, pin{sum: sum, machine: m})
	}
	s.data, s.pins, s.stamp, s.err = d, pins, st, nil
}

func (s *Store) view() (*fileData, []pin, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refreshLocked(false)
	if s.err != nil {
		return nil, nil, fmt.Errorf("%w: %w", ErrUnreadable, s.err)
	}
	return s.data, s.pins, nil
}

func (s *Store) Forget() {
	s.had.Store(false)
	s.mu.Lock()
	s.refreshLocked(true)
	s.mu.Unlock()
}

func (s *Store) Err() error {
	_, _, err := s.view()
	return err
}

func (s *Store) OnDisk() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refreshLocked(false)
	return s.stamp.exists
}

func (s *Store) Machines() ([]Machine, error) {
	d, _, err := s.view()
	if err != nil {
		return nil, err
	}
	out := make([]Machine, 0, len(d.Machines))
	for _, m := range d.Machines {
		out = append(out, *m)
	}
	slices.SortFunc(out, func(a, b Machine) int {
		return cmp.Or(strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), strings.Compare(a.ID, b.ID))
	})
	return out, nil
}

func (s *Store) Machine(id string) (Machine, error) {
	d, _, err := s.view()
	if err != nil {
		return Machine{}, err
	}
	m, ok := d.Machines[id]
	if !ok {
		return Machine{}, ErrUnknown
	}
	return *m, nil
}

func (s *Store) ByName(name string) (Machine, error) {
	d, _, err := s.view()
	if err != nil {
		return Machine{}, err
	}
	if m := d.named(name, ""); m != nil {
		return *m, nil
	}
	return Machine{}, ErrUnknown
}

func (d *fileData) named(name, except string) *Machine {
	for id, m := range d.Machines {
		if id != except && m.State != StateRevoked && strings.EqualFold(m.Name, name) {
			return m
		}
	}
	return nil
}

func (s *Store) Identify(cs *tls.ConnectionState) (Machine, error) {
	_, sum, err := verified(cs)
	if err != nil {
		return Machine{}, err
	}
	_, pins, err := s.view()
	if err != nil {
		return Machine{}, err
	}
	found := -1
	for i := range pins {
		found = subtle.ConstantTimeSelect(subtle.ConstantTimeCompare(pins[i].sum, sum), i, found)
	}
	if found < 0 {
		return Machine{}, ErrUnknown
	}
	m := *pins[found].machine
	if m.State == StateRevoked && !m.Wipe {
		return Machine{}, ErrRevoked
	}
	return m, nil
}

func (s *Store) Check(id string) error {
	m, err := s.Machine(id)
	if err != nil {
		return err
	}
	return m.check()
}

func (m Machine) check() error {
	switch m.State {
	case StateConfirmed:
		return nil
	case StatePending:
		return ErrPending
	case StatePaused:
		return ErrPaused
	}
	return ErrRevoked
}

func (s *Store) Addresses() ([]string, error) {
	d, _, err := s.view()
	if err != nil {
		return nil, err
	}
	return slices.Clone(d.Addresses), nil
}

func (s *Store) EnrollOpen() bool {
	d, _, err := s.view()
	return err == nil && !d.EnrollOff
}

func (s *Store) Watch(ctx context.Context, held func() []string, fn func(id string, state State)) {
	known := map[string]State{}
	tick := time.NewTicker(s.watchEvery)
	defer tick.Stop()
	for {
		var holding []string
		if held != nil {
			holding = held()
		}
		if now := s.states(true); now != nil {
			for id, state := range now {
				held := (state == StatePaused || state == StatePending) && slices.Contains(holding, id)
				if known[id] != state || held {
					fn(id, state)
				}
			}
			for id, state := range known {
				if _, ok := now[id]; !ok && state != StateRevoked {
					fn(id, StateRevoked)
					now[id] = StateRevoked
				}
			}
			for _, id := range holding {
				if _, ok := now[id]; ok {
					continue
				}
				if _, read := known[id]; !read {
					fn(id, StateRevoked)
				}
				now[id] = StateRevoked
			}
			known = now
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (s *Store) states(force bool) map[string]State {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refreshLocked(force)
	if s.err != nil {
		return nil
	}
	out := make(map[string]State, len(s.data.Machines))
	for id, m := range s.data.Machines {
		out[id] = m.State
	}
	return out
}

var errUnchanged = errors.New("unchanged")

func (s *Store) mutate(fn func(d *fileData) error) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	err := s.write(fn)
	s.mu.Lock()
	s.refreshLocked(true)
	s.mu.Unlock()
	if errors.Is(err, errUnchanged) {
		return nil
	}
	return err
}

func (s *Store) write(fn func(d *fileData) error) error {
	lock, err := datalock.File(s.path, true)
	if err != nil {
		return fmt.Errorf("fleet: lock fleet.json: %w", err)
	}
	defer lock.Release()
	d, prev, err := readStore(s.path, false)
	if err == nil && !prev.exists && s.had.Load() {
		err = errGone
	}
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUnreadable, err)
	}
	records := len(d.Machines) + len(d.Enrollments)
	if err := fn(d); err != nil {
		return err
	}
	d.prune(s.now())
	b, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return fmt.Errorf("fleet: encode fleet.json: %w", err)
	}
	limit := maxStoreBytes
	if len(d.Machines)+len(d.Enrollments) > records {
		limit -= storeReserve
	}
	if b = append(b, '\n'); len(b) > limit {
		return fmt.Errorf("fleet: fleet.json would grow past %d bytes", limit)
	}
	if _, err := parseStore(b); err != nil {
		return fmt.Errorf("fleet: the change is not saved, it would leave fleet.json unreadable: %w", err)
	}
	if err := writePrivate(s.path, b); err != nil {
		return fmt.Errorf("fleet: save fleet.json: %w", err)
	}
	if fi, err := os.Lstat(s.path); err == nil && prev.exists && !fi.ModTime().After(prev.mod) {
		_ = os.Chtimes(s.path, time.Time{}, prev.mod.Add(time.Millisecond))
	}
	return nil
}

func writePrivate(path string, b []byte) error {
	for wait := time.Millisecond; ; wait *= 2 {
		err := secrets.WriteFile(path, b)
		if err == nil || wait > 512*time.Millisecond || !heldForAnInstant(err) {
			return err
		}
		time.Sleep(wait)
	}
}

func heldForAnInstant(err error) bool {
	const sharingViolation = syscall.Errno(32)
	return runtime.GOOS == "windows" && (errors.Is(err, fs.ErrPermission) || errors.Is(err, sharingViolation))
}

func steady(op func() error) error { return retry(op, heldForAnInstant) }

func sharedForAnInstant(err error) bool {
	const sharingViolation = syscall.Errno(32)
	return runtime.GOOS == "windows" && errors.Is(err, sharingViolation)
}

func retry(op func() error, held func(error) bool) error {
	for wait := time.Millisecond; ; wait *= 2 {
		err := op()
		if err == nil || wait > 512*time.Millisecond || !held(err) {
			return err
		}
		time.Sleep(wait)
	}
}

func peekSteady(path string) ([]byte, error) {
	for wait := time.Millisecond; ; wait *= 2 {
		b, err := secrets.Peek(path)
		if err == nil || wait > 512*time.Millisecond || !heldForAnInstant(err) {
			return b, err
		}
		time.Sleep(wait)
	}
}

func (s *Store) change(id string, fn func(d *fileData, m *Machine) error) error {
	return s.mutate(func(d *fileData) error {
		m, ok := d.Machines[id]
		if !ok {
			return ErrUnknown
		}
		return fn(d, m)
	})
}

func (s *Store) SetAddresses(addresses []string) error {
	if err := validAddresses(addresses); err != nil {
		return err
	}
	return s.mutate(func(d *fileData) error {
		if slices.Equal(d.Addresses, addresses) {
			return errUnchanged
		}
		d.Addresses = slices.Clone(addresses)
		return nil
	})
}

func validRecovery(recipient string, proven time.Time) error {
	if recipient == "" {
		if !proven.IsZero() {
			return errors.New("fleet: a recovery key is recorded as proven and there is none")
		}
		return nil
	}
	if _, err := age.ParseX25519Recipient(recipient); err != nil || recipient != strings.ToLower(recipient) {
		return errors.New("fleet: the recovery key is not an age X25519 recipient")
	}
	return nil
}

func (s *Store) Recovery() (recipient string, proven time.Time, err error) {
	d, _, err := s.view()
	if err != nil {
		return "", time.Time{}, err
	}
	return d.Recovery, d.RecoveryProven, nil
}

func (s *Store) SetRecovery(recipient string, proven time.Time) error {
	if err := validRecovery(recipient, proven); err != nil {
		return err
	}
	return s.mutate(func(d *fileData) error {
		d.Recovery, d.RecoveryProven = recipient, proven.UTC()
		return nil
	})
}

func (s *Store) SetEnrollOpen(open bool) error {
	return s.mutate(func(d *fileData) error {
		if d.EnrollOff == !open {
			return errUnchanged
		}
		d.EnrollOff = !open
		return nil
	})
}

func (s *Store) Rename(id, name string) error {
	if !validName(name) {
		return errInvalidName(name)
	}
	return s.change(id, func(d *fileData, m *Machine) error {
		if m.State == StateRevoked {
			return ErrRevoked
		}
		if d.named(name, id) != nil || d.reserved(name, s.now()) {
			return fmt.Errorf("fleet: the name %q is taken", name)
		}
		if m.Name == name {
			return errUnchanged
		}
		m.Name = name
		return nil
	})
}

func errInvalidName(name string) error {
	return fmt.Errorf("fleet: %q is not a machine name: use up to %d letters, digits, '.', '-' or '_', starting with a letter or digit", name, maxNameLen)
}

func (s *Store) Revoke(id string) error {
	return s.change(id, func(_ *fileData, m *Machine) error {
		if m.State == StateRevoked {
			return errUnchanged
		}
		m.State, m.RevokedAt = StateRevoked, s.now().UTC()
		return nil
	})
}

func (s *Store) Wipe(id string) error {
	return s.change(id, func(_ *fileData, m *Machine) error {
		if m.State == StateRevoked {
			return errors.New("fleet: a revoked machine no longer connects, so it cannot be told to wipe itself")
		}
		m.State, m.RevokedAt, m.Wipe = StateRevoked, s.now().UTC(), true
		return nil
	})
}

func (s *Store) Wiped(id string, told bool) error {
	return s.change(id, func(d *fileData, m *Machine) error {
		switch {
		case !m.Wipe:
			return errUnchanged
		case told:
			delete(d.Machines, id)
		default:
			m.Wipe = false
		}
		return nil
	})
}

func (s *Store) Remove(id string) error {
	return s.change(id, func(d *fileData, m *Machine) error {
		if m.State != StateRevoked {
			return errors.New("fleet: only a revoked machine can be removed")
		}
		delete(d.Machines, id)
		return nil
	})
}

func (s *Store) SetEnrollmentGroups(name string, groups []string) error {
	if len(groups) > maxEnrollGroups {
		return fmt.Errorf("fleet: a new machine joins at most %d groups", maxEnrollGroups)
	}
	return s.mutate(func(d *fileData) error {
		for _, e := range d.Enrollments {
			if e.UsedBy == "" && strings.EqualFold(e.Name, name) {
				e.Groups = slices.Clone(groups)
				return nil
			}
		}
		return ErrUnknown
	})
}

func (s *Store) EnrollmentGroups(id string) []string {
	d, _, err := s.view()
	if err != nil {
		return nil
	}
	for _, e := range d.Enrollments {
		if e.UsedBy == id {
			return slices.Clone(e.Groups)
		}
	}
	return nil
}

func (s *Store) TakeEnrollmentGroups(id string) (groups []string, err error) {
	err = s.mutate(func(d *fileData) error {
		for _, e := range d.Enrollments {
			if e.UsedBy == id && len(e.Groups) > 0 {
				groups, e.Groups = e.Groups, nil
				return nil
			}
		}
		return errUnchanged
	})
	return groups, err
}

func (s *Store) Pause(id string) error {
	return s.setPaused(id, StateConfirmed, StatePaused)
}

func (s *Store) Resume(id string) error {
	return s.setPaused(id, StatePaused, StateConfirmed)
}

func (s *Store) setPaused(id string, from, to State) error {
	return s.change(id, func(_ *fileData, m *Machine) error {
		switch m.State {
		case to:
			return errUnchanged
		case from:
			m.State = to
			return nil
		}
		return fmt.Errorf("fleet: the machine is %s", m.State)
	})
}

func (s *Store) SetReported(id string, r Reported) error {
	if err := r.validate(); err != nil {
		return err
	}
	return s.change(id, func(_ *fileData, m *Machine) error {
		if m.State == StateRevoked {
			return ErrRevoked
		}
		if m.Reported == r {
			return errUnchanged
		}
		m.Reported = r
		return nil
	})
}
