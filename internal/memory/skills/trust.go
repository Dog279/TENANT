package skills

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
)

const (
	TrustTrusted   = "trusted"
	TrustUntrusted = "untrusted"
)

const (
	OriginOperator  = "operator"
	OriginAgent     = "agent"
	OriginInduction = "induction"
	OriginSeed      = "seed"
	OriginImport    = "import"
)

type PackageInfo struct {
	Source        string            `json:"source"`
	Digest        string            `json:"digest"`
	License       string            `json:"license,omitempty"`
	Compatibility string            `json:"compatibility,omitempty"`
	Metadata      map[string]string `json:"metadata,omitempty"`
	Files         []string          `json:"files,omitempty"`
	Scripts       []Script          `json:"scripts,omitempty"`
	ImportedAt    time.Time         `json:"imported_at"`
}

type Script struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

func (p *PackageInfo) NotInstalled() []string {
	var out []string
	for _, f := range p.Files {
		if !slices.ContainsFunc(p.Scripts, func(s Script) bool { return s.Path == f }) {
			out = append(out, f)
		}
	}
	return out
}

func (sk *Skill) Eligible(available func(tool string) bool) (ok bool, reason string) {
	switch {
	case sk.Status == StatusProposed:
		return false, "proposed: accept it first"
	case sk.Status == StatusTombstoned:
		return false, "removed"
	case sk.Status != StatusLive:
		return false, "status " + sk.Status
	case !sk.Enabled:
		return false, "disabled"
	case sk.Trust != TrustTrusted:
		return false, "untrusted: review it, then trust it"
	}
	if available != nil {
		var missing []string
		for _, t := range sk.RequiresTools {
			if !available(t) {
				missing = append(missing, t)
			}
		}
		if len(missing) > 0 {
			return false, "needs tools not available here: " + strings.Join(missing, ", ")
		}
	}
	return true, ""
}

func (s *Store) SetTrust(ctx context.Context, agentID, name, trust string) (bool, error) {
	if trust != TrustTrusted && trust != TrustUntrusted {
		return false, fmt.Errorf("skills: unknown trust %q", trust)
	}
	cur, err := s.GetByName(ctx, agentID, name)
	if err != nil || cur == nil {
		return false, err
	}
	if cur.Trust == trust {
		return true, nil
	}
	source := "trust"
	if trust == TrustUntrusted {
		source = "distrust"
	}
	cur.Trust = trust
	if _, err := s.UpsertWithSource(ctx, cur, source); err != nil {
		return false, err
	}
	return true, nil
}

func widens(prior, next []string) bool {
	had := make(map[string]bool, len(prior))
	for _, t := range prior {
		had[t] = true
	}
	for _, t := range next {
		if !had[t] {
			return true
		}
	}
	return false
}

func decodeTools(v sql.NullString) []string {
	if !v.Valid || v.String == "" || v.String == "null" {
		return nil
	}
	var out []string
	if err := json.Unmarshal([]byte(v.String), &out); err != nil {
		return nil
	}
	if out == nil {
		out = []string{}
	}
	return out
}
