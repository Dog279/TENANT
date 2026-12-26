package compress

import (
	"fmt"

	"tenant/internal/memory/working"
)

const KindToolElided = "tool-elided"

const (
	redundantElideFloor  = 256
	microcompactMinBytes = 2000
	microcompactProtect  = 3
)

func (c *Compressor) Microcompact(msgs []working.Message) ([]working.Message, bool, error) {
	minBytes := c.MicrocompactMinBytes
	if minBytes <= 0 {
		minBytes = microcompactMinBytes
	}
	protect := c.MicrocompactProtectRecent
	if protect <= 0 {
		protect = microcompactProtect
	}

	toolName := make(map[string]string)
	for _, m := range msgs {
		for _, tc := range m.ToolCalls {
			if tc.ID != "" {
				toolName[tc.ID] = tc.Name
			}
		}
	}

	var toolIdx []int
	latest := make(map[string]int)
	for i, m := range msgs {
		if m.Role == "tool" {
			toolIdx = append(toolIdx, i)
			latest[m.Content] = i
		}
	}
	if len(toolIdx) == 0 {
		return msgs, false, nil
	}

	protected := make(map[int]bool, protect)
	for k := len(toolIdx) - 1; k >= 0 && k >= len(toolIdx)-protect; k-- {
		protected[toolIdx[k]] = true
	}

	out := make([]working.Message, len(msgs))
	copy(out, msgs)
	changed := false
	for _, i := range toolIdx {
		if protected[i] || msgs[i].Kind == KindToolElided || len(msgs[i].Images) > 0 {
			continue
		}
		body := msgs[i].Content
		n := len(body)
		superseded := n > 0 && latest[body] != i
		switch {
		case n >= minBytes:
		case superseded && n >= redundantElideFloor:
		default:
			continue
		}

		out[i] = Elided(msgs[i], toolName[msgs[i].ToolCallID], superseded)
		changed = true
	}
	return out, changed, nil
}

func Elided(m working.Message, name string, superseded bool) working.Message {
	if name == "" {
		name = "tool"
	}
	id := m.ToolCallID
	if id == "" {
		id = "?"
	}
	n := len(m.Content)
	m.Content = fmt.Sprintf("[tool result elided — %s, %d bytes, %s — recall:%s]", name, n, m.Timestamp.UTC().Format("2006-01-02 15:04"), id)
	m.Kind = KindToolElided
	m.Meta = mergeMeta(m.Meta, map[string]any{
		"elided":     true,
		"orig_bytes": n,
		"call_id":    m.ToolCallID,
		"superseded": superseded,
	})
	return m
}

func mergeMeta(base, extra map[string]any) map[string]any {
	m := make(map[string]any, len(base)+len(extra))
	for k, v := range base {
		m[k] = v
	}
	for k, v := range extra {
		m[k] = v
	}
	return m
}
