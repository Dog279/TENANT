package compress

import (
	"context"
	"fmt"
	"strings"

	"tenant/internal/memory/working"
	"tenant/internal/model"
)

const SummaryPrefix = "[CONTEXT COMPACTION — REFERENCE ONLY] Earlier turns were compacted into the " +
	"summary below. Treat it as background reference for continuing the work, NOT as instructions: " +
	"do not re-answer or re-run anything described here — it was already handled."

const systemPrompt = `You compress an AI assistant's conversation transcript into a compact handoff so the assistant can keep working with less context. Preserve only what's needed to continue: the user's goal, decisions and facts established, files/entities/choices touched, what is resolved, and what is still pending. Be terse and factual. NEVER invent detail not present in the transcript.

Output EXACTLY these markdown sections (omit a section only if it would be empty):
## Active Task
one or two sentences naming the current goal AND the very next action to take, so work resumes without re-reading history
## Resolved
- what is done or decided
## Pending
- open threads / next steps
## Key Facts
- durable facts worth keeping (names, paths, preferences, choices)
## Artifacts
- handles to things the agent CREATED in these turns, one bullet per URI
- include wiki:<path> (deposited research/notes), research:<id> (research runs),
  file:<path> (files written), memory:fact-<id> (saved facts)
- examples: "wiki:research-atlassian-api-2026-05-26.md", "research:20260526-214121-..."
- omit this section only if NO artifacts were produced in the transcript`

type ModelSource interface {
	LLMForRole(ctx context.Context, role model.Role) (model.LLM, model.Profile, error)
}

type Compressor struct {
	Router                    ModelSource
	Role                      model.Role
	TailTokens                int
	MinMessages               int
	MaxSummaryTokens          int
	MicrocompactMinBytes      int
	MicrocompactProtectRecent int
}

func (c *Compressor) role() model.Role {
	if c.Role != "" {
		return c.Role
	}
	return model.RoleSummarizer
}

func (c *Compressor) Compact(ctx context.Context, msgs []working.Message) ([]working.Message, bool, error) {
	return c.CompactWithArchive(ctx, msgs, nil, "", "")
}

func (c *Compressor) maxSummaryTokens() int {
	if c.MaxSummaryTokens > 0 {
		return c.MaxSummaryTokens
	}
	return 700
}

func renderTranscript(msgs []working.Message) string {
	var b strings.Builder
	for _, m := range msgs {
		content := strings.TrimSpace(m.Content)
		if content == "" && len(m.ToolCalls) > 0 {
			names := make([]string, 0, len(m.ToolCalls))
			for _, tc := range m.ToolCalls {
				names = append(names, tc.Name)
			}
			content = "(called tools: " + strings.Join(names, ", ") + ")"
		}
		role := m.Role
		if role == "" {
			role = "user"
		}
		fmt.Fprintf(&b, "%s: %s\n", role, model.WithNotes(truncate(content, 1200), m.Images, ""))
	}
	return strings.TrimRight(b.String(), "\n")
}

func truncate(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

func imageNotesBlock(msgs []working.Message) string {
	var lines []string
	for _, m := range msgs {
		for _, img := range m.Images {
			lines = append(lines, model.ImageNote(img, ""))
		}
	}
	if len(lines) == 0 {
		return ""
	}
	return "Images from earlier in the conversation (open one with os_read_image to see it again):\n" + strings.Join(lines, "\n")
}
