package fleet

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"unicode"

	"tenant/internal/datalock"
)

const (
	childFileName  = "child.json"
	childVersion   = 1
	maxChildBytes  = 64 << 10
	maxChildTools  = 512
	maxToolLen     = 128
	maxSandboxLen  = 32
	maxSecretPaths = 256
	maxPathLen     = 1024
)

func (c Ceiling) valid() bool {
	switch c {
	case CeilingFull, CeilingNoExec, CeilingReadOnly:
		return true
	}
	return false
}

type Child struct {
	ID                string     `json:"id"`
	Name              string     `json:"name"`
	MasterAddresses   []string   `json:"master_addresses"`
	MasterFingerprint string     `json:"master_fingerprint"`
	Sandbox           string     `json:"sandbox"`
	Ceiling           Ceiling    `json:"ceiling"`
	Tools             []string   `json:"tools,omitempty"`
	SecretPaths       []string   `json:"secret_paths,omitempty"`
	Updates           UpdateRule `json:"updates,omitempty"`
	Desktop           bool       `json:"desktop,omitempty"`
}

type UpdateRule string

const (
	UpdatesRelease UpdateRule = "release"
	UpdatesMaster  UpdateRule = "master"
)

func (c Child) Rule() UpdateRule {
	if c.Updates == UpdatesMaster {
		return UpdatesMaster
	}
	return UpdatesRelease
}

type childFile struct {
	Version int `json:"version"`
	Child
}

func (c Child) Serves(tool string) bool {
	return c.Ceiling.valid() && (c.Tools == nil || slices.Contains(c.Tools, tool))
}

var errInvalidSandbox = fmt.Errorf("fleet: the sandbox backend is a name of up to %d lowercase letters, digits, '-' or '_'", maxSandboxLen)

func validSandbox(s string) bool {
	if len(s) == 0 || len(s) > maxSandboxLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' && c != '_' {
			return false
		}
	}
	return true
}

func (c Child) validate() error {
	if !validID(c.ID) {
		return errors.New("fleet: child.json: id is not a machine id")
	}
	if !validName(c.Name) {
		return errInvalidName(c.Name)
	}
	if len(c.MasterAddresses) == 0 {
		return errors.New("fleet: child.json: master_addresses is empty")
	}
	if err := validAddresses(c.MasterAddresses); err != nil {
		return err
	}
	if _, err := parseFingerprint(c.MasterFingerprint); err != nil {
		if len(c.MasterFingerprint) == oldPinLen {
			return errors.New("fleet: child.json: this machine still pins its master by the certificate that master had before the ML-DSA-87 profile, and this Tenant links by no such one: uninstall the child and enroll the machine again")
		}
		return fmt.Errorf("child.json: master_fingerprint: %w", err)
	}
	if !validSandbox(c.Sandbox) {
		return errInvalidSandbox
	}
	if !c.Ceiling.valid() {
		return errors.New("fleet: child.json: ceiling is not full, no-exec or read-only")
	}
	switch c.Updates {
	case "", UpdatesRelease, UpdatesMaster:
	default:
		return errors.New("fleet: child.json: updates is release or master")
	}
	if c.SecretPaths != nil && (len(c.SecretPaths) == 0 || len(c.SecretPaths) > maxSecretPaths) {
		return fmt.Errorf("fleet: child.json: secret_paths lists between 1 and %d paths; leave it out to add none", maxSecretPaths)
	}
	for i, p := range c.SecretPaths {
		if len(p) > maxPathLen || !printable(p) || !filepath.IsAbs(p) || slices.Contains(c.SecretPaths[:i], p) {
			return fmt.Errorf("fleet: child.json: secret_paths entry %d is not an absolute path, or is there twice", i)
		}
	}
	if c.Tools == nil {
		return nil
	}
	if len(c.Tools) == 0 || len(c.Tools) > maxChildTools {
		return fmt.Errorf("fleet: child.json: tools lists between 1 and %d tools; leave it out to serve every tool", maxChildTools)
	}
	for i, tool := range c.Tools {
		if len(tool) == 0 || len(tool) > maxToolLen || !printable(tool) || strings.ContainsFunc(tool, unicode.IsSpace) ||
			slices.Contains(c.Tools[:i], tool) {
			return fmt.Errorf("fleet: child.json: tools entry %d is not a tool name, or is there twice", i)
		}
	}
	return nil
}

func parseChild(b []byte) (Child, error) {
	if len(b) > maxChildBytes {
		return Child{}, fmt.Errorf("fleet: child.json is larger than %d bytes", maxChildBytes)
	}
	var f childFile
	if err := decodeStrict(b, &f); err != nil {
		return Child{}, fmt.Errorf("fleet: child.json: %w", err)
	}
	if f.Version != childVersion {
		return Child{}, fmt.Errorf("fleet: child.json is version %d and this Tenant reads version %d", f.Version, childVersion)
	}
	if err := f.Child.validate(); err != nil {
		return Child{}, err
	}
	return f.Child, nil
}

func ChildPath(dir string) string { return filepath.Join(dir, childFileName) }

func SystemDir() string { return systemDir(runtime.GOOS, os.Getenv("ProgramData")) }

func systemDir(goos, programData string) string {
	switch goos {
	case "windows":
		if programData == "" {
			programData = `C:\ProgramData`
		}
		return strings.TrimRight(programData, `\/`) + `\tenant\child`
	case "darwin":
		return "/Library/Application Support/tenant/child"
	}
	return "/etc/tenant/child"
}

func LoadChild(path string) (Child, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return Child{}, fmt.Errorf("fleet: child.json: %w", err)
	}
	if fi.Size() > maxChildBytes {
		return Child{}, fmt.Errorf("fleet: child.json is larger than %d bytes", maxChildBytes)
	}
	b, err := peekSteady(path)
	if err != nil {
		return Child{}, fmt.Errorf("fleet: child.json: %w", err)
	}
	return parseChild(b)
}

func SaveChild(path string, c Child) error {
	if err := c.validate(); err != nil {
		return err
	}
	b, err := json.MarshalIndent(childFile{Version: childVersion, Child: c}, "", "  ")
	if err != nil {
		return fmt.Errorf("fleet: encode child.json: %w", err)
	}
	if err := writePrivate(path, append(b, '\n')); err != nil {
		return fmt.Errorf("fleet: save child.json: %w", err)
	}
	return nil
}

func UpdateChild(path string, fn func(*Child) error) error {
	lock, err := datalock.File(path, true)
	if err != nil {
		return fmt.Errorf("fleet: lock child.json: %w", err)
	}
	defer lock.Release()
	c, err := LoadChild(path)
	if err != nil {
		return err
	}
	if err := fn(&c); err != nil {
		return err
	}
	return SaveChild(path, c)
}

type ChildFile struct {
	path string

	mu     sync.Mutex
	loaded bool
	stamp  stamp
	cur    Child
	err    error
}

func OpenChild(path string) *ChildFile { return &ChildFile{path: path} }

func (f *ChildFile) Current() (Child, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fi, err := os.Lstat(f.path)
	if err != nil {
		f.loaded = false
		return Child{}, fmt.Errorf("fleet: child.json: %w", err)
	}
	if st := (stamp{mod: fi.ModTime(), size: fi.Size(), exists: true}); !f.loaded || !f.stamp.same(st) {
		f.cur, f.err = LoadChild(f.path)
		f.stamp, f.loaded = st, f.err == nil
	}
	c := f.cur
	c.MasterAddresses, c.Tools, c.SecretPaths = slices.Clone(c.MasterAddresses), slices.Clone(c.Tools), slices.Clone(c.SecretPaths)
	return c, f.err
}
