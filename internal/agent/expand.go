package agent

import (
	"context"
	"time"

	"tenant/internal/memory/archive"
	"tenant/internal/memory/compress"
	"tenant/internal/memory/working"
)

const expandMaxEvents = 500

type CompactionExpansion struct {
	Summary string
	Source  CompactionSource
	Events  []ExpandedEvent
}

type CompactionSource struct {
	SessionID string
	After     time.Time
	Before    time.Time
	MsgCount  int
	Origin    string
}

type ExpandedEvent struct {
	When    time.Time
	Role    string
	Content string
}

func (a *Agent) ExpandLatestCompaction(_ context.Context) (*CompactionExpansion, error) {
	if a.cfg.Working == nil {
		return nil, nil
	}
	msgs := a.cfg.Working.Messages()
	var summary *working.Message
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Kind == compress.KindCompactionSummary {
			m := msgs[i]
			summary = &m
			break
		}
	}
	if summary == nil {
		return nil, nil
	}

	src := CompactionSource{
		SessionID: metaString(summary.Meta, "source_session"),
		MsgCount:  int(metaInt64(summary.Meta, "source_msg_count")),
		Origin:    metaString(summary.Meta, "source_origin"),
	}
	if sa := metaInt64(summary.Meta, "source_after"); sa > 0 {
		src.After = time.Unix(sa, 0)
	}
	if sb := metaInt64(summary.Meta, "source_before"); sb > 0 {
		src.Before = time.Unix(sb, 0)
	}

	exp := &CompactionExpansion{Summary: summary.Content, Source: src}
	if a.cfg.Archive == nil {
		return exp, nil
	}

	filter := archive.Filter{SessionID: src.SessionID}
	if !src.Before.IsZero() {
		filter.Before = src.Before.Add(time.Second)
	}
	for ev, err := range a.cfg.Archive.Reader().Stream(filter) {
		if err != nil {
			break
		}
		if !src.After.IsZero() && ev.Timestamp.Before(src.After) {
			continue
		}
		exp.Events = append(exp.Events, ExpandedEvent{When: ev.Timestamp, Role: ev.Role, Content: ev.Content})
		if len(exp.Events) >= expandMaxEvents {
			break
		}
	}
	return exp, nil
}

func metaString(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	s, _ := m[key].(string)
	return s
}

func metaInt64(m map[string]any, key string) int64 {
	if m == nil {
		return 0
	}
	switch v := m[key].(type) {
	case int64:
		return v
	case int:
		return int64(v)
	case float64:
		return int64(v)
	default:
		return 0
	}
}
