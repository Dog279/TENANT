package agent

import (
	"context"
	"fmt"
	"strings"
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

func (a *Agent) ExpandLatestCompaction(ctx context.Context) (*CompactionExpansion, error) {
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
		if err != nil || ctx.Err() != nil {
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
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return exp, nil
}

func (a *Agent) ExpandText(ctx context.Context) (string, error) {
	exp, err := a.ExpandLatestCompaction(ctx)
	if err != nil || exp == nil {
		return "", err
	}
	return exp.Render(), nil
}

func (e *CompactionExpansion) Render() string {
	const maxShow, clip = 30, 300
	span := "the whole session"
	if !e.Source.After.IsZero() || !e.Source.Before.IsZero() {
		span = e.Source.After.Format("2006-01-02 15:04") + " – " + e.Source.Before.Format("2006-01-02 15:04")
	}
	origin := e.Source.Origin
	if origin == "" {
		origin = "working"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "what the last summary replaced: %d messages, %s (source: %s)", e.Source.MsgCount, span, origin)
	if len(e.Events) == 0 {
		b.WriteString("\n(no archived messages were found for this span)")
		return b.String()
	}
	shown := e.Events[max(0, len(e.Events)-maxShow):]
	for _, ev := range shown {
		content := strings.TrimSpace(ev.Content)
		if r := []rune(content); len(r) > clip {
			content = string(r[:clip]) + "…"
		}
		fmt.Fprintf(&b, "\n[%s] %s", ev.Role, content)
	}
	if len(shown) < len(e.Events) {
		which := "%d"
		if len(e.Events) >= expandMaxEvents {
			which = "the first %d"
		}
		fmt.Fprintf(&b, "\n\n(showing the last %d of "+which+"; the dashboard's Memory page shows the same %d, up to 500 characters of each)", len(shown), len(e.Events), len(e.Events))
	}
	return b.String()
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
