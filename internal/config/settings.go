package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"tenant/internal/fsperm"
)

type Settings struct {
	Tools                  map[string]bool            `json:"tools"`
	Permissions            map[string]string          `json:"permissions,omitempty"`
	KnownCategories        []string                   `json:"known_categories,omitempty"`
	AnnouncedCategories    []string                   `json:"announced_categories,omitempty"`
	ToolRules              map[string]string          `json:"tool_rules,omitempty"`
	ExecProfiles           map[string]ExecProfile     `json:"exec_profiles,omitempty"`
	ExecExceptions         map[string][]string        `json:"exec_exceptions,omitempty"`
	ProtectionAcknowledged []ProtectionAck            `json:"protection_acknowledged,omitempty"`
	FleetSchemes           map[string]json.RawMessage `json:"fleet_schemes,omitempty"`
	FleetRules             json.RawMessage            `json:"fleet_rules,omitempty"`
	FleetPermissions       json.RawMessage            `json:"fleet_permissions,omitempty"`
	FleetGroups            json.RawMessage            `json:"fleet_groups,omitempty"`
}

type ProtectionAck struct {
	Control string    `json:"control"`
	Reason  string    `json:"reason"`
	Version string    `json:"version"`
	At      time.Time `json:"at"`
}

const maxProtectionAcks = 16

func (s *Settings) Acknowledged(control, reason, version string) (ProtectionAck, bool) {
	for _, a := range s.ProtectionAcknowledged {
		if a.Control == control && a.Reason == reason && a.Version == version {
			return a, true
		}
	}
	return ProtectionAck{}, false
}

func (s *Settings) Acknowledge(control, reason, version string, at time.Time) {
	if _, ok := s.Acknowledged(control, reason, version); ok {
		return
	}
	s.ProtectionAcknowledged = append(s.ProtectionAcknowledged, ProtectionAck{Control: control, Reason: reason, Version: version, At: at.UTC().Truncate(time.Second)})
	if n := len(s.ProtectionAcknowledged) - maxProtectionAcks; n > 0 {
		s.ProtectionAcknowledged = s.ProtectionAcknowledged[n:]
	}
}

type ExecProfile struct {
	Backend    string            `json:"backend,omitempty"`
	Enforce    *bool             `json:"enforce,omitempty"`
	GitLogins  *bool             `json:"git_logins,omitempty"`
	Network    string            `json:"network,omitempty"`
	Allow      []string          `json:"allow,omitempty"`
	ReadRoots  []string          `json:"read_roots,omitempty"`
	WriteRoots []string          `json:"write_roots,omitempty"`
	DenyRoots  []string          `json:"deny_roots,omitempty"`
	EnvPass    []string          `json:"env_pass,omitempty"`
	EnvSet     map[string]string `json:"env_set,omitempty"`
	CPUSeconds int               `json:"cpu_seconds,omitempty"`
	MemoryMB   int               `json:"memory_mb,omitempty"`
	MaxPIDs    int               `json:"max_pids,omitempty"`
}

func SettingsPath(cfgDir, agentID string) string {
	return filepath.Join(cfgDir, "settings."+agentID+".json")
}

func LoadSettings(cfgDir, agentID string) (*Settings, error) {
	s := &Settings{Tools: map[string]bool{}}
	b, err := os.ReadFile(SettingsPath(cfgDir, agentID))
	if os.IsNotExist(err) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(b, s); err != nil {
		return &Settings{Tools: map[string]bool{}}, fmt.Errorf("settings file corrupt: %w", err)
	}
	if s.Tools == nil {
		s.Tools = map[string]bool{}
	}
	return s, nil
}

func (s *Settings) Save(cfgDir, agentID string) error {
	if s.Tools == nil {
		s.Tools = map[string]bool{}
	}
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	p := SettingsPath(cfgDir, agentID)
	if err := fsperm.MkdirAll(filepath.Dir(p)); err != nil {
		return err
	}
	return saveAudited(p, b)
}
