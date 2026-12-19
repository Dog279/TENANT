package main

import (
	"context"
	"fmt"
	"strings"
	"time"

	"tenant/internal/memory/assemble"
	"tenant/internal/memory/episodic"
	"tenant/internal/memory/working"
)

const (
	resumeEpisodes = 4
	resumeMaxChars = 1500
	resumeMaxAge   = 48 * time.Hour
)

func seedResumeBridge(ctx context.Context, w *working.Set, ep *episodic.Store, agentID string, now time.Time) int {
	if w == nil || ep == nil || w.Len() != 0 {
		return 0
	}
	eps, err := ep.Recent(ctx, agentID, resumeEpisodes)
	if err != nil || len(eps) == 0 {
		return 0
	}
	if now.Sub(eps[len(eps)-1].Timestamp) > resumeMaxAge {
		return 0
	}
	bridge := renderSessionBridge(eps)
	if strings.TrimSpace(bridge) == "" {
		return 0
	}
	w.Append(working.Message{Role: "assistant", Kind: "resume", Content: bridge, Timestamp: now})
	return len(eps)
}

func renderSessionBridge(eps []*episodic.Episode) string {
	if len(eps) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("## Resuming — your last session\n")
	b.WriteString("(Recent activity, for continuity only. If the new request is about something else, ignore this and follow the new request.)\n")
	for _, e := range eps {
		date := e.Timestamp.Format("2006-01-02 15:04")
		fmt.Fprintf(&b, "- [%s] %s -> %s\n", date, resumeSnip(e.Prompt, 100), resumeSnip(e.Response, 180))
		if arts := assemble.ExtractArtifactURIs(e.Response); len(arts) > 0 {
			fmt.Fprintf(&b, "    artifacts: %s\n", strings.Join(arts, ", "))
		}
	}
	out := strings.TrimRight(b.String(), "\n")
	if r := []rune(out); len(r) > resumeMaxChars {
		out = string(r[:resumeMaxChars]) + "\n…(truncated)"
	}
	return out
}

func resumeSnip(s string, n int) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "..."
	}
	return s
}
