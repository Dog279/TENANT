package compress

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"tenant/internal/memory"
	"tenant/internal/memory/archive"
	"tenant/internal/memory/assemble"
	"tenant/internal/memory/working"
	"tenant/internal/model"
)

const KindCompactionSummary = "compaction-summary"

const summaryInputBudgetChars = 24000

const maxAllowlistItems = 48

func (c *Compressor) CompactWithArchive(ctx context.Context, msgs []working.Message, reader *archive.Reader, sessionID string) ([]working.Message, bool, error) {
	minMsgs := c.MinMessages
	if minMsgs <= 0 {
		minMsgs = 6
	}
	if len(msgs) < minMsgs {
		return msgs, false, nil
	}
	tailBudget := c.TailTokens
	if tailBudget <= 0 {
		tailBudget = defaultTailTokens
	}

	llm, _, err := c.Router.LLMForRole(ctx, c.role())
	if err != nil {
		return msgs, false, fmt.Errorf("compress: resolve summarizer: %w", err)
	}
	tok := func(s string) int {
		if n, cerr := llm.TokenCount(ctx, s); cerr == nil {
			return n
		}
		return len(s) / 4
	}

	tailStartIdx := chooseTailStart(msgs, tok, tailBudget, floorExchanges)
	head := msgs[:tailStartIdx]
	if len(head) < 2 {
		return msgs, false, nil
	}
	tail := msgs[tailStartIdx:]

	var (
		summaryText   string
		allowText     string
		srcCount      int
		srcAfterUnix  int64
		srcBeforeUnix int64
		origin        = "working"
	)
	tailStart := earliestStamp(tail)
	if reader != nil && sessionID != "" && !tailStart.IsZero() {
		events := collectSpan(reader, sessionID, tailStart)
		if len(events) > 0 {
			summaryText = renderArchiveSpan(events, summaryInputBudgetChars)
			allowText = joinArchiveContent(events)
			srcCount = len(events)
			srcAfterUnix = events[0].Timestamp.UTC().Unix()
			srcBeforeUnix = tailStart.UTC().Unix()
			origin = "archive"
		}
	}
	if origin == "working" {
		summaryText = renderTranscript(head)
		allowText = joinMessages(head)
		srcCount = len(head)
		if es := earliestStamp(head); !es.IsZero() {
			srcAfterUnix = es.UTC().Unix()
		}
		if !tailStart.IsZero() {
			srcBeforeUnix = tailStart.UTC().Unix()
		}
	}

	resp, err := llm.Generate(ctx, model.GenerateRequest{
		Messages: []model.Message{
			{Role: "system", Content: systemPrompt},
			{Role: "user", Content: summaryText},
		},
		Temperature: 0.2,
		MaxTokens:   c.maxSummaryTokens(),
	})
	if err != nil {
		return msgs, false, fmt.Errorf("compress: summarize: %w", err)
	}
	summary := strings.TrimSpace(resp.Text)
	if summary == "" {
		return msgs, false, nil
	}

	content := SummaryPrefix + "\n\n" + summary
	if ub := userRequestsBlock(head, verbatimUserTurns); ub != "" {
		content += "\n\n" + ub
	}
	if vb := verbatimBlock(extractAllowlist(allowText)); vb != "" {
		content += "\n\n" + vb
	}
	if ib := imageNotesBlock(head); ib != "" {
		content += "\n\n" + ib
	}
	summaryMsg := working.Message{
		Role:      "user",
		Content:   content,
		Timestamp: time.Now().UTC(),
		Kind:      KindCompactionSummary,
		Meta: map[string]any{
			"source_session":   sessionID,
			"source_after":     srcAfterUnix,
			"source_before":    srcBeforeUnix,
			"source_msg_count": srcCount,
			"source_origin":    origin,
		},
	}
	out := make([]working.Message, 0, len(tail)+1)
	out = append(out, summaryMsg)
	out = append(out, tail...)
	memory.Compacted.Log(ctx, "session", sessionID, "before", len(msgs), "after", len(out), "origin", origin, "source_messages", srcCount)
	return out, true, nil
}

const (
	floorExchanges    = 3
	defaultTailTokens = 6000
	verbatimUserTurns = 4
)

func exchangeStartIndices(msgs []working.Message) []int {
	var idx []int
	for i, m := range msgs {
		if m.Role == "user" && m.Kind == "" {
			idx = append(idx, i)
		}
	}
	return idx
}

func chooseTailStart(msgs []working.Message, tok func(string) int, budget, floor int) int {
	starts := exchangeStartIndices(msgs)
	if len(starts) == 0 {
		return len(msgs) - 1
	}
	minKeep := floor
	if minKeep > len(starts)-1 {
		minKeep = len(starts) - 1
	}
	if minKeep < 1 {
		minKeep = 1
	}
	chosen := starts[len(starts)-1]
	total := 0
	for b := len(starts) - 1; b >= 1; b-- {
		start := starts[b]
		end := len(msgs)
		if b+1 < len(starts) {
			end = starts[b+1]
		}
		exTokens := 0
		for j := start; j < end; j++ {
			exTokens += tok(msgs[j].Content)
		}
		included := len(starts) - b
		if included > minKeep && total+exTokens > budget {
			break
		}
		total += exTokens
		chosen = start
	}
	return chosen
}

func userRequestsBlock(head []working.Message, k int) string {
	var users []string
	for _, m := range head {
		if m.Role == "user" && m.Kind == "" {
			if s := strings.TrimSpace(m.Content); s != "" {
				users = append(users, s)
			}
		}
	}
	if len(users) == 0 {
		return ""
	}
	if len(users) > k {
		users = users[len(users)-k:]
	}
	var b strings.Builder
	b.WriteString("## User Requests (verbatim)\n")
	for _, u := range users {
		b.WriteString("- ")
		b.WriteString(truncate(u, 800))
		b.WriteString("\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

func earliestStamp(msgs []working.Message) time.Time {
	var min time.Time
	for _, m := range msgs {
		if m.Timestamp.IsZero() {
			continue
		}
		if min.IsZero() || m.Timestamp.Before(min) {
			min = m.Timestamp
		}
	}
	return min
}

func collectSpan(reader *archive.Reader, sessionID string, before time.Time) []archive.Event {
	var out []archive.Event
	for ev, err := range reader.Stream(archive.Filter{SessionID: sessionID, Before: before}) {
		if err != nil {
			continue
		}
		out = append(out, ev)
	}
	return out
}

func renderArchiveSpan(events []archive.Event, budgetChars int) string {
	var pieces []string
	used := 0
	for i := len(events) - 1; i >= 0; i-- {
		e := events[i]
		var b strings.Builder
		role := e.Role
		if role == "" {
			role = "user"
		}
		if s := strings.TrimSpace(e.Content); s != "" {
			fmt.Fprintf(&b, "%s: %s\n", role, truncate(s, 2000))
		}
		for _, tc := range e.ToolCalls {
			fmt.Fprintf(&b, "%s: (tool %s %s)\n", role, tc.Name, truncate(string(tc.Arguments), 300))
		}
		if e.ToolResult != nil {
			status := "ok"
			if e.ToolResult.IsError {
				status = "error"
			}
			fmt.Fprintf(&b, "tool[%s]: %s\n", status, truncate(e.ToolResult.Content, 1500))
		}
		piece := b.String()
		if budgetChars > 0 && used+len(piece) > budgetChars && len(pieces) > 0 {
			break
		}
		used += len(piece)
		pieces = append(pieces, piece)
	}
	var out strings.Builder
	for i := len(pieces) - 1; i >= 0; i-- {
		out.WriteString(pieces[i])
	}
	return strings.TrimRight(out.String(), "\n")
}

func joinArchiveContent(events []archive.Event) string {
	var b strings.Builder
	for _, e := range events {
		b.WriteString(e.Content)
		b.WriteByte('\n')
		for _, tc := range e.ToolCalls {
			fmt.Fprintf(&b, "%s %s\n", tc.Name, string(tc.Arguments))
		}
		if e.ToolResult != nil {
			b.WriteString(e.ToolResult.Content)
			b.WriteByte('\n')
		}
	}
	return b.String()
}

func joinMessages(msgs []working.Message) string {
	var b strings.Builder
	for _, m := range msgs {
		b.WriteString(m.Content)
		b.WriteByte('\n')
		for _, tc := range m.ToolCalls {
			fmt.Fprintf(&b, "%s %s\n", tc.Name, string(tc.Arguments))
		}
	}
	return b.String()
}

var (
	allowIDRe   = regexp.MustCompile(`\b[A-Z][A-Z0-9]{1,}-[A-Z0-9]+\b`)
	allowPathRe = regexp.MustCompile(`(?:[\w.\-]+[\\/])+[\w.\-]+\.[A-Za-z0-9]{1,6}`)
	allowErrRe  = regexp.MustCompile(`(?i)\b(error|failed|panic|exception|denied|refused|timeout)\b`)
)

func extractAllowlist(text string) []string {
	seen := make(map[string]bool)
	var out []string
	add := func(s string) bool {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			return true
		}
		seen[s] = true
		out = append(out, s)
		return len(out) < maxAllowlistItems
	}
	for _, u := range assemble.ExtractArtifactURIs(text) {
		if !add("artifact: " + u) {
			return out
		}
	}
	for _, m := range allowIDRe.FindAllString(text, -1) {
		if !add("id: " + m) {
			return out
		}
	}
	for _, m := range allowPathRe.FindAllString(text, -1) {
		if !add("path: " + m) {
			return out
		}
	}
	for _, line := range strings.Split(text, "\n") {
		if allowErrRe.MatchString(line) {
			if !add("error: " + truncate(strings.TrimSpace(line), 200)) {
				return out
			}
		}
	}
	return out
}

func verbatimBlock(items []string) string {
	if len(items) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("## Verbatim (exact values preserved from the compacted turns — do not paraphrase)\n")
	for _, it := range items {
		fmt.Fprintf(&b, "- %s\n", it)
	}
	return strings.TrimRight(b.String(), "\n")
}
