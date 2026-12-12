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
	// maxStoreBytes bounds fleet.json, read or written. A record is a few
	// hundred bytes, so this is thousands of machines.
	maxStoreBytes = 4 << 20
	// storeReserve is the part of that no new machine or code is let into:
	// room for changes to the records there are (Store.write).
	storeReserve = 64 << 10

	maxNameLen = 63
	// maxEnrollGroups is the most groups one enrollment code names.
	maxEnrollGroups = 16
	maxAddresses    = 16
	maxAddressLen   = 255
	maxReportedLen  = 128
)

// WaitingForConfirmation is the one thing a master says to a machine that
// has enrolled and has not been confirmed yet.
const WaitingForConfirmation = "waiting for confirmation"

// What a lookup or a change can fail with. Test with errors.Is.
var (
	// ErrUnreadable: fleet.json is there and cannot be read or understood, or
	// was there and is gone. Every lookup fails with it until the file can be
	// read again.
	ErrUnreadable = errors.New("fleet: fleet.json cannot be read")
	// ErrUnknown: no machine with that id, name or certificate.
	ErrUnknown = errors.New("fleet: unknown machine")
	// ErrPending: the machine enrolled and waits for the operator.
	ErrPending = errors.New("fleet: " + WaitingForConfirmation)
	// ErrPaused: the operator paused the machine.
	ErrPaused = errors.New("fleet: the machine is paused")
	// ErrRevoked: the machine was revoked.
	ErrRevoked = errors.New("fleet: the machine is revoked")
)

// State is where a machine stands with its master.
type State string

const (
	// StatePending: enrolled, its certificate pinned, not confirmed. It may
	// connect and is told WaitingForConfirmation and nothing else.
	StatePending State = "pending"
	// StateConfirmed: the only state in which calls are made.
	StateConfirmed State = "confirmed"
	// StatePaused: confirmed, and switched off by the operator for now. It
	// may connect, and no call is made.
	StatePaused State = "paused"
	// StateRevoked: its certificate is refused at the handshake. The record
	// stays, so the id can be adopted by a machine enrolled later, until
	// Remove deletes it. One the operator removed (Machine.Wipe) is let
	// through the handshake once more, to be told to delete itself.
	StateRevoked State = "revoked"
)

func (s State) valid() bool {
	switch s {
	case StatePending, StateConfirmed, StatePaused, StateRevoked:
		return true
	}
	return false
}

// Reported is what a machine said about itself. It is that machine's word
// and nothing more: text to show the operator, marked as reported, and never
// something to decide by. OS and Ceiling are one of their known values; the
// rest is printable text of bounded length.
type Reported struct {
	OS      string `json:"os"` // windows, linux or darwin
	User    string `json:"user,omitempty"`
	Version string `json:"version,omitempty"`
	Sandbox string `json:"sandbox,omitempty"`
	Ceiling string `json:"ceiling"` // full, no-exec or read-only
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

// Machine is one machine of the fleet.
type Machine struct {
	// ID is assigned by the master at enrollment and never changes. Rules,
	// memory and everything else about a machine is kept under it.
	ID string `json:"-"`
	// Name is the operator's label. It can change, and a revoked machine's
	// name can be given to another.
	Name string `json:"name"`
	// Fingerprint is the machine's pinned certificate, its only credential:
	// the SHA-384 of an ML-DSA-87 certificate. (A revoked machine's record
	// may still hold the SHA-256 a Tenant up to 0.4.0-beta.3 pinned an older
	// certificate by: it answers for no connection. See parseStore.)
	Fingerprint string `json:"fingerprint"`
	// Next is read so that a file a Tenant up to 0.4.0-beta.3 left with a
	// machine half way to a new certificate is refused by the machine's
	// name, and not as an unknown key (parseStore). Nothing writes it.
	Next     string   `json:"next_fingerprint,omitempty"`
	State    State    `json:"state"`
	Reported Reported `json:"reported"`

	EnrolledAt  time.Time `json:"enrolled_at"`
	ConfirmedAt time.Time `json:"confirmed_at,omitzero"`
	RevokedAt   time.Time `json:"revoked_at,omitzero"`
	// Wipe marks a revoked machine the operator removed (Store.Wipe): its
	// certificate is still let through the handshake, for the one answer
	// that tells its child to delete itself. The record goes once the child
	// was told (Store.Wiped).
	Wipe bool `json:"wipe,omitempty"`
}

// fileData is fleet.json.
type fileData struct {
	Version int `json:"version"`
	// Addresses are the host:port pairs children dial the master at.
	Addresses []string `json:"addresses,omitempty"`
	// EnrollOff closes the enroll endpoint.
	EnrollOff   bool                `json:"enroll_off,omitempty"`
	Machines    map[string]*Machine `json:"machines"`
	Enrollments []*enrollment       `json:"enrollments,omitempty"`
	// Recovery is the public half of the fleet's recovery identity (an age
	// X25519 recipient, "age1…"): every snapshot of a machine's memory is
	// encrypted to it as well as to the fleet key (TEN-532). It is public;
	// the identity itself is kept by the operator and never by Tenant.
	Recovery string `json:"recovery,omitempty"`
	// RecoveryProven is when the operator last gave the recovery identity
	// back and a test decryption opened with it. Zero: never.
	RecoveryProven time.Time `json:"recovery_proven,omitzero"`
}

// enrollment is one enrollment code the master gave out. The code holds the
// seed of a one-time signing key; the file holds the SHA-384 of that key's
// public half, which is enough to recognise the key and useless for
// enrolling (enroll.go).
type enrollment struct {
	Name string `json:"name"`
	Key  string `json:"key_sha384,omitempty"`
	// Secret is read so that the record of a code from before the cnsa
	// profile does not make the file unreadable: such a code enrolls
	// nothing, and its record is forgotten as the file is read (parseStore).
	Secret  string `json:"secret_sha256,omitempty"`
	Expires int64  `json:"expires"`           // unix seconds
	Adopt   string `json:"adopt,omitempty"`   // a revoked machine's id the new machine takes over
	UsedBy  string `json:"used_by,omitempty"` // the machine this code enrolled: it is spent
	// Groups are the operator's groups the new machine joins as it enrolls
	// (SetEnrollmentGroups). The store keeps the names and nothing else: a
	// group is the approval settings' own.
	Groups []string `json:"groups,omitempty"`
}

func emptyData() *fileData {
	return &fileData{Version: storeVersion, Machines: map[string]*Machine{}}
}

// decodeStrict reads exactly one JSON value into v. It refuses a key v has
// no field for, so a misspelt setting is an error and not a default, and a
// key that is there twice, so no file means one thing to its reader and
// another to this parser, which would take the last.
func decodeStrict(b []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("unexpected data after the JSON value")
	}
	// After Decode, which has bounded how deep the value nests.
	return uniqueKeys(json.NewDecoder(bytes.NewReader(b)))
}

// uniqueKeys reads one JSON value and fails if an object in it has a key
// twice. Keys are compared without regard to case, as the decoder matches
// them to fields.
func uniqueKeys(dec *json.Decoder) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	open, _ := tok.(json.Delim)
	if open != '{' && open != '[' {
		return nil // a string, a number, true, false or null
	}
	seen := map[string]bool{}
	for dec.More() {
		if open == '{' {
			tok, err := dec.Token()
			if err != nil {
				return err
			}
			key := strings.ToLower(tok.(string)) // the decoder gives an object's key as a string
			if seen[key] {
				return fmt.Errorf("the key %q is there twice", tok)
			}
			seen[key] = true
		}
		if err := uniqueKeys(dec); err != nil {
			return err
		}
	}
	_, err = dec.Token() // the closing bracket
	return err
}

// parseStore reads and checks fleet.json. Anything it does not accept makes
// the whole file unreadable: half a fleet is not a state to run in.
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
		// A machine still pinned by the certificate it had before the
		// ML-DSA-87 profile, or half way to a new one: nothing links such a
		// machine any more (the last Tenant that moved one was 0.4.0-beta.3).
		// It is refused by name, since reading past it would drop a machine
		// without a word. A revoked machine's record is only a record, and
		// stays as it is.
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
	// A code from before the cnsa profile enrolls nothing: its record goes.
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

// validID accepts what newID makes: m and sixteen lowercase hex digits. Ids
// name directories and settings keys, so nothing else is let in.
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

// validName accepts a label of letters, digits, '.', '-' and '_' that starts
// with a letter or digit and cannot be mistaken for an id.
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

// CheckAddresses reports why list cannot be the addresses children dial the
// master at (SetAddresses), before anything is made for them.
func CheckAddresses(list []string) error { return validAddresses(list) }

// validAddresses checks a list of host:port addresses of the master.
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
		case c == '.' || c == '-' || c == '_' || c == ':' || c == '%': // a name, an IPv4 or an IPv6 address with its zone
		default:
			return false
		}
	}
	return true
}

// oldPinLen is the length of what a Tenant up to 0.4.0-beta.3 pinned a
// certificate from before the cnsa profile by: its SHA-256, in hex. Only a
// revoked machine's record may still have one (parseStore).
const oldPinLen = 2 * sha256.Size

// pin is one machine's fingerprint, decoded for the handshake's comparison.
type pin struct {
	sum     []byte
	machine *Machine
}

// Store is the master's fleet.json: its machines, the addresses children
// dial, and the enrollment codes it has given out. All its methods are safe
// for concurrent use, and several processes may hold a Store of one file.
//
// A lookup answers from memory after one stat that tells whether the file
// changed. While the file cannot be read every lookup fails with
// ErrUnreadable. A change re-reads the file under a lock every Tenant process
// takes, applies itself to what it read, and replaces the file whole.
//
// A file that is not there is an empty fleet to a store that has never read
// one. To a store that has, it is a file that cannot be read, and nothing is
// written in its place (errGone): no save of Tenant's leaves the file out of
// its place, but a restore, a sync tool or a hand can for a moment, and a
// master that took that moment for an empty fleet told every machine it held
// a link to that it is revoked, for good (TEN-664). The file put back is read
// again; a fleet that is to start over starts with a Tenant that was started
// after the file went, or with Forget.
//
// That is one store's memory, and no more. A store that never read the file,
// another process's or one opened after the file went, sees an empty fleet
// there, and a change it makes writes a new file, which a running master
// then reads as its fleet.
type Store struct {
	path string
	// now and watchEvery are replaced by tests.
	now        func() time.Time
	watchEvery time.Duration

	wmu sync.Mutex // one change at a time in this process; taken before mu

	mu    sync.Mutex
	data  *fileData // what was last read; replaced, never changed in place
	pins  []pin
	stamp stamp
	err   error // why the file cannot be read; nil when it can

	// had says that a read of this store found the file there. Not under mu:
	// a change asks while it holds the file's lock, and a lookup holds mu
	// while it asks for that lock.
	had atomic.Bool
}

// errGone is why a store that has read fleet.json cannot read it when it is
// no longer there.
var errGone = errors.New("fleet.json was here and is gone: put it back (to start the fleet over, move the master's identity away too and run fleet init)")

// stamp is what one stat says about a version of the file.
type stamp struct {
	mod    time.Time
	size   int64
	exists bool
}

func (a stamp) same(b stamp) bool {
	return a.exists == b.exists && a.size == b.size && a.mod.Equal(b.mod)
}

// StorePath is fleet.json under the master's config dir.
func StorePath(dir string) string { return filepath.Join(dir, storeFileName) }

// Open returns the store for the fleet.json in dir. A file that is not
// there is an empty fleet. A file that cannot be read does not fail Open: the
// store reports it from Err and from every lookup, and recovers by itself
// once the file can be read. So does a file that goes missing after the store
// has read it (Store).
func Open(dir string) *Store {
	s := &Store{path: StorePath(dir), now: time.Now, watchEvery: time.Second, data: emptyData()}
	s.mu.Lock()
	s.refreshLocked(false)
	s.mu.Unlock()
	return s
}

// readStore reads fleet.json as it is right now. With lock it takes the
// file's lock shared for the read; a caller that holds the lock passes false.
func readStore(path string, lock bool) (*fileData, stamp, error) {
	if lock {
		// Shared with other readers, excluded by a writer: on Windows a file
		// that is open cannot be replaced, so an unlocked read would make a
		// writer's save fail. Taken only if the lock file is there: a reader
		// never makes it, so a Tenant without a fleet leaves nothing behind
		// for having looked, and a look at a fleet being deleted does not make
		// its folder again (TEN-664). Without it no fleet was saved here, or
		// it is being deleted, or fleet.json came from elsewhere (a restore, a
		// copy); the file is read as it is, and the next save makes the lock.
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
	// On Windows a scanner, an indexer or a sync tool that opens the file
	// just after a save, without leave for others to read it, refuses this
	// read for an instant; one such refusal made the lookup unreadable, and
	// dropped a tool's result or refused a machine's handshake (TEN-664).
	// Only a sharing violation is tried again: a file that is refused for
	// good ("access is denied") would cost every lookup a second.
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

// refreshLocked brings memory up to date with the file. Without force it
// reads only when a stat says the file changed. Caller holds s.mu.
func (s *Store) refreshLocked(force bool) {
	if !force {
		fi, err := os.Lstat(s.path)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			if !s.stamp.exists && (s.err == nil || s.err == errGone) {
				return // still no file: an empty fleet, or one whose file is gone
			}
		case err == nil:
			if s.stamp.same(stamp{mod: fi.ModTime(), size: fi.Size(), exists: true}) {
				return // the version in memory, or the one that did not parse
			}
		}
	}
	d, st, err := readStore(s.path, true)
	if err == nil && !st.exists && s.had.Load() {
		err = errGone
	}
	if err != nil {
		// Nothing from the last good read stays usable.
		s.data, s.pins, s.stamp, s.err = emptyData(), nil, st, err
		return
	}
	if st.exists {
		s.had.Store(true)
	}
	pins := make([]pin, 0, len(d.Machines))
	for _, m := range d.Machines {
		sum, _ := hex.DecodeString(m.Fingerprint) // parseStore checked it
		pins = append(pins, pin{sum: sum, machine: m})
	}
	s.data, s.pins, s.stamp, s.err = d, pins, st, nil
}

// view is the fleet as of now, or the reason it cannot be read. What it
// returns is shared and must not be changed.
func (s *Store) view() (*fileData, []pin, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refreshLocked(false)
	if s.err != nil {
		return nil, nil, fmt.Errorf("%w: %w", ErrUnreadable, s.err)
	}
	return s.data, s.pins, nil
}

// Forget makes the store one that has never read fleet.json: a file that is
// not there is an empty fleet to it again, and its next change writes a new
// one. It is for the one caller that knows the file is meant to be gone:
// fleet init, when it has just made a new master identity, which no machine
// of an earlier fleet.json would dial anyway.
func (s *Store) Forget() {
	s.had.Store(false)
	s.mu.Lock()
	s.refreshLocked(true)
	s.mu.Unlock()
}

// Err is nil while fleet.json can be read (or is not there), and otherwise
// says why not, wrapped in ErrUnreadable.
func (s *Store) Err() error {
	_, _, err := s.view()
	return err
}

// Machines lists every machine, revoked ones included, by name.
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

// Machine returns the machine with that id.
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

// ByName returns the machine that carries that name now. Names are compared
// without regard to case; a revoked machine no longer holds its name.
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

// named is the machine that is not revoked, is not except, and has that name.
func (d *fileData) named(name, except string) *Machine {
	for id, m := range d.Machines {
		if id != except && m.State != StateRevoked && strings.EqualFold(m.Name, name) {
			return m
		}
	}
	return nil
}

// Identify returns the machine a TLS connection belongs to, from the
// certificate the handshake verified. Pass r.TLS in an HTTP handler. It
// answers for a pending, confirmed or paused machine, and for a revoked one
// the operator removed (Machine.Wipe), which is to be told so. It fails with
// ErrUnknown for a certificate that is not pinned, ErrRevoked for any other
// revoked machine, and ErrUnreadable while fleet.json cannot be read.
//
// Knowing the machine is not permission to call it: see Check.
//
// The connection has to be on the cnsa profile (verified); a connection
// that is not fails, whoever made it.
func (s *Store) Identify(cs *tls.ConnectionState) (Machine, error) {
	_, sum, err := verified(cs)
	if err != nil {
		return Machine{}, err
	}
	_, pins, err := s.view()
	if err != nil {
		return Machine{}, err
	}
	// Every pinned fingerprint is compared, whichever matches, so how long
	// this takes says nothing about which certificates are pinned. (A revoked
	// machine's record from before the profile is of another length, which is
	// no secret, and matches nothing.)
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
	// A removed machine (Wipe) is let through to be told so, and to nothing
	// else: Check refuses it every call, as it does any revoked machine.
	return m, nil
}

// Check says whether calls may be made to the machine right now: nil for a
// confirmed machine, and otherwise ErrPending, ErrPaused, ErrRevoked,
// ErrUnknown or ErrUnreadable. The link asks before it upgrades a connection
// and again for every message.
func (s *Store) Check(id string) error {
	m, err := s.Machine(id)
	if err != nil {
		return err
	}
	return m.check()
}

// check is Check for a record that has been read: what its state lets it do.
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

// Addresses are the host:port addresses children dial the master at.
func (s *Store) Addresses() ([]string, error) {
	d, _, err := s.view()
	if err != nil {
		return nil, err
	}
	return slices.Clone(d.Addresses), nil
}

// EnrollOpen reports whether the enroll endpoint is switched on. It is off
// while fleet.json cannot be read.
func (s *Store) EnrollOpen() bool {
	d, _, err := s.view()
	return err == nil && !d.EnrollOff
}

// Watch tells fn the state of every machine, and from then on each state
// that is no longer what fn was last told, until ctx ends. It is how the link
// learns that a machine it holds a socket for was revoked or paused,
// whichever process did it: fn then closes the socket. A machine whose record
// is gone is reported as StateRevoked.
//
// held, which may be nil, names the machines the caller holds a socket for.
// One of them that has no record is reported as StateRevoked, once, though
// Watch never read a record for it: a record can be written and removed
// between two reads, and a socket opened in between is still one to close.
// held is asked before the file is read: a machine whose record and socket
// are both newer than the read would be found held and without a record, and
// a healthy machine reported as revoked (TEN-664).
//
// One of them that is paused or pending is reported at every read for as long
// as it is held, not only when its state changes: paused, resumed and paused
// again between two reads, it was never reported again, and the socket it
// opened while it was confirmed stayed up (TEN-664). fn re-asks the store, and
// closing a socket that is already closing does nothing more.
//
// Watch reads the file once a second whether or not it looks changed, so a
// change is reported within that second. fn and held run on Watch's goroutine,
// one call at a time, and may call the store. While the file cannot be read
// nothing is reported; Check already refuses every call. A report is as old
// as the read it comes from: fn asks the store again before it acts on one.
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
					// Remembered through the next read: a socket of this machine
					// that was opened after held was asked is named there, and is
					// not one of a machine never read, to be told a second time.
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
				// Remembered for as long as it is held, so it is told once.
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

// states is every machine's state, or nil while the file cannot be read.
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

// errUnchanged is returned by a change that found nothing to do.
var errUnchanged = errors.New("unchanged")

// mutate is the one way fleet.json is written. Under the file's exclusive
// lock it reads the file as it is now, lets fn change that, and replaces the
// file; so a change made by another process a moment ago is kept, not
// overwritten with what this process had in memory. A file that cannot be
// read is never written over.
func (s *Store) mutate(fn func(d *fileData) error) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	err := s.write(fn)
	// Memory follows the file, read back the way every other read is.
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
		// Not replaced by an empty fleet's file, which every lookup would then
		// read as the fleet.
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
	// A change that adds a record stops short of the limit, so that a change
	// to the records there are always fits: a revoke must never be the one
	// thing a full file has no room for.
	limit := maxStoreBytes
	if len(d.Machines)+len(d.Enrollments) > records {
		limit -= storeReserve
	}
	if b = append(b, '\n'); len(b) > limit {
		return fmt.Errorf("fleet: fleet.json would grow past %d bytes", limit)
	}
	// Read back as the next reader will read it: a change that would leave
	// the file unreadable, and the whole fleet down with it, is not saved.
	if _, err := parseStore(b); err != nil {
		return fmt.Errorf("fleet: the change is not saved, it would leave fleet.json unreadable: %w", err)
	}
	if err := writePrivate(s.path, b); err != nil {
		return fmt.Errorf("fleet: save fleet.json: %w", err)
	}
	// A version is dated after the one it replaces, even when both were
	// written inside one tick of the file system's clock: the stat a lookup
	// makes then always tells them apart.
	if fi, err := os.Lstat(s.path); err == nil && prev.exists && !fi.ModTime().After(prev.mod) {
		_ = os.Chtimes(s.path, time.Time{}, prev.mod.Add(time.Millisecond))
	}
	return nil
}

// writePrivate replaces path with an owner-only file holding b, whole or not
// at all.
//
// On Windows a file cannot be replaced at an instant when anything has it
// open: a virus scanner reading the last version, or another process's stat.
// The rename then fails with "access is denied" or a sharing violation
// (seen about once in a hundred saves with four processes on one file,
// 2026-11-18). The instant passes, so the save is tried again, for about a
// second in all, before the caller is told.
func writePrivate(path string, b []byte) error {
	for wait := time.Millisecond; ; wait *= 2 {
		err := secrets.WriteFile(path, b)
		if err == nil || wait > 512*time.Millisecond || !heldForAnInstant(err) {
			return err
		}
		time.Sleep(wait)
	}
}

// heldForAnInstant reports whether err is what Windows answers for a file
// that something else has open at this instant: "access is denied", or a
// sharing violation.
func heldForAnInstant(err error) bool {
	const sharingViolation = syscall.Errno(32) // ERROR_SHARING_VIOLATION
	return runtime.GOOS == "windows" && (errors.Is(err, fs.ErrPermission) || errors.Is(err, sharingViolation))
}

// steady runs a rename or an open of a file that another process may have
// open at this instant, and runs it again while Windows answers that it has
// (heldForAnInstant), for about a second in all, as writePrivate does for a
// save. Go opens a file on Windows without leave to rename it meanwhile: a
// child that closes its full audit file while `tenant child audit` reads it
// is refused the rename, and the reader's open is refused in the instant of
// the rename. A read of fleet.json is tried again too, on a sharing violation
// only (readStore).
func steady(op func() error) error { return retry(op, heldForAnInstant) }

// sharedForAnInstant is heldForAnInstant without "access is denied": only a
// sharing violation, which a program that holds the file causes and ends.
func sharedForAnInstant(err error) bool {
	const sharingViolation = syscall.Errno(32) // ERROR_SHARING_VIOLATION
	return runtime.GOOS == "windows" && errors.Is(err, sharingViolation)
}

// retry runs op again while held says its error is a moment's, for about a
// second in all.
func retry(op func() error, held func(error) bool) error {
	for wait := time.Millisecond; ; wait *= 2 {
		err := op()
		if err == nil || wait > 512*time.Millisecond || !held(err) {
			return err
		}
		time.Sleep(wait)
	}
}

// peekSteady reads a file that is saved with writePrivate, as it is.
//
// It is the other side of writePrivate's wait. On Windows a file cannot be
// opened to read at an instant when it is being replaced, or when a scanner
// has the version just written open on its own terms: the open fails with a
// sharing violation ("being used by another process"). A fleet machine read
// its child.json at such an instant, right after an edit, and refused the
// call it was checking (CI on Windows, 2026-12-05). The instant passes, so
// the read is tried again, for about a second in all, before the caller is
// told.
func peekSteady(path string) ([]byte, error) {
	for wait := time.Millisecond; ; wait *= 2 {
		b, err := secrets.Peek(path)
		if err == nil || wait > 512*time.Millisecond || !heldForAnInstant(err) {
			return b, err
		}
		time.Sleep(wait)
	}
}

// change applies fn to one machine.
func (s *Store) change(id string, fn func(d *fileData, m *Machine) error) error {
	return s.mutate(func(d *fileData) error {
		m, ok := d.Machines[id]
		if !ok {
			return ErrUnknown
		}
		return fn(d, m)
	})
}

// SetAddresses replaces the host:port addresses children dial the master at.
// Enrollment codes made from now on carry them.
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

// validRecovery accepts no recovery key, or an age X25519 recipient with,
// optionally, when it was proven. A proof of no key is not one.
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

// Recovery is the public half of the fleet's recovery identity, and when the
// operator proved they hold the identity; "" while the fleet has none.
func (s *Store) Recovery() (recipient string, proven time.Time, err error) {
	d, _, err := s.view()
	if err != nil {
		return "", time.Time{}, err
	}
	return d.Recovery, d.RecoveryProven, nil
}

// SetRecovery records the public half of the recovery identity and when it
// was proven. It is written once a test decryption has opened with the
// identity the operator gave back, never before.
func (s *Store) SetRecovery(recipient string, proven time.Time) error {
	if err := validRecovery(recipient, proven); err != nil {
		return err
	}
	return s.mutate(func(d *fileData) error {
		d.Recovery, d.RecoveryProven = recipient, proven.UTC()
		return nil
	})
}

// SetEnrollOpen switches the enroll endpoint on or off, in every process
// that serves it. It is on until switched off. While it is off no code can
// be spent and MasterTLS lets no certificate through that is not pinned.
func (s *Store) SetEnrollOpen(open bool) error {
	return s.mutate(func(d *fileData) error {
		if d.EnrollOff == !open {
			return errUnchanged
		}
		d.EnrollOff = !open
		return nil
	})
}

// Rename gives a machine another name. The id and everything kept under it
// stay as they are.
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

// Revoke ends a machine: its certificate is refused from the next handshake
// on, and Watch tells the link to close the socket it holds. The record and
// its id stay until Remove. Revoking a revoked machine does nothing.
func (s *Store) Revoke(id string) error {
	return s.change(id, func(_ *fileData, m *Machine) error {
		if m.State == StateRevoked {
			return errUnchanged
		}
		m.State, m.RevokedAt = StateRevoked, s.now().UTC()
		return nil
	})
}

// Wipe revokes a machine and marks it to be told to delete itself: the
// operator removed it. Its link is closed like any revoked machine's, and the
// next time its child dials it is answered "removed" (Manager.serveLink),
// which a child obeys by deleting everything it keeps. A machine that is
// revoked already has stopped dialing and cannot be told.
func (s *Store) Wipe(id string) error {
	return s.change(id, func(_ *fileData, m *Machine) error {
		if m.State == StateRevoked {
			return errors.New("fleet: a revoked machine no longer connects, so it cannot be told to wipe itself")
		}
		m.State, m.RevokedAt, m.Wipe = StateRevoked, s.now().UTC(), true
		return nil
	})
}

// Wiped ends a removal once the machine's child has dialed. told: it was
// answered "removed", and its record is deleted. Not told: its Tenant is too
// old to know the answer, so it was answered "revoked" and the record stays,
// as a revoked machine's. A record that is not marked is left alone.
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

// Remove deletes the record of a revoked machine, for an operator who does
// not keep its rules and memory. Its id can then no longer be adopted.
func (s *Store) Remove(id string) error {
	return s.change(id, func(d *fileData, m *Machine) error {
		if m.State != StateRevoked {
			return errors.New("fleet: only a revoked machine can be removed")
		}
		delete(d.Machines, id)
		return nil
	})
}

// SetEnrollmentGroups names the groups the machine enrolled with name's
// unspent code joins. The names are the caller's: the store keeps them for
// EnrollmentGroups and checks only their shape.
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

// EnrollmentGroups are the groups the code that enrolled machine id named.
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

// TakeEnrollmentGroups is EnrollmentGroups for the caller that acts on them:
// the names leave the record with this call, so they are acted on once, and
// the file is again one a Tenant from before them reads.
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

// Pause stops calls to a confirmed machine until Resume. Its certificate
// stays pinned.
func (s *Store) Pause(id string) error {
	return s.setPaused(id, StateConfirmed, StatePaused)
}

// Resume lets calls to a paused machine go on.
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

// SetReported records what a machine says about itself now, for example its
// version after an update.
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
