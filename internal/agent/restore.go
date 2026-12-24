package agent

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"tenant/internal/memory/archive"
	"tenant/internal/memory/assemble"
	"tenant/internal/memory/compress"
	"tenant/internal/memory/working"
	"tenant/internal/model"
)

type resultView func(content string, labels []model.InfoFlowLabel, callID string) string

type flowSeed struct {
	labels  []model.InfoFlowLabel
	content string
}

type LoadedSession struct {
	SessionID string
	Messages  int
	Skipped   int
	Repaired  int
	Dropped   int
	Clipped   int
	Compacted bool
	Current   bool
}

var (
	ErrSessionBusy     = errors.New("a task is running")
	ErrSessionNotFound = errors.New("no such session")
	ErrNotOperator     = errors.New("only the signed-in operator can reopen a session")
)

type restoreLimits struct{ messages, bytes int }

type restored struct {
	msgs             []working.Message
	seeds            []flowSeed
	skipped, clipped int
	size, shortened  int
	question         *working.Message
}

const (
	restoreMaxMessages = 20000
	restoreMaxBytes    = 8 << 20
	restoreMaxImages   = 16
	restoreMaxPath     = 4096
	restoreMaxName     = 255
	restoreQuoteBytes  = 800
	loadCompactWait    = 2 * time.Minute
	interruptedResult  = "interrupted: this tool call has no result on record. The task was cut off before it finished, so it may or may not have taken effect. Check before you repeat it."
)

func (a *Agent) LoadSession(ctx context.Context, id string) (LoadedSession, error) {
	if !FromOperator(ctx) {
		return LoadedSession{}, ErrNotOperator
	}
	if a.cfg.Archive == nil || !archive.ValidSessionID(id) {
		return LoadedSession{}, ErrSessionNotFound
	}
	if !a.turnMu.TryLock() {
		return LoadedSession{}, ErrSessionBusy
	}
	defer a.turnMu.Unlock()
	was := a.SessionID()
	if id == was {
		return LoadedSession{SessionID: id, Messages: a.cfg.Working.Len(), Current: true}, nil
	}
	profile, _ := a.Router().ForRole(a.plannerRole)
	r, err := a.readSession(ctx, id, a.resultView(profile), restoreLimits{restoreMaxMessages, restoreMaxBytes})
	if errors.Is(err, ErrSessionNotFound) {
		return LoadedSession{}, err
	}
	if err != nil {
		if ctx.Err() == nil {
			SessionReopenFailed.Log(a.ev(ctx), "agent", a.cfg.AgentID, "session", id, "err", err)
		}
		return LoadedSession{}, fmt.Errorf("session %s can't be read: %w", id, err)
	}
	msgs, repaired, dropped := pairToolCalls(fromFirstUser(r.msgs))
	if len(msgs) == 0 {
		return LoadedSession{}, ErrSessionNotFound
	}
	a.enterSession(id, msgs, r.seeds)
	compacted := a.compactLoaded(ctx, msgs, r.clipped > 0, profile)
	if r.clipped > 0 && !compacted {
		a.noteClipped(r)
	}
	conversation := strings.ToLower(rand.Text()[:8])
	a.conversationID.Store(&conversation)
	now := a.cfg.Working.Messages()
	out := LoadedSession{SessionID: id, Messages: len(now), Skipped: r.skipped, Repaired: repaired, Dropped: dropped, Clipped: r.clipped, Compacted: compacted}
	SessionReopened.Log(a.ev(ctx), "agent", a.cfg.AgentID, "session", id, "was", was, "messages", out.Messages,
		"tokens", estimateRouteContext(now, ""), "skipped", out.Skipped, "repaired", out.Repaired,
		"dropped", out.Dropped, "clipped", out.Clipped, "compacted", out.Compacted)
	return out, nil
}

func (a *Agent) enterSession(id string, msgs []working.Message, seeds []flowSeed) {
	a.switchSession(id, msgs)
	for _, s := range seeds {
		a.infoFlow.record(s.labels, s.content)
	}
	if a.cfg.OnSessionLoad != nil {
		a.cfg.OnSessionLoad()
	}
}

func (a *Agent) compactLoaded(ctx context.Context, msgs []working.Message, clipped bool, p model.Profile) bool {
	point := assemble.CompactionPoint(p)
	if !clipped && (point <= 0 || estimateRouteContext(msgs, "") < point) {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, loadCompactWait)
	defer cancel()
	a.compactWorking(ctx)
	return latestSummaryContent(a.cfg.Working.Messages()) != ""
}

func (a *Agent) readSession(ctx context.Context, id string, view resultView, lim restoreLimits) (restored, error) {
	var r restored
	for ev, err := range a.cfg.Archive.Reader().Stream(archive.Filter{SessionID: id, AgentID: a.cfg.AgentID}) {
		if ctx.Err() != nil {
			return restored{}, ctx.Err()
		}
		if errors.Is(err, archive.ErrParse) {
			r.skipped++
			continue
		}
		if err != nil {
			return restored{}, err
		}
		if ev.Origin != "" && ev.Origin != a.cfg.Origin {
			return restored{}, ErrSessionNotFound
		}
		r.seeds = keepSeeds(r.seeds, ev)
		m, ok := restoreMessage(ev, view)
		if !ok {
			continue
		}
		r.add(m, lim)
	}
	r.keepQuestion()
	return r, nil
}

func (r *restored) add(m working.Message, lim restoreLimits) {
	r.msgs = append(r.msgs, m)
	r.size += estimateRouteContextBytes(r.msgs[len(r.msgs)-1:])
	for r.size > lim.bytes && r.shortened < len(r.msgs)-1 {
		r.shorten(r.shortened)
		r.shortened++
	}
	for len(r.msgs) > 1 && (len(r.msgs) > lim.messages || r.size > lim.bytes) {
		if first := r.msgs[0]; isQuestion(first) {
			r.question = &first
		}
		r.size -= estimateRouteContextBytes(r.msgs[:1])
		r.msgs[0] = working.Message{}
		r.msgs = r.msgs[1:]
		r.shortened = max(0, r.shortened-1)
		r.clipped++
	}
}

func (r *restored) shorten(i int) {
	m := r.msgs[i]
	if m.Role != "tool" {
		return
	}
	name := ""
	for j := i - 1; j >= 0 && name == ""; j-- {
		if r.msgs[j].Role == "tool" {
			continue
		}
		for _, tc := range r.msgs[j].ToolCalls {
			if tc.ID == m.ToolCallID {
				name = tc.Name
			}
		}
		break
	}
	short := compress.Elided(m, name, false)
	if saved := len(m.Content) - len(short.Content); saved > 0 {
		r.msgs[i] = short
		r.size -= saved
	}
}

func (r *restored) keepQuestion() {
	if r.clipped == 0 || isQuestion(r.msgs[0]) {
		return
	}
	if r.question != nil {
		r.msgs = slices.Insert(r.msgs, 0, *r.question)
		r.question = nil
		r.clipped--
		return
	}
	kept := fromFirstUser(r.msgs)
	r.clipped += len(r.msgs) - len(kept)
	r.msgs = kept
}

func isQuestion(m working.Message) bool {
	return m.Role == "user" && m.Meta["kind"] != archive.KindJudgeNudge
}

func (a *Agent) noteClipped(r restored) {
	msgs := a.cfg.Working.Messages()
	if len(msgs) == 0 {
		return
	}
	note := fmt.Sprintf("[This conversation was too long to reopen whole: %d of its older messages are left out here.", r.clipped)
	if r.question != nil {
		q := r.question.Content
		if len(q) > restoreQuoteBytes {
			q = strings.ToValidUTF8(q[:restoreQuoteBytes], "") + "…"
		}
		note += " The last request among them: " + q
	}
	msgs[0].Content += "\n" + note + "]"
	a.cfg.Working.Replace(msgs)
}

func (a *Agent) resultView(p model.Profile) resultView {
	readOn, limit := a.canReadOn(p), p.ToolResultCap()
	return func(content string, labels []model.InfoFlowLabel, callID string) string {
		if !readOn {
			callID = ""
		}
		body, note := contextView(content, limit, hasSensitiveLabel(labels), callID)
		return body + note
	}
}

func restoreMessage(ev archive.Event, view resultView) (working.Message, bool) {
	m := working.Message{Role: ev.Role, Timestamp: ev.Timestamp}
	switch ev.Role {
	case "user":
		text := ev.Content
		if text != "" && ev.Metadata["kind"] == archive.KindJudgeNudge {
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
	labels, content := ev.ToolResult.Labels, ev.ToolResult.Content
	if read := ev.ToolResult.Read; read != nil {
		labels, content = read.Labels, read.Text
	}
	seeds = addSeed(seeds, flowSeed{labels, content})
	for _, img := range restoredImages(ev.Metadata) {
		seeds = addSeed(seeds, flowSeed{img.Labels, img.Path + "\n" + img.Name})
	}
	return seeds[max(0, len(seeds)-infoFlowRecentResults):]
}

func addSeed(seeds []flowSeed, s flowSeed) []flowSeed {
	if !hasSensitiveLabel(s.labels) || strings.TrimSpace(s.content) == "" {
		return seeds
	}
	same := func(o flowSeed) bool { return o.content == s.content && slices.Equal(o.labels, s.labels) }
	return append(slices.DeleteFunc(seeds, same), s)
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
