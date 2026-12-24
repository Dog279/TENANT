package agent

import (
	"encoding/json"
	"slices"
	"strings"

	"tenant/internal/memory/archive"
	"tenant/internal/memory/working"
	"tenant/internal/model"
)

type resultView func(content string, labels []model.InfoFlowLabel, callID string) string

type flowSeed struct {
	labels  []model.InfoFlowLabel
	content string
}

const (
	restoreMaxImages  = 16
	restoreMaxPath    = 4096
	restoreMaxName    = 255
	interruptedResult = "interrupted: this tool call has no result on record. The task was cut off before it finished, so it may or may not have taken effect. Check before you repeat it."
)

func restoreMessage(ev archive.Event, view resultView) (working.Message, bool) {
	m := working.Message{Role: ev.Role, Timestamp: ev.Timestamp}
	switch ev.Role {
	case "user":
		text := ev.Content
		if text != "" && ev.Metadata["kind"] == "judge_nudge" {
			text = judgeNudgePrefix + text
		}
		m.Content = model.WithNotes(text, restoredImages(ev.Metadata), model.ReasonAgedOut)
		m.Meta = stringMeta(ev.Metadata)
		return m, m.Content != ""
	case "assistant":
		m.Content, m.ToolCalls = ev.Content, restoredCalls(ev.ToolCalls)
		return m, m.Content != "" || len(m.ToolCalls) > 0
	case "tool":
		r := ev.ToolResult
		if r == nil || r.CallID == "" || ev.Metadata["via"] == viaScript {
			return working.Message{}, false
		}
		m.ToolCallID, m.ToolError, m.Meta = r.CallID, r.IsError, infoFlowMeta(r.Labels)
		m.Content = model.WithNotes(view(r.Content, r.Labels, r.CallID), restoredImages(ev.Metadata), model.ReasonAgedOut)
		return m, true
	}
	return working.Message{}, false
}

func restoredCalls(calls []archive.ToolCall) []model.ToolCall {
	var out []model.ToolCall
	for _, c := range calls {
		if c.ID == "" || c.Name == "" {
			continue
		}
		args := c.Arguments
		if len(args) == 0 {
			args = json.RawMessage("{}")
		}
		out = append(out, model.ToolCall{ID: c.ID, Name: c.Name, Arguments: args})
	}
	return out
}

func restoredImages(meta map[string]any) []model.Image {
	if meta["images"] == nil {
		return nil
	}
	raw, err := json.Marshal(meta["images"])
	if err != nil {
		return nil
	}
	var refs, out []model.Image
	if json.Unmarshal(raw, &refs) != nil {
		return nil
	}
	for _, img := range refs {
		if img.Path == "" || len(img.Path) > restoreMaxPath {
			continue
		}
		if len(img.Name) > restoreMaxName {
			img.Name = strings.ToValidUTF8(img.Name[:restoreMaxName], "")
		}
		if out = append(out, img); len(out) == restoreMaxImages {
			break
		}
	}
	return out
}

func stringMeta(meta map[string]any) map[string]any {
	var out map[string]any
	for k, v := range meta {
		s, ok := v.(string)
		if !ok || k == "images" {
			continue
		}
		if out == nil {
			out = map[string]any{}
		}
		out[k] = s
	}
	return out
}

func keepSeeds(seeds []flowSeed, ev archive.Event) []flowSeed {
	if ev.Role != "tool" || ev.ToolResult == nil {
		return seeds
	}
	if hasSensitiveLabel(ev.ToolResult.Labels) {
		seeds = append(seeds, flowSeed{ev.ToolResult.Labels, ev.ToolResult.Content})
	}
	for _, img := range restoredImages(ev.Metadata) {
		if hasSensitiveLabel(img.Labels) {
			seeds = append(seeds, flowSeed{img.Labels, img.Path + "\n" + img.Name})
		}
	}
	return seeds[max(0, len(seeds)-infoFlowRecentResults):]
}

func fromFirstUser(msgs []working.Message) []working.Message {
	i := slices.IndexFunc(msgs, func(m working.Message) bool { return m.Role == "user" })
	if i < 0 {
		return nil
	}
	return msgs[i:]
}

func pairToolCalls(msgs []working.Message) (out []working.Message, repaired, dropped int) {
	out = make([]working.Message, 0, len(msgs))
	for i := 0; i < len(msgs); i++ {
		m := msgs[i]
		if m.Role == "tool" {
			dropped++
			continue
		}
		out = append(out, m)
		if len(m.ToolCalls) == 0 {
			continue
		}
		end := i + 1
		for end < len(msgs) && msgs[end].Role == "tool" {
			end++
		}
		run := slices.Clone(msgs[i+1 : end])
		for _, tc := range m.ToolCalls {
			j := slices.IndexFunc(run, func(r working.Message) bool { return r.ToolCallID == tc.ID })
			if j < 0 {
				out = append(out, working.Message{Role: "tool", ToolCallID: tc.ID, Content: interruptedResult, ToolError: true, Timestamp: m.Timestamp})
				repaired++
				continue
			}
			out = append(out, run[j])
			run = slices.Delete(run, j, j+1)
		}
		dropped += len(run)
		i = end - 1
	}
	return out, repaired, dropped
}
