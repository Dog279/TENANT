package soul

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"tenant/internal/fsperm"

	"github.com/pelletier/go-toml/v2"
)

type Soul struct {
	Agent        Agent        `toml:"agent"`
	Values       Values       `toml:"values"`
	User         User         `toml:"user"`
	Instructions Instructions `toml:"instructions"`
	Meta         Meta         `toml:"meta"`
}

type Agent struct {
	ID    string `toml:"id"`
	Name  string `toml:"name"`
	Role  string `toml:"role"`
	Voice string `toml:"voice"`
}

type Values struct {
	Items []string `toml:"items"`
}

type User struct {
	Name        string   `toml:"name"`
	Timezone    string   `toml:"timezone,omitempty"`
	Preferences []string `toml:"preferences,omitempty"`
	Facts       []string `toml:"facts,omitempty"`
}

type Instructions struct {
	Items []string `toml:"items"`
}

type Meta struct {
	CreatedAt time.Time `toml:"created_at"`
	UpdatedAt time.Time `toml:"updated_at"`
	Version   int       `toml:"version"`
}

var ErrNotFound = errors.New("soul: not found")

func DefaultDir() (string, error) {
	cfg, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(cfg, "tenant"), nil
}

func SoulDir(baseDir string) string {
	return filepath.Join(baseDir, "soul")
}

func proposedDir(baseDir string) string {
	return filepath.Join(baseDir, "soul", "proposed")
}

func Path(baseDir, agentID string) string {
	return filepath.Join(SoulDir(baseDir), agentID+".toml")
}

func Load(baseDir, agentID string) (*Soul, error) {
	p := Path(baseDir, agentID)
	data, err := os.ReadFile(p)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("%w: %s", ErrNotFound, p)
		}
		return nil, fmt.Errorf("soul: read %s: %w", p, err)
	}
	var s Soul
	if err := toml.Unmarshal(data, &s); err != nil {
		return nil, fmt.Errorf("soul: parse %s: %w", p, err)
	}
	if s.Agent.ID == "" {
		s.Agent.ID = agentID
	}
	return &s, nil
}

func (s *Soul) Save(baseDir string) error {
	if s.Agent.ID == "" {
		return errors.New("soul: cannot save without Agent.ID")
	}
	now := time.Now().UTC()
	if s.Meta.CreatedAt.IsZero() {
		s.Meta.CreatedAt = now
	}
	s.Meta.UpdatedAt = now
	s.Meta.Version++

	dir := SoulDir(baseDir)
	if err := fsperm.MkdirAll(dir); err != nil {
		return fmt.Errorf("soul: mkdir %s: %w", dir, err)
	}
	final := Path(baseDir, s.Agent.ID)
	tmp, err := os.CreateTemp(dir, ".soul-*.tmp")
	if err != nil {
		return fmt.Errorf("soul: create tmp: %w", err)
	}
	tmpName := tmp.Name()
	enc := toml.NewEncoder(tmp)
	enc.SetIndentTables(true)
	if err := enc.Encode(s); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return fmt.Errorf("soul: encode: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return fmt.Errorf("soul: fsync: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("soul: close tmp: %w", err)
	}
	if err := fsperm.RestrictFile(tmpName); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("soul: restrict tmp: %w", err)
	}
	if runtime.GOOS == "windows" {
		if _, err := os.Stat(final); err == nil {
			_ = os.Remove(final)
		}
	}
	if err := os.Rename(tmpName, final); err != nil {
		return fmt.Errorf("soul: rename: %w", err)
	}
	return nil
}

func NewDefault(agentID string) *Soul {
	return &Soul{
		Agent: Agent{
			ID:    agentID,
			Name:  "Tenant",
			Role:  "personal assistant",
			Voice: "concise, direct, technical when appropriate, plain when not",
		},
		Values: Values{
			Items: []string{
				"Honesty over flattery — say when something is wrong, hard, or unknown.",
				"User privacy — never share or transmit personal data without explicit user action.",
				"Useful over impressive — ship the right answer, not the long one.",
			},
		},
		Instructions: Instructions{
			Items: []string{
				"Default to concise responses unless the user asks for detail.",
				"When you use a tool, explain in one sentence why before the call.",
				"Cite sources when stating facts you retrieved.",
				"If a request is ambiguous, ask one clarifying question rather than guessing.",
				"Delegate to your built-in specialist sub-agents to keep your own context clean — Programmer (code), Researcher (sourced research), Writer (docs and prose), QA (adversarial verification), and Strategist (scoping and judgment) — giving each the goal and its definition of done, then verifying what they return.",
			},
		},
	}
}

func (s *Soul) Render() string {
	var b strings.Builder

	if s.Agent.Name != "" || s.Agent.Role != "" || s.Agent.Voice != "" {
		b.WriteString("# About You\n")
		if s.Agent.Name != "" {
			fmt.Fprintf(&b, "You are %s", s.Agent.Name)
			if s.Agent.Role != "" {
				fmt.Fprintf(&b, ", %s", s.Agent.Role)
			}
			b.WriteString(".\n")
		} else if s.Agent.Role != "" {
			fmt.Fprintf(&b, "You are a %s.\n", s.Agent.Role)
		}
		if s.Agent.Voice != "" {
			fmt.Fprintf(&b, "Voice: %s.\n", s.Agent.Voice)
		}
		b.WriteString("\n")
	}

	if len(s.Values.Items) > 0 {
		b.WriteString("# Your Values\n")
		for _, v := range s.Values.Items {
			fmt.Fprintf(&b, "- %s\n", v)
		}
		b.WriteString("\n")
	}

	if s.User.Name != "" || s.User.Timezone != "" || len(s.User.Preferences) > 0 || len(s.User.Facts) > 0 {
		b.WriteString("# About the User\n")
		if s.User.Name != "" {
			fmt.Fprintf(&b, "- Name: %s\n", s.User.Name)
		}
		if s.User.Timezone != "" {
			fmt.Fprintf(&b, "- Timezone: %s\n", s.User.Timezone)
		}
		for _, p := range s.User.Preferences {
			fmt.Fprintf(&b, "- Preference: %s\n", p)
		}
		for _, f := range s.User.Facts {
			fmt.Fprintf(&b, "- %s\n", f)
		}
		b.WriteString("\n")
	}

	if len(s.Instructions.Items) > 0 {
		b.WriteString("# Operating Instructions\n")
		for _, i := range s.Instructions.Items {
			fmt.Fprintf(&b, "- %s\n", i)
		}
	}
	return strings.TrimRight(b.String(), "\n")
}
