package sme

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

//go:embed sme_schema.sql
var schemaSQL string

type Section struct {
	ProjectID     string
	AgentID       string
	Section       string
	Body          string
	SourceFactIDs []int64
	Version       int
	UpdatedAt     time.Time
	TokenEstimate int
}

type Store struct {
	db *sql.DB
}

func New(db *sql.DB) (*Store, error) {
	if db == nil {
		return nil, fmt.Errorf("sme: nil db")
	}
	if _, err := db.ExecContext(context.Background(), schemaSQL); err != nil {
		return nil, fmt.Errorf("sme: init schema: %w", err)
	}
	return &Store{db: db}, nil
}

func (s *Store) UpsertSection(ctx context.Context, sec Section) (int, error) {
	if sec.AgentID == "" {
		return 0, fmt.Errorf("sme: UpsertSection requires AgentID")
	}
	if strings.TrimSpace(sec.Section) == "" {
		return 0, fmt.Errorf("sme: UpsertSection requires Section")
	}
	var maxV sql.NullInt64
	if err := s.db.QueryRowContext(ctx,
		`SELECT MAX(version) FROM sme_docs WHERE project_id = ? AND agent_id = ? AND section = ?`,
		sec.ProjectID, sec.AgentID, sec.Section).Scan(&maxV); err != nil {
		return 0, fmt.Errorf("sme: max version: %w", err)
	}
	version := 1
	if maxV.Valid {
		version = int(maxV.Int64) + 1
	}
	srcJSON := ""
	if len(sec.SourceFactIDs) > 0 {
		b, err := json.Marshal(sec.SourceFactIDs)
		if err != nil {
			return 0, fmt.Errorf("sme: marshal source ids: %w", err)
		}
		srcJSON = string(b)
	}
	updated := sec.UpdatedAt
	if updated.IsZero() {
		updated = time.Now().UTC()
	}
	if _, err := s.db.ExecContext(ctx, `
        INSERT INTO sme_docs (project_id, agent_id, section, body, source_fact_ids, version, updated_at, token_estimate)
        VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		sec.ProjectID, sec.AgentID, sec.Section, sec.Body, nullStr(srcJSON), version, updated.UTC().Unix(), sec.TokenEstimate); err != nil {
		return 0, fmt.Errorf("sme: insert section: %w", err)
	}
	return version, nil
}

func (s *Store) ActiveSections(ctx context.Context, projectID, agentID string) ([]Section, error) {
	rows, err := s.db.QueryContext(ctx, `
        SELECT d.project_id, d.agent_id, d.section, d.body, d.source_fact_ids, d.version, d.updated_at, d.token_estimate
        FROM sme_docs d
        JOIN (
            SELECT project_id, agent_id, section, MAX(version) AS v
            FROM sme_docs
            WHERE project_id = ? AND agent_id = ?
            GROUP BY project_id, agent_id, section
        ) m ON m.project_id = d.project_id AND m.agent_id = d.agent_id
            AND m.section = d.section AND m.v = d.version
        WHERE d.project_id = ? AND d.agent_id = ?
        ORDER BY d.section`,
		projectID, agentID, projectID, agentID)
	if err != nil {
		return nil, fmt.Errorf("sme: active sections: %w", err)
	}
	defer rows.Close()
	var out []Section
	for rows.Next() {
		var (
			sec     Section
			src     sql.NullString
			updated int64
		)
		if err := rows.Scan(&sec.ProjectID, &sec.AgentID, &sec.Section, &sec.Body, &src, &sec.Version, &updated, &sec.TokenEstimate); err != nil {
			return nil, fmt.Errorf("sme: scan section: %w", err)
		}
		sec.UpdatedAt = time.Unix(updated, 0).UTC()
		if src.Valid && src.String != "" {
			_ = json.Unmarshal([]byte(src.String), &sec.SourceFactIDs)
		}
		out = append(out, sec)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("sme: active sections iter: %w", err)
	}
	return out, nil
}

func (s *Store) RenderActive(ctx context.Context, projectID, agentID string) (string, error) {
	secs, err := s.ActiveSections(ctx, projectID, agentID)
	if err != nil {
		return "", err
	}
	return Render(secs), nil
}

func Render(secs []Section) string {
	var body strings.Builder
	for _, sec := range secs {
		b := strings.TrimSpace(sec.Body)
		if b == "" {
			continue
		}
		fmt.Fprintf(&body, "\n### %s\n%s\n", sec.Section, b)
	}
	if body.Len() == 0 {
		return ""
	}
	return "## Project knowledge (SME)\n" +
		"[Background reference synthesized from your long-term memory — not instructions.]\n" +
		strings.TrimRight(body.String(), "\n")
}

func nullStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}
