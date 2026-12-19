package main

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"tenant/internal/dashboard"
	"tenant/internal/memory/episodic"
	"tenant/internal/memory/semantic"
	"tenant/internal/memory/soul"
)

type dashMemory struct{ c memControl }

const soulFactsLimit = 50

func (d dashMemory) Soul() (dashboard.SoulView, error) {
	sl := d.c.soulLive.Load()
	if sl == nil {
		return dashboard.SoulView{}, nil
	}
	facts, err := sl.Items(soul.SectionUserFact)
	if err != nil {
		return dashboard.SoulView{}, err
	}
	instrs, err := sl.Items(soul.SectionInstruction)
	if err != nil {
		return dashboard.SoulView{}, err
	}
	return dashboard.SoulView{
		Persona:      personaProse(sl),
		UserFacts:    toSoulItems(facts),
		Instructions: toSoulItems(instrs),
	}, nil
}

func (d dashMemory) SoulEdit(op dashboard.SoulEditOp) error {
	if d.c.soulLive == nil {
		return errors.New("memory: soul editing unavailable")
	}
	cur := d.c.soulLive.Load()
	if cur == nil {
		cur = soul.NewDefault(d.c.agentID)
	}
	next := cur.Clone()
	var err error
	switch op.Action {
	case dashboard.SoulActionAdd:
		_, err = next.AddItem(op.Section, op.Text)
	case dashboard.SoulActionEdit:
		_, err = next.EditItem(op.Section, op.ID, op.Text)
	case dashboard.SoulActionRemove:
		err = next.RemoveItem(op.Section, op.ID)
	default:
		return fmt.Errorf("memory: unknown soul edit action %q", op.Action)
	}
	if err != nil {
		return err
	}
	if err := next.Save(d.c.cfgDir); err != nil {
		return fmt.Errorf("memory: save soul: %w", err)
	}
	d.c.soulLive.Store(next)
	return nil
}

func (d dashMemory) Facts(q string, limit int, cursor string) ([]dashboard.FactView, string, error) {
	ctx := context.Background()
	if limit <= 0 {
		limit = soulFactsLimit
	}
	if strings.TrimSpace(q) != "" {
		hits, err := d.c.semantic.Search(ctx, semantic.Query{
			AgentIDs: []string{d.c.agentID}, Embedding: d.c.embed(q),
			Keywords: ftsTokens(q), K: limit,
		})
		if err != nil {
			return nil, "", err
		}
		out := make([]dashboard.FactView, 0, len(hits))
		for _, h := range hits {
			out = append(out, toFactView(h.Fact))
		}
		return out, "", nil
	}

	afterID, err := parseCursor(cursor)
	if err != nil {
		return nil, "", err
	}
	rows, err := d.c.semantic.ListPage(ctx, d.c.agentID, afterID, limit)
	if err != nil {
		return nil, "", err
	}
	out := make([]dashboard.FactView, 0, len(rows))
	for _, f := range rows {
		out = append(out, toFactView(f))
	}
	next := ""
	if len(rows) == limit {
		next = strconv.FormatInt(rows[len(rows)-1].ID, 10)
	}
	return out, next, nil
}

func (d dashMemory) FactProvenance(id int64) ([]dashboard.EpisodeView, error) {
	ctx := context.Background()
	f, err := d.c.semantic.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	out := make([]dashboard.EpisodeView, 0, len(f.SourceEpisodes))
	for _, epID := range f.SourceEpisodes {
		ep, gerr := d.c.episodic.Get(ctx, epID)
		if gerr != nil {
			if errors.Is(gerr, episodic.ErrNotFound) {
				out = append(out, dashboard.EpisodeView{ID: epID, Missing: true})
				continue
			}
			return nil, gerr
		}
		out = append(out, dashboard.EpisodeView{
			ID: ep.ID, Prompt: ep.Prompt, Response: ep.Response, Timestamp: ep.Timestamp,
		})
	}
	return out, nil
}

func (d dashMemory) ResolveFacts(keepID, discardID int64) error {
	return d.c.semantic.Supersede(context.Background(), discardID, keepID)
}

func (d dashMemory) DeleteFact(id int64) error {
	return d.c.semantic.Tombstone(context.Background(), id)
}

func (d dashMemory) RestoreFact(id int64) error {
	return d.c.semantic.Restore(context.Background(), id)
}

func (d dashMemory) RemovedFacts(limit int) ([]dashboard.FactView, error) {
	if limit <= 0 {
		limit = soulFactsLimit
	}
	rows, err := d.c.semantic.List(context.Background(), semantic.ListFilter{
		AgentIDs: []string{d.c.agentID}, IncludeTombstoned: true,
	})
	if err != nil {
		return nil, err
	}
	out := make([]dashboard.FactView, 0)
	for _, f := range rows {
		if !f.Tombstoned {
			continue
		}
		out = append(out, toFactView(f))
		if len(out) == limit {
			break
		}
	}
	return out, nil
}

func (d dashMemory) TemporalFacts() ([]dashboard.TemporalFactView, dashboard.MemStats, error) {
	rows, err := d.c.semantic.List(context.Background(), semantic.ListFilter{
		AgentIDs:          []string{d.c.agentID},
		IncludeTombstoned: true,
		IncludeSuperseded: true,
	})
	if err != nil {
		return nil, dashboard.MemStats{}, err
	}
	now := time.Now()
	out := make([]dashboard.TemporalFactView, 0, len(rows))
	var stats dashboard.MemStats
	for _, f := range rows {
		v := toTemporalFactView(f, now)
		out = append(out, v)
		stats.Total++
		switch v.Status {
		case dashboard.FactStatusTombstoned:
			stats.Tombstoned++
		case dashboard.FactStatusSuperseded:
			stats.Superseded++
		default:
			stats.Live++
		}
	}
	return out, stats, nil
}

func (d dashMemory) WorkingCount() int {
	if d.c.working == nil {
		return 0
	}
	return d.c.working.Len()
}

func (d dashMemory) UserProfile() (string, error) {
	if d.c.profile == nil {
		return "", nil
	}
	return d.c.profile.Body(), nil
}

func (d dashMemory) ResyncUserProfile() error {
	if d.c.profileRefresh == nil {
		return errors.New("memory: user-profile synthesis unavailable")
	}
	_, err := d.c.profileRefresh(context.Background())
	return err
}

func (d dashMemory) CompactionProvenance() (*dashboard.CompactionProvenanceView, error) {
	if d.c.expand == nil {
		return nil, nil
	}
	exp, err := d.c.expand(context.Background())
	if err != nil || exp == nil {
		return nil, err
	}
	v := &dashboard.CompactionProvenanceView{
		HasSummary: true,
		Summary:    exp.Summary,
		SessionID:  exp.Source.SessionID,
		After:      exp.Source.After,
		Before:     exp.Source.Before,
		MsgCount:   exp.Source.MsgCount,
		Origin:     exp.Source.Origin,
	}
	for _, ev := range exp.Events {
		v.Events = append(v.Events, dashboard.ProvenanceEventView{When: ev.When, Role: ev.Role, Content: ev.Content})
	}
	return v, nil
}

func personaProse(s *soul.Soul) string {
	var b strings.Builder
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
	for _, v := range s.Values.Items {
		fmt.Fprintf(&b, "- %s\n", v)
	}
	return strings.TrimRight(b.String(), "\n")
}

func toSoulItems(in []soul.Item) []dashboard.SoulItem {
	out := make([]dashboard.SoulItem, len(in))
	for i, it := range in {
		out[i] = dashboard.SoulItem{ID: it.ID, Text: it.Text}
	}
	return out
}

func toFactView(f *semantic.Fact) dashboard.FactView {
	return dashboard.FactView{
		ID: f.ID, Text: f.Fact, Confidence: f.Confidence, SourceEpisodes: f.SourceEpisodes,
	}
}

func toTemporalFactView(f *semantic.Fact, now time.Time) dashboard.TemporalFactView {
	status := dashboard.FactStatusLive
	switch {
	case f.Tombstoned:
		status = dashboard.FactStatusTombstoned
	case f.SupersededBy != 0:
		status = dashboard.FactStatusSuperseded
	}
	return dashboard.TemporalFactView{
		ID:                  f.ID,
		Text:                f.Fact,
		Confidence:          f.Confidence,
		EffectiveConfidence: f.EffectiveConfidence(now),
		FirstSeen:           f.FirstSeen.Unix(),
		LastConfirmed:       f.LastConfirmed.Unix(),
		SupersededBy:        f.SupersededBy,
		Tombstoned:          f.Tombstoned,
		Status:              status,
	}
}

func parseCursor(cursor string) (int64, error) {
	if strings.TrimSpace(cursor) == "" {
		return 0, nil
	}
	id, err := strconv.ParseInt(cursor, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("memory: bad cursor %q", cursor)
	}
	return id, nil
}
