package compress

import (
	"fmt"

	"tenant/internal/memory/working"
)

const KindToolElided = "tool-elided"

const redundantElideFloor = 256

func (c *Compressor) Microcompact(msgs []working.Message) ([]working.Message, bool, error) {
	minBytes := c.MicrocompactMinBytes
	if minBytes <= 0 {
		minBytes = 2000
	}
	protect := c.MicrocompactProtectRecent
	if protect <= 0 {
		protect = 3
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

		callID := msgs[i].ToolCallID
		name := toolName[callID]
		if name == "" {
			name = "tool"
		}
		idForStub := callID
		if idForStub == "" {
			idForStub = "?"
		}
		ts := msgs[i].Timestamp.UTC().Format("2006-01-02 15:04")
		out[i].Content = fmt.Sprintf("[tool result elided — %s, %d bytes, %s — recall:%s]", name, n, ts, idForStub)
		out[i].Kind = KindToolElided
		out[i].Meta = mergeMeta(msgs[i].Meta, map[string]any{
			"elided":     true,
			"orig_bytes": n,
			"call_id":    callID,
			"superseded": superseded,
		})
		changed = true
	}
	return out, changed, nil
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
